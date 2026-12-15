// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// producerOf returns the record's one entry for output and component.
func producerOf(t *testing.T, plan *Plan, output, component string) delivery.OutputProducer {
	t.Helper()
	record, err := OutputProducerRecord(plan)
	if err != nil {
		t.Fatal(err)
	}
	found := record.Lookup(output, component)
	if len(found) != 1 {
		t.Fatalf("%d entries for output %q component %q", len(found), output, component)
	}
	return found[0]
}

// The record describes every output and component; nothing in it is specific
// to nvkectl.
func TestOutputProducerRecord(t *testing.T) {
	image := "source.example/cli@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, mode, component, format string
		fromSource                    bool
		toolchain                     string
	}{
		{"source-built-executable", "scalar", "nvkectl", "executable", true, image},
		// Any component name, not only nvkectl and its recipe variants.
		{"any-component", "component:kubectl", "kubectl", "executable", true, image},
		{"oci-image", "image", "nvkectl", "oci", true, image},
		// A prebuilt component has no source and no build toolchain to report.
		{"prebuilt", "acquired", "nvkectl", "executable", false, ""},
		// Only a hermetic container build has a toolchain image to run a suite in.
		{"nix-build", "nix", "nvkectl", "executable", true, ""},
		{"no-version-stamp", "missing-version", "nvkectl", "executable", true, image},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := cliTestPlan(t, "amd64", tc.mode, 1)
			producer := producerOf(t, plan, "renamed-cli", tc.component)
			build := plan.Builds[0]
			component := build.CatalogSnapshot.Components[tc.component]
			if producer.Format != tc.format || producer.Platform != "linux/amd64" || producer.BuildDigest != build.BuildDigest ||
				(producer.Source != nil) != tc.fromSource || (producer.Toolchain != nil) != (tc.toolchain != "") {
				t.Fatalf("unexpected producer: %+v", producer)
			}
			if tc.toolchain != "" && (producer.Toolchain.Image != tc.toolchain || !producer.Toolchain.Local) {
				t.Fatalf("toolchain %+v, want admitted %s", producer.Toolchain, tc.toolchain)
			}
			// A compiled CLI bundle packages the component as an executable member.
			if producer.ExecutableMember != (tc.format == "executable") {
				t.Fatalf("executable member %v for a %s output", producer.ExecutableMember, tc.format)
			}
			if tc.fromSource && (producer.Source.Repository != component.Repo || producer.Source.Commit != component.Commit ||
				producer.Source.Tree != component.TreeHash || len(producer.Source.Commit) != 40) {
				t.Fatalf("source not reported: %+v", producer.Source)
			}
			if !reflect.DeepEqual(producer.VersionStamps, component.VersionStamp) && (len(producer.VersionStamps) != 0 || len(component.VersionStamp) != 0) {
				t.Fatalf("stamps %v, want %v", producer.VersionStamps, component.VersionStamp)
			}
			// The stamps are the record's own copy.
			if producer.VersionStamps != nil {
				producer.VersionStamps["NKECTL_VERSION"] = "changed"
				if component.VersionStamp["NKECTL_VERSION"] == "changed" {
					t.Fatal("record stamps share the Plan's map")
				}
			}
		})
	}
}

// Every build of every output is recorded, once per component, in canonical
// order, so equal Plans give equal records.
func TestOutputProducerRecordCoversEveryBuild(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 2)
	record, err := OutputProducerRecord(plan)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, build := range plan.Builds {
		want += len(build.Components)
		for _, component := range build.Components {
			if len(record.Lookup(build.Name, component)) != 1 {
				t.Fatalf("build %q component %q not recorded once", build.Name, component)
			}
		}
	}
	if len(record.Producers) != want || record.APIVersion != delivery.OutputProducersAPIVersion {
		t.Fatalf("record %+v, want %d entries", record, want)
	}
	sorted := record
	sorted.Producers = slices.Clone(record.Producers)
	sorted.Sort()
	if !reflect.DeepEqual(sorted, record) {
		t.Fatal("record is not in canonical order")
	}
	_, err = OutputProducerRecord(nil)
	assertFactoryErrorCode(t, err, e.CodeUsage)
}

