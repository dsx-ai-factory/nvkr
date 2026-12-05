// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func imageIndexTestPlan(t *testing.T) *Plan {
	t.Helper()
	plan, err := LoadPlanContext(t.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	selected := map[string]bool{"controller-chart": true, "nvke-controller": true, "nvkectl": true, "nvkectl-linux-arm64": true, "postgresql": true, "spire": true, "spire-crds": true, "temporal": true}
	var outputs []authored.DefinitionOutput
	for _, output := range plan.Definition.Outputs {
		if selected[output.Name] {
			outputs = append(outputs, output)
		}
	}
	plan.Definition.Outputs = outputs
	plan.Definition.InternalTools = nil // The selected outputs do not use the CAPNICo runtime.
	plan.Environment.GitHubARC, plan.Environment.DiskEvidence = "", ""
	plan.Environment.ExecutionClasses, plan.Environment.DiskInspectionProfiles = nil, nil
	plan.Environment.SourceAccess = nil // This offline subset does not select the OS-only fetch routes.
	return compileImageIndexFixture(t, plan, plan.Environment)
}

// Compile from checked-in resolved snapshots, without fetching private pin sets.
func compileImageIndexFixture(t *testing.T, original *Plan, environment authored.Environment) *Plan {
	t.Helper()
	stack, err := catalog.ApplyStack(original.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	targetStacks := make(map[string]*catalog.Stack)
	for _, output := range original.Definition.Outputs {
		if output.Derived != nil {
			continue
		}
		if output.Catalog == nil && len(original.CatalogCandidates) == 0 {
			continue
		}
		for _, build := range original.Builds {
			if build.Name == output.Name || strings.HasPrefix(build.Name, output.Name+"/") {
				targetStacks[output.Name] = &catalog.Stack{Catalog: build.CatalogSnapshot, Digest: build.CatalogDigest, Applied: build.AppliedOverlays}
			}
		}
		if targetStacks[output.Name] == nil {
			t.Fatalf("missing catalog for %s", output.Name)
		}
	}
	plan, err := compileWithTargetStacksFor(t.Context(), original.Definition, environment, stack, targetStacks,
		original.GeneratorVersion, original.DefinitionPath, original.EnvironmentPath, nil, original.CatalogCandidates)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestImageIndexPlanFreezesNativeMembershipAndEvidence(t *testing.T) {
	plan := imageIndexTestPlan(t)
	var output LifecycleOutputPlan
	for _, candidate := range plan.LifecycleOutputs {
		if candidate.Name == "nvke-controller" {
			output = candidate
		}
	}
	if output.ImageIndex == nil || len(output.ImageIndex.Children) != 2 || len(plan.LifecycleOutputs) != 8 || len(plan.Builds) != 9 {
		t.Fatalf("incorrect aggregate/native membership: %+v", output)
	}
	children := make([]ir.ImageIndexBuildChild, 0, 2)
	nodes, artifacts := planIndex(plan)
	for _, child := range output.ImageIndex.Children {
		if child.BuildTarget != "nvke-controller/"+child.Platform {
			t.Fatal("noninjective child target")
		}
		for _, id := range []string{child.ArtifactID, child.ResultArtifactID, child.SBOMArtifactID, "observation/" + child.BuildTarget} {
			if !containsString(nodes[output.ArtifactID].Inputs, id) {
				t.Fatalf("aggregate omitted %s", id)
			}
		}
		route, err := plan.GitHubExecutionFor(nodes[artifacts[child.ArtifactID].Producer])
		if err != nil {
			t.Fatal(err)
		}
		if route.Platform != child.Platform || route.RunsOn != plan.Environment.GitHubRunners[child.Platform] {
			t.Fatalf("wrong native route: %+v", route)
		}
		children = append(children, ir.ImageIndexBuildChild{Platform: child.Platform, BuildDigest: child.BuildDigest, Component: child.Component})
	}
	digest, err := ir.ImageIndexBuildDigest(output.ImageIndex.RequiredPlatforms, children)
	if err != nil || digest != output.BuildDigest {
		t.Fatalf("aggregate identity=%s,%v", digest, err)
	}
	clone := output.ImageIndex.Clone()
	clone.RequiredPlatforms[0] = "changed"
	clone.Children[0].Component = "changed"
	if reflect.DeepEqual(clone, output.ImageIndex) {
		t.Fatal("requirements not independently owned")
	}
	if _, err := RenderGitHub(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
}

func TestImageIndexPlanRejectsIncompleteOrSubstitutedMembership(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Plan, int)
		code   e.Code
	}{
		{"missing child", func(p *Plan, i int) {
			p.LifecycleOutputs[i].ImageIndex.Children = p.LifecycleOutputs[i].ImageIndex.Children[:1]
		}, e.CodeUnverifiedRef},
		{"changed required set", func(p *Plan, i int) {
			p.LifecycleOutputs[i].ImageIndex.RequiredPlatforms = p.LifecycleOutputs[i].ImageIndex.RequiredPlatforms[:1]
		}, e.CodeUnverifiedRef},
		{"sibling result", func(p *Plan, i int) {
			p.LifecycleOutputs[i].ImageIndex.Children[1].ResultArtifactID = p.LifecycleOutputs[i].ImageIndex.Children[0].ResultArtifactID
		}, e.CodeUnverifiedRef},
		{"missing native build", func(p *Plan, _ int) { p.Builds = p.Builds[:len(p.Builds)-1] }, e.CodeUnverifiedRef},
		{"missing evidence edge", func(p *Plan, i int) {
			for n := range p.Graph.Nodes {
				if p.Graph.Nodes[n].ID == p.LifecycleOutputs[i].ArtifactID {
					ids := p.Graph.Nodes[n].Inputs
					for j, id := range ids {
						if id == p.LifecycleOutputs[i].ImageIndex.Children[0].SBOMArtifactID {
							p.Graph.Nodes[n].Inputs = append(ids[:j:j], ids[j+1:]...)
							break
						}
					}
				}
			}
		}, e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := imageIndexTestPlan(t)
			index := -1
			for i, o := range p.LifecycleOutputs {
				if o.Name == "nvke-controller" {
					index = i
				}
			}
			tc.mutate(p, index)
			assertFactoryErrorCode(t, p.Validate(), tc.code)
		})
	}
}
