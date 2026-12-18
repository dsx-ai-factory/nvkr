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
	for _, config := range []string{"seed-provisioned", "site-capnico"} {
		t.Run(config, func(t *testing.T) {
			bundle, ok := outputs["management-"+config]
			if !ok || bundle.Format != OutputBundle || bundle.Platform != "linux/amd64" {
				t.Fatal("missing native bundle output")
			}
			inventory := "management-inventory"
			if !slices.Equal(bundle.Components, []string{inventory, config, config + "-recipe"}) {
				t.Fatal("incomplete bundle component closure")
			}
			tool := slices.IndexFunc(effective.InternalTools, func(tool InternalTool) bool { return tool.Name == "management-runtime" })
			if tool < 0 || effective.InternalTools[tool].Platform != bundle.Platform || effective.InternalTools[tool].Result != "management-aicr-runtime" {
				t.Fatal("bundle lacks native in-Run runtime")
			}
			executable := "management-aicr"
			for _, producer := range []string{config, config + "-recipe"} {
				if registry.Components[producer].Tool != executable {
					t.Fatalf("%s lost its distinct native executable", producer)
				}
			}
			pin := registry.Components[executable]
			if pin.Source != executable || !slices.Equal(pin.Platforms, []string{"linux/amd64", "linux/arm64"}) {
				t.Fatal("native executable lost its shared source or platform coverage")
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
	reviewed := lock.Pins["management-aicr"]
	if reviewed.Tag != "v1.5.0" || len(reviewed.Tools) != 2 {
		t.Fatal("expected reviewed two-platform AICR release")
	}
	if reviewed.Commit != "aefcc3d2fd72a6d5b64dae35682c8f12be917a7e" || reviewed.TreeHash != "5c3aa291dec06c63bea5c99349b39de6ca38e37c" || reviewed.GoVersion != "1.27.5" || reviewed.SourceDateEpoch != 1797280417 {
		t.Fatal("shared tool changed the reviewed source release")
	}
	for i, expected := range []struct{ arch, archive, executable string }{
		{"amd64", "df25c148e8d175e83cde3b8cc406881033837a718264d3d7d6e3a2c8b2582188", "b81d47956fef48e81a91a0be0ef2335a1b2c382b39caa2fd77f1a25f9c73ba30"},
		{"arm64", "5aebe1193c0b0d85daa3466d46e48e62c2638751e335b0045ed8cbbd0a9b0e86", "24c741788402e093e4b2db1f00e21b00ac224f87eda6f5578385802390a276b4"},
	} {
		want := tool{Platform: "linux/" + expected.arch, URL: "https://github.com/NVIDIA/aicr/releases/download/v1.5.0/aicr_1.5.0_linux_" + expected.arch + ".tar.gz", Format: "tar-gzip", ExecutablePath: "aicr", ArchiveDigest: "sha256:" + expected.archive, ExecutableDigest: "sha256:" + expected.executable}
		if !reflect.DeepEqual(reviewed.Tools[i], want) {
			t.Fatalf("shared tool changed %s release bytes or transport", expected.arch)
		}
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
		"cluster-api-provider-provisioned", "provisioned-provider-chart",
		"seed-postgresql", "seed-postgresql-image",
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
	// One inventory serves both native platforms.
	inventory, exists := registry.Components["management-inventory"]
	if !exists {
		t.Fatal("missing management-inventory component")
	}
	for _, tc := range []struct {
		name      string
		mutate    func(map[string]string)
		wantError bool
	}{
		{"complete", func(map[string]string) {}, false},
		{"missing image", func(m map[string]string) { delete(m, "nktp-lgtm-image") }, true},
		{"site database for seed", func(m map[string]string) { m["seed-postgresql"] = "postgresql" }, true},
		{"site provider for seed", func(m map[string]string) { m["cluster-api-provider-provisioned"] = "capnico-controller" }, true},
		{"same-format substitution", func(m map[string]string) {
			m["nktp-collector-image"] = "management-nktp-operator-image"
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := maps.Clone(inventory.Materials)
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