// The toolchain is the compiled build node's, after per-platform selection and
// relocation, as the CLI artifact test reports it.
func TestOutputProducerRecordToolchains(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, mode := range []string{"scalar", "map", "precedence", "fallback", "relocated", "local-image"} {
			t.Run(arch+"/"+mode, func(t *testing.T) {
				plan := cliTestPlan(t, arch, mode, 1)
				want, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "")
				if err != nil {
					t.Fatal(err)
				}
				producer := producerOf(t, plan, "renamed-cli", "nvkectl")
				if producer.Toolchain == nil || producer.Toolchain.Image != want.ToolchainImage || producer.Platform != want.Platform ||
					producer.Source.Commit != want.Commit || producer.BuildDigest != want.BuildDigest {
					t.Fatalf("producer %+v differs from CLI inputs %+v", producer, want)
				}
			})
		}
	}
}

// The record describes a toolchain the environment does not admit rather than
// refusing it: only a consumer that launches an image requires admission.
func TestOutputProducerRecordDescribesUnadmittedToolchain(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 1)
	admitted := producerOf(t, plan, "renamed-cli", "nvkectl")
	if admitted.Toolchain == nil || !admitted.Toolchain.Local || admitted.Toolchain.LocalRefusal != "" {
		t.Fatalf("admitted control: %+v", admitted.Toolchain)
	}
	access := *plan.Environment.ToolchainAccess
	access.PublicRoots, access.PrivateRoots = []string{"elsewhere.example/toolchains"}, nil
	plan.Environment.ToolchainAccess = &access
	// The pin is described unchanged, with the access rule's own reason.
	producer := producerOf(t, plan, "renamed-cli", "nvkectl")
	if producer.Toolchain == nil || producer.Toolchain.Image != admitted.Toolchain.Image || producer.Toolchain.Local ||
		!strings.Contains(producer.Toolchain.LocalRefusal, "toolchainAccess root") || strings.Contains(producer.Toolchain.LocalRefusal, "[NVKR-E-") {
		t.Fatalf("unadmitted toolchain: %+v", producer.Toolchain)
	}
}

// A private toolchain is never admitted for local use, even with a declared
// reader: the reader serves only the native hosted route.
func TestOutputProducerRecordRefusesAPrivateLocalToolchain(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 1)
	admitted := producerOf(t, plan, "renamed-cli", "nvkectl")
	if admitted.Toolchain == nil || !admitted.Toolchain.Local {
		t.Fatalf("admitted control: %+v", admitted.Toolchain)
	}
	private := "ghcr.io/example/cli@sha256:" + strings.Repeat("a", 64)
	for b := range plan.Builds {
		for i := range plan.Builds[b].Graph.Nodes {
			if node := &plan.Builds[b].Graph.Nodes[i]; node.Toolchain == admitted.Toolchain.Image {
				node.Toolchain = private
			}
		}
	}
	access := *plan.Environment.ToolchainAccess
	access.PrivateRoots = []string{"ghcr.io/example/cli"}
	access.Reader = &authored.ToolchainReader{CredentialRef: "github:NVKR_REGISTRY_READ", UsernameRef: "github:NVKR_REGISTRY_READ_USER"}
	plan.Environment.ToolchainAccess = &access
	producer := producerOf(t, plan, "renamed-cli", "nvkectl")
	if producer.Toolchain == nil || producer.Toolchain.Image != private || producer.Toolchain.Local ||
		!strings.Contains(producer.Toolchain.LocalRefusal, "private image") || !strings.Contains(producer.Toolchain.LocalRefusal, "routes are unsupported") {
		t.Fatalf("private local toolchain: %+v", producer.Toolchain)
	}
}

