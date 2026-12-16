// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// The producer lookup describes any named output and component; nothing in it
// is specific to nvkectl.
func TestSelectTestInputProducer(t *testing.T) {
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
			producer, err := SelectTestInputProducer(plan, "renamed-cli", tc.component)
			if err != nil {
				t.Fatal(err)
			}
			build := plan.Builds[0]
			component := build.CatalogSnapshot.Components[tc.component]
			if producer.Output != "renamed-cli" || producer.Component != tc.component || producer.Format != tc.format ||
				producer.Platform != "linux/amd64" || producer.BuildDigest != build.BuildDigest || producer.FromSource != tc.fromSource ||
				producer.ToolchainImage != tc.toolchain || producer.ToolchainLocal != (tc.toolchain != "") {
				t.Fatalf("unexpected producer: %+v", producer)
			}
			// A compiled CLI bundle packages the component as an executable member.
			if producer.ExecutableMember != (tc.format == "executable") {
				t.Fatalf("executable member %v for a %s output", producer.ExecutableMember, tc.format)
			}
			if tc.fromSource && (producer.Repo != component.Repo || producer.Commit != component.Commit || producer.TreeHash != component.TreeHash || len(producer.Commit) != 40) {
				t.Fatalf("source not reported: %+v", producer)
			}
			if !tc.fromSource && (producer.Repo != "" || producer.Commit != "" || producer.TreeHash != "") {
				t.Fatalf("prebuilt component reported a source: %+v", producer)
			}
			if len(producer.VersionStamps) != len(component.VersionStamp) || producer.VersionStamps["NKECTL_VERSION"] != component.VersionStamp["NKECTL_VERSION"] {
				t.Fatalf("stamps %v, want %v", producer.VersionStamps, component.VersionStamp)
			}
			// The stamps are the caller's own copy.
			if producer.VersionStamps != nil {
				producer.VersionStamps["NKECTL_VERSION"] = "changed"
				if component.VersionStamp["NKECTL_VERSION"] == "changed" {
					t.Fatal("producer stamps share the Plan's map")
				}
			}
		})
	}
}

func TestSelectTestInputProducerRefusals(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 2)
	for _, tc := range []struct {
		name              string
		plan              *Plan
		output, component string
		code              e.Code
	}{
		{"nil-plan", nil, "renamed-cli", "nvkectl", e.CodeUsage},
		// A caller binding a named output never falls back to another.
		{"implicit-output", plan, "", "nvkectl", e.CodeUsage},
		{"implicit-component", plan, "renamed-cli", "", e.CodeUsage},
		{"unknown-output", plan, "missing", "nvkectl", e.CodeUsage},
		{"other-component", plan, "renamed-cli", "containerd", e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			producer, err := SelectTestInputProducer(tc.plan, tc.output, tc.component)
			assertFactoryErrorCode(t, err, tc.code)
			if producer != nil {
				t.Fatal("refusal returned a producer")
			}
		})
	}
}

// The toolchain is the compiled build node's, after per-platform selection and
// relocation, as the CLI artifact test reports it.
func TestSelectTestInputProducerToolchains(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, mode := range []string{"scalar", "map", "precedence", "fallback", "relocated", "local-image"} {
			t.Run(arch+"/"+mode, func(t *testing.T) {
				plan := cliTestPlan(t, arch, mode, 1)
				want, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "")
				if err != nil {
					t.Fatal(err)
				}
				producer, err := SelectTestInputProducer(plan, "renamed-cli", "nvkectl")
				if err != nil || producer.ToolchainImage != want.ToolchainImage || producer.Platform != want.Platform ||
					producer.Commit != want.Commit || producer.BuildDigest != want.BuildDigest {
					t.Fatalf("producer %+v differs from CLI inputs %+v: %v", producer, want, err)
				}
			})
		}
	}
}

