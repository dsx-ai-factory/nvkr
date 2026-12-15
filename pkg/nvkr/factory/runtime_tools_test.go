// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"maps"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestRunBuiltRuntimeCompilation(t *testing.T) {
	base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := pinnedToolFactoryInputs(t, func(cat *catalog.Catalog, def *authored.Definition) {
				cat.Actions = base.Actions
				for name, component := range cat.Components {
					component.Platforms = []string{platform}
					if component.ToolExecutable != nil {
						pin := *component.ToolExecutable
						pin.Platform = platform
						component.ToolExecutable = &pin
					}
					cat.Components[name] = component
				}
				def.Outputs[0].Platform = platform
				runtime := cat.Components["consumer"]
				runtime.Materials = nil
				runtime.OutputType = "oci-image"
				runtime.ArtifactPath = "out/runtime.tar"
				cat.Components["runtime"] = runtime
				recipe := cat.Components["recipe"]
				recipe.ToolchainImage = ""
				recipe.ToolchainTool = "runtime"
				cat.Components["recipe"] = recipe
				bundle := recipe
				bundle.OutputType, bundle.ArtifactPath = "oci-layout", ""
				bundle.Materials = map[string]string{"recipe.yaml": "recipe"}
				bundle.ToolArgs = []string{"bundle", "--recipe", `{{.Material "recipe.yaml"}}`, "--deployer", "flux", "--output", "oci-layout:{{.Output}}"}
				cat.Components["consumer"] = bundle
				def.Outputs[0].Format = authored.OutputBundle

				def.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
			})
			environment.RunsOn = ""
			environment.UtilityPlatform = platform
			environment.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"}
			plan, err := Compile(t.Context(), definition, environment, stack, "v0.0.0 (test)")
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = "examples/definition.yaml", "examples/environment.yaml"
			t.Run("composite", func(t *testing.T) { testRuntimeComposite(t, definition, environment, stack) })
			t.Run("alongside ARC", func(t *testing.T) { testRuntimeAlongsideARC(t, plan) })
			testRuntimeBoundaries(t, plan)
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			if err := requirePinnedToolDependencies(plan, resolvedDependencies(plan)); err != nil {
				t.Fatalf("Run-built runtime lost separate pinned executable provenance: %v", err)
			}
			if err := admitInternalToolExecution(plan); err != nil {
				t.Fatal(err)
			}
			stages, jobs, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			producerJob := jobs["internal/runtime/build-runtime"]
			if producerJob == "" || producerJob != jobs["rendered/build-recipe"] || producerJob != jobs["rendered/build-consumer"] {
				t.Fatal("runtime production and consumption lost their shared owner")
			}
			for _, stage := range stages {
				if stage.ID != producerJob {
					continue
				}
				if stage.RuntimeGroup != platform {
					t.Fatal("missing native runtime group")
				}
				minutes, err := githubStageTimeoutMinutes(stage)
				if err != nil {
					t.Fatal(err)
				}
				executor := githubStep{ID: "run-runtime", Name: stage.Name, Run: githubRunnerCommand(plan, "run-runtime", "stage", stage.ID), TimeoutMinutes: minutes}
				for _, tc := range []struct {
					name string
					edit func(*githubStep)
				}{
					{"substitution", func(step *githubStep) { step.Run += " --stage other" }},
					{"conditional", func(step *githubStep) { step.If = "false" }},
					{"credential", func(step *githubStep) { step.Env = map[string]string{"NVKR_CREDENTIAL": "synthetic"} }},
					{"ignored failure", func(step *githubStep) { step.ContinueOnError = true }},
					{"unbounded", func(step *githubStep) { step.TimeoutMinutes = 0 }},
				} {
					t.Run(tc.name, func(t *testing.T) {
						step := executor
						tc.edit(&step)
						if err := validateGitHubStageExecution(plan, stage, []githubStep{step}); factoryErrorCode(err) != e.CodeEngineCapability {
							t.Fatalf("changed runtime executor admitted: %v", err)
						}
					})
				}
				for _, steps := range [][]githubStep{nil, {executor, executor}} {
					if err := validateGitHubStageExecution(plan, stage, steps); factoryErrorCode(err) != e.CodeEngineCapability {
						t.Fatalf("missing or repeated runtime executor admitted: %v", err)
					}
				}
				seenProducer := false
				for _, node := range stage.Nodes {
					if node.ID == "internal/runtime/build-runtime" {
						seenProducer = true
					}
					if node.ID == "rendered/build-recipe" && !seenProducer {
						t.Fatal("consumer precedes production")
					}
				}
			}
			for _, build := range plan.Builds {
				for _, node := range build.Graph.Nodes {
					if node.Kind == ir.KindBuild && node.Component == "recipe" && (node.Toolchain != "" || node.ToolchainProducer == nil) {
						t.Fatal("recipe retained prebuilt runtime")
					}
				}
			}
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
			invocations := 0
			for _, raw := range bundle.Files {
				invocations += strings.Count(string(raw), "factory github run-runtime ")
			}
			if invocations != 1 {
				t.Fatalf("runtime owner invocations=%d", invocations)
			}
			withoutRuntime := definition
			withoutRuntime.InternalTools = nil
			if _, err := Compile(t.Context(), withoutRuntime, environment, stack, "v0.0.0 (test)"); factoryErrorCode(err) != e.CodeEngineCapability {
				t.Fatalf("absent runtime admitted: %v", err)
			}
			before := plan.Builds[0].BuildDigest
			changed := stack.Catalog.Components["runtime"]
			changed.BuildCommand = []string{"sh", "changed-recipe.sh"}
			stack.Catalog.Components["runtime"] = changed
			stack, err = catalog.ApplyStack(stack.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			changedPlan, err := Compile(t.Context(), definition, environment, stack, "v0.0.0 (test)")
			if err != nil {
				t.Fatal(err)
			}
			if changedPlan.Builds[0].BuildDigest == before {
				t.Fatal("changed runtime recipe did not change consumer Build identity")
			}
			uses, err := plan.ImageUses("github")
			if err != nil {
				t.Fatal(err)
			}
			for _, use := range uses {
				if strings.Contains(use.Reference, "example.test/runner") {
					t.Fatal("prebuilt consumer runtime admitted")
				}
			}
		})
	}
}

