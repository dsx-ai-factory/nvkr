// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

const nightlyComposerScript = `mkdir -p /src/nvkr-output/bin
export PATH="/src/nvkr-output/bin:/src/.nvkr-tools/go/bin:$PATH"
(
  cd /src/os-image
  GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=-mod=vendor GOPROXY=off CGO_ENABLED=0 \
    go build -trimpath -o /src/nvkr-output/bin/nvke-os ./cmd/nvke-os
)
exec python3 /src/os-image/packer/scripts/compose-image-inputs.py \
  --version "${NVKR_SOURCE_TAG:?}" \
  --architecture {{.Arch}} \
  --materials-dir /nvkr/inputs/materials \
  --source-files-dir /src/os-image/files \
  --output /src/nvkr-output/image-inputs.tar \
  --source-date-epoch "$SOURCE_DATE_EPOCH"
`

func TestPrepareLocalNVKESourceFreezesCapturedAMD64Graph(t *testing.T) {
	// Reuse the owning pin-set fixture: only its temporary lock follows the local
	// deploy metadata. Authored producer commands and every other pin remain exact.
	scripts, err := filepath.Abs("../../../scripts")
	if err != nil {
		t.Fatal(err)
	}
	fixture, commit := controllerCatalogFixture(t, "../../../inputs/catalogs/nvke")
	source := strings.TrimSuffix(strings.TrimPrefix(os.Getenv("GIT_CONFIG_KEY_0"), "url."), ".insteadOf")
	if err := os.Symlink(source, source+".git"); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "git", "-C", source, "branch", "-M", "main")
	if raw, err := command.CombinedOutput(); err != nil {
		t.Fatalf("fixture main: %v: %s", err, raw)
	}
	root := t.TempDir()
	if err := os.CopyFS(filepath.Join(root, "inputs"), os.DirFS("../../../inputs")); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "inputs/catalogs/nvke")
	lock, err := catalog.LoadLockContext(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	originalCommit := lock.Pins["nvke-deploy"].Commit
	fixturePin, err := fixture.SourcePin("nvke")
	if err != nil {
		t.Fatal(err)
	}
	for name, pin := range lock.Pins {
		if strings.TrimSuffix(fixture.Sources[name].Repo, ".git") != localNVKERepository {
			continue
		}
		pin.Commit, pin.TreeHash, pin.SourceDateEpoch = fixturePin.Commit, fixturePin.TreeHash, fixturePin.SourceDateEpoch
		lock.Pins[name] = pin
	}
	for name, pin := range lock.Artifacts {
		owner, old, ok := strings.Cut(pin.DerivedFrom, "@")
		if ok && (owner == "nvke" || owner == "nvke-deploy") && old == originalCommit {
			pin.DerivedFrom = owner + "@" + commit
			lock.Artifacts[name] = pin
		}
	}
	if err := catalog.WriteLockContext(t.Context(), directory, lock); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_1", "url."+source+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_1", localNVKERepository+".git")
	t.Chdir(root)
	root, err = os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	const definitionPath = "inputs/definitions/demo/amd64-nvidia-local-kvm.json"
	const environmentPath = "inputs/environments/local-amd64-kvm.json"
	// The fixture changed the site source pins. Rebind its copied producers and
	// predecessor while retaining the authored nightly compiler and stamp templates.
	site, err := catalog.LoadContext(t.Context(), catalog.Dir(directory))
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := "inputs/catalogs/nvke/variants/nightly-go.json"
	overlay, err := catalog.LoadOverlayContext(t.Context(), overlayPath)
	if err != nil {
		t.Fatal(err)
	}
	overlay.RequiresCatalogDigest, err = site.SnapshotDigest()
	if err != nil {
		t.Fatal(err)
	}
	for name, replacement := range overlay.Components {
		component := replacement.Component
		fixture := site.Components[name]
		component.Commit, component.Tag, component.TreeHash = fixture.Commit, fixture.Tag, fixture.TreeHash
		component.SourceDate = fixture.SourceDate
	}
	rawOverlay, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlayPath, rawOverlay, 0600); err != nil {
		t.Fatal(err)
	}
	// Exercise an implicit candidate from a stack different from the shared tools.
	definition, err := authored.LoadDefinition(t.Context(), definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := range definition.Outputs {
		if definition.Outputs[i].Name == "nvke-controller" {
			definition.Catalogs = []authored.Catalog{*definition.Outputs[i].Catalog}
			definition.Outputs[i].Catalog = nil
		}
	}
	writeSnapshotFixtureDocument(t, root, definitionPath, definition)
	original, err := os.ReadFile(definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := CaptureCompileFiles(t.Context(), root, definitionPath, environmentPath, "source-test")
	if err != nil {
		t.Fatal(err)
	}
	// Stand in for the frozen overlays and registry: each CAPI acquisition moves
	// to a parent the tagged pins do not hold, keeping its reviewed repository.
	var derived map[string]catalog.Component
	calls := 0
	previousAcquire := acquireFrozenCAPIAuthImages
	t.Cleanup(func() { acquireFrozenCAPIAuthImages = previousAcquire })
	acquireFrozenCAPIAuthImages = func(_ context.Context, revision *catalog.SourceRevision, acquired map[string]catalog.Component) (map[string]catalog.Component, error) {
		calls++
		if revision == nil || !slices.Equal(slices.Sorted(maps.Keys(acquired)), slices.Sorted(maps.Keys(localNVKECAPIAuthImages))) {
			t.Fatalf("frozen CAPI acquisition received %v", slices.Sorted(maps.Keys(acquired)))
		}
		derived = make(map[string]catalog.Component, len(acquired))
		for name, component := range acquired {
			digest := "sha256:" + strings.Repeat(map[string]string{"init": "e", "plugin": "f"}[localNVKECAPIAuthImages[name]], 64)
			prebuilt := *component.Prebuilt
			repository, _, _ := strings.Cut(prebuilt.Image, "@")
			prebuilt.Image, prebuilt.ImageParentDigest = repository+"@"+digest, digest
			prebuilt.Digests = map[string]string{"amd64": "sha256:" + strings.Repeat("1", 64), "arm64": "sha256:" + strings.Repeat("2", 64)}
			component.Prebuilt = &prebuilt
			derived[name] = component
		}
		return derived, nil
	}
	trace := filepath.Join(t.TempDir(), "git-trace.jsonl")
	previousTrace := os.Getenv("GIT_TRACE2_EVENT")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	prepared, err := PrepareLocalNVKESource(t.Context(), root, definitionPath, environmentPath, ".nvkr/source", commit)
	t.Setenv("GIT_TRACE2_EVENT", previousTrace)
	if err != nil {
		t.Fatal(err)
	}
	rawTrace, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(rawTrace))
	catalogFetches := 0
	for {
		var event struct {
			Event string   `json:"event"`
			Argv  []string `json:"argv"`
		}
		if err := decoder.Decode(&event); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if event.Event == "start" && slices.Contains(event.Argv, "fetch") && strings.Contains(strings.Join(event.Argv, "\x00"), "nvkr-pin-tree-") {
			catalogFetches++
		}
	}
	// The shared NVKE domain has two pin-set owners and two admitted stacks:
	// the profile output selects the base, while site outputs select the nightly
	// overlay. Authenticate each owner once per stack, not per selecting output.
	if catalogFetches != 4 {
		t.Fatalf("shared catalog fetched %d times, want two pin-set owners per admitted stack", catalogFetches)
	}
	after, _, err := CaptureCompileFiles(t.Context(), root, prepared.Definition, prepared.Environment, "source-test")
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Builds) != len(after.Builds) {
		t.Fatal("source selection changed outputs")
	}
	bindings, err := LoadLocalToolchainBindings(t.Context(), filepath.Join(scripts, "..", "toolchains/nvkr-packer/local-bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	preparation, err := CompileLocalToolchainPreparation(t.Context(), after, bindings, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	compiledScopes, err := preparation.Scopes(t.Context(), "sha256:"+strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	var scopes []struct {
		Outputs, Components []string
		Pin                 string
	}
	for _, scope := range compiledScopes {
		if len(scope.Overlay.Components) > 0 {
			for name, replacement := range scope.Overlay.Components {
				component := replacement.Component
				if component == nil || component.ToolchainFromRun || component.ToolchainImage != "sha256:"+strings.Repeat("a", 64) {
					t.Fatalf("replacement %s did not select the requested local toolchain", name)
				}
				if component.BuilderType == catalog.BuilderVMImage && component.ToolchainImages["amd64"] != component.ToolchainImage {
					t.Fatalf("replacement %s lost its native VM toolchain mapping", name)
				}
			}
			scopes = append(scopes, struct {
				Outputs, Components []string
				Pin                 string
			}{Outputs: scope.Outputs, Components: sortedKeys(scope.Overlay.Components)})
		}
		for _, substitution := range scope.Overlay.ToolchainSubstitutions {
			scopes = append(scopes, struct {
				Outputs, Components []string
				Pin                 string
			}{scope.Outputs, substitution.Components, substitution.From})
		}
	}
	// NKTP is acquired from NGC, so only the source-built controller chart
	// takes the site chart toolchain.
	siteCharts := false
	for _, scope := range scopes {
		if slices.Contains(scope.Outputs, "nktp") {
			t.Fatal("acquired NKTP chart joined a source toolchain cohort")
		}
		if slices.Contains(scope.Outputs, "controller-chart") {
			siteCharts = true
		}
	}
	if len(scopes) != 3 || !siteCharts {
		t.Fatal("native source preparation split the site chart toolchain cohort")
	}
	cohorts := make(map[string]string)
	for index, build := range after.Builds {
		original := before.Builds[index]
		if digest, exists := cohorts[original.CatalogDigest]; exists && digest != build.CatalogDigest {
			t.Fatalf("source preparation split catalog cohort for %s", build.Name)
		}
		cohorts[original.CatalogDigest] = build.CatalogDigest
	}
	if calls != 1 {
		t.Fatalf("frozen CAPI images were acquired %d times, want once", calls)
	}
	frozen, frozenCAPI := 0, 0
	for index, build := range after.Builds {
		prior := before.Builds[index]
		if len(prior.ResolvedComponents) != len(build.ResolvedComponents) {
			t.Fatal("source selection changed material membership")
		}
		if prior.Name != build.Name || build.Platform != "linux/amd64" {
			t.Fatal("source selection changed named target")
		}
		for name, component := range build.CatalogSnapshot.Components {
			original := prior.CatalogSnapshot.Components[name]
			if want, ok := derived[name]; ok {
				// NVKE main's CAPI overlays pin their own parents; the tagged acquisitions must not leak in.
				if reflect.DeepEqual(original, want) || !reflect.DeepEqual(component, want) {
					t.Fatalf("catalog member %s/%s does not select the frozen source's image", build.Name, name)
				}
			} else if component.FromSource && strings.TrimSuffix(component.Repo, ".git") == localNVKERepository {
				if component.Commit != commit || component.Tag != commit {
					t.Fatalf("catalog member %s/%s was not frozen", build.Name, name)
				}
				if component.ToolchainImage != original.ToolchainImage || !reflect.DeepEqual(component.ToolchainImages, original.ToolchainImages) {
					t.Fatalf("source preparation changed catalog toolchain %s/%s", build.Name, name)
				}
			} else if !reflect.DeepEqual(component, original) {
				t.Fatalf("independent catalog member %s changed", name)
			}
		}
		for componentIndex, component := range build.ResolvedComponents {
			name := component.Name
			if name == "nvke-node-image-amd64" && (component.Packer == nil || component.Packer.PackerVersion != "1.15.4") {
				t.Fatal("frozen nightly disk must match NVKE's Packer 1.15.4 contract")
			}
			// NVKE's own pins accept this Packer version, so the version-pin patch must not apply here.
			if name == "nvke-node-image-amd64" && len(component.Patches) != 0 {
				t.Fatal("frozen nightly disk must build unpatched NVKE source")
			}
			original := prior.ResolvedComponents[componentIndex]
			if original.Name != name {
				t.Fatal("source selection changed component membership")
			}
			if want, ok := derived[name]; ok {
				frozenCAPI++
				if !reflect.DeepEqual(component.Component, want) {
					t.Fatalf("%s/%s does not acquire the frozen source's image", build.Name, name)
				}
			} else if component.FromSource && strings.TrimSuffix(component.Repo, ".git") == localNVKERepository {
				frozen++
				if component.Commit != commit || component.Tag != commit || component.SourceDate == 0 || component.TreeHash == "" {
					t.Fatalf("%s/%s was not frozen", build.Name, name)
				}
				if original.ToolchainImage != component.ToolchainImage || !reflect.DeepEqual(original.ToolchainImages, component.ToolchainImages) || !reflect.DeepEqual(original.BuildCommand, component.BuildCommand) || !reflect.DeepEqual(original.Materials, component.Materials) {
					t.Fatalf("source selection changed producer %s", name)
				}
			} else if !reflect.DeepEqual(component, original) {
				t.Fatalf("independent component %s changed", name)
			}
			if name == "nvke-image-inputs" {
				if want := []string{"bash", "-ec", nightlyComposerScript}; !slices.Equal(component.BuildCommand, want) {
					t.Fatalf("nightly composer command differs from the complete contract: %q", component.BuildCommand)
				}
				wantMaterials := map[string]string{
					"agent": "nvke-agent", "calico": "nvke-cni-calico", "doca-ovs": "nvke-doca-ovs",
					"kubeadm-distro": "nvke-kubeadm-distro", "ovn": "nvke-cni-ovn", "spire-agent": "nvke-spire-agent",
					"nvke-node-boot": "nvke-node-boot", "nvke-node-identity": "nvke-node-identity", "nvke-node-sysconfig": "nvke-node-sysconfig",
				}
				if !maps.Equal(component.Materials, wantMaterials) {
					t.Fatalf("nightly composer materials: %v, want %v", component.Materials, wantMaterials)
				}
				found := false
				for _, node := range build.Graph.Nodes {
					if node.Kind != ir.KindBuild || node.Component != name {
						continue
					}
					found = true
					want := []string{"bash", "-ec", strings.ReplaceAll(nightlyComposerScript, "{{.Arch}}", "amd64")}
					if !slices.Equal(node.Command, want) {
						t.Fatalf("compiled nightly composer command: %q, want %q", node.Command, want)
					}
					env := make(map[string]string)
					for _, variable := range node.Env {
						env[variable.Name] = variable.Value
					}
					if env["NVKR_SOURCE_TAG"] != commit || env["SOURCE_DATE_EPOCH"] != strconv.FormatInt(fixturePin.SourceDateEpoch, 10) {
						t.Fatal("compiled composer must use the captured version and buildEnv source epoch")
					}
				}
				if !found {
					t.Fatal("missing compiled nightly composer node")
				}
				covered := false
				for _, scope := range scopes {
					if slices.Contains(scope.Outputs, build.Name) && slices.Contains(scope.Components, name) && (component.ToolchainFromRun || scope.Pin != "" && scope.Pin == component.ToolchainImages["amd64"]) {
						covered = true
					}
				}
				if !covered {
					t.Fatal("current-main material producer is outside local toolchain preparation")
				}
				if component.Materials["doca-ovs"] != "nvke-doca-ovs" {
					t.Fatal("source preparation lost the authored DOCA material edge")
				}
				if !reflect.DeepEqual(component.Platforms, []string{"linux/amd64", "linux/arm64"}) {
					t.Fatal("current-main material producer lost declared platforms")
				}
			}
		}
	}
	if frozen == 0 || frozenCAPI != len(localNVKECAPIAuthImages) {
		t.Fatal("no NVKE source producers frozen, or a CAPI image output kept its tagged acquisition")
	}
	captured, snapshot, err := CaptureCompileFiles(t.Context(), root, prepared.Definition, prepared.Environment, "source-test")
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := CompileSnapshot(t.Context(), snapshot, "source-test")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := after.Digest()
	for _, plan := range []*Plan{captured, replayed} {
		got, err := plan.Digest()
		if err != nil || got != want {
			t.Fatalf("source selection capture/replay changed identity: %s %v", got, err)
		}
	}
	unchanged, err := os.ReadFile(definitionPath)
	if err != nil || !bytes.Equal(original, unchanged) {
		t.Fatal("authored Definition was mutated")
	}
}

