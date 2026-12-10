// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"reflect"
	"strings"
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func executableIndexTestPlan(t *testing.T) *Plan {
	t.Helper()
	return executableIndexTestPlanFor(t, "nvkectl")
}

func executableIndexTestPlanFor(t *testing.T, name string) *Plan {
	t.Helper()
	original, err := LoadPlanContext(t.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var outputs []authored.DefinitionOutput
	for _, output := range original.Definition.Outputs {
		if output.Name != name {
			continue
		}
		output.Platform = ""
		output.Platforms = []string{"linux/amd64", "linux/arm64"}
		outputs = append(outputs, output)
	}
	if len(outputs) != 1 {
		t.Fatal("fixture lacks CLI")
	}
	original.Definition.Outputs = outputs
	original.Definition.InternalTools = nil
	original.Environment.GitHubARC, original.Environment.DiskEvidence = "", ""
	original.Environment.ExecutionClasses, original.Environment.DiskInspectionProfiles = nil, nil
	original.Environment.SourceAccess = nil
	return compileImageIndexFixture(t, original, original.Environment)
}

func TestExecutableIndexMultiBinaryPlan(t *testing.T) {
	plan := executableIndexTestPlanFor(t, "operator-tools")
	output := plan.LifecycleOutputs[0]
	if output.ExecutableIndex == nil || len(output.ExecutableIndex.Children) != 2 {
		t.Fatal("missing native bundles")
	}
	for _, child := range output.ExecutableIndex.Children {
		if !reflect.DeepEqual(child.Components, []string{"helm-operator", "kubectl-operator"}) {
			t.Fatalf("lost binary membership: %+v", child)
		}
	}
	identity, err := executableIndexIdentity(plan, output.Name, output.ExecutableIndex)
	if err != nil || len(identity.Sources) != 2 {
		t.Fatalf("lost source identities: %+v, %v", identity, err)
	}
}

func TestNVKEExecutableIndexPreservesNativeBuildIdentity(t *testing.T) {
	for _, name := range []string{"nvkectl", "operator-tools"} {
		t.Run(name, func(t *testing.T) {
			indexed := executableIndexTestPlanFor(t, name)
			for _, child := range indexed.LifecycleOutputs[0].ExecutableIndex.Children {
				fixture := *indexed
				fixture.Definition.Outputs = append([]authored.DefinitionOutput(nil), indexed.Definition.Outputs...)
				fixture.Definition.Outputs[0].Platforms = nil
				fixture.Definition.Outputs[0].Platform = child.Platform
				native := compileImageIndexFixture(t, &fixture, fixture.Environment)
				if len(native.Builds) != 1 || native.Builds[0].BuildDigest != child.BuildDigest {
					t.Fatalf("%s changed its native Build Digest", child.Platform)
				}
				for _, build := range indexed.Builds {
					if build.Platform != child.Platform {
						continue
					}
					build.Name = native.Builds[0].Name
					if !reflect.DeepEqual(build, native.Builds[0]) {
						t.Fatalf("%s changed its native build graph or resolved inputs", child.Platform)
					}
				}
			}
		})
	}
}

func TestExecutableIndexPlanNativeClosure(t *testing.T) {
	plan := executableIndexTestPlan(t)
	if len(plan.LifecycleOutputs) != 1 || len(plan.Builds) != 2 {
		t.Fatal("wrong native membership")
	}
	output := plan.LifecycleOutputs[0]
	if output.ExecutableIndex == nil || output.ImageIndex != nil {
		t.Fatal("wrong output contract")
	}
	nodes, artifacts := planIndex(plan)
	for _, child := range output.ExecutableIndex.Children {
		for _, component := range child.Components {
			id := "artifact/" + child.BuildTarget + "/" + component
			for _, input := range []string{id, "result/" + child.BuildTarget + "/" + component, "sbom/" + child.BuildTarget} {
				if !containsString(nodes[output.ArtifactID].Inputs, input) {
					t.Fatalf("missing %s", input)
				}
			}
			route, err := plan.GitHubExecutionFor(nodes[artifacts[id].Producer])
			if err != nil {
				t.Fatal(err)
			}
			if route.Platform != child.Platform || route.RunsOn != plan.Environment.GitHubRunners[child.Platform] {
				t.Fatalf("wrong native route: %+v", route)
			}
		}
	}
	first, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	second, err := RenderGitHub(t.Context(), plan)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("render changed: %v", err)
	}
}

func TestExecutableIndexPlanRejectsChangedMembership(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Plan)
		code   e.Code
	}{
		{"missing child", func(p *Plan) {
			p.LifecycleOutputs[0].ExecutableIndex.Children = p.LifecycleOutputs[0].ExecutableIndex.Children[:1]
		}, e.CodeUnverifiedRef},
		{"sibling target", func(p *Plan) { p.LifecycleOutputs[0].ExecutableIndex.Children[1].BuildTarget = "other/linux/arm64" }, e.CodeUnverifiedRef},
		{"component substitution", func(p *Plan) { p.LifecycleOutputs[0].ExecutableIndex.Children[1].Components = []string{"other"} }, e.CodeUnverifiedRef},
		{"missing SBOM", func(p *Plan) {
			for i := range p.Graph.Nodes {
				if p.Graph.Nodes[i].ID == p.LifecycleOutputs[0].ArtifactID {
					var kept []string
					for _, id := range p.Graph.Nodes[i].Inputs {
						if id != "sbom/nvkectl/linux/arm64" {
							kept = append(kept, id)
						}
					}
					p.Graph.Nodes[i].Inputs = kept
				}
			}
		}, e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := executableIndexTestPlan(t)
			tc.mutate(p)
			assertFactoryErrorCode(t, p.Validate(), tc.code)
		})
	}
}