func TestRunBuiltRuntimeSourceConsumer(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := pinnedToolFactoryInputs(t, func(cat *catalog.Catalog, def *authored.Definition) {
				delete(cat.Components, "recipe")
				consumer := cat.Components["consumer"]
				consumer.Platforms, consumer.Materials = []string{platform}, nil
				producer := consumer
				producer.OutputType, producer.ArtifactPath = "oci-image", "out/runtime.tar"
				cat.Components["runtime"] = producer
				consumer.ToolchainImage, consumer.ToolchainTool = "", "runtime"
				consumer.BuildCommand = []string{"sh", "-ec", "tar -czf out/chart.tar.gz chart"}
				cat.Components["consumer"] = consumer
				def.Outputs[0].Components, def.Outputs[0].Platform = []string{"consumer"}, platform
				def.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
			})
			environment.RunsOn, environment.UtilityPlatform = "", platform
			environment.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"}
			plan, err := Compile(t.Context(), definition, environment, stack, "v0.0.0 (test)")
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = "examples/definition.yaml", "examples/environment.yaml"
			testRuntimeBoundaries(t, plan)
			if err := admitInternalToolExecution(plan); err != nil {
				t.Fatal(err)
			}
			_, jobs, err := githubStages(plan)
			if err != nil || jobs["internal/runtime/build-runtime"] == "" || jobs["internal/runtime/build-runtime"] != jobs["rendered/build-consumer"] {
				t.Fatalf("source consumer lost original runtime owner: %v", err)
			}
			for _, node := range plan.Builds[0].Graph.Nodes {
				if node.Kind == ir.KindBuild && (node.ToolchainProducer == nil || node.Toolchain != "" || node.Network != ir.NetworkNone) {
					t.Fatalf("source runtime binding lost: %+v", node)
				}
				if node.Kind == ir.KindFetch && (node.VendorImage != "" || len(node.VendorCmd) != 0) {
					t.Fatal("source runtime selection retained a prebuilt vendoring runtime")
				}
			}
			t.Run("local owner lifetime", func(t *testing.T) {
				if runtime.GOOS != "linux" || platform != "linux/"+runtime.GOARCH {
					t.Skip("owner execution requires the native Linux host")
				}
				t.Chdir(t.TempDir())
				localEnvironment := environment.Clone()
				localEnvironment.GitHubRunners = nil
				localPlan, err := Compile(t.Context(), definition, localEnvironment, stack, "v0.0.0 (test)")
				if err != nil {
					t.Fatal(err)
				}
				var owner *LocalRunResult
				_, err = runLocal(t.Context(), localPlan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/runtime-owner"}), localRunDeps{
					prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil },
					executeNode: func(_ context.Context, _ *Plan, _ Node, options LocalRunOptions, _ map[string]string) error {
						owner = options.materialOwner
						return e.New(e.CodeBuildFailed, "stop after observing original owner")
					},
				})
				if factoryErrorCode(err) != e.CodeBuildFailed || owner == nil || !owner.diskClosed {
					t.Fatalf("internal tool Run must pass and close its original owner: owner=%v error=%v", owner, err)
				}
			})
			for _, tc := range []struct {
				name string
				edit func(*catalog.Component)
			}{
				{"network", func(c *catalog.Component) { c.BuildNetwork = "default" }},
				{"vendoring", func(c *catalog.Component) { c.VendorCommand = []string{"go", "mod", "vendor"} }},
				{"prebuilt", func(c *catalog.Component) { c.ToolchainImage = "example.test/other@sha256:" + strings.Repeat("d", 64) }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					candidate, err := catalog.ApplyStack(stack.Catalog)
					if err != nil {
						t.Fatal(err)
					}
					component := candidate.Catalog.Components["consumer"]
					tc.edit(&component)
					candidate.Catalog.Components["consumer"] = component
					if err := candidate.Catalog.Validate(); factoryErrorCode(err) != e.CodeEngineCapability {
						t.Fatalf("unsupported source runtime admitted: %v", err)
					}
				})
			}
		})
	}
}