func TestPrepareLocalNVKESourceAdmission(t *testing.T) {
	for _, test := range []struct {
		name, commit, definition string
		wrongDirectory           bool
		code                     e.Code
	}{
		{"mutable source", "main", "inputs/definitions/demo/amd64-nvidia-local-kvm.json", false, e.CodeUsage},
		{"wrong cwd", strings.Repeat("a", 40), "inputs/definitions/demo/amd64-nvidia-local-kvm.json", true, e.CodeUsage},
		{"other definition", strings.Repeat("a", 40), "inputs/definitions/demo/arm64-nvidia-local-kvm.json", false, e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if !test.wrongDirectory {
				t.Chdir(root)
				var err error
				root, err = os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
			}
			_, err := PrepareLocalNVKESource(t.Context(), root, test.definition, "inputs/environments/local-amd64-kvm.json", ".nvkr/rejected", test.commit)
			assertFactoryErrorCode(t, err, test.code)
			if _, err := os.Lstat(filepath.Join(root, ".nvkr")); !os.IsNotExist(err) {
				t.Fatal("rejected preparation wrote output")
			}
		})
	}
}

func TestPrepareLocalNVKESourceRejectsDestinationBeforeSourceWork(t *testing.T) {
	for _, out := range []string{"../escape", "/absolute", ".nvkr/existing"} {
		t.Run(out, func(t *testing.T) {
			root := t.TempDir()
			t.Chdir(root)
			if err := os.MkdirAll(".nvkr/existing", 0700); err != nil {
				t.Fatal(err)
			}
			// No catalog inputs exist. Destination admission must win over catalog or
			// network work, including when a caller reuses an existing attempt.
			_, err := PrepareLocalNVKESource(t.Context(), root, "inputs/definitions/demo/amd64-nvidia-local-kvm.json", "inputs/environments/local-amd64-kvm.json", out, strings.Repeat("a", 40))
			assertFactoryErrorCode(t, err, e.CodeUsage)
		})
	}
}

