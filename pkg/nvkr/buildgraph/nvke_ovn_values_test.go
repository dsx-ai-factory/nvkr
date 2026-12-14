// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"go.yaml.in/yaml/v3"
)

// Read the literal shipped by the maintained producer; tests do not keep another
// copy of NVKE's YAML. This extracts one known heredoc, not arbitrary shell syntax.
func ovnPackagedIsolatedValues(t *testing.T, directory string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../inputs/catalogs/" + directory + "/scripts/build-nvke-cni-ovn.sh.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	const start = `cat >"$charts/etc/dgx/ovn-kubernetes/values-nvke-isolated.yaml" <<'EOF'` + "\n"
	_, body, ok := strings.Cut(string(raw), start)
	if !ok {
		t.Fatal("missing isolated values heredoc")
	}
	values, _, ok := strings.Cut(body, "\nEOF\n")
	if !ok {
		t.Fatal("missing isolated values terminator")
	}
	return values + "\n"
}

func TestNVKEOVNIsolatedValuesTemplatesAgree(t *testing.T) {
	want := ovnPackagedIsolatedValues(t, "node-images")
	for _, directory := range []string{"ovn/nvidia", "ovn/upstream"} {
		t.Run(directory, func(t *testing.T) {
			if got := ovnPackagedIsolatedValues(t, directory); got != want {
				t.Fatalf("isolated values differ byte for byte from node-images:\n%s", got)
			}
		})
	}
}

// This is an assertion over Helm output, decoded by the existing YAML library.
// It is not a deployment admission validator.
func checkOVNIsolatedRender(rendered []byte, isolatedValues string, wantPDB bool) error {
	var expected map[string]struct {
		Affinity map[string]any `yaml:"affinity"`
	}
	if err := yaml.Unmarshal([]byte(isolatedValues), &expected); err != nil {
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
	expectedBudgets := 0
	if wantPDB {
		expectedBudgets = 1
	}
	if deployments != 1 || budgets != expectedBudgets {
		return fmt.Errorf("isolated render must have one cluster-manager Deployment and %d PDBs, got %d and %d", expectedBudgets, deployments, budgets)
	}
	return nil
}

func TestNVKEOVNIsolatedRenderCheck(t *testing.T) {
	isolatedValues := ovnPackagedIsolatedValues(t, "node-images")
	var values map[string]any
	if err := yaml.Unmarshal([]byte(isolatedValues), &values); err != nil {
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
		{"wrong node label", "node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/worker"},
		{"control-plane hosts", "DoesNotExist", "Exists"},
		{"preferred anti-affinity", "podAntiAffinity:", "ignoredPodAntiAffinity:"},
		{"wrong pod label", "key: name", "key: app"},
		{"wrong pod selection", "- ovnkube-control-plane", "- ovnkube-node"},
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
			if err := checkOVNIsolatedRender([]byte(rendered), isolatedValues, true); (err != nil) != (tc.from != "") {
				t.Fatalf("isolated render check: %v", err)
			}
		})
	}
}

func TestNVKEOVNPackagedIsolatedValues(t *testing.T) {
	for _, directory := range []string{"node-images", "ovn/nvidia", "ovn/upstream"} {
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
					stream := catalog.NormalizeVersion(cat.Components["ovn-kubernetes-chart"].Tag)
					root, err := runOVNPackageFixture(t, cat, arch, stream)
					if omitFromDeb {
						if err == nil || !strings.Contains(err.Error(), "values-nvke-isolated.yaml") {
							t.Fatalf("package missing the isolated values must fail at the payload check: %v", err)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					values, err := os.ReadFile(filepath.Join(root, "nvkr-output/charts/etc/dgx/ovn-kubernetes/values-nvke-isolated.yaml"))
					if err != nil || string(values) != ovnPackagedIsolatedValues(t, directory) {
						t.Fatalf("isolated values differ from the producer template: %v\n%s", err, values)
					}
				})
			}
		}
	}
}

// This default-suite test needs only Helm on PATH, not a container runtime,
// registry, Kubernetes API or source download. Pin changes require new fixtures.
func TestNVKEOVNIsolatedRealChart(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("offline pinned-chart render requires helm on PATH; see testdata/ovn-charts/README.md")
	}
	for _, directory := range []string{"node-images", "ovn/nvidia", "ovn/upstream"} {
		t.Run(directory, func(t *testing.T) {
			cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/"+directory))
			if err != nil {
				t.Fatal(err)
			}
			component := cat.Components["ovn-kubernetes-chart"]
			flavor, wantPDB := "nvidia", true
			if directory == "ovn/upstream" {
				flavor, wantPDB = "upstream", false
			}
			fixture := filepath.Join("testdata/ovn-charts", flavor+"-"+component.Commit+".tar.gz")
			root, err := runOVNPackageFixtureWithSource(t, cat, "amd64", catalog.NormalizeVersion(component.Tag), fixture)
			if err != nil {
				t.Fatal(err)
			}
			chart := filepath.Join(root, "nvkr-output/charts/etc/dgx/ovn-kubernetes")
			isolatedValues := ovnPackagedIsolatedValues(t, directory)
			for _, tc := range []struct {
				name     string
				isolated bool
				set      string
				wantErr  bool
			}{
				{name: "isolated", isolated: true},
				{name: "without override", wantErr: true},
				{name: "one replica", isolated: true, set: "ovnkube-control-plane.replicas=1", wantErr: true},
				{name: "control-plane hosts", isolated: true, set: "ovnkube-control-plane.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[0].matchExpressions[0].operator=Exists", wantErr: true},
				{name: "no pod anti-affinity", isolated: true, set: "ovnkube-control-plane.affinity.podAntiAffinity=null", wantErr: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					args := []string{"template", "ovn", chart, "-f", filepath.Join(chart, "values.yaml"), "-f", filepath.Join(chart, "values-nke.yaml")}
					if tc.isolated {
						args = append(args, "-f", filepath.Join(chart, "values-nvke-isolated.yaml"))
					}
					args = append(args, "--set-string", "k8sAPIServer=https://127.0.0.1:6443", "--set-string", "podNetwork=10.244.0.0/16/24",
						"--set-string", "serviceNetwork=10.96.0.0/16", "--set-string", "global.corednsClusterIP=10.96.0.10")
					if tc.set != "" {
						args = append(args, "--set", tc.set)
					}
					ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, helm, args...)
					cmd.WaitDelay = time.Second
					rendered, err := cmd.CombinedOutput()
					if err != nil {
						t.Fatalf("pinned chart render: %v: %s", err, rendered)
					}
					if err := checkOVNRenderedImages(rendered, component.Commit); err != nil {
						t.Fatal(err)
					}
					if err := checkOVNIsolatedRender(rendered, isolatedValues, wantPDB); (err != nil) != tc.wantErr {
						t.Fatalf("isolated render check: %v, wantErr=%t", err, tc.wantErr)
					}
				})
			}
			t.Logf("rendered packaged pinned %s chart %s; isolated scheduling and image bindings verified; control-plane PDB=%t", flavor, component.Commit, wantPDB)
		})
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
