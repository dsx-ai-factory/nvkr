// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"encoding/json"
	"maps"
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

const runtimeDependenciesDir = "../../../inputs/catalogs/runtime-dependencies"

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
// and native pins through their owning loader. TestMaintainedNVKEDeploymentImageMembership
// uses the maintained Definition and catalog to compile each expected runtime
// image for both native platforms.
func TestMaintainedNVKETagImageResolveCompile(t *testing.T) {
	provider := catalog.Dir(runtimeDependenciesDir).(catalog.ContextDataProvider)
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
	lock, err := catalog.LoadLockContext(t.Context(), runtimeDependenciesDir)
	if err != nil {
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
	// Every declaration whose image is a tag, not a digest, must resolve natively.
	type declaration struct {
		Source   string
		Prebuilt *struct{ Image string }
	}
	tagged := map[string]declaration{}
	for component, raw := range declarations.Components {
		var declared declaration
		if err := json.Unmarshal(raw, &declared); err != nil {
			t.Fatalf("decode component %s: %v", component, err)
		}
		if declared.Prebuilt != nil && !strings.Contains(declared.Prebuilt.Image, "@sha256:") {
			tagged[component] = declared
		}
	}
	components := slices.Sorted(maps.Keys(tagged))
	if len(components) == 0 {
		t.Fatal("no tag-backed runtime images declared")
	}
	arches := []string{"amd64", "arm64"}
	for _, component := range components {
		t.Run(component, func(t *testing.T) {
			raw, selected := declarations.Components[component], tagged[component]
			pin, exists := lock.Artifacts[component]
			if !exists || len(pin.Digests) != len(arches) || pin.ImageParentDigest == "" {
				t.Fatalf("%s must retain both native artifact pins", component)
			}
			fixtureRegistry := declarations
			fixtureRegistry.Components = map[string]json.RawMessage{component: raw}
			fixtureLock := *lock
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
			for _, arch := range arches {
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
				})
			}
			if len(buildDigests) != len(arches) || buildDigests["amd64"] == buildDigests["arm64"] {
				t.Fatal("both native builds must produce distinct BuildDigests")
			}
		})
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
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir(runtimeDependenciesDir))
	if err != nil {
		t.Fatal(err)
	}
	expected := cat.Components
	// Catalog admission checks every image source against this single declaration.
	if _, ok := cat.Sources["nvke-deployment-selection"]; !ok || len(cat.Sources) != 1 || len(expected) == 0 {
		t.Fatalf("runtime images must all use nvke-deployment-selection%s", coordinateImages)
	}
	lock, err := catalog.LoadLockContext(t.Context(), runtimeDependenciesDir)
	if err != nil {
		t.Fatal(err)
	}
	// The release-only management member supplies the seed image, not the
	// standalone NVKE Definition. Check its native children against the same lock.
	management, err := definition.LoadDefinition(t.Context(), filepath.Join(root, "management.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	const seed = "seed-postgresql-image"
	const parent = "sha256:06cad38a5d9f5d24b4d83d86def30795d5e4b757fedbf5281172b576dedcd941"
	if got := expected[seed]; got.Prebuilt == nil ||
		got.Prebuilt.Image != "registry-1.docker.io/library/postgres@"+parent ||
		!slices.Equal(got.Platforms, []string{"linux/amd64", "linux/arm64"}) {
		t.Fatalf("unexpected seed image declaration: %+v", got)
	}
	if lock.Pins["nvke-deployment-selection"].Commit != commit {
		t.Fatalf("deployment selection source %s differs from the controller nvke pin %s%s", lock.Pins["nvke-deployment-selection"].Commit, commit, coordinateImages)
	}
	if pin := lock.Artifacts[seed]; pin.ImageParentDigest != parent || len(pin.Digests) != 2 ||
		pin.Digests["amd64"] != "sha256:cd78ca58eb75f929698e117a589488ccb2bd45107247fe02400b50ff6c418324" ||
		pin.Digests["arm64"] != "sha256:772ab753f714afefc07b096906b4961e2bb576938c7d007beaa9b62d80680c48" {
		t.Fatalf("unexpected seed image pins: %+v", pin)
	}
	seen := map[string]map[string]bool{}
	for _, output := range authored.Outputs {
		if slices.Contains(output.Components, seed) {
			t.Fatalf("seed PostgreSQL unexpectedly selected by %s", output.Name)
		}
	}
	for _, output := range slices.Concat(authored.Outputs, management.Outputs) {
		if len(output.Components) != 1 || expected[output.Components[0]].Prebuilt == nil {
			continue
		}
		component := output.Components[0]
		want := expected[component].Prebuilt.Image
		pin := lock.Artifacts[component]
		if output.Format != definition.OutputOCI || want == "" {
			t.Fatalf("bad image output %+v: image %q%s", output, want, coordinateImages)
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
			resolved, err := Resolve(cat, Selection{Components: output.Components, Platform: platform, OutputFormat: output.Format})
			if err != nil {
				t.Fatal(err)
			}
			graph, err := Compile(resolved)
			if err != nil {
				t.Fatal(err)
			}
			pull := graph.Nodes[0]
			if pull.Kind != ir.KindPull || pull.Component != component || pull.Platform != platform || pull.Artifact != want ||
				pull.Digest == "" || pull.Digest != pin.Digests[target.Arch(platform)] || pull.ImageParentDigest == "" || pull.ImageParentDigest != pin.ImageParentDigest {
				t.Fatalf("got %+v, want %s on %s at %+v", pull, want, platform, pin)
			}
			if at := strings.LastIndex(want, "@"); at >= 0 && pull.ImageParentDigest != want[at+1:] {
				t.Fatal("authored parent did not enter frozen IR")
			}
		}
	}
	for component := range expected {
		if !seen[component]["linux/amd64"] || !seen[component]["linux/arm64"] {
			t.Fatalf("missing native image member for %s", component)
		}
	}
}