func TestRunBuiltRuntimeGroupRetainsInterveningPackaging(t *testing.T) {
	// A source chart is packaged and inventoried before a second runtime user
	// consumes it. Contracting only the runtime users would create a job cycle.
	ordered := []Node{
		{ID: "fetch", Kind: NodeFetch, Outputs: []string{"source"}},
		{ID: "runtime", BuildTarget: "internal/runtime", Inputs: []string{"source"}, Outputs: []string{"runtime"}},
		{ID: "chart", BuildTarget: "chart", InternalTools: []string{"runtime"}, Inputs: []string{"runtime"}, Outputs: []string{"chart"}},
		{ID: "package", Inputs: []string{"chart"}, Outputs: []string{"package"}},
		{ID: "inventory", Inputs: []string{"package"}, Outputs: []string{"inventory"}},
		{ID: "unrelated", Outputs: []string{"unrelated"}},
		{ID: "bundle", BuildTarget: "bundle", InternalTools: []string{"runtime"}, Inputs: []string{"runtime", "inventory", "unrelated"}, Outputs: []string{"bundle"}},
		{ID: "terminal", Inputs: []string{"bundle"}},
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			groups, _, err := runtimeGroupClosure(ordered, map[string]string{"internal/runtime": platform, "chart": platform, "bundle": platform})
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"runtime", "chart", "package", "inventory", "bundle"} {
				if groups[id] != platform {
					t.Fatalf("operation %s left its live runtime owner", id)
				}
			}
			for _, id := range []string{"fetch", "unrelated", "terminal"} {
				if groups[id] != "" {
					t.Fatalf("independent operation %s was pulled into runtime group", id)
				}
			}
		})
	}
}

