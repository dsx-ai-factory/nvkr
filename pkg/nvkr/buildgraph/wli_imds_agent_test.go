// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// The first Go probe must use the same explicit environment as preparation and
// compilation, even when the caller supplies incompatible workspace settings.
func TestWLIIMDSGoEnvironment(t *testing.T) {
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/nvidia-workload-identity"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		argv []string
	}{
		{"vendor", cat.Sources["nvidia-workload-identity"].VendorCommand},
		{"build", cat.Components[imdsAgent].BuildCommand},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "vendor"), 0700); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{"go.mod", "go.sum", "vendor/modules.txt"} {
				if err := os.WriteFile(filepath.Join(root, file), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			probe := `#!/bin/sh
set -eu
test "$GOENV" = off
test "$GOTOOLCHAIN" = local
test "$GOWORK" = off
case "$*" in
  'env GOVERSION') echo go1.26.10 ;;
  'env GOOS') echo linux ;;
  'env GOARCH') echo arm64 ;;
  'mod download'|'mod verify'|'mod vendor') ;;
  'build '*) test "$GOPROXY" = off; test "$GOSUMDB" = off; test "$CGO_ENABLED" = 0 ;;
  *) exit 1 ;;
esac
`
			if err := os.WriteFile(filepath.Join(root, "go"), []byte(probe), 0700); err != nil {
				t.Fatal(err)
			}
			argv := append([]string(nil), test.argv...)
			argv[2] = strings.NewReplacer("/src", root, "{{.Arch}}", "arm64").Replace(argv[2])
			cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"), "GOENV=/nonexistent/goenv", "GOTOOLCHAIN=auto", "GOWORK=/nonexistent/go.work")
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("recipe inherited caller Go settings: %v\n%s", err, output)
			}
		})
	}
}

func wliCode(err error) e.Code {
	if coded, ok := err.(*e.Error); ok {
		return coded.Code
	}
	return ""
}

