// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func helmMemberFixture() Definition {
	definition := compositeMemberFixture("charts")
	definition.Outputs = []DefinitionOutput{
		{Name: "chart", Platform: "linux/amd64", Components: []string{"chart"}, Format: OutputHelm, Helm: &HelmOutput{Images: map[string]string{"controller": "controller-image"}}},
		{Name: "controller-image", Platform: "linux/amd64", Components: []string{"controller-image"}, Format: OutputOCI,
			Catalog: &Catalog{Base: "../images", Overlays: []string{"overlay.yaml"}}},
	}
	return definition
}

func mergeMembers() []AdmittedMember {
	return []AdmittedMember{
		{Name: "alpha", Path: "defs/alpha.yaml", Definition: compositeMemberFixture("alpha", "alpha-cli", "alpha-tool")},
		{Name: "beta", Path: "defs/beta.yaml", Definition: compositeMemberFixture("beta", "beta-cli")},
		{Name: "charts", Path: "defs/charts.yaml", Definition: helmMemberFixture()},
	}
}

func TestCompositeMergeContract(t *testing.T) {
	for _, tc := range []struct {
		name      string
		composite string
		mutate    func(members []AdmittedMember)
		code      e.Code
		noSBOM    bool
	}{
		{name: "valid beside members", composite: "defs/composite.yaml"},
		{name: "valid in another directory", composite: "product/composite.yaml"},
		{name: "duplicate identical output", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[1].Definition.Outputs = append(members[1].Definition.Outputs, members[0].Definition.Outputs[0])
		}},
		{name: "differing top-level base", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[1].Definition.Catalog.Base = "../release"
		}},
		{name: "differing top-level overlays", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[1].Definition.Catalog.Overlays = []string{"overlay.yaml"}
		}},
		{name: "same stack spelled from another directory", composite: "defs/composite.yaml", mutate: func(members []AdmittedMember) {
			members[1].Path = "defs/nested/beta.yaml"
			members[1].Definition.Catalog.Base = "../../catalog"
		}},
		{name: "differing sbomTool", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[1].Definition.SBOMTool = "trivy"
		}},
		{name: "omitted sbomTool inherits the shared one", composite: "defs/composite.yaml", mutate: func(members []AdmittedMember) {
			members[0].Definition.SBOMTool = ""
		}},
		{name: "every member omits sbomTool", composite: "defs/composite.yaml", noSBOM: true, mutate: func(members []AdmittedMember) {
			for i := range members {
				members[i].Definition.SBOMTool = ""
			}
		}},
		{name: "differing sbomTool after an omitted one", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[0].Definition.SBOMTool = ""
			members[2].Definition.SBOMTool = "trivy"
		}},
		{name: "omitted cosignTool", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[2].Definition.CosignTool = ""
		}},
		{name: "top-level catalog escapes root", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			for i := range members {
				members[i].Definition.Catalog.Base = "../../catalog"
			}
		}},
		{name: "output overlay escapes root", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[2].Definition.Outputs[1].Catalog.Overlays = []string{"../../overlay.yaml"}
		}},
		{name: "absolute catalog", composite: "defs/composite.yaml", code: e.CodeInvalidCatalog, mutate: func(members []AdmittedMember) {
			members[2].Definition.Outputs[1].Catalog.Base = "/catalog"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members := mergeMembers()
			if tc.mutate != nil {
				tc.mutate(members)
			}
			effective, attribution, err := mergeComposite(tc.composite, Metadata{Name: "product"}, members)
			if tc.code != "" {
				requireCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := effective.Validate(); err != nil {
				t.Fatal(err)
			}
			wantBase, wantImages, wantOverlay, wantSBOM := "../catalog", "../images", "overlay.yaml", "syft"
			if tc.noSBOM {
				wantSBOM = ""
			}
			if tc.composite == "product/composite.yaml" {
				wantOverlay = "../defs/overlay.yaml"
			}
			if effective.Metadata.Name != "product" || effective.Catalog.Base != wantBase || effective.SBOMTool != wantSBOM || len(effective.Outputs) != 5 {
				t.Fatalf("effective Definition = %+v", effective)
			}
			for _, output := range effective.Outputs {
				if output.Catalog == nil {
					t.Fatalf("output %q has no explicit catalog stack", output.Name)
				}
				switch output.Name {
				case "controller-image":
					if output.Catalog.Base != wantImages || len(output.Catalog.Overlays) != 1 || output.Catalog.Overlays[0] != wantOverlay {
						t.Fatalf("override stack not rebased: %+v", output.Catalog)
					}
				default:
					if output.Catalog.Base != wantBase {
						t.Fatalf("default stack not rebased for %q: %+v", output.Name, output.Catalog)
					}
				}
			}
			chart := effective.Outputs[3]
			if chart.Name != "chart" || chart.Helm.Images["controller"] != "controller-image" {
				t.Fatalf("Helm binding changed: %+v", chart)
			}
			want := []OutputAttribution{{"alpha-cli", "alpha"}, {"alpha-tool", "alpha"}, {"beta-cli", "beta"}, {"chart", "charts"}, {"controller-image", "charts"}}
			if len(attribution) != len(want) {
				t.Fatalf("attribution = %+v", attribution)
			}
			for i := range want {
				if attribution[i] != want[i] {
					t.Fatalf("attribution = %+v", attribution)
				}
			}
		})
	}
}