func TestFrozenCAPIAuthReferencesRequiresOneImagePerRole(t *testing.T) {
	const initRef = "alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf"
	const pluginRef = "ghcr.io/spiffe/k8s-spiffe-workload-jwt-exec-auth:1.0.0@sha256:e30e90774e5951f84eb6dfb36f972fead08b64c3bfdc0912c5b15f988e79de3a"
	overlay := func(init, plugin string) []byte {
		return []byte("spec:\n  template:\n    spec:\n      volumes:\n        - name: spiffe-workload-api\n          csi: {driver: csi.spiffe.io}\n" +
			plugin + "      initContainers:\n" + init + "        - name: other\n          image: busybox\n")
	}
	initEntry := func(ref string) string {
		return "        - name: install-spiffe-exec-plugin\n          image: " + ref + "\n"
	}
	pluginEntry := func(ref string) string {
		return "        - name: spiffe-exec-plugin\n          image:\n            reference: " + ref + "\n"
	}
	files := func(edit func(map[string][]byte)) map[string][]byte {
		files := make(map[string][]byte)
		for _, controller := range localNVKECAPIAuthControllers {
			files[localNVKECAPIAuthOverlays+controller+".yaml"] = overlay(initEntry(initRef), pluginEntry(pluginRef))
		}
		edit(files)
		return files
	}
	first := localNVKECAPIAuthOverlays + localNVKECAPIAuthControllers[0] + ".yaml"
	got, err := frozenCAPIAuthReferences(files(func(map[string][]byte) {}))
	if err != nil || !reflect.DeepEqual(got, map[string]string{"native-capi-exec-init-image": initRef, "native-capi-exec-plugin-image": pluginRef}) {
		t.Fatalf("frozenCAPIAuthReferences = %v, %v", got, err)
	}
	for _, test := range []struct {
		name string
		edit func(map[string][]byte)
	}{
		{"missing overlay", func(files map[string][]byte) { delete(files, first) }},
		{"init disagrees", func(files map[string][]byte) {
			files[first] = overlay(initEntry("alpine:3.24.3@sha256:"+strings.Repeat("b", 64)), pluginEntry(pluginRef))
		}},
		{"plugin disagrees", func(files map[string][]byte) {
			files[first] = overlay(initEntry(initRef), pluginEntry("ghcr.io/spiffe/k8s-spiffe-workload-jwt-exec-auth@sha256:"+strings.Repeat("c", 64)))
		}},
		{"two init containers", func(files map[string][]byte) {
			files[first] = overlay(initEntry(initRef)+initEntry(initRef), pluginEntry(pluginRef))
		}},
		{"no plugin volume", func(files map[string][]byte) { files[first] = overlay(initEntry(initRef), "") }},
		{"empty init image", func(files map[string][]byte) { files[first] = overlay(initEntry(`""`), pluginEntry(pluginRef)) }},
		{"malformed", func(files map[string][]byte) { files[first] = []byte("spec: [\n") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := frozenCAPIAuthReferences(files(test.edit))
			if got != nil {
				t.Fatalf("partial references returned: %v", got)
			}
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
		})
	}
}

