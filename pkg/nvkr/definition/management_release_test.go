// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// Exercise the maintained selection against the catalog's inventory contract.
// This is input admission coverage, not native execution or publication evidence.
func TestManagementReleaseClosure(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	composition, err := LoadComposite(t.Context(), root, "inputs/definitions/nvke/nvke-release.composite.yaml")
	if err != nil {
		t.Fatal(err)
	}
	effective := composition.Effective()
	outputs := make(map[string]DefinitionOutput)
	for _, output := range effective.Outputs {
		outputs[output.Name] = output
	}
	if _, ok := outputs["aicr-inventory"]; !ok {
		t.Fatal("release lost aicr-inventory")
	}
	if _, ok := outputs["management-seed-provisioned"]; ok {
		t.Fatal("seed requires the deferred catalog inputs")
	}
	raw, err := os.ReadFile(filepath.Join(root, "inputs/catalogs/management-clusters/registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var registry struct {
		Components map[string]struct {
			Materials map[string]string `json:"materials"`
			Tool      string            `json:"tool"`
			Source    string            `json:"source"`
			Platforms []string          `json:"platforms"`
		} `json:"components"`
	}
	if err := yaml.Unmarshal(raw, &registry); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ arch, output string }{
		{"amd64", "management-site-capnico"},
	} {
		t.Run(tc.arch, func(t *testing.T) {
			bundle, ok := outputs[tc.output]
			if !ok || bundle.Format != OutputBundle || bundle.Platform != "linux/"+tc.arch {
				t.Fatal("missing native bundle output")
			}
			inventory := "management-inventory-" + tc.arch
			if !slices.Contains(bundle.Components, inventory) || !slices.Contains(bundle.Components, "site-capnico-recipe-"+tc.arch) || !slices.Contains(bundle.Components, "site-capnico-"+tc.arch) {
				t.Fatal("incomplete bundle component closure")
			}
			tool := slices.IndexFunc(effective.InternalTools, func(tool InternalTool) bool { return tool.Name == "management-runtime-"+tc.arch })
			if tool < 0 || effective.InternalTools[tool].Platform != bundle.Platform || effective.InternalTools[tool].Result != "management-aicr-runtime" {
				t.Fatal("bundle lacks native in-Run runtime")
			}
			executable := "management-aicr-" + tc.arch
			for _, producer := range []string{"site-capnico-" + tc.arch, "site-capnico-recipe-" + tc.arch} {
				if registry.Components[producer].Tool != executable {
					t.Fatalf("%s lost its distinct native executable", producer)
				}
			}
			pin := registry.Components[executable]
			if pin.Source != executable || !slices.Equal(pin.Platforms, []string{bundle.Platform}) {
				t.Fatal("native executable alias lost the existing source pin or platform")
			}
			materials := registry.Components[inventory].Materials

			if err := checkManagementReleaseMaterials(materials); err != nil {
				t.Fatal(err)
			}
			for name, outputName := range materials {
				output, exists := outputs[outputName]
				if !exists {
					t.Fatalf("inventory material %s has no selected output %s", name, outputName)
				}
				switch output.Format {
				case OutputOCI:
					if !slices.Equal(output.Platforms, []string{"linux/amd64", "linux/arm64"}) {
						t.Fatalf("inventory image %s lacks exact native index coverage: %v", name, output.Platforms)
					}
				case OutputHelm:
				default:
					t.Fatalf("inventory material %s has unsupported output format %s", name, output.Format)
				}
			}
		})
	}
}

