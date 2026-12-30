// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	yamlv3 "go.yaml.in/yaml/v3"
)

func runtimeInventoryInputs(t *testing.T, platform string) (authored.Definition, authored.Environment, *catalog.Stack) {
	t.Helper()
	definition, environment, stack := inventoryProducerInputs(t, platform)
	_, _, tools := pinnedToolFactoryInputs(t, nil)
	producer := tools.Catalog.Components["consumer"]
	producer.Platforms, producer.Materials = []string{platform}, nil
	producer.OutputType, producer.ArtifactPath = "oci-image", "out/runtime.tar"
	stack.Catalog.Components["runtime"] = producer
	recipe := tools.Catalog.Components["recipe"]
	recipe.Platforms = []string{platform}
	pin := *recipe.ToolExecutable
	pin.Platform = platform
	recipe.ToolExecutable = &pin
	recipe.ToolchainImage, recipe.ToolchainTool = "", "runtime"
	recipe.Materials = map[string]string{"inventory": "inventory"}
	recipe.ToolArgs = []string{"recipe", "--data", `{{.Material "inventory"}}`, "--output", "{{.Output}}/recipe.yaml"}
	stack.Catalog.Components["recipe"] = recipe
	bundle := recipe
	bundle.OutputType, bundle.ArtifactPath = "oci-layout", ""
	bundle.Materials = map[string]string{"recipe.yaml": "recipe"}
	bundle.ToolArgs = []string{"bundle", "--recipe", `{{.Material "recipe.yaml"}}`, "--deployer", "flux", "--output", "oci-layout:{{.Output}}"}
	stack.Catalog.Components["consumer"] = bundle
	definition.Outputs[1].Components = []string{"consumer", "inventory", "recipe"}
	definition.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
	environment.RunsOn = ""
	environment.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"}
	environment.ToolchainAccess.PublicRoots = uniqueSorted(append(environment.ToolchainAccess.PublicRoots, "example.test/consumer"))
	stack, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	return definition, environment, stack
}

func TestRunBuiltRuntimeInventoryConsumer(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := runtimeInventoryInputs(t, platform)
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			recipeNode := planNode(plan, "inventory/build-recipe")
			for _, input := range []string{"package/chart", "result/chart/containerd", "artifact/inventory/inventory", "result/inventory/inventory"} {
				if !containsString(recipeNode.Inputs, input) {
					t.Fatalf("recipe lacks authenticated input %s", input)
				}
			}
			_, jobs, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			owner := jobs["internal/runtime/build-runtime"]
			if owner == "" || jobs["inventory/build-recipe"] != owner || jobs["inventory/build-consumer"] != owner {
				t.Fatal("inventory consumers lost the original runtime owner")
			}
			definition.InternalTools = nil
			_, err = Compile(t.Context(), definition, environment, stack, "test")
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}

