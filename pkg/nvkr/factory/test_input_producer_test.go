// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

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
				producer.ToolchainImage != tc.toolchain {
				t.Fatalf("unexpected producer: %+v", producer)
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