// A Plan is never trusted to be well formed: two identical builds of an output
// are refused, a prebuilt component reports no source even if its entry has
// one, and a component with no catalog entry is described without source or
// stamps rather than refused.
func TestOutputProducerRecordHeldPlanEdges(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 1)
	plan.Builds = append(plan.Builds, plan.Builds[0])
	_, err := OutputProducerRecord(plan)
	assertFactoryErrorCode(t, err, e.CodeVerifyFailed)

	plan = cliTestPlan(t, "amd64", "acquired", 1)
	entry := plan.Builds[0].CatalogSnapshot.Components["nvkectl"]
	entry.Repo, entry.Commit, entry.TreeHash = "https://example.invalid/tool", strings.Repeat("1", 40), strings.Repeat("2", 40)
	plan.Builds[0].CatalogSnapshot.Components["nvkectl"] = entry
	if producer := producerOf(t, plan, "renamed-cli", "nvkectl"); producer.Source != nil {
		t.Fatalf("prebuilt component reported a source: %+v", producer.Source)
	}

	plan = cliTestPlan(t, "amd64", "scalar", 1)
	plan.Builds[0].CatalogSnapshot = nil
	if producer := producerOf(t, plan, "renamed-cli", "nvkectl"); producer.Source != nil || producer.VersionStamps != nil {
		t.Fatalf("component without a catalog entry reported facts: %+v", producer)
	}
}

// A member is executable only when the binary bundle packages exactly one
// member named for the component, with the mode the packager gives its kind.
func TestExecutableBundleMember(t *testing.T) {
	bundle := func(inputs ...Artifact) *Plan {
		plan := &Plan{Graph: ArtifactGraph{Artifacts: []Artifact{{ID: "package/cli", Name: "cli", Kind: PackageBinaryBundle}}}}
		node := Node{ID: "package-cli", Kind: NodePackage, PackageKind: PackageBinaryBundle, Outputs: []string{"package/cli"}}
		for _, input := range inputs {
			plan.Graph.Artifacts = append(plan.Graph.Artifacts, input)
			node.Inputs = append(node.Inputs, input.ID)
		}
		plan.Graph.Nodes = []Node{node}
		return plan
	}
	tool := Artifact{ID: "artifact/cli/tool", Name: "tool", Kind: "binary", Component: "tool"}
	for _, tc := range []struct {
		name string
		plan *Plan
		want bool
	}{
		{"executable", bundle(tool), true},
		// Runtime assets, release companions and pinned-tool files are packaged 0644.
		{"runtime-assets", bundle(Artifact{ID: "artifact/cli/tool", Name: "tool", Kind: "tarball"}), false},
		{"release-companion", bundle(Artifact{ID: "artifact/cli/tool", Name: "tool", Kind: ArtifactReleaseCompanion}), false},
		{"file-result", bundle(Artifact{ID: "artifact/cli/tool", Name: "tool", Kind: "file"}), false},
		{"no-member", bundle(Artifact{ID: "artifact/cli/other", Name: "other", Kind: "binary"}), false},
		{"two-members", bundle(tool, Artifact{ID: "artifact/cli/tool-2", Name: "tool", Kind: "binary"}), false},
		// Inputs that only authenticate the bundle are not members.
		{"producer-result", bundle(Artifact{ID: "result/cli/tool", Name: "tool", Kind: "producer-result"}), false},
		{"other-output", func() *Plan { p := bundle(tool); p.Graph.Artifacts[0].Name = "other"; return p }(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := executableBundleMember(tc.plan, "cli", "tool"); got != tc.want {
				t.Fatalf("executable member %v, want %v", got, tc.want)
			}
		})
	}
	// An inventory input is not a member.
	plan := bundle(tool)
	plan.Graph.Nodes[0].InventoryInputs = []string{tool.ID}
	if executableBundleMember(plan, "cli", "tool") {
		t.Fatal("inventory input counted as a member")
	}
}
