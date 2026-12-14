// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// These are compiler contracts, not a five-output build or installation test.
func TestLaptopSiteArtifactContract(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	definitionPath := filepath.Join("inputs", "definitions", "diagnostics", "demo-arm64", "site.json")
	for _, tc := range []struct {
		name             string
		foreign, unbound bool
		wantCode         e.Code
	}{
		{"Docker", false, false, ""},
		{"foreign target", true, false, e.CodeNoMatch},
		{"unbound controller chart", false, true, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := definition.LoadDefinition(t.Context(), definitionPath)
			if err != nil {
				t.Fatal(err)
			}
			environmentPath := "inputs/environments/local-arm64-tcg.json"
			env, err := definition.LoadEnvironment(t.Context(), environmentPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.foreign {
				for i := range doc.Outputs {
					doc.Outputs[i].Platform = "linux/amd64"
				}
			}
			if tc.unbound {
				doc.Outputs[0].Helm = nil
			}
			plan, err := CompileDocuments(t.Context(), definitionPath, doc, environmentPath, env, "contract-test")
			if tc.wantCode != "" {
				assertFactoryErrorCode(t, err, tc.wantCode)
				if plan != nil {
					t.Fatal("rejected inputs returned an executable Plan")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			installerPin, err := plan.CatalogSnapshot.SourcePin("nvke-cli-local-site")
			if err != nil {
				t.Fatal(err)
			}
			installerSource := plan.CatalogSnapshot.Sources["nvke-cli-local-site"]
			compiler := installerSource.ToolchainImage
			var names []string
			for _, output := range plan.LifecycleOutputs {
				names = append(names, output.Name)
			}
			if !slices.Equal(names, []string{"controller-chart", "controller-profiles", "nktp", "nvke-controller", "nvkectl"}) {
				t.Fatalf("not the declared five-output site subset: %v", names)
			}
			for _, build := range plan.Builds {
				if build.Platform != "linux/arm64" || len(build.Components) != 1 {
					t.Fatalf("unexpected source target: %+v", build)
				}
				if build.Name == "nktp" {
					// The selected NVKE release installs NKTP from NGC, so the site
					// acquires that pinned chart instead of building one from source.
					if !slices.Equal(build.Components, []string{"nktp-chart-ngc"}) {
						t.Fatalf("NKTP must select the NGC chart its NVKE release installs: %v", build.Components)
					}
					pulls := 0
					for _, node := range build.Graph.Nodes {
						switch node.Kind {
						case ir.KindFetch, ir.KindBuild:
							t.Fatal("NKTP must not be built from source")
						case ir.KindPull:
							pulls++
						}
					}
					if pulls != 1 {
						t.Fatalf("NKTP pulls=%d want 1", pulls)
					}
					continue
				}
				fetches, producers := 0, 0
				for _, node := range build.Graph.Nodes {
					switch node.Kind {
					case ir.KindPull:
						t.Fatal("site applications/charts must not fall back to acquired releases")
					case ir.KindFetch:
						fetches++
						if node.Repo != installerSource.Repo || node.Commit != installerPin.Commit || node.TreeHash != installerPin.TreeHash {
							t.Fatal("CLI, controller and controller chart must share the selected installer source")
						}
						if build.Name == "nvkectl" {
							command := strings.Join(node.VendorCmd, " ")
							for _, required := range []string{"GOWORK=off", "go mod verify", "go mod vendor", "cli/go.mod cli/go.sum", "$i == \"=>\"", "CLI has no local replace targets", "unsupported CLI replace target", "test ! -e controller/deploy/charts/go.sum", "sha256sum --quiet -c"} {
								if !strings.Contains(command, required) {
									t.Fatalf("CLI preparation lacks %q", required)
								}
							}
						}
					case ir.KindBuild:
						producers++
						if build.Name == "nvke-controller" {
							command := strings.Join(node.Command, " ")
							if node.BuilderType != ir.BuilderBuildKit || node.Network != ir.NetworkDefault || !strings.Contains(command, "--local dockerfile=/src/controller") {
								t.Fatal("controller must use its source-owned Dockerfile with declared build networking")
							}
							if strings.Count(command, "--opt build-arg:GOLANG_IMAGE=docker.io/library/"+compiler) != 1 {
								t.Fatal("controller must bind the exact reviewed compiler through its source-owned build argument")
							}
						} else if build.Name == "controller-profiles" {
							if node.BuilderType != ir.BuilderBuildKit || node.Network != ir.NetworkDefault || len(node.Patches) != 1 {
								t.Fatal("profiles must use the authenticated diagnostic image producer")
							}
						} else if node.Network != ir.NetworkNone || !node.SourceReadOnly {
							t.Fatal("CLI/chart producers must consume prepared sources offline and read-only")
						}
						if build.Name == "nvkectl" && node.Toolchain != compiler {
							t.Fatal("site CLI must select the exact reviewed compiler, not the retained producer pin")
						}
						if build.Name == "nvkectl" && !strings.Contains(strings.Join(node.Command, " "), "make -C cli build NVKECTL_TREE=clean") {
							t.Fatal("source-owned Make must own the changed CLI linker symbols and stamp assertion")
						}
					}
				}
				if fetches != 1 || producers != 1 {
					t.Fatalf("%s fetches=%d producers=%d", build.Name, fetches, producers)
				}
			}
			found := false
			for _, node := range plan.Graph.Nodes {
				if node.ID == "package/controller-chart" {
					found = node.HelmImage != nil && slices.Contains(node.Inputs, "package/nvke-controller")
				}
				if node.Kind == "publish" || node.Kind == "sign" {
					t.Fatal("local candidate must not imply publication or signing")
				}
			}
			if !found {
				t.Fatal("controller chart must bind the exact produced controller image")
			}
		})
	}
}
