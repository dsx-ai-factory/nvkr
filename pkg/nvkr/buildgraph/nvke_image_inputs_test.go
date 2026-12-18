// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// Exercise the loaded and compiled catalog command, including its source-derived
// environment. The stand-ins observe the compiler and composer handoffs; they do
// not claim to build a signed repository or a disk.
func TestNVKEImageInputsPassPinnedVersionToComposer(t *testing.T) {
	selected := loadNodeImageCatalog(t)
	for _, name := range []string{"nvke-image-inputs", "nvke-image-inputs-diagnostic"} {
		if selected.Components[name].Materials["ovn"] != "nvke-cni-ovn" {
			t.Fatalf("%s must consume the maintained OVN stream selected by the publisher's source locks", name)
		}
		for _, arch := range []string{"amd64", "arm64"} {
			t.Run(name+"/"+arch, func(t *testing.T) {
				description, err := selected.Describe(name)
				if err != nil {
					t.Fatal(err)
				}
				members := append(slices.Clone(description.Closure), name)
				resolved, err := buildgraph.Resolve(selected, buildgraph.Selection{Platform: "linux/" + arch, Components: members})
				if err != nil {
					t.Fatal(err)
				}
				graph, err := buildgraph.CompileWithRuntimeTools(resolved, nil, fixtureRuntimeProducers(resolved))
				if err != nil {
					t.Fatal(err)
				}
				var build, fetch ir.Node
				for _, node := range graph.Nodes {
					if node.Kind == ir.KindBuild && node.Component == name {
						build = node
					}
					if node.Kind == ir.KindFetch && strings.Contains(strings.Join(node.VendorCmd, "\n"), "cd ../os-image") {
						fetch = node
					}
				}
				if len(build.Command) != 3 || len(fetch.VendorCmd) != 3 {
					t.Fatal("missing composer build or publisher dependency acquisition")
				}
				if !strings.Contains(fetch.VendorCmd[2], "go.mod go.sum ../agent/go.mod ../agent/go.sum") ||
					!strings.Contains(fetch.VendorCmd[2], "GOPROXY=off timeout --kill-after=10s 180s go mod vendor") {
					t.Fatal("publisher dependencies must be vendored with both modules' pins protected")
				}
				root := t.TempDir()
				bin := filepath.Join(root, "bin")
				for _, dir := range []string{bin, filepath.Join(root, "os-image")} {
					if err := os.MkdirAll(dir, 0700); err != nil {
						t.Fatal(err)
					}
				}
				for tool, body := range map[string]string{
					"go": `#!/bin/sh
[ "$GOENV/$GOWORK/$GOTOOLCHAIN/$GOFLAGS/$GOPROXY/$CGO_ENABLED" = 'off/off/local/-mod=vendor/off/0' ] || exit 90
[ "$1 $2 $3" = 'build -trimpath -o' ] || exit 91
[ "$5" = './cmd/nvke-os' ] || exit 92
touch "$4"
`,
					"python3": `#!/bin/sh
[ -f "$TEST_ROOT/nvkr-output/bin/nvke-os" ] || exit 93
printf '%s\n' "$@" > "$TEST_ROOT/composer-args"
`,
				} {
					if err := os.WriteFile(filepath.Join(bin, tool), []byte(body), 0700); err != nil {
						t.Fatal(err)
					}
				}
				command := slices.Clone(build.Command)
				command[2] = strings.ReplaceAll(command[2], "/src/", filepath.ToSlash(root)+"/")
				cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
				cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TEST_ROOT="+root)
				for _, variable := range build.Env {
					cmd.Env = append(cmd.Env, variable.Name+"="+variable.Value)
				}
				if output, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("execute composer handoff: %v: %s", err, output)
				}
				args, err := os.ReadFile(filepath.Join(root, "composer-args"))
				if err != nil {
					t.Fatal(err)
				}
				argv := strings.Split(strings.TrimSpace(string(args)), "\n")
				for flag, want := range map[string]string{"--version": selected.Components[name].Tag, "--architecture": arch} {
					index := slices.Index(argv, flag)
					if index < 0 || index+1 >= len(argv) || argv[index+1] != want {
						t.Fatalf("composer argv %q must pass %s %q", argv, flag, want)
					}
				}
			})
		}
	}
}