func TestExecutableIndexSourcePolicy(t *testing.T) {
	plan := executableIndexTestPlan(t)
	output := plan.LifecycleOutputs[0]
	for _, tc := range []struct {
		repository, credential string
		want                   delivery.ExecutableSourceAnnotationPolicy
	}{
		{"ghcr.io/example/product", "github:GITHUB_TOKEN", delivery.ExecutableSourceIncluded},
		{"ghcr.io/example/product", "github:REGISTRY_TOKEN", delivery.ExecutableSourceOmitted},
		{"registry.example.test/product", "github:REGISTRY_TOKEN", delivery.ExecutableSourceIncluded},
	} {
		t.Run(tc.repository+"/"+tc.credential, func(t *testing.T) {
			plan.Environment.Publication.RepositoryPrefix = tc.repository
			plan.Environment.Publication.CredentialRef = tc.credential
			identity, err := executableIndexIdentity(plan, output.Name, output.ExecutableIndex)
			if err != nil || identity.SourcePolicy != tc.want || len(identity.Sources) != 1 || identity.Sources[0].Commit == "" {
				t.Fatalf("identity=%+v, %v", identity, err)
			}
		})
	}
}

func TestExecutableIndexQualificationAdmission(t *testing.T) {
	plan := executableIndexTestPlan(t)
	if err := AdmitQualificationHandoff(plan); err != nil {
		t.Fatal(err)
	}
	if err := AdmitQualificationReplay(plan); err != nil {
		t.Fatal(err)
	}
	err := AdmitDevelopmentQualification(plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "development qualification requires signed per-output development publication") {
		t.Fatalf("development qualification was refused for another reason: %v", err)
	}
}

func TestExecutableIndexSingletonTektonAdmission(t *testing.T) {
	plan := tektonTestPlan(t)
	for i := range plan.Definition.Outputs {
		plan.Definition.Outputs[i].Platform = ""
		plan.Definition.Outputs[i].Platforms = []string{"linux/amd64"}
	}
	plan = compileImageIndexFixture(t, plan, plan.Environment)
	for _, tc := range []struct {
		name  string
		admit func(*Plan) error
	}{
		{"handoff", AdmitQualificationHandoff},
		{"replay", AdmitQualificationReplay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.admit(plan)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "Tekton qualification does not admit executable indexes") {
				t.Fatalf("qualification was refused for another reason: %v", err)
			}
		})
	}
	bundle, err := Render(t.Context(), plan, "tekton")
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if bundle != nil {
		t.Fatal("unsupported index emitted a bundle")
	}
}

func TestExecutableIndexPlanRejectsSiblingTarget(t *testing.T) {
	plan := executableIndexTestPlan(t)
	output := plan.LifecycleOutputs[0]
	index := output.ExecutableIndex.Clone()
	index.Children[1].BuildTarget = "other/linux/arm64"
	assertFactoryErrorCode(t, index.ValidateFor(output.Name, output.BuildDigest, output.Components), e.CodeUnverifiedRef)
}

func TestExecutableIndexPackageRejectsMixedProducerKinds(t *testing.T) {
	plan := executableIndexTestPlanFor(t, "operator-tools")
	node := planNode(plan, "package/operator-tools")
	_, artifacts := planIndex(plan)
	var inputs []string
	for _, child := range node.ExecutableIndex.Children {
		for i, component := range child.Components {
			id := "artifact/" + child.BuildTarget + "/" + component
			if i == 1 {
				artifact := artifacts[id]
				artifact.Kind = "oci-image"
				artifacts[id] = artifact
			}
			inputs = append(inputs, id)
		}
	}
	assertFactoryErrorCode(t, validatePackageInputs(packageSpec{Name: "operator-tools", Kind: PackageBinaryBundle, ExecutableIndex: node.ExecutableIndex}, inputs, artifacts), e.CodeInvalidCatalog)
}

func TestExecutableIndexPackageProducerAdmission(t *testing.T) {
	plan := executableIndexTestPlan(t)
	node := planNode(plan, "package/nvkectl")
	for _, kind := range []string{"tarball", "oci-image"} {
		t.Run(kind, func(t *testing.T) {
			_, artifacts := planIndex(plan)
			var inputs []string
			for _, child := range node.ExecutableIndex.Children {
				for _, component := range child.Components {
					id := "artifact/" + child.BuildTarget + "/" + component
					artifact := artifacts[id]
					artifact.Kind = kind
					artifacts[id] = artifact
					inputs = append(inputs, id)
				}
			}
			assertFactoryErrorCode(t, validatePackageInputs(packageSpec{Name: "nvkectl", Kind: PackageBinaryBundle, ExecutableIndex: node.ExecutableIndex}, inputs, artifacts), e.CodeInvalidCatalog)
		})
	}
}
