// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
	"sigs.k8s.io/yaml"
)

func TestMaintainedNVKEEnvironmentUsesSupportedRuntimeControls(t *testing.T) {
	environment, err := definition.LoadEnvironment(t.Context(), "../../../inputs/environments/github-release.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if environment.Runtime.Runtime != "docker" || environment.Runtime.BuildNetworkPolicy != "producer-declared" {
		t.Fatalf("candidate runtime controls changed: %+v", environment.Runtime)
	}
	if len(environment.Runtime.Variables) != 0 || len(environment.Runtime.Setup) != 0 {
		t.Fatal("candidate supplies an ambient storage/isolation workaround")
	}
	if environment.GitHubARC != "native-kvm-v1" || len(environment.ExecutionClasses) != 2 {
		t.Fatal("explicit native ARC routes must be selected")
	}
	if environment.DiskEvidence != "guest-inventory-v1" {
		t.Fatal("maintained disks must select guest inventory evidence")
	}
}

// These isolated test catalogs exercise the unchanged tag-backed declarations
// and native pins through their owning loader. They are not alternative product
// inputs: TestMaintainedNVKEDeploymentImageMembership still requires the entire
// actual catalog to retain all 53 outputs and compile all 30 runtime image subjects.
func TestMaintainedNVKETagImageResolveCompile(t *testing.T) {
	provider := catalog.Dir("../../../inputs/catalogs/runtime-dependencies").(catalog.ContextDataProvider)
	registryBytes, err := provider.ReadFileContext(t.Context(), catalog.RegistryFile)
	if err != nil {
		t.Fatal(err)
	}
	var declarations struct {
		APIVersion string                     `json:"apiVersion"`
		Kind       string                     `json:"kind"`
		Metadata   json.RawMessage            `json:"metadata"`
		Sources    map[string]json.RawMessage `json:"sources"`
		Components map[string]json.RawMessage `json:"components"`
	}
	if err := yaml.UnmarshalStrict(registryBytes, &declarations); err != nil {
		t.Fatal(err)
	}
	lockBytes, err := provider.ReadFileContext(t.Context(), catalog.LockFile)
	if err != nil {
		t.Fatal(err)
	}
	var lock catalog.PinLock
	if err := yaml.UnmarshalStrict(lockBytes, &lock); err != nil {
		t.Fatal(err)
	}
	writeFixture := func(directory, name string, value any) {
		t.Helper()
		// Serialization is only fixture transport, never structured identity.
		raw, err := yaml.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	components := []string{
		"csi-node-driver-registrar-image", "spiffe-csi-image", "spire-agent-image",
		"spire-controller-manager-image", "spire-oidc-image", "spire-server-image",
		"spire-tpm-server-image", "temporal-admin-tools-image", "temporal-server-image", "temporal-ui-image",
	}
	rows := 0
	for _, component := range components {
		t.Run(component, func(t *testing.T) {
			raw, exists := declarations.Components[component]
			if !exists {
				t.Fatalf("maintained tag declaration %q is absent", component)
			}
			var selected struct {
				Source   string
				Prebuilt struct{ Image string }
			}
			if err := json.Unmarshal(raw, &selected); err != nil {
				t.Fatal(err)
			}
			pin, exists := lock.Artifacts[component]
			if !exists || len(pin.Digests) != 2 || pin.ImageParentDigest == "" {
				t.Fatalf("%s must retain both native artifact pins", component)
			}
			fixtureRegistry := declarations
			fixtureRegistry.Components = map[string]json.RawMessage{component: raw}
			fixtureLock := lock
			fixtureLock.Artifacts = map[string]catalog.ArtifactPin{component: pin}
			directory := t.TempDir()
			writeFixture(directory, catalog.RegistryFile, fixtureRegistry)
			writeFixture(directory, catalog.LockFile, fixtureLock)
			cat, err := catalog.LoadContext(t.Context(), catalog.Dir(directory))
			if err != nil {
				t.Fatal(err)
			}
			sourcePin, err := cat.SourcePin(selected.Source)
			if err != nil || !reflect.DeepEqual(sourcePin, lock.Pins[selected.Source]) {
				t.Fatalf("source pin changed in fixture: pin=%+v error=%v", sourcePin, err)
			}
			if cat.Components[component].Prebuilt.Image != selected.Prebuilt.Image ||
				!reflect.DeepEqual(cat.Components[component].Prebuilt.Digests, pin.Digests) {
				t.Fatal("loaded fixture changed the authored transport or native pins")
			}
			buildDigests := make(map[string]string)
			for _, arch := range []string{"amd64", "arm64"} {
				t.Run(arch, func(t *testing.T) {
					platform := "linux/" + arch
					resolved, err := Resolve(cat, Selection{
						Components: []string{component}, Platform: platform, OutputFormat: definition.OutputOCI,
					})
					if err != nil {
						t.Fatal(err)
					}
					graph, err := Compile(resolved)
					if err != nil {
						t.Fatal(err)
					}
					if err := graph.Validate(); err != nil {
						t.Fatal(err)
					}
					if graph.Platform != platform || len(graph.Nodes) != 2 {
						t.Fatalf("want native pull/verify closure, got %+v", graph)
					}
					pull, verify := graph.Nodes[0], graph.Nodes[1]
					if pull.Kind != ir.KindPull || pull.Component != component || pull.Artifact != selected.Prebuilt.Image ||
						pull.Platform != platform || pull.Digest != pin.Digests[arch] || pull.ImageParentDigest != pin.ImageParentDigest || pull.OutputType != "oci-image" ||
						pull.Network != ir.NetworkDefault || len(pull.Needs) != 0 {
						t.Fatalf("wrong native pull identity/transport: %+v", pull)
					}
					if verify.Kind != ir.KindVerify || !slices.Equal(verify.Needs, []string{pull.ID}) {
						t.Fatalf("verify does not cover the exact native pull: %+v", verify)
					}
					buildDigests[arch], err = graph.Digest()
					if err != nil {
						t.Fatal(err)
					}
					rows++
				})
			}
			if buildDigests["amd64"] == buildDigests["arm64"] {
				t.Fatal("native platform and subject changes must change BuildDigest")
			}
		})
	}
	if rows != 20 {
		t.Fatalf("got %d compiled tag-backed native rows, want 20", rows)
	}
}

// coordinateImages points a failure at the inputs a release advance must coordinate by hand.
const coordinateImages = "; coordinate the runtime catalog and deployment selection, see " +
	"docs/catalog-maintenance.md \"Coordinate deployment images before a moving release\""

func TestMaintainedNVKEDeploymentImageMembership(t *testing.T) {
	const root = "../../../inputs/definitions/nvke"
	// The deployment selection must come from the release the controller catalog
	// pins. The runtime catalog owns the image references and native digests.
	controllerLock, err := catalog.LoadLockContext(t.Context(), "../../../inputs/catalogs/nvke")
	if err != nil {
		t.Fatal(err)
	}
	commit := controllerLock.Pins["nvke"].Commit
	if len(commit) != 40 {
		t.Fatalf("controller nvke pin %q is not a full commit", commit)
	}
	authored, err := definition.LoadDefinition(t.Context(), filepath.Join(root, "definition.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(authored.Outputs) != 44 {
		t.Fatalf("got %d outputs, want 44 selected outputs", len(authored.Outputs))
	}
	provider := catalog.Dir(filepath.Join(root, "../../catalogs/runtime-dependencies")).(catalog.ContextDataProvider)
	cat, err := catalog.LoadContext(t.Context(), provider)
	if err != nil {
		t.Fatal(err)
	}
	expected := cat.Components
	// Public catalog admission preserves the exact authored parent. Runtime
	// acquisition still authenticates its relationship before output work.
	raw, err := provider.ReadFileContext(t.Context(), catalog.RegistryFile)
	if err != nil {
		t.Fatal(err)
	}
	var declarations struct {
		Components map[string]struct {
			Source   string
			Prebuilt struct{ Image string }
		}
	}
	if err := yaml.Unmarshal(raw, &declarations); err != nil {
		t.Fatal(err)
	}
	if len(declarations.Components) != len(expected) {
		t.Fatalf("got %d image declarations, want %d%s", len(declarations.Components), len(expected), coordinateImages)
	}
	lock, err := catalog.LoadLockContext(t.Context(), "../../../inputs/catalogs/runtime-dependencies")
	if err != nil {
		t.Fatal(err)
	}
	if lock.Pins["nvke-deployment-selection"].Commit != commit {
		t.Fatalf("deployment selection source %s differs from the controller nvke pin %s%s", lock.Pins["nvke-deployment-selection"].Commit, commit, coordinateImages)
	}
	seen := map[string]map[string]bool{}
	selections := 0
	for _, output := range authored.Outputs {
		if len(output.Components) != 1 || expected[output.Components[0]].Prebuilt == nil {
			continue
		}
		if output.Format != definition.OutputOCI {
			t.Fatalf("bad image output %+v", output)
		}
		component := output.Components[0]
		want := expected[component].Prebuilt.Image
		selected := declarations.Components[component]
		if selected.Source != "nvke-deployment-selection" || want == "" || selected.Prebuilt.Image != want {
			t.Fatalf("wrong source/selection for %s%s", component, coordinateImages)
		}
		if seen[component] == nil {
			seen[component] = map[string]bool{}
		}
		if output.Platform != "" || !slices.Equal(output.Platforms, []string{"linux/amd64", "linux/arm64"}) {
			t.Fatalf("image %s must select exactly both native index children", component)
		}
		for _, platform := range output.Platforms {
			if seen[component][platform] {
				t.Fatalf("duplicate native image member %s/%s", component, platform)
			}
			seen[component][platform] = true
			arch := target.Arch(platform)
			if got := lock.Artifacts[component].Digests[arch]; got == "" || got != expected[component].Prebuilt.Digests[arch] {
				t.Fatalf("native lock binding for %s/%s=%s, want %s%s", component, arch, got, expected[component].Prebuilt.Digests[arch], coordinateImages)
			}
			resolved, err := Resolve(cat, Selection{Components: output.Components, Platform: platform, OutputFormat: output.Format})
			if err != nil {
				t.Fatal(err)
			}
			graph, err := Compile(resolved)
			if err != nil {
				t.Fatal(err)
			}
			pull := graph.Nodes[0]
			if pull.Digest != lock.Artifacts[component].Digests[arch] || pull.Platform != platform || pull.Artifact != want ||
				pull.ImageParentDigest == "" || pull.ImageParentDigest != lock.Artifacts[component].ImageParentDigest {
				t.Fatalf("changed maintained image binding: %+v", pull)
			}
			if at := strings.LastIndex(want, "@"); at >= 0 && pull.ImageParentDigest != want[at+1:] {
				t.Fatal("authored parent did not enter frozen IR")
			}
			selections++
		}
	}
	if selections != 30 {
		t.Fatalf("got %d literal image selections; all 30 must remain selected and statically compiled", selections)
	}
	for component := range expected {
		if !seen[component]["linux/amd64"] || !seen[component]["linux/arm64"] {
			t.Fatalf("missing native image member for %s", component)
		}
	}
}