// The DSX IMDS NodeAttestor agent selection lowers exactly two single-platform
// executable outputs onto one pinned root-module source. These checks bind the
// resolved graphs to that contract; they do not execute a producer.
func TestWLIIMDSAgentGraphs(t *testing.T) {
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/nvidia-workload-identity"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := definition.LoadDefinition(t.Context(), "../../../inputs/definitions/nvidia-workload-identity/imds-agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Outputs) != 2 {
		t.Fatalf("definition declares %d outputs, want the two agent executables", len(doc.Outputs))
	}
	lock, err := catalog.LoadLockContext(t.Context(), "../../../inputs/catalogs/nvidia-workload-identity")
	if err != nil {
		t.Fatal(err)
	}
	pin, ok := lock.Pins["nvidia-workload-identity"]
	if !ok {
		t.Fatal("agent source pin is missing")
	}
	source := cat.Sources["nvidia-workload-identity"]
	for _, output := range doc.Outputs {
		t.Run(output.Name, func(t *testing.T) {
			arch := strings.TrimPrefix(output.Platform, "linux/")
			wantImage := source.ToolchainImagesByArch[arch]
			if wantImage == "" {
				t.Fatal("selected architecture has no toolchain image")
			}
			resolved, err := buildgraph.Resolve(cat, buildgraph.Selection{
				Components: output.Components, Platform: output.Platform, OutputFormat: output.Format,
			})
			if err != nil {
				t.Fatal(err)
			}
			graph, err := buildgraph.Compile(resolved)
			if err != nil {
				t.Fatal(err)
			}
			if graph.Platform != output.Platform || len(graph.Nodes) != 3 {
				t.Fatalf("graph %q has %d nodes, want one fetch, build and verify", graph.Platform, len(graph.Nodes))
			}
			var fetch, build, verify *ir.Node
			for i := range graph.Nodes {
				switch graph.Nodes[i].Kind {
				case ir.KindFetch:
					fetch = &graph.Nodes[i]
				case ir.KindBuild:
					build = &graph.Nodes[i]
				case ir.KindVerify:
					verify = &graph.Nodes[i]
				}
			}
			if fetch == nil || build == nil || verify == nil {
				t.Fatalf("graph kinds are %s/%s/%s", graph.Nodes[0].Kind, graph.Nodes[1].Kind, graph.Nodes[2].Kind)
			}
			if fetch.Repo != "https://github.com/dsx-ai-factory/nvidia-workload-identity" ||
				fetch.Commit != pin.Commit || fetch.TreeHash != pin.TreeHash {
				t.Fatalf("fetch node lost the exact v1.15.0 root-source identity: %+v", fetch)
			}
			if fetch.VendorImage != wantImage {
				t.Fatalf("vendor image %q does not match the %s producer toolchain", fetch.VendorImage, arch)
			}
			vendor := strings.Join(fetch.VendorCmd, "\n")
			for _, required := range []string{"go mod download", "go mod verify", "go mod vendor", `test "$before" = "$after"`} {
				if !strings.Contains(vendor, required) {
					t.Fatalf("vendor command omits %q", required)
				}
			}
			if build.Toolchain != wantImage ||
				build.SourceCommit != pin.Commit || build.SourceTreeHash != pin.TreeHash || !build.SourceReadOnly {
				t.Fatalf("build node lost its source or toolchain binding: %+v", build)
			}
			if build.OutputType != "host-package" || build.WriteDir != "nvkr-output" ||
				build.ArtifactPath != "nvkr-output/dsx-imds-node-attestor-agent" || build.Version != strings.TrimPrefix(pin.Tag, "v") {
				t.Fatalf("build node lost its host-package contract: %+v", build)
			}
			command := strings.Join(build.Command, "\n")
			if !strings.Contains(command, "./cmd/dsx-imds-node-attestor-agent") || strings.Contains(command, "dsx-imds-node-attestor-server") {
				t.Fatal("build command does not compile exactly the agent package")
			}
			for _, required := range []string{"GOENV=off", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "-mod=vendor", "-trimpath", "-buildvcs=false"} {
				if !strings.Contains(command, required) {
					t.Fatalf("build command omits the offline flag %q", required)
				}
			}
			env := map[string]string{}
			for _, variable := range build.Env {
				env[variable.Name] = variable.Value
			}
			wantEnv := map[string]string{
				"CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": arch, "GOTOOLCHAIN": "local",
			}
			for name, value := range wantEnv {
				if env[name] != value {
					t.Fatalf("build env %s = %q, want %q", name, env[name], value)
				}
			}
			if build.Needs == nil || len(build.Needs) != 1 || build.Needs[0] != fetch.ID || len(verify.Needs) != 1 || verify.Needs[0] != build.ID {
				t.Fatal("graph dependencies do not chain fetch into build into verify")
			}
		})
	}
}

func TestWLIIMDSAgentGraphRejectsMismatchedSelections(t *testing.T) {
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/nvidia-workload-identity"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		selection buildgraph.Selection
		code      e.Code
	}{
		{"undeclared platform", buildgraph.Selection{Components: []string{"dsx-imds-node-attestor-agent"}, Platform: "linux/riscv64", OutputFormat: definition.OutputExecutable}, e.CodeInvalidCatalog},
		{"valid unsupported executable target", buildgraph.Selection{Components: []string{"dsx-imds-node-attestor-agent"}, Platform: "darwin/arm64", OutputFormat: definition.OutputExecutable}, e.CodeEngineCapability},
		{"unknown producer", buildgraph.Selection{Components: []string{"dsx-imds-node-attestor-server"}, Platform: "linux/amd64", OutputFormat: definition.OutputExecutable}, e.CodeInvalidCatalog},
		{"duplicate producer", buildgraph.Selection{Components: []string{"dsx-imds-node-attestor-agent", "dsx-imds-node-attestor-agent"}, Platform: "linux/amd64", OutputFormat: definition.OutputExecutable}, e.CodeInvalidCatalog},
	} {
		t.Run(test.name, func(t *testing.T) {
			resolved, err := buildgraph.Resolve(cat, test.selection)
			if test.name == "unknown producer" && (err == nil || !strings.Contains(err.Error(), "unknown selected component")) {
				t.Fatalf("unknown producer refused for another reason: %v", err)
			}
			if resolved != nil || wliCode(err) != test.code {
				t.Fatalf("Resolve = %+v, %v; want no result and %s", resolved, err, test.code)
			}
		})
	}
}
