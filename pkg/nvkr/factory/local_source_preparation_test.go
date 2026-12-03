// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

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
	sharedCharts := false
	for _, scope := range scopes {
		if slices.Contains(scope.Outputs, "controller-chart") && slices.Contains(scope.Outputs, "nktp") {
			sharedCharts = true
		}
	}
	if len(scopes) != 3 || !sharedCharts {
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
	frozen, currentMainInit := 0, 0
	for index, build := range after.Builds {
		prior := before.Builds[index]
		if len(prior.ResolvedComponents) != len(build.ResolvedComponents) {
			t.Fatal("source selection changed material membership")
		}
		if prior.Name != build.Name || build.Platform != "linux/amd64" {
			t.Fatal("source selection changed named target")
		}
		reviewedMain := prior.CatalogSnapshot.Components[localNVKECAPIInitMain]
		for name, component := range build.CatalogSnapshot.Components {
			original := prior.CatalogSnapshot.Components[name]
			if name == localNVKECAPIInit {
				// NVKE main's CAPI overlays pin their own init parent; the tagged acquisition must not leak in.
				if reviewedMain.Prebuilt == nil || !reflect.DeepEqual(component, reviewedMain) {
					t.Fatalf("catalog member %s/%s does not select the reviewed current-main acquisition", build.Name, name)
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
			if name == localNVKECAPIInit {
				currentMainInit++
				if !reflect.DeepEqual(component.Component, reviewedMain) {
					t.Fatalf("%s/%s does not acquire the reviewed current-main parent", build.Name, name)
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
	if frozen == 0 || currentMainInit != 1 {
		t.Fatal("no NVKE source producers frozen, or the CAPI init output kept its tagged acquisition")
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

func TestCurrentMainCAPIInitRequiresReviewedAcquisition(t *testing.T) {
	platforms := []string{"linux/amd64", "linux/arm64"}
	tagged := catalog.Component{OutputType: "oci-image", Platforms: platforms, Prebuilt: &catalog.Prebuilt{Image: "docker.io/library/alpine@sha256:" + strings.Repeat("a", 64)}}
	reviewed := catalog.Component{OutputType: "oci-image", Platforms: platforms, Prebuilt: &catalog.Prebuilt{Image: "docker.io/library/alpine@sha256:" + strings.Repeat("b", 64)}}
	for _, test := range []struct {
		name   string
		mutate func(*catalog.Component) bool
	}{
		{"reviewed", func(*catalog.Component) bool { return true }},
		// A tagged release that catches up with main is still a valid selection.
		{"converged", func(c *catalog.Component) bool { *c = tagged; return true }},
		{"missing", func(*catalog.Component) bool { return false }},
		{"from source", func(c *catalog.Component) bool { c.FromSource = true; return true }},
		{"no prebuilt", func(c *catalog.Component) bool { c.Prebuilt = nil; return true }},
		{"other output type", func(c *catalog.Component) bool { c.OutputType = "tarball"; return true }},
		{"other platforms", func(c *catalog.Component) bool { c.Platforms = platforms[:1]; return true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := reviewed
			components := map[string]catalog.Component{localNVKECAPIInit: tagged}
			if test.mutate(&candidate) {
				components[localNVKECAPIInitMain] = candidate
			}
			got, err := currentMainCAPIInit(components, tagged)
			if test.name == "reviewed" || test.name == "converged" {
				if err != nil || !reflect.DeepEqual(got, candidate) {
					t.Fatalf("reviewed acquisition not selected: %v", err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
		})
	}
}