func TestCompositeMergeIsDeterministic(t *testing.T) {
	members := mergeMembers()
	for i, name := range []string{"z-runtime", "a-runtime"} {
		members[i].Definition.InternalTools = []InternalTool{{Name: name, Platform: "linux/arm64", Components: []string{"runtime"}, Result: "runtime", Format: OutputOCI}}
	}
	first, firstAttribution, err := mergeComposite("defs/composite.yaml", Metadata{Name: "product"}, members)
	if err != nil {
		t.Fatal(err)
	}
	shuffled := []AdmittedMember{members[2], members[0], members[1]}
	second, secondAttribution, err := mergeComposite("defs/composite.yaml", Metadata{Name: "product"}, shuffled)
	if err != nil {
		t.Fatal(err)
	}
	left, _ := canonical.Marshal(struct {
		D Definition
		A []OutputAttribution
	}{first, firstAttribution})
	right, _ := canonical.Marshal(struct {
		D Definition
		A []OutputAttribution
	}{second, secondAttribution})
	if !bytes.Equal(left, right) {
		t.Fatal("member order changed the effective Definition")
	}
	// The merge must not alias or mutate admitted member values.
	if members[2].Definition.Outputs[0].Catalog != nil || members[2].Definition.Outputs[1].Catalog.Base != "../images" {
		t.Fatal("merge mutated an admitted member")
	}
}

func TestCompositeAdmissionDerivesEffectiveDefinition(t *testing.T) {
	root, composite := compositeFixture(t)
	writeCompositeFile(t, filepath.Join(root, "defs", "composite.yaml"), composite)
	admitted, err := LoadComposite(t.Context(), root, "defs/composite.yaml")
	if err != nil {
		t.Fatal(err)
	}
	effective := admitted.Effective()
	if effective.Metadata.Name != "product" || len(effective.Outputs) != 2 || effective.Outputs[0].Catalog.Base != "../catalog" {
		t.Fatalf("effective Definition = %+v", effective)
	}
	if _, err := effective.Digest(); err != nil {
		t.Fatal(err)
	}
	effective.Outputs[0].Name = "changed"
	if admitted.Effective().Outputs[0].Name != "alpha-cli" || admitted.Attribution()[1].Member != "beta" {
		t.Fatal("effective Definition is not independently owned")
	}
}