func TestManagementNativeToolPinsPreserveReleaseBytes(t *testing.T) {
	raw, err := os.ReadFile("../../../inputs/catalogs/management-clusters/pins.lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	type tool struct {
		Platform         string `json:"platform"`
		URL              string `json:"url"`
		Format           string `json:"format"`
		ArchiveDigest    string `json:"archiveDigest"`
		ExecutableDigest string `json:"executableDigest"`
		ExecutablePath   string `json:"executablePath"`
		Companions       []struct {
			Path   string `json:"path"`
			Digest string `json:"digest"`
		} `json:"companions,omitempty"`
	}
	var lock struct {
		Pins map[string]struct {
			Commit          string `json:"commit"`
			TreeHash        string `json:"treeHash"`
			Tag             string `json:"tag"`
			Tools           []tool `json:"tools"`
			GoVersion       string `json:"goVersion"`
			SourceDateEpoch int64  `json:"sourceDateEpoch"`
		} `json:"pins"`
	}
	if err := yaml.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	original := lock.Pins["management-aicr"]
	if original.Tag != "v1.4.0" || len(original.Tools) != 2 {
		t.Fatal("expected original two-platform AICR release")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			alias := lock.Pins["management-aicr-"+arch]
			if alias.Tag != original.Tag || alias.Commit != original.Commit || alias.TreeHash != original.TreeHash || alias.GoVersion != original.GoVersion || alias.SourceDateEpoch != original.SourceDateEpoch || len(alias.Tools) != 1 {
				t.Fatal("native alias changed the source release")
			}
			i := slices.IndexFunc(original.Tools, func(pin tool) bool { return pin.Platform == "linux/"+arch })
			if i < 0 || !reflect.DeepEqual(alias.Tools[0], original.Tools[i]) {
				t.Fatal("native alias changed release executable bytes or transport")
			}
		})
	}
}

// This is the product membership contract, independent of the authored mapping.
func checkManagementReleaseMaterials(materials map[string]string) error {
	expected := map[string]string{
		"nktp":                          "management-nktp",
		"nktp-collector-image":          "management-nktp-collector-image",
		"nktp-kube-state-metrics-image": "management-nktp-kube-state-metrics-image",
		"nktp-kubectl-image":            "management-nktp-kubectl-image",
		"nktp-lgtm-image":               "management-nktp-lgtm-image",
		"nktp-metrics-server-image":     "management-nktp-metrics-server-image",
		"nktp-node-exporter-image":      "management-nktp-node-exporter-image",
		"nktp-operator-image":           "management-nktp-operator-image",
		"nktp-target-allocator-image":   "management-nktp-target-allocator-image",
	}
	for _, name := range []string{
		"capnico-chart", "capnico-controller", "cert-manager",
		"cert-manager-acmesolver-image", "cert-manager-cainjector-image",
		"cert-manager-controller-image", "cert-manager-startupapicheck-image",
		"cert-manager-webhook-image", "controller-chart", "controller-profiles",
		"csi-node-driver-registrar-image", "nvke-controller", "postgresql",
		"postgresql-image", "spiffe-csi-image", "spire", "spire-agent-image",
		"spire-bash-image", "spire-controller-manager-image", "spire-crds",
		"spire-oidc-image", "spire-server-image", "spire-test-busybox-image",
		"spire-test-step-image", "spire-test-toolkit-image", "spire-tpm-server-image",
		"temporal", "temporal-admin-tools-image", "temporal-server-image", "temporal-ui-image",
	} {
		expected[name] = name
	}
	if !maps.Equal(materials, expected) {
		return fmt.Errorf("management inventory material mapping differs: got %v; want %v", materials, expected)
	}
	return nil
}

func TestManagementReleaseMaterialMapping(t *testing.T) {
	raw, err := os.ReadFile("../../../inputs/catalogs/management-clusters/registry.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var registry struct {
		Components map[string]struct {
			Materials map[string]string `json:"materials"`
		} `json:"components"`
	}
	if err := yaml.Unmarshal(raw, &registry); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		materials := registry.Components["management-inventory-"+arch].Materials
		for _, tc := range []struct {
			name      string
			mutate    func(map[string]string)
			wantError bool
		}{
			{"complete", func(map[string]string) {}, false},
			{"missing image", func(m map[string]string) { delete(m, "nktp-lgtm-image") }, true},
			{"same-format substitution", func(m map[string]string) {
				m["nktp-collector-image"] = "management-nktp-operator-image"
			}, true},
		} {
			t.Run(arch+"/"+tc.name, func(t *testing.T) {
				changed := maps.Clone(materials)
				tc.mutate(changed)
				err := checkManagementReleaseMaterials(changed)
				if tc.wantError {
					if err == nil || !strings.Contains(err.Error(), "material mapping differs") {
						t.Fatalf("expected mapping refusal; got %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
