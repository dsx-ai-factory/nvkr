// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// Compiler admission is not proof that the upstream tools were built or that a
// management cluster, site or QCOW2-backed tenant runs.
func TestLaptopInstallerToolsContract(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	path := filepath.Join("inputs", "definitions", "diagnostics", "demo-arm64", "tools.json")
	for _, tc := range []struct {
		name               string
		foreign, duplicate bool
		wantCode           e.Code
	}{
		{"Docker", false, false, ""},
		{"foreign target", true, false, e.CodeNoMatch},
		{"duplicate tool", false, true, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := definition.LoadDefinition(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			envPath := "inputs/environments/local-arm64-tcg.json"
			env, err := definition.LoadEnvironment(t.Context(), envPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.foreign {
				doc.Outputs[0].Platform = "linux/amd64"
			}
			if tc.duplicate {
				doc.Outputs[0].Components = append(doc.Outputs[0].Components, "helm-installer-local")
			}
			plan, err := CompileDocuments(t.Context(), path, doc, envPath, env, "tools-contract")
			if tc.wantCode != "" {
				assertFactoryErrorCode(t, err, tc.wantCode)
				if plan != nil {
					t.Fatal("invalid selection returned an executable Plan")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			want := []string{"clusterctl-installer-local", "helm-installer-local", "kind-installer-local", "kubectl-installer-local", "oras-installer-local"}
			if len(plan.Builds) != 1 || !slices.Equal(plan.Builds[0].Components, want) ||
				len(plan.LifecycleOutputs) != 1 || plan.LifecycleOutputs[0].Name != "installer-tools-arm64" {
				t.Fatal("tools must be one complete five-component executable bundle")
			}
			const tools = "inputs/catalogs/tools"
			lock, err := catalog.LoadLockContext(t.Context(), tools)
			if err != nil {
				t.Fatal(err)
			}
			sources, err := catalog.ReadSourcesContext(t.Context(), catalog.Dir(tools))
			if err != nil {
				t.Fatal(err)
			}
			images := make(map[string]string)
			pending := make(map[string]catalog.Pin)
			for _, component := range plan.Builds[0].ResolvedComponents {
				tool := strings.TrimSuffix(component.Name, "-installer-local")
				source := tool + "-installer-hosted"
				if tool == "helm" {
					source = "helm-installer-local"
				}
				pin := lock.Pins[source]
				if pin.Tag != "v"+sources[source].Constraint || component.Tag != pin.Tag || component.Commit != pin.Commit || component.TreeHash != pin.TreeHash ||
					component.Repo != sources[source].Repo || !component.FromSource || component.Prebuilt != nil ||
					component.OutputType != "raw" || component.ArtifactPath != "nvkr-output/"+tool {
					t.Fatalf("%s selected %s %s %s %s, want %s %+v", component.Name, component.Repo, component.Tag, component.Commit, component.TreeHash, source, pin)
				}
				pending[component.Repo] = pin
				images[component.Name] = sources[source].ToolchainImagesByArch["arm64"]
			}
			fetches, producers := 0, 0
			for _, node := range plan.Builds[0].Graph.Nodes {
				switch node.Kind {
				case ir.KindPull:
					t.Fatal("tools must not fall back to prebuilt release acquisition")
				case ir.KindFetch:
					fetches++
					pin, ok := pending[node.Repo]
					if !ok || node.Commit != pin.Commit || node.TreeHash != pin.TreeHash {
						t.Fatalf("unexpected fetch %s %s %s, pending pin %+v", node.Repo, node.Commit, node.TreeHash, pin)
					}
					delete(pending, node.Repo)
					command := strings.Join(node.VendorCmd, " ")
					if command != "" {
						for _, required := range []string{"GOTOOLCHAIN=local", "go mod download", "go mod verify", "go mod vendor", "sha256sum --quiet -c -"} {
							if !strings.Contains(command, required) {
								t.Fatalf("incomplete bounded preparation: missing %s", required)
							}
						}
					}
					if node.Repo == "https://github.com/helm/helm" {
						if strings.Count(command, "test \"$(readlink ") != 4 || !strings.Contains(command, "held hosted fetch route") ||
							!strings.Contains(command, "git -c safe.directory=/src rm --") || strings.Contains(command, "safe.directory=*") {
							t.Fatal("Helm fixture preparation must be exact, checked and explicitly local-only")
						}
						for _, path := range []string{
							"internal/chart/v3/loader/testdata/frobnitz_with_dev_null/null",
							"pkg/chart/v2/loader/testdata/frobnitz_with_dev_null/null",
							"internal/third_party/dep/fs/testdata/symlinks/invalid-symlink",
							"internal/third_party/dep/fs/testdata/symlinks/windows-file-symlink",
						} {
							if strings.Count(command, path) != 2 {
								t.Fatalf("Helm fixture %s must be target-checked and removed exactly once", path)
							}
						}
					}
				case ir.KindBuild:
					producers++
					image := images[node.Component]
					if node.BuilderType != ir.BuilderOCIHermetic || node.Network != ir.NetworkNone || !node.SourceReadOnly ||
						image == "" || node.Toolchain != image {
						t.Fatalf("%s must build offline in %q, got %q", node.Component, image, node.Toolchain)
					}
					command := strings.Join(node.Command, " ")
					if !strings.Contains(command, "GOPROXY=off") || !strings.Contains(command, "-mod=vendor") || strings.Contains(command, "GOFLAGS=") {
						t.Fatal("offline producers must preserve the compiler's reproducibility GOFLAGS")
					}
					if node.Component == "helm-installer-local" && (!strings.Contains(command, "version.metadata=") || !strings.Contains(command, "version --template")) {
						t.Fatal("Helm must stamp and execute the exact selected version")
					}
					if node.Component == "kubectl-installer-local" && (!strings.Contains(command, "k8s.io/component-base/version.gitVersion=") || !strings.Contains(command, "k8s.io/client-go/pkg/version.gitVersion=")) {
						t.Fatal("kubectl must stamp both upstream version namespaces")
					}
				}
			}
			if len(pending) != 0 || fetches != len(want) || producers != len(want) {
				t.Fatalf("fetches=%d producers=%d; missing source pins: %v", fetches, producers, pending)
			}
			for _, node := range plan.Graph.Nodes {
				if node.Kind == "sign" || node.Kind == "publish" {
					t.Fatal("the local tools lane cannot imply signed publication")
				}
			}
		})
	}
}