func TestCAPIAuthAcquisitionsRequiresBothRolesOnce(t *testing.T) {
	image := func(digit string) catalog.Component {
		return catalog.Component{OutputType: "oci-image", Prebuilt: &catalog.Prebuilt{Image: "docker.io/library/alpine@sha256:" + strings.Repeat(digit, 64)}}
	}
	both := map[string]catalog.Component{"native-capi-exec-init-image": image("a"), "native-capi-exec-plugin-image": image("b"), "other": image("c")}
	got, err := capiAuthAcquisitions(map[string]map[string]catalog.Component{"site": {"other": image("c")}, "tools": both, "tools-copy": both})
	if err != nil || !reflect.DeepEqual(got, map[string]catalog.Component{"native-capi-exec-init-image": image("a"), "native-capi-exec-plugin-image": image("b")}) {
		t.Fatalf("capiAuthAcquisitions = %v, %v", got, err)
	}
	diverged := maps.Clone(both)
	diverged["native-capi-exec-plugin-image"] = image("d")
	for _, test := range []struct {
		name       string
		components map[string]map[string]catalog.Component
	}{
		{"no role", map[string]map[string]catalog.Component{"site": {"other": image("c")}}},
		{"missing plugin", map[string]map[string]catalog.Component{"tools": {"native-capi-exec-init-image": image("a")}}},
		{"siblings diverge", map[string]map[string]catalog.Component{"tools": both, "tools-copy": diverged}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := capiAuthAcquisitions(test.components)
			if got != nil {
				t.Fatalf("partial acquisitions returned: %v", got)
			}
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
		})
	}
}
