// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"go.yaml.in/yaml/v3"
)

// Reference output of NVKE's cni-ovn/bundle.sh, verified against origin/main.
// This test executes the compiled packaging command; Debian tooling is modeled.
const ovnIsolatedValues = `ovnkube-control-plane:
  replicas: 2
  affinity:
    nodeAffinity:
      requiredDuringSchedulingIgnoredDuringExecution:
        nodeSelectorTerms:
        - matchExpressions:
          - key: node-role.kubernetes.io/control-plane
            operator: DoesNotExist
    podAntiAffinity:
      requiredDuringSchedulingIgnoredDuringExecution:
      - labelSelector:
          matchExpressions:
          - key: name
            operator: In
            values:
            - ovnkube-control-plane
        topologyKey: kubernetes.io/hostname
`

// This is an assertion over Helm output, decoded by the existing YAML library.
// It is not a deployment admission validator.
func checkOVNIsolatedRender(rendered []byte) error {
	var expected map[string]struct {
		Affinity map[string]any `yaml:"affinity"`
	}
	if err := yaml.Unmarshal([]byte(ovnIsolatedValues), &expected); err != nil {
		return err
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(rendered)))
	deployments, budgets := 0, 0
	for {
		var doc struct {
			Kind     string `yaml:"kind"`
			Metadata struct {
				Name string `yaml:"name"`
			} `yaml:"metadata"`
			Spec struct {
				Replicas int `yaml:"replicas"`
				Template struct {
					Spec struct {
						Affinity map[string]any `yaml:"affinity"`
					} `yaml:"spec"`
				} `yaml:"template"`
			} `yaml:"spec"`
		}
		if err := decoder.Decode(&doc); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		if doc.Kind == "Deployment" && doc.Metadata.Name == "ovnkube-control-plane" {
			deployments++
			if doc.Spec.Replicas != 2 || !reflect.DeepEqual(doc.Spec.Template.Spec.Affinity, expected["ovnkube-control-plane"].Affinity) {
				return fmt.Errorf("isolated cluster-manager must have two worker-only replicas and required pod anti-affinity")
			}
		}
		if doc.Kind == "PodDisruptionBudget" && doc.Metadata.Name == "ovnkube-control-plane-pdb" {
			budgets++
		}
	}
	if deployments != 1 || budgets != 1 {
		return fmt.Errorf("isolated render must have one cluster-manager Deployment and PDB, got %d and %d", deployments, budgets)
	}
	return nil
}

func TestNVKEOVNIsolatedRenderCheck(t *testing.T) {
	var values map[string]any
	if err := yaml.Unmarshal([]byte(ovnIsolatedValues), &values); err != nil {
		t.Fatal(err)
	}
	placement := values["ovnkube-control-plane"].(map[string]any)
	deployment, err := yaml.Marshal(map[string]any{
		"kind": "Deployment", "metadata": map[string]string{"name": "ovnkube-control-plane"},
		"spec": map[string]any{"replicas": 2, "template": map[string]any{"spec": map[string]any{"affinity": placement["affinity"]}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	valid := string(deployment) + "---\nkind: PodDisruptionBudget\nmetadata:\n  name: ovnkube-control-plane-pdb\n"
	for _, tc := range []struct {
		name, from, to string
	}{
		{"valid", "", ""},
		{"one replica", "replicas: 2", "replicas: 1"},
		{"control-plane hosts", "DoesNotExist", "Exists"},
		{"preferred anti-affinity", "podAntiAffinity:", "ignoredPodAntiAffinity:"},
		{"wrong topology", "kubernetes.io/hostname", "topology.kubernetes.io/zone"},
		{"no PDB", "kind: PodDisruptionBudget", "kind: ConfigMap"},
		{"no Deployment", "kind: Deployment", "kind: ConfigMap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rendered := valid
			if tc.from != "" {
				rendered = strings.ReplaceAll(valid, tc.from, tc.to)
				if rendered == valid {
					t.Fatal("mutation did not change the render")
				}
			}
			if err := checkOVNIsolatedRender([]byte(rendered)); (err != nil) != (tc.from != "") {
				t.Fatalf("isolated render check: %v", err)
			}
		})
	}
}

func TestNVKEOVNPackagedIsolatedValues(t *testing.T) {
	for _, directory := range []string{"node-images", "ovn/nvidia"} {
		for _, arch := range []string{"amd64", "arm64"} {
			for _, omitFromDeb := range []bool{false, true} {
				name := directory + "/" + arch
				if omitFromDeb {
					name += "/missing-deb-member"
				}
				t.Run(name, func(t *testing.T) {
					cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/"+directory))
					if err != nil {
						t.Fatal(err)
					}
					if omitFromDeb {
						cat.Components = maps.Clone(cat.Components)
						component := cat.Components["nvke-cni-ovn"]
						component.BuildCommand = slices.Clone(component.BuildCommand)
						// Keep the stage intact but model a packager omitting the file.
						component.BuildCommand[2] = strings.Replace(component.BuildCommand[2],
							"dpkg-deb --root-owner-group", "dpkg-deb() { if [ \"$1\" = --fsys-tarfile ]; then tar -cf - --files-from /dev/null; else command dpkg-deb \"$@\"; fi; }; dpkg-deb --root-owner-group", 1)
						cat.Components["nvke-cni-ovn"] = component
					}
					root, err := runOVNPackageFixture(t, cat, arch, "2.4.2")
					if omitFromDeb {
						if err == nil {
							t.Fatal("package missing the isolated values passed the payload check")
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					values, err := os.ReadFile(filepath.Join(root, "nvkr-output/charts/etc/dgx/ovn-kubernetes/values-nvke-isolated.yaml"))
					if err != nil || string(values) != ovnIsolatedValues {
						t.Fatalf("isolated values differ from NVKE: %v\n%s", err, values)
					}
				})
			}
		}
	}
}

func TestNVKEOVNPackagedValuesUseClusterLookup(t *testing.T) {
	for _, catalog := range []string{"node-images", "ovn/nvidia", "ovn/upstream"} {
		t.Run(catalog, func(t *testing.T) {
			path := "../../../inputs/catalogs/" + catalog + "/scripts/build-nvke-cni-ovn.sh.tmpl"
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			_, heredoc, ok := strings.Cut(string(raw), `cat >"$charts/etc/dgx/ovn-kubernetes/values-nke.yaml" <<`)
			if !ok {
				t.Fatal("missing packaged values heredoc")
			}
			marker, body, ok := strings.Cut(heredoc, "\n")
			if !ok {
				t.Fatal("missing packaged values body")
			}
			marker = strings.Trim(marker, "'\"")
			values, _, ok := strings.Cut(body, "\n"+marker+"\n")
			if !ok {
				t.Fatal("missing packaged values terminator")
			}
			var packaged struct {
				SkipCallToK8s bool `yaml:"skipCallToK8s"`
				Global        struct {
					SkipCallToK8s bool `yaml:"skipCallToK8s"`
				} `yaml:"global"`
			}
			if err := yaml.Unmarshal([]byte(values), &packaged); err != nil {
				t.Fatalf("decode packaged values: %v", err)
			}
			if packaged.SkipCallToK8s || packaged.Global.SkipCallToK8s {
				t.Fatal("packaged values must allow cluster lookup at both skipCallToK8s keys")
			}
		})
	}
}