// The management recipe consumes the packaged chart, while a second provider
// chart uses an independent runtime. Only the recipe and bundle share a receipt.
func TestRunBuiltRuntimeInventoryShards(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := runtimeInventoryInputs(t, platform)
			environment.UtilityPlatform = platform
			cosign := stack.Catalog.Tools["cosign"]
			cosign.Platform = platform
			stack.Catalog.Tools["cosign"] = cosign
			definition.Outputs = append(definition.Outputs, authored.DefinitionOutput{Name: "provider", Format: authored.OutputHelm})
			for i := range definition.Outputs {
				output := &definition.Outputs[i]
				if output.Format != authored.OutputHelm {
					continue
				}
				name := output.Name + "-runtime"
				stack.Catalog.Components[name] = stack.Catalog.Components["runtime"]
				definition.InternalTools = append(definition.InternalTools, authored.InternalTool{
					Name: name, Platform: platform, Format: authored.OutputOCI, Components: []string{name}, Result: name,
				})
				chart := stack.Catalog.Components["runtime"]
				chart.OutputType, chart.ArtifactPath = "tarball", "out/chart.tar.gz"
				chart.ToolchainImage, chart.ToolchainTool = "", name
				stack.Catalog.Components[output.Name] = chart
				output.Platform, output.Components = platform, []string{output.Name}
			}
			slices.SortFunc(definition.InternalTools, func(a, b authored.InternalTool) int { return strings.Compare(a.Name, b.Name) })
			stack, err := catalog.ApplyStack(stack.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, environment, stack, "v0.0.0 (test)")
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = "examples/definition.yaml", "examples/environment.yaml"
			targets, err := runtimeGroupTargets(plan)
			if err != nil {
				t.Fatal(err)
			}
			closure, _, err := runtimeGroupClosure(topologicalFactoryNodes(plan.Graph), targets)
			if err != nil || len(closure) != 17 {
				t.Fatalf("platform closure = %d operations, want 17: %v", len(closure), err)
			}
			stages, jobs, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			shards := map[string]bool{}
			for _, stage := range stages {
				if stage.RuntimeGroup == "" {
					continue
				}
				minutes, err := githubStageTimeoutMinutes(stage)
				if err != nil || minutes != 360 || len(stage.Nodes) > 16 || stage.RuntimeGroup != platform {
					t.Fatalf("%s: %s, %d nodes, %d minutes: %v", stage.ID, stage.RuntimeGroup, len(stage.Nodes), minutes, err)
				}
				shards[stage.ID] = true
			}
			if len(shards) != 3 {
				t.Fatalf("want three independent runtime owners, got %v", shards)
			}
			for _, tool := range plan.InternalTools {
				owner := jobs["internal/"+tool.Name+"/build-"+tool.Component]
				if !shards[owner] {
					t.Fatalf("%s has no native runtime job", tool.Name)
				}
				for _, node := range plan.Graph.Nodes {
					if node.Kind != NodeFetch && (node.BuildTarget == tool.BuildTarget || containsString(node.InternalTools, tool.Name)) && jobs[node.ID] != owner {
						t.Fatalf("%s escaped runtime owner %s", node.ID, owner)
					}
				}
			}
			const chart = "package/chart"
			packageJob, inventoryJob, recipeJob := jobs[chart], jobs["inventory/build-inventory"], jobs["inventory/build-recipe"]
			if packageJob == "" || inventoryJob == "" || shards[packageJob] || shards[inventoryJob] || !shards[recipeJob] {
				t.Fatalf("want ordinary package and inventory jobs and a runtime recipe job, got %q, %q, %q", packageJob, inventoryJob, recipeJob)
			}
			if !slices.Contains(planNode(plan, "inventory/build-recipe").Inputs, chart) {
				t.Fatal("recipe lost its chart package input")
			}
			recipeStage, ok := byNodeForJob(stages, recipeJob)
			if !ok {
				t.Fatalf("missing recipe stage %q", recipeJob)
			}
			_, artifacts := planIndex(plan)
			inputs, err := recipeStage.carrierInputs(plan, artifacts, jobs)
			if err != nil || !slices.Contains(inputs, chart) {
				t.Fatalf("recipe restore inputs %v lack %q: %v", inputs, chart, err)
			}
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
			rendered := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
			recipe := rendered.Jobs[recipeJob]
			if !slices.Contains(recipe.Needs, packageJob) || !slices.Contains(recipe.Needs, inventoryJob) {
				t.Fatalf("recipe job needs %v, want both %q and %q", recipe.Needs, packageJob, inventoryJob)
			}
			carrier := githubArtifactName(chart)
			if !testActionRefs(t, plan).stepUploads(rendered.Jobs[packageJob].Steps, carrier, carrierPath(chart)) {
				t.Fatalf("package job %q lacks upload of %q", packageJob, carrier)
			}
			restoreCommand := githubRunnerCommand(plan, "restore-inputs", "stage", recipeJob)
			restore := slices.IndexFunc(recipe.Steps, func(step githubStep) bool {
				return hasExactGitHubRun([]githubStep{step}, restoreCommand)
			})
			if restore < 0 {
				t.Fatalf("recipe job %q lacks its input restore step", recipeJob)
			}
			if !stepDownloadsArtifact(plan, recipe.Steps[:restore], carrier) {
				t.Fatalf("recipe job %q must download %q before restoring inputs", recipeJob, carrier)
			}
			for id := range shards {
				job := rendered.Jobs[id]
				if job.TimeoutMinutes != 360 || job.RunsOn != environment.GitHubRunners[platform] {
					t.Fatalf("%s: runner %s, timeout %d", id, job.RunsOn, job.TimeoutMinutes)
				}
				executorCommand := githubRunnerCommand(plan, "run-runtime", "stage", id)
				count := 0
				for i, step := range job.Steps {
					if command := strings.TrimSpace(step.Run); command != executorCommand {
						for other := range shards {
							if other != id && command == githubRunnerCommand(plan, "run-runtime", "stage", other) {
								t.Fatalf("%s: invokes runtime executor for shard %s", id, other)
							}
						}
						if step.ID == "run-runtime" {
							t.Fatalf("%s: run-runtime step has the wrong command", id)
						}
						continue
					}
					count++
					if id == recipeJob && i <= restore {
						t.Fatalf("recipe job %q must restore inputs before running the runtime executor", id)
					}
					if step.ID != "run-runtime" || step.TimeoutMinutes != 360 {
						t.Fatalf("%s: runtime executor has ID %q and timeout %d", id, step.ID, step.TimeoutMinutes)
					}
				}
				if count != 1 {
					t.Fatalf("%s has %d executors", id, count)
				}
			}
			t.Run("reject ID-less executor for another shard", func(t *testing.T) {
				ids := sortedKeys(shards)
				changed := mutateGitHubBundleYAML(t, bundle, bundle.WorkflowPath, func(root *yamlv3.Node) {
					steps := githubTestYAMLField(t, root, "jobs", ids[0], "steps")
					command := githubRunnerCommand(plan, "run-runtime", "stage", ids[1])
					steps.Content = append(steps.Content, githubYAMLMap("run", githubYAMLString(command)))
				})
				assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), plan, changed), e.CodeEngineCapability)
			})
		})
	}
}
