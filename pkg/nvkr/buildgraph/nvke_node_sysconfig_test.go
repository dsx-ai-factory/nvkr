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
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestNVKENodeSysconfigDiskClosure(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			definitionPath := "inputs/definitions/diagnostics/os-" + arch + ".yaml"
			environmentPath := "inputs/environments/local-linux-" + arch + "-kvm.yaml"
			d, err := definition.LoadDefinition(t.Context(), definitionPath)
			if err != nil {
				t.Fatal(err)
			}
			env, err := definition.LoadEnvironment(t.Context(), environmentPath)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := factory.CompileDocuments(t.Context(), definitionPath, d, environmentPath, env, "sysconfig-test")
			if err != nil {
				t.Fatal(err)
			}
			for _, build := range plan.Builds {
				if strings.HasPrefix(build.Name, "internal/") {
					continue
				}
				var producer string
				for _, node := range build.Graph.Nodes {
					if node.Kind == ir.KindBuild && node.Component == "nvke-node-sysconfig" {
						producer = node.ID
					}
				}
				if producer == "" {
					t.Fatal("disk closure lacks the sysconfig producer")
				}
				bound := false
				for _, node := range build.Graph.Nodes {
					if node.Kind != ir.KindBuild || node.Component != "nvke-image-inputs-diagnostic" {
						continue
					}
					for _, material := range node.Materials {
						if material.Binding == "nvke-node-sysconfig" {
							bound = material.Component == "nvke-node-sysconfig" && material.Producer == producer && slices.Contains(node.Needs, producer)
						}
					}
				}
				if !bound {
					t.Fatal("image composer lacks the exact sysconfig material dependency")
				}
			}
		})
	}
}

func sysconfigCommand(t *testing.T, arch string) []string {
	t.Helper()
	cat := loadNodeImageCatalog(t)
	for _, name := range []string{"nvke-image-inputs", "nvke-image-inputs-diagnostic"} {
		if cat.Components[name].Materials["nvke-node-sysconfig"] != "nvke-node-sysconfig" {
			t.Fatalf("%s lacks the sysconfig archive binding", name)
		}
	}
	producer, ok := cat.Components["nvke-node-sysconfig"]
	if !ok || !producer.FromSource || producer.Commit == "" || producer.OutputType != "tarball" {
		t.Fatal("sysconfig must be a pinned from-source tarball producer")
	}
	resolved, err := buildgraph.Resolve(cat, buildgraph.Selection{Platform: "linux/" + arch, Components: []string{"nvke-node-sysconfig"}})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := buildgraph.CompileWithRuntimeTools(resolved, nil, fixtureRuntimeProducers(resolved))
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range graph.Nodes {
		if node.Kind == ir.KindBuild && node.Component == "nvke-node-sysconfig" {
			if node.SourceCommit != producer.Commit || node.Network != ir.NetworkNone {
				t.Fatal("sysconfig packaging lost its pinned source or offline build")
			}
			return node.Command
		}
	}
	t.Fatal("sysconfig Build missing")
	return nil
}

func TestNVKENodeSysconfigArchive(t *testing.T) {
	gnuTar := gnuTarPath(t)
	for _, arch := range []string{"amd64", "arm64"} {
		command := sysconfigCommand(t, arch)
		for _, tc := range []struct {
			name, control string
			extra         bool
			valid         bool
		}{
			{"valid", "Package: nvke-node-sysconfig\nArchitecture: all\nVersion: 0.1.0\n", false, true},
			{"wrong package", "Package: other\nArchitecture: all\nVersion: 0.1.0\n", false, false},
			{"wrong architecture", "Package: nvke-node-sysconfig\nArchitecture: " + arch + "\nVersion: 0.1.0\n", false, false},
			{"wrong version", "Package: nvke-node-sysconfig\nArchitecture: all\nVersion: 9.0.0\n", false, false},
			{"extra package", "Package: nvke-node-sysconfig\nArchitecture: all\nVersion: 0.1.0\n", true, false},
			{"symlinked package", "Package: nvke-node-sysconfig\nArchitecture: all\nVersion: 0.1.0\n", false, false},
			{"missing package", "", false, false},
		} {
			t.Run(arch+"/"+tc.name, func(t *testing.T) {
				root := filepath.Join(t.TempDir(), "source with spaces")
				packaging := filepath.Join(root, "os-image/packages/nvke-node-sysconfig/packaging")
				for _, dir := range []string{packaging, filepath.Join(root, "os-image/files"), filepath.Join(root, "bin")} {
					if err := os.MkdirAll(dir, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				// Substitute only the upstream package builder and control reader.
				// The catalog's admission and tar commands execute unchanged.
				builder := "#!/bin/bash\nset -eu\nmkdir -p \"$1\"\nif [ -n \"$FIXTURE_CONTROL\" ]; then printf '%s' \"$FIXTURE_CONTROL\" >\"$1/nvke-node-sysconfig_0.1.0_all.deb\"; fi\nif [ \"$FIXTURE_EXTRA\" = true ]; then touch \"$1/extra.deb\"; fi\n"
				if tc.name == "symlinked package" {
					builder += "mv \"$1/nvke-node-sysconfig_0.1.0_all.deb\" \"$FIXTURE_ROOT/package\"\nln -s \"$FIXTURE_ROOT/package\" \"$1/nvke-node-sysconfig_0.1.0_all.deb\"\n"
				}
				for path, body := range map[string]string{
					filepath.Join(packaging, "build-deb.sh"): builder,
					filepath.Join(root, "bin/dpkg-deb"):      "#!/bin/sh\n[ \"$1\" = --field ] || exit 2\nsed -n \"s/^$3: //p\" \"$2\"\n",
				} {
					if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(gnuTar, filepath.Join(root, "bin/tar")); err != nil {
					t.Fatal(err)
				}
				script := strings.ReplaceAll(command[2], "/src/", `"${FIXTURE_ROOT}/"`)
				cmd := exec.CommandContext(t.Context(), command[0], command[1], script)
				cmd.Dir = root
				extra := "false"
				if tc.extra {
					extra = "true"
				}
				cmd.Env = append(os.Environ(), "FIXTURE_ROOT="+root, "FIXTURE_CONTROL="+tc.control, "FIXTURE_EXTRA="+extra,
					"SOURCE_DATE_EPOCH=1793236039", "PATH="+filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
				out, err := cmd.CombinedOutput()
				archive := filepath.Join(root, "nvkr-output/nvke-node-sysconfig.tar")
				if !tc.valid {
					if err == nil {
						t.Fatalf("invalid package accepted: %s", out)
					}
					if _, err := os.Stat(archive); !os.IsNotExist(err) {
						t.Fatal("rejection left a sysconfig archive", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("valid package rejected: %v: %s", err, out)
				}
				members := readDOCAOVSArchive(t, archive)
				if len(members) != 1 || members["nvke-node-sysconfig_0.1.0_all.deb"] != tc.control {
					t.Fatalf("unexpected archive members: %v", members)
				}
			})
		}
	}
}

func TestNVKENodeSysconfigProducer(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			command := sysconfigCommand(t, arch)
			if len(command) != 3 || command[0] != "bash" || command[1] != "-ec" {
				t.Fatalf("unexpected package command: %q", command)
			}
			if out, err := exec.CommandContext(t.Context(), "bash", "-n", "-c", command[2]).CombinedOutput(); err != nil {
				t.Fatalf("invalid package shell command: %v: %s", err, out)
			}
		})
	}
}