func testRuntimeComposite(t *testing.T, definition authored.Definition, environment authored.Environment, stack *catalog.Stack) {
	t.Helper()
	digest, err := definition.Digest()
	if err != nil {
		t.Fatal(err)
	}
	composite := authored.CompositeDefinition{APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind, Metadata: authored.Metadata{Name: "composite"}, Members: []authored.CompositeMember{{Name: definition.Metadata.Name, Definition: "member.json", Digest: digest}}}
	sibling := definition.Clone()
	sibling.Metadata.Name = "sibling"
	sibling.InternalTools = nil
	sibling.Outputs = []authored.DefinitionOutput{{Name: "sibling", Platform: definition.InternalTools[0].Platform, Format: authored.OutputOCI, Components: []string{"runtime"}}}
	siblingDigest, err := sibling.Digest()
	if err != nil {
		t.Fatal(err)
	}
	composite.Members = append(composite.Members, authored.CompositeMember{Name: "sibling", Definition: "sibling.json", Digest: siblingDigest})
	raw := mustCanonical(t, definition)
	siblingRaw := mustCanonical(t, sibling)
	composition, err := authored.AdmitComposite(t.Context(), "composite.json", mustCanonical(t, composite), func(_ context.Context, name string) ([]byte, error) {
		if name == "sibling.json" {
			return siblingRaw, nil
		}
		return raw, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileComposition(t.Context(), composition, "environment.json", environment, "test", func(context.Context, authored.Catalog) (*catalog.Stack, error) { return stack, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(plan.InternalTools) != 1 || len(plan.LifecycleOutputs) != 2 {
		t.Fatal("composite lost tool or added delivery output")
	}
	if owner, ok := plan.Composition.InternalToolMemberOf("runtime"); !ok || owner != definition.Metadata.Name {
		t.Fatal("missing runtime owner")
	}
	for _, tc := range []struct {
		name string
		edit func(*Plan)
		code e.Code
	}{
		{"missing attribution", func(p *Plan) { p.Composition.InternalTools = nil }, e.CodeUnverifiedRef},
		{"relabelled to listed member", func(p *Plan) { p.Composition.InternalTools[0].Member = "sibling" }, e.CodeUnverifiedRef},
		{"missing producer", func(p *Plan) {
			p.Builds = slices.DeleteFunc(p.Builds, func(b BuildPlan) bool { return b.Name == "internal/runtime" })
		}, e.CodeUnverifiedRef},
		{"missing requirement", func(p *Plan) { p.InternalTools = nil }, e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forged := *plan
			forged.Composition = plan.Composition.Clone()
			forged.Builds = slices.Clone(plan.Builds)
			tc.edit(&forged)
			assertFactoryErrorCode(t, forged.Validate(), tc.code)
		})
	}
}

func testRuntimeAlongsideARC(t *testing.T, runtimePlan *Plan) {
	for _, inRun := range []bool{false, true} {
		name := "static disk runtime"
		if inRun {
			name = "in-Run disk runtime"
		}
		t.Run(name, func(t *testing.T) { testRuntimeAlongsideDisk(t, runtimePlan, inRun) })
	}
}

func testRuntimeAlongsideDisk(t *testing.T, runtimePlan *Plan, inRun bool) {
	t.Helper()
	platform := runtimePlan.InternalTools[0].Platform
	disk := arcTestPlan(t, platform)
	if inRun {
		_, produced := internalRuntimePlanFixture(t, platform)
		image := disk.CatalogSnapshot.Components["image"]
		image.ToolchainImage, image.ToolchainImages, image.ToolchainFromRun = "", nil, true
		disk.CatalogSnapshot.Components["image"] = image
		disk.CatalogSnapshot.Components["helper"] = produced.CatalogSnapshot.Components["helper"]
		disk.Definition.InternalTools = produced.Definition.InternalTools
		disk.Definition.Outputs[0].RuntimeTools = produced.Definition.Outputs[0].RuntimeTools
		disk.Environment.ToolchainAccess.PublicRoots = uniqueSorted(append(disk.Environment.ToolchainAccess.PublicRoots, produced.Environment.ToolchainAccess.PublicRoots...))
	}
	cat := disk.CatalogSnapshot
	cat.Components = maps.Clone(cat.Components)
	maps.Copy(cat.Components, runtimePlan.CatalogSnapshot.Components)
	stack, err := catalog.ApplyStack(cat)
	if err != nil {
		t.Fatal(err)
	}
	definition := disk.Definition.Clone()
	definition.InternalTools = append(definition.InternalTools, runtimePlan.Definition.Clone().InternalTools...)
	slices.SortFunc(definition.InternalTools, func(a, b authored.InternalTool) int { return strings.Compare(a.Name, b.Name) })
	definition.Outputs = append(definition.Outputs, runtimePlan.Definition.Clone().Outputs...)
	slices.SortFunc(definition.Outputs, func(a, b authored.DefinitionOutput) int { return strings.Compare(a.Name, b.Name) })
	environment := disk.Environment.Clone()
	environment.ToolchainAccess.PublicRoots = uniqueSorted(append(environment.ToolchainAccess.PublicRoots, runtimePlan.Environment.ToolchainAccess.PublicRoots...))
	plan, err := Compile(t.Context(), definition, environment, stack, "v0.0.0 (test)")
	if err != nil {
		t.Fatal(err)
	}
	plan.DefinitionPath, plan.EnvironmentPath = "definition.yaml", "environment.yaml"
	stages, jobs, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	if inRun {
		diskJob := jobs["node-image/build-image"]
		if diskJob == "" || jobs["internal/inspector/build-helper"] != diskJob || jobs["internal/runtime/build-runtime"] == diskJob {
			t.Fatal("disk and management runtimes lost their distinct original job owners")
		}
	}
	runtimeGroups, diskGroups := 0, 0
	for _, stage := range stages {
		if stage.RuntimeGroup != "" {
			runtimeGroups++
			for _, node := range stage.Nodes {
				if node.RunsOn != githubBootstrapRunner(node.RunsOn) || node.Platform != platform {
					t.Fatal("runtime assigned to ARC or wrong platform")
				}
			}
		}
		if stage.DiskOutput != "" {
			diskGroups++
			for _, node := range stage.Nodes {
				if node.RunsOn != githubARCRunner(platform) {
					t.Fatal("disk escaped ARC")
				}
			}
		}
	}
	if runtimeGroups != 1 || diskGroups != 1 {
		t.Fatalf("runtime groups=%d disk groups=%d", runtimeGroups, diskGroups)
	}
	writeCheckedBundle(t, t.TempDir(), plan)
	_, _, err = projectExecutionStages(plan, func(node Node) (Node, error) {
		placed, err := plan.GitHubExecutionFor(node)
		if placed.ID == "internal/runtime/sbom" {
			placed.RunsOn = githubARCRunner(platform)
		}
		return placed, err
	}, true)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
}

func TestCompositeAggregateNamedInternal(t *testing.T) {
	definition, environment, stack := pinnedToolFactoryInputs(t, func(cat *catalog.Catalog, def *authored.Definition) {
		component := cat.Components["consumer"]
		component.Platforms = []string{"linux/amd64", "linux/arm64"}
		component.Materials = nil
		component.OutputType = "oci-image"
		component.ArtifactPath = "out/image.tar"
		cat.Components["consumer"] = component
		def.Outputs = []authored.DefinitionOutput{{Name: "internal", Platforms: []string{"linux/amd64", "linux/arm64"}, Format: authored.OutputOCI, Components: []string{"consumer"}}}
	})
	environment.RunsOn = ""
	digest, err := definition.Digest()
	if err != nil {
		t.Fatal(err)
	}
	composite := authored.CompositeDefinition{APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind, Metadata: authored.Metadata{Name: "composite"}, Members: []authored.CompositeMember{{Name: definition.Metadata.Name, Definition: "member.json", Digest: digest}}}
	composition, err := authored.AdmitComposite(t.Context(), "composite.json", mustCanonical(t, composite), func(context.Context, string) ([]byte, error) { return mustCanonical(t, definition), nil })
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileComposition(t.Context(), composition, "environment.json", environment, "v0.0.0 (test)", func(context.Context, authored.Catalog) (*catalog.Stack, error) { return stack, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	var builds []string
	for _, build := range plan.Builds {
		builds = append(builds, build.Name)
	}
	if !slices.Equal(builds, []string{"internal/linux/amd64", "internal/linux/arm64"}) || len(plan.InternalTools) != 0 {
		t.Fatalf("aggregate output misclassified: %v", builds)
	}
}
