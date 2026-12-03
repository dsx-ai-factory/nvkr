// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"runtime"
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
			groups, err := runtimeGroupClosure(ordered, map[string]string{"internal/runtime": platform, "chart": platform, "bundle": platform})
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