// The lookup describes a toolchain the environment does not admit rather than
// refusing it: a payload role's toolchain is never launched, so only the caller
// that runs an image requires admission.
func TestSelectTestInputProducerDescribesUnadmittedToolchain(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 1)
	admitted, err := SelectTestInputProducer(plan, "renamed-cli", "nvkectl")
	if err != nil || !admitted.ToolchainLocal || admitted.ToolchainRefusal != "" {
		t.Fatalf("admitted control: %+v, %v", admitted, err)
	}
	access := *plan.Environment.ToolchainAccess
	access.PublicRoots, access.PrivateRoots = []string{"elsewhere.example/toolchains"}, nil
	plan.Environment.ToolchainAccess = &access
	producer, err := SelectTestInputProducer(plan, "renamed-cli", "nvkectl")
	// The pin is described unchanged, with the access rule's own reason.
	if err != nil || producer.ToolchainImage != admitted.ToolchainImage || producer.ToolchainLocal ||
		!strings.Contains(producer.ToolchainRefusal, "toolchainAccess root") || strings.Contains(producer.ToolchainRefusal, "[NVKR-E-") {
		t.Fatalf("unadmitted toolchain: %+v, %v", producer, err)
	}
}

// A private toolchain is never admitted for local use, even with a declared
// reader: the reader serves only the native hosted route.
func TestSelectTestInputProducerRefusesAPrivateLocalToolchain(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 1)
	admitted, err := SelectTestInputProducer(plan, "renamed-cli", "nvkectl")
	if err != nil || !admitted.ToolchainLocal {
		t.Fatalf("admitted control: %+v, %v", admitted, err)
	}
	private := "ghcr.io/example/cli@sha256:" + strings.Repeat("a", 64)
	for b := range plan.Builds {
		for i := range plan.Builds[b].Graph.Nodes {
			if node := &plan.Builds[b].Graph.Nodes[i]; node.Toolchain == admitted.ToolchainImage {
				node.Toolchain = private
			}
		}
	}
	access := *plan.Environment.ToolchainAccess
	access.PrivateRoots = []string{"ghcr.io/example/cli"}
	access.Reader = &authored.ToolchainReader{CredentialRef: "github:NVKR_REGISTRY_READ", UsernameRef: "github:NVKR_REGISTRY_READ_USER"}
	plan.Environment.ToolchainAccess = &access
	producer, err := SelectTestInputProducer(plan, "renamed-cli", "nvkectl")
	if err != nil || producer.ToolchainImage != private || producer.ToolchainLocal ||
		!strings.Contains(producer.ToolchainRefusal, "private image") || !strings.Contains(producer.ToolchainRefusal, "routes are unsupported") {
		t.Fatalf("private local toolchain: %+v, %v", producer, err)
	}
}

// A Plan is never trusted to be well formed: two builds of the named output are
// ambiguous, and a prebuilt component reports no source even if its entry has one.
func TestSelectTestInputProducerHeldPlanEdges(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 1)
	plan.Builds = append(plan.Builds, plan.Builds[0])
	producer, err := SelectTestInputProducer(plan, "renamed-cli", "nvkectl")
	assertFactoryErrorCode(t, err, e.CodeUsage)
	if producer != nil {
		t.Fatal("ambiguous build returned a producer")
	}
	plan = cliTestPlan(t, "amd64", "acquired", 1)
	entry := plan.Builds[0].CatalogSnapshot.Components["nvkectl"]
	entry.Repo, entry.Commit, entry.TreeHash = "https://example.invalid/tool", strings.Repeat("1", 40), strings.Repeat("2", 40)
	plan.Builds[0].CatalogSnapshot.Components["nvkectl"] = entry
	producer, err = SelectTestInputProducer(plan, "renamed-cli", "nvkectl")
	if err != nil || producer.FromSource || producer.Repo != "" || producer.Commit != "" || producer.TreeHash != "" {
		t.Fatalf("prebuilt component reported a source: %+v, %v", producer, err)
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