func TestCompositeInternalTools(t *testing.T) {
	for _, tc := range []struct {
		name                                    string
		candidates, override, duplicate, escape bool
	}{
		{name: "inherited stack"}, {name: "candidate list", candidates: true},
		{name: "override", override: true}, {name: "duplicate", duplicate: true}, {name: "escape", override: true, escape: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, composite := compositeFixture(t)
			alpha := compositeMemberFixture("alpha", "alpha-cli")
			beta := compositeMemberFixture("beta", "beta-cli")
			alpha.InternalTools = []InternalTool{{Name: "runtime", Platform: "linux/arm64", Components: []string{"runtime"}, Result: "runtime", Format: OutputOCI}}
			if tc.candidates {
				alpha.Catalogs = []Catalog{alpha.Catalog}
				beta.Catalogs = []Catalog{beta.Catalog}
			}
			if tc.override {
				alpha.InternalTools[0].Catalog = &Catalog{Base: "../tools", Overlays: []string{"tool.yaml"}}
			}
			if tc.escape {
				alpha.InternalTools[0].Catalog.Base = "../../outside"
			}
			if tc.duplicate {
				beta.InternalTools = alpha.Clone().InternalTools
			}
			for i, member := range []Definition{alpha, beta} {
				writeCompositeFile(t, filepath.Join(root, "defs", member.Metadata.Name+".yaml"), member)
				composite.Members[i] = memberPin(t, member.Metadata.Name, member.Metadata.Name+".yaml", member)
			}
			// Member locators are relative to the relocated composite.
			for i := range composite.Members {
				composite.Members[i].Definition = "../defs/" + composite.Members[i].Definition
			}
			writeCompositeFile(t, filepath.Join(root, "product", "composite.yaml"), composite)
			admitted, err := LoadComposite(t.Context(), root, "product/composite.yaml")
			if tc.duplicate || tc.escape {
				requireCode(t, err, e.CodeInvalidCatalog)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			effective := admitted.Effective()
			if len(effective.Outputs) != 2 || len(effective.InternalTools) != 1 {
				t.Fatal("internal tool changed delivered membership or was dropped")
			}
			tool := effective.InternalTools[0]
			if tc.override {
				if tool.Catalog.Base != "../tools" || tool.Catalog.Overlays[0] != "../defs/tool.yaml" {
					t.Fatalf("override not rebased: %+v", tool.Catalog)
				}
			} else if tc.candidates {
				if tool.Catalog != nil {
					t.Fatal("candidate selection overridden")
				}
			} else if tool.Catalog == nil || tool.Catalog.Base != "../catalog" {
				t.Fatal("inherited stack lost")
			}
			record, err := NewCompositionRecord(admitted)
			if err != nil {
				t.Fatal(err)
			}
			if err := record.Validate(effective, admitted.Digest()); err != nil {
				t.Fatal(err)
			}
			if member, ok := record.InternalToolMemberOf("runtime"); !ok || member != "alpha" {
				t.Fatal("tool attribution lost")
			}
			for _, change := range []struct {
				name string
				edit func(*CompositionRecord)
			}{
				{"missing", func(r *CompositionRecord) { r.InternalTools = nil }},
				{"extra", func(r *CompositionRecord) {
					r.InternalTools = append(r.InternalTools, InternalToolAttribution{Tool: "second", Member: "alpha"})
				}},
				{"unlisted", func(r *CompositionRecord) { r.InternalTools[0].Member = "unknown" }},
				{"relabelled to listed member", func(r *CompositionRecord) { r.InternalTools[0].Member = "beta" }},
				{"missing member proof", func(r *CompositionRecord) { r.InternalToolMembers = nil }},
				{"changed member proof", func(r *CompositionRecord) { r.InternalToolMembers[0].InternalTools[0].Result = "other" }},
				{"relabelled member proof", func(r *CompositionRecord) {
					r.InternalToolMembers[0].Metadata.Name = "beta"
					r.InternalTools[0].Member = "beta"
				}},
				{"duplicate member proof", func(r *CompositionRecord) {
					r.InternalToolMembers = append(r.InternalToolMembers, r.InternalToolMembers[0])
				}},
				{"substituted", func(r *CompositionRecord) { r.InternalTools[0].Tool = "other" }},
				{"duplicate", func(r *CompositionRecord) { r.InternalTools = append(r.InternalTools, r.InternalTools[0]) }},
			} {
				t.Run(change.name, func(t *testing.T) {
					forged := record.Clone()
					change.edit(forged)
					requireCode(t, forged.Validate(effective, admitted.Digest()), e.CodeUnverifiedRef)
				})
			}
			if err := record.Validate(effective, admitted.Digest()); err != nil {
				t.Fatal("clone mutated original:", err)
			}
			effective.InternalTools[0].Components[0] = "changed"
			if admitted.Effective().InternalTools[0].Components[0] != "runtime" {
				t.Fatal("effective internal tool aliases composition")
			}
		})
	}
}
