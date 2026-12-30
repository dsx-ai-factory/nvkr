// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestGitHubDebianBudgetHasNoPackerDiagnosticReserve(t *testing.T) {
	d, environment, stack := debianObjectPublicationInputs(t, true)
	plan, err := Compile(t.Context(), d, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []uint64{0, 1} {
		t.Run((time.Duration(extra) * time.Second).String(), func(t *testing.T) {
			seconds := uint64((githubMaximumDiskJobTimeoutMinutes-githubDefaultStageTimeoutMinutes-githubDiskProviderOverheadMinutes-githubDiskCleanupHeadroomMinutes)*60) + extra
			stage := githubStage{ID: "package", DiskOutput: "agent"}
			for seconds > 3600 {
				stage.Nodes = append(stage.Nodes, Node{Kind: NodeBuild})
				seconds -= 3600
			}
			stage.Nodes = append(stage.Nodes, Node{Kind: NodeBuild, Requirements: &execution.Requirements{TimeoutSeconds: seconds}})
			_, minutes, err := githubDiskStageBudget(plan, stage)
			if extra != 0 {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			} else if err != nil || minutes != githubMaximumDiskJobTimeoutMinutes {
				t.Fatalf("package-only provider boundary: %d, %v", minutes, err)
			}
		})
	}
}

func TestGitHubDiskStepTimeoutRespectsProviderMaximum(t *testing.T) {
	for _, test := range []struct {
		name        string
		budget      time.Duration
		wantMinutes int
	}{
		{"short deadline rounded up with cleanup", time.Minute + time.Second, 7},
		{"exact provider maximum", 355 * time.Minute, 360},
		{"one second beyond maximum", 355*time.Minute + time.Second, 0},
		{"long native disk deadline", 17 * time.Hour, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			stage := githubStage{diskExecutionBudget: test.budget}
			if got := githubDiskStepTimeoutMinutes(stage); got != test.wantMinutes {
				t.Fatalf("step timeout %d, want %d", got, test.wantMinutes)
			}
		})
	}
}

func TestGitHubLongDiskStepKeepsHelperAndJobBudgets(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			base := githubDiskBuildPlan(t, platform, "luks2")
			environment := base.Environment.Clone()
			for index := range environment.ExecutionClasses {
				environment.ExecutionClasses[index].MaxTimeoutSeconds = 21600
			}
			cat := base.CatalogSnapshot
			component := cat.Components["image"]
			component.BuildRequirements = execution.Clone(component.BuildRequirements)
			component.BuildRequirements.TimeoutSeconds = 21600
			cat.Components["image"] = component
			stack, err := catalog.ApplyStack(cat)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), base.Definition, environment, stack, "dev (unknown)")
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = base.DefinitionPath, base.EnvironmentPath
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			stages, _, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			document := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
			found := false
			for _, stage := range stages {
				if stage.DiskOutput == "" {
					continue
				}
				found = true
				job := document.Jobs[stage.ID]
				if stage.diskExecutionBudget != 7*time.Hour || job.TimeoutMinutes != 445 {
					t.Fatalf("execution budget %s/job %d, want seven hours/445 minutes", stage.diskExecutionBudget, job.TimeoutMinutes)
				}
				executors := 0
				for index, step := range job.Steps {
					if step.ID != "run-disk" {
						continue
					}
					executors++
					if step.TimeoutMinutes != 0 {
						t.Fatalf("unsupported disk step timeout %d", step.TimeoutMinutes)
					}
					for _, timeout := range []int{360, 425} {
						job.Steps[index].TimeoutMinutes = timeout
						assertFactoryErrorCode(t, validateGitHubStageExecution(plan, stage, job.Steps), e.CodeEngineCapability)
					}
				}
				if executors != 1 {
					t.Fatalf("native disk stage has %d live executors, want one", executors)
				}
			}
			if !found {
				t.Fatal("missing native disk stage")
			}
		})
	}
}

func diskVMRequirements(seconds uint64) *execution.Requirements {
	return &execution.Requirements{
		Capabilities:   []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: execution.CapabilityRequired}},
		TimeoutSeconds: seconds,
	}
}

func TestGitHubDiskBudgetSumsProducerSeconds(t *testing.T) {
	binding := &execution.Binding{Class: execution.Class{MaxTimeoutSeconds: 21600}}
	for _, first := range []uint64{0, 1, 59, 60, 61, 3599, 3600} {
		for _, second := range []uint64{0, 1, 59, 60, 61, 3599, 3600} {
			stage := githubStage{DiskOutput: "image", Nodes: []Node{
				{Kind: NodeBuild, Requirements: diskVMRequirements(21540), ExecutionBinding: binding},
				{Kind: NodeAcquire}, {Kind: NodeVerify}, {Kind: NodeSBOM}, {Kind: NodePackage},
			}}
			want := uint64(3600 + 21540 + 3600) // completion, VM, acquisition
			for _, seconds := range []uint64{first, second} {
				node := Node{Kind: NodeBuild}
				if seconds == 0 {
					want += 3600
				} else {
					node.Requirements = &execution.Requirements{TimeoutSeconds: seconds}
					node.ExecutionBinding = binding
					want += seconds
				}
				stage.Nodes = append(stage.Nodes, node)
			}
			budget, minutes, err := githubDiskStageBudget(&Plan{}, stage)
			if err != nil || budget != time.Duration(want)*time.Second || minutes != int((want+59)/60)+25 {
				t.Fatalf("declarations %d/%d: helper %s/job %d: %v; want %ds plus 25m", first, second, budget, minutes, err, want)
			}
		}
	}
}

func TestGitHubDiskTimeoutOnly(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request execution.Requirements
	}{
		{"zero", execution.Requirements{}},
		{"over one hour", execution.Requirements{TimeoutSeconds: 3601}},
		{"overflow", execution.Requirements{TimeoutSeconds: ^uint64(0)}},
		{"resources", execution.Requirements{TimeoutSeconds: 30, Resources: &execution.ResourceRequest{CPUMillis: 1}}},
		{"host", execution.Requirements{TimeoutSeconds: 30, AllowedHostPlatforms: []execution.HostPlatform{execution.HostPlatformLinuxAMD64}}},
		{"capability", execution.Requirements{TimeoutSeconds: 30, Capabilities: []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: execution.CapabilityRequired}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name != "capability" {
				for _, binding := range []*execution.Binding{nil, {Class: execution.Class{MaxTimeoutSeconds: 21600}}} {
					_, err := githubDiskProducerTimeoutSeconds(Node{Kind: NodeBuild, Requirements: &tc.request, ExecutionBinding: binding})
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				}
			}
			plan := arcTestPlan(t, "linux/amd64")
			for i := range plan.Builds[0].ResolvedComponents {
				component := &plan.Builds[0].ResolvedComponents[i]
				if component.Name == "agent" {
					component.BuildRequirements = &tc.request
				}
			}
			err := admitGitHubRequirements(plan, "test")
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "buildRequirements.timeoutSeconds") {
				t.Fatal(err)
			}
		})
	}
}

func TestARCTimedBuildRequiresDiskOwner(t *testing.T) {
	const platform = "linux/amd64"
	for _, tc := range []string{"disk", "ordinary", "package scan", "runtime group", "foreign class", "foreign build", "wrong runner", "class ceiling", "unbound", "no ARC"} {
		t.Run(tc, func(t *testing.T) {
			// Exercise adapter admission independently of structural validation.
			plan := arcTestPlan(t, platform)
			target := "node-image"
			instruction := ir.Node{ID: "build-config", Kind: ir.KindBuild, Platform: platform, BuilderType: ir.BuilderOCIHermetic,
				Requirements: &execution.Requirements{TimeoutSeconds: 60}, ExecutionBinding: &execution.Binding{Class: plan.Environment.ExecutionClasses[0]}}
			want := "requires linux/amd64 on arc-amd64-kvm"
			switch tc {
			case "ordinary":
				target = "ordinary"
				want = "no native ARC disk job"
			case "package scan":
				target = "deb"
				want = "cannot enforce a disk timeout"
				plan.Definition.SBOMTool = "syft"
				plan.Environment.PackageInspectionProfiles = map[string]definition.PackageInspectionProfile{platform: {}}
				plan.LifecycleOutputs = append(plan.LifecycleOutputs, LifecycleOutputPlan{Name: target, Kind: PackageDebian})
				plan.Definition.Outputs = append(plan.Definition.Outputs, definition.DefinitionOutput{Name: target, Format: PackageDebian, Platform: platform})
			case "foreign class":
				instruction.ExecutionBinding.Class.HostPlatform = execution.HostPlatformLinuxARM64
			case "foreign build":
				instruction.Platform = "linux/arm64"
			case "wrong runner":
				instruction.ExecutionBinding.Class.Name = "aaa-hosted-amd64"
				instruction.ExecutionBinding.Class.RunsOn = "ubuntu-24.04"
			case "class ceiling":
				instruction.ExecutionBinding.Class.MaxTimeoutSeconds = 59
				want = "bound class limit"
			case "unbound":
				instruction.ExecutionBinding = nil
				want = "bound class limit"
			case "runtime group":
				want = "runtime group cannot enforce"
				plan.InternalTools = []InternalToolPlan{{Name: "tool", BuildTarget: "internal/tool", Format: "oci", Platform: platform}}
				instruction.ToolchainProducer = &ir.RuntimeProducer{Name: "tool"}
			}
			node := Node{ID: target + "/" + instruction.ID, BuildTarget: target, Kind: NodeBuild, IRNode: instruction.ID}
			if tc == "runtime group" {
				node.InternalTools = []string{"tool"}
			}
			if target == "node-image" {
				plan.Builds[0].Graph.Nodes = append(plan.Builds[0].Graph.Nodes, instruction)
			} else {
				plan.Builds = append(plan.Builds, BuildPlan{Name: target, Platform: platform, Graph: &ir.Graph{Nodes: []ir.Node{instruction}}})
			}
			plan.Graph.Nodes = append(plan.Graph.Nodes, node)
			if tc == "no ARC" {
				plan.Environment.GitHubARC = ""
				err := admitGitHubDiskTimedBuild(plan, node, instruction)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if !strings.Contains(err.Error(), "timeout-only native ARC build") {
					t.Fatal(err)
				}
				return
			}
			err := admitSharedExecutionRequirements(plan, "test")
			if tc == "disk" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), want) || tc == "wrong runner" && !strings.Contains(err.Error(), "aaa-hosted-amd64") {
				t.Fatal(err)
			}
		})
	}
}

func TestTimeoutOnlyRequiresNativeDiskRoute(t *testing.T) {
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	req := &execution.Requirements{TimeoutSeconds: 60}
	bindFirstTestPlanExecution(t, plan, req)
	for _, tc := range []struct {
		name  string
		admit func() error
		want  string
	}{
		{"hosted", func() error { return admitGitHubRequirements(plan, "GitHub") }, "cannot enforce execution requirements"},
		{"Tekton", func() error {
			_, err := projectTektonExecution(t.Context(), plan, plan.Environment.UtilityPlatform)
			return err
		}, "unsupported execution capability"},
		{"GitLab", func() error {
			return ValidateGitLabPlan(t.Context(), gitlabResolvedExecutionPlan(t, req, []string{"linux/amd64", "linux/arm64"}))
		}, "cannot enforce execution requirements"},
		{"GitLab disk", func() error {
			disk := gitlabDiskPlan(t, "linux/amd64", true, func(_ *definition.Environment, cat *catalog.Catalog) {
				agent := cat.Components["agent"]
				agent.Prebuilt, agent.FromSource = nil, true
				agent.Repo, agent.Commit, agent.TreeHash = "https://example.test/agent", strings.Repeat("a", 40), strings.Repeat("b", 40)
				agent.BuildCommand, agent.ArtifactPath, agent.WriteDir = []string{"build"}, "out/agent.deb", "out"
				agent.ToolchainImage, agent.BuildRequirements = cat.Components["image"].ToolchainImages["amd64"], req
				cat.Components["agent"] = agent
			})
			return ValidateGitLabPlan(t.Context(), disk)
		}, "cannot enforce execution requirements"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.admit()
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestGitHubDiskBudgetRejectsSummedBounds(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, test := range []struct {
			name, wantMessage string
			strict            bool
			profileSeconds    uint64
			materialSeconds   []uint64
		}{
			{"summed producers under individual caps", `GitHub disk stage "disk" exceeds its job duration bound`, false, 600, slices.Repeat([]uint64{3600}, 18)},
		} {
			t.Run(platform+"/"+test.name, func(t *testing.T) {
				plan := &Plan{Environment: definition.Environment{DiskEvidence: sbom.DiskBuildProvenance}}
				stage := githubStage{ID: "disk", DiskOutput: "image", Nodes: []Node{{ID: "root", Kind: NodeBuild,
					Requirements:     diskVMRequirements(21600),
					ExecutionBinding: &execution.Binding{Class: execution.Class{HostPlatform: execution.HostPlatform(platform), MaxTimeoutSeconds: 21600}}}}}
				for _, seconds := range test.materialSeconds {
					stage.Nodes = append(stage.Nodes, Node{ID: "material", Kind: NodeBuild, Requirements: &execution.Requirements{TimeoutSeconds: seconds}})
				}
				for _, node := range stage.Nodes {
					if _, err := githubDiskProducerTimeoutSeconds(node); err != nil {
						t.Fatalf("individual producer must remain under its cap: %v", err)
					}
				}
				budget, minutes, err := githubDiskStageBudget(plan, stage)
				var coded *e.Error
				if budget != 0 || minutes != 0 || !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability || coded.Msg != test.wantMessage {
					t.Fatalf("budget=%s minutes=%d error=%v; want no projection and %s %q", budget, minutes, err, e.CodeEngineCapability, test.wantMessage)
				}
			})
		}
	}
}

func TestGitHubDiskBudgetUsesClassAndLiveCompletion(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, test := range []struct {
			name        string
			change      func(*Plan, *githubStage)
			wantMinutes int
			wantCode    e.Code
		}{
			{"producer provenance", nil, 505, ""},
			// This is a scheduling projection only. The owning VM runtime
			// admission still requires a positive authored producer timeout.
			{"scheduling-only zero timeout uses class ceiling", func(_ *Plan, s *githubStage) { s.Nodes[0].Requirements.TimeoutSeconds = 0 }, 505, ""},
			{"shorter producer timeout", func(_ *Plan, s *githubStage) { s.Nodes[0].Requirements.TimeoutSeconds = 60 }, 146, ""},
			{"root exceeds class", func(_ *Plan, s *githubStage) { s.Nodes[0].Requirements.TimeoutSeconds++ }, 0, e.CodeEngineCapability},
			{"missing ceiling", func(_ *Plan, s *githubStage) { s.Nodes[0].ExecutionBinding.Class.MaxTimeoutSeconds = 0 }, 0, e.CodeEngineCapability},
			{"missing root", func(_ *Plan, s *githubStage) { s.Nodes[0].ExecutionBinding = nil }, 0, e.CodeEngineCapability},
			{"two roots", func(_ *Plan, s *githubStage) { s.Nodes = append(s.Nodes, s.Nodes[0]) }, 0, e.CodeEngineCapability},
			{"provider exact maximum", func(_ *Plan, s *githubStage) {
				s.Nodes = s.Nodes[:1]
				s.Nodes[0].Requirements.TimeoutSeconds = (githubMaximumDiskJobTimeoutMinutes - githubDefaultStageTimeoutMinutes - githubDiskProviderOverheadMinutes - githubDiskCleanupHeadroomMinutes - githubDiskDiagnosticUploadMinutes) * 60
				s.Nodes[0].ExecutionBinding.Class.MaxTimeoutSeconds = s.Nodes[0].Requirements.TimeoutSeconds
			}, 1440, ""},
			{"provider lacks cleanup headroom", func(_ *Plan, s *githubStage) {
				s.Nodes = s.Nodes[:1]
				s.Nodes[0].Requirements.TimeoutSeconds = (githubMaximumDiskJobTimeoutMinutes-githubDefaultStageTimeoutMinutes-githubDiskProviderOverheadMinutes-githubDiskCleanupHeadroomMinutes-githubDiskDiagnosticUploadMinutes)*60 + 1
				s.Nodes[0].ExecutionBinding.Class.MaxTimeoutSeconds = s.Nodes[0].Requirements.TimeoutSeconds
			}, 0, e.CodeEngineCapability},
			{"overflow", func(_ *Plan, s *githubStage) {
				s.Nodes[1].Requirements = &execution.Requirements{TimeoutSeconds: ^uint64(0)}
			}, 0, e.CodeEngineCapability},
		} {
			t.Run(platform+"/"+test.name, func(t *testing.T) {
				plan := &Plan{Environment: definition.Environment{DiskEvidence: sbom.DiskBuildProvenance}}
				stage := githubStage{ID: "disk", DiskOutput: "image", Nodes: []Node{
					{ID: "root", Kind: NodeBuild, Requirements: diskVMRequirements(21600), ExecutionBinding: &execution.Binding{Class: execution.Class{HostPlatform: execution.HostPlatform(platform), MaxTimeoutSeconds: 21600}}},
					{ID: "material", Kind: NodeAcquire},
					// These are completed live, not three additional default jobs.
					{Kind: NodeVerify}, {Kind: NodeSBOM}, {Kind: NodePackage},
				}}
				if test.change != nil {
					test.change(plan, &stage)
				}
				budget, minutes, err := githubDiskStageBudget(plan, stage)
				if test.wantCode != "" {
					assertFactoryErrorCode(t, err, test.wantCode)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if minutes != test.wantMinutes {
					t.Fatalf("job budget %d, want %d", minutes, test.wantMinutes)
				}
				if budget >= time.Duration(minutes-githubDiskCleanupHeadroomMinutes)*time.Minute {
					t.Fatal("helper deadline leaves no cleanup headroom")
				}
				boundedSteps := int((budget+time.Minute-1)/time.Minute) + githubDiskProviderOverheadMinutes + githubDiskCleanupHeadroomMinutes + githubDiskDiagnosticUploadMinutes
				if boundedSteps > minutes {
					t.Fatalf("bounded preparation/run/upload steps %d exceed job timeout %d", boundedSteps, minutes)
				}
				stage.diskExecutionBudget, stage.diskJobTimeoutMinutes = budget, minutes
				if projected, err := githubStageTimeoutMinutes(stage); err != nil || projected != minutes {
					t.Fatalf("projection %d: %v", projected, err)
				}
			})
		}
	}
}

// Keep the real VM, in-Run toolchain, scanner and staging reserves. Two
// additional packages share the sysconfig source/runtime. Development must
// also shorten the existing sysconfig allowance; zero leaves it undeclared.
func timedDiskPlan(t *testing.T, envPath string, sysconfigSeconds uint64) *Plan {
	t.Helper()
	const dPath = "inputs/definitions/nvke/disks.yaml"
	d, err := definition.LoadDefinition(t.Context(), dPath)
	if err != nil {
		t.Fatal(err)
	}
	env, err := definition.LoadEnvironment(t.Context(), envPath)
	if err != nil {
		t.Fatal(err)
	}
	const original = "nvke-node-sysconfig"
	extra := []string{"config-deb-a", "config-deb-b"}
	// One variant on each architecture is enough for the rendering check.
	d.Outputs = slices.DeleteFunc(d.Outputs, func(o definition.DefinitionOutput) bool { return !strings.Contains(o.Name, "-fde-") })
	d.InternalTools = slices.DeleteFunc(d.InternalTools, func(tool definition.InternalTool) bool { return !strings.Contains(tool.Name, "-fde-") })
	for i := range d.Outputs {
		output := &d.Outputs[i]
		output.Components = append(output.Components, extra...)
		slices.Sort(output.Components)
		for _, name := range extra {
			output.RuntimeTools[name] = output.RuntimeTools[original]
		}
	}
	plan, err := compileDocumentsWithLoader(t.Context(), dPath, d, envPath, env, "dev (unknown)",
		func(ctx context.Context, spec definition.Catalog) (*catalog.Stack, error) {
			stack, err := loadFactoryCatalogStack(ctx, dPath, spec)
			if err != nil || spec.Base != d.Outputs[0].Catalog.Base {
				return stack, err
			}
			components := stack.Catalog.Components
			base := components[original]
			base.BuildRequirements = nil
			if sysconfigSeconds != 0 {
				base.BuildRequirements = &execution.Requirements{TimeoutSeconds: sysconfigSeconds}
			}
			components[original] = base
			for i, name := range extra {
				deb := base
				deb.BuildRequirements = &execution.Requirements{TimeoutSeconds: uint64(301 + i)}
				deb.ArtifactPath = "nvkr-output/" + name + ".tar"
				components[name] = deb
				components["nvke-image-inputs"].Materials[name] = name
			}
			return catalog.ApplyStack(stack.Catalog)
		})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestGitHubDiskTwoNewTimeoutsWithoutReclaim(t *testing.T) {
	t.Chdir(nvkefixture.Root(t))
	for _, environment := range []string{"github-development", "github-nvke-disks"} {
		t.Run(environment, func(t *testing.T) {
			plan := timedDiskPlan(t, "inputs/environments/"+environment+".yaml", 0)
			if err := admitGitHubRequirements(plan, "test"); err != nil {
				t.Fatal(err)
			}
			// With boot and identity in the maintained closure, ARM64 also
			// exceeds the unstaged limit if sysconfig keeps its default hour.
			stages, _, err := githubStages(plan)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if stages != nil || !strings.Contains(err.Error(), "headroom") {
				t.Fatalf("expected job to exceed the cap: %v", err)
			}
		})
	}
}

func TestGitHubDiskTimedMaterials(t *testing.T) {
	t.Chdir(nvkefixture.Root(t))
	const envPath = "inputs/environments/github-development.yaml"
	plan := timedDiskPlan(t, envPath, 600)
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
	stages, _, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	disks := 0
	deadlines := map[string]time.Duration{
		"build-config-deb-a": 301 * time.Second, "build-config-deb-b": 302 * time.Second,
		"build-nvke-node-sysconfig": 600 * time.Second,
	}
	for _, stage := range stages {
		if stage.DiskOutput == "" {
			continue
		}
		disks++
		// The maintained AMD64 closure saves another 30m on its patched installer.
		wantHelper := 1369*time.Minute + 3*time.Second
		wantJob := 1431
		if strings.HasSuffix(stage.DiskOutput, "-amd64") {
			wantHelper -= 30 * time.Minute
			wantJob -= 30
		}
		if stage.diskExecutionBudget != wantHelper || doc.Jobs[stage.ID].TimeoutMinutes != wantJob {
			t.Fatalf("%s: helper %s/job %d", stage.ID, stage.diskExecutionBudget, doc.Jobs[stage.ID].TimeoutMinutes)
		}
		timed := 0
		err := executeGitHubDiskNodes(t.Context(), plan, stage, &LocalRunResult{}, GitHubStepOptions{}, func(ctx context.Context, node Node) error {
			want := deadlines[node.IRNode]
			if want == 0 {
				return nil
			}
			timed++
			build, instruction, err := plan.producerInstruction(node)
			if err != nil {
				t.Fatal(err)
			}
			if instruction.ProducedToolchain == nil || instruction.ExecutionBinding.Class.RunsOn != githubARCRunner(node.Platform) {
				t.Fatalf("%s lost its native runtime or class", node.ID)
			}
			deadline, ok := ctx.Deadline()
			if left := time.Until(deadline); !ok || left > want || left < want-time.Second {
				t.Fatalf("%s deadline %s, want %s", node.ID, left, want)
			}
			launch, _, err := producerLaunch(ctx, plan, node, build.Graph, instruction)
			if err != nil || launch.Requirements != nil || launch.ExecutionBinding != nil || launch.ProducedToolchain == nil {
				t.Fatalf("%s invalid launch projection: %v", node.ID, err)
			}
			if err := launch.Validate(); err != nil {
				t.Fatal(err)
			}
			_, _, err = producerLaunch(context.WithoutCancel(ctx), plan, node, build.Graph, instruction)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			late, cancel := context.WithTimeout(t.Context(), want+time.Minute)
			defer cancel()
			_, _, err = producerLaunch(late, plan, node, build.Graph, instruction)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			return nil
		}, func(context.Context) error { return nil })
		if err != nil || timed != 3 {
			t.Fatalf("%s: %d timed producers: %v", stage.ID, timed, err)
		}
	}
	if disks != 2 {
		t.Fatalf("got %d disks, want one per architecture", disks)
	}
	// AMD64 is one second past the staged ceiling; ARM64 is already over it.
	over := timedDiskPlan(t, envPath, 2998)
	partial, err := RenderGitHub(t.Context(), over)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if partial != nil || !strings.Contains(err.Error(), "headroom") {
		t.Fatalf("expected rejection at 1440m1s, got %v", err)
	}
}

// Exercise the maintained compiler and scheduler at the development provider
// boundary, including both maintained composites. Every declared material keeps
// its native class and the full provider, staging and cleanup reserves.
func TestMaintainedNVKEDiskDeadlinesPreserveReserves(t *testing.T) {
	repo := nvkefixture.Root(t)
	nvkefixture.RebindNightly(t, repo)
	t.Chdir(repo)
	for _, tc := range []struct {
		name, definition, environment string
		disks, reserves               int
	}{
		{"disks", "disks.yaml", "github-development", 4, 61},
		{"disks-ubuntu24", "disks-ubuntu24.yaml", "github-development", 4, 61},
		{"development", "nvke.composite.yaml", "github-development", 8, 61},
		{"release", "nvke-release.composite.yaml", "github-nvke", 8, 25},
		{"nightly", "nvke-release.composite.yaml", "github-nvke-nightly", 8, 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			definitionPath := "inputs/definitions/nvke/" + tc.definition
			environmentPath := "inputs/environments/" + tc.environment + ".yaml"
			plan, err := CompileAuthoredFiles(t.Context(), repo, definitionPath, environmentPath, "dev (unknown)")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := RenderGitHub(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
			stages, jobs, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			disks := 0
			for _, stage := range stages {
				if stage.DiskOutput == "" {
					continue
				}
				disks++
				wantHelper, wantDeclarations := 1379, 4
				if strings.HasSuffix(stage.DiskOutput, "-amd64") {
					wantHelper, wantDeclarations = 1349, 5
				}
				if stage.diskExecutionBudget != time.Duration(wantHelper)*time.Minute || stage.diskJobTimeoutMinutes != wantHelper+tc.reserves {
					t.Fatalf("%s: helper %s/job %d; want %dm/%dm", stage.ID, stage.diskExecutionBudget, stage.diskJobTimeoutMinutes, wantHelper, wantHelper+tc.reserves)
				}
				t.Logf("%s: helper=%dm job=%dm", stage.DiskOutput, wantHelper, stage.diskJobTimeoutMinutes)
				sysconfig, boot, root, declarations := -1, -1, -1, 0
				for i, node := range stage.Nodes {
					if node.ExecutionBinding != nil && execution.RequiresKVM(node.Requirements) {
						root = i
						if node.Requirements.TimeoutSeconds != 21540 || node.ExecutionBinding.Class.MaxTimeoutSeconds != 21600 {
							t.Fatalf("%s changed producer deadline or class ceiling", node.ID)
						}
					}
					switch node.IRNode {
					case "build-nvke-node-boot", "build-nvke-node-identity", "build-nvke-node-sysconfig", "build-nvke-image-inputs", "build-nvke-patched-installer-iso-amd64":
						declarations++
						seconds, err := githubDiskProducerTimeoutSeconds(node)
						if err != nil || seconds != 1800 || !producerTimeoutOnly(node.Requirements) || node.ExecutionBinding == nil ||
							string(node.ExecutionBinding.Class.HostPlatform) != node.Platform || node.ExecutionBinding.Class.RunsOn != githubARCRunner(node.Platform) {
							t.Fatalf("%s lost its 1800-second declaration or platform-matched ARC class: %+v, %v", node.ID, node, err)
						}
					}
					if node.IRNode == "build-nvke-node-sysconfig" {
						sysconfig = i
					}
					if node.IRNode == "build-nvke-node-boot" {
						boot = i
					}
				}
				if sysconfig < 0 || boot < 0 || root < 0 || declarations != wantDeclarations {
					t.Fatalf("%s lacks sysconfig, boot or VM root", stage.ID)
				}
				// No source coalescing or new cross-job runtime receipt is introduced.
				for _, node := range plan.Graph.Nodes {
					if node.BuildTarget != stage.DiskOutput || node.Kind != NodeBuild || node.IRNode != "build-nvke-node-sysconfig" {
						continue
					}
					_, instruction, err := plan.producerInstruction(node)
					if err != nil {
						t.Fatal(err)
					}
					if instruction.ProducedToolchain == nil || instruction.SourceCommit == "" {
						t.Fatal("sysconfig lost its original runtime or pinned source")
					}
					for _, source := range plan.Graph.Nodes {
						if source.BuildTarget != node.BuildTarget || source.Kind != NodeFetch {
							continue
						}
						_, fetch, err := plan.producerInstruction(source)
						if err != nil {
							t.Fatal(err)
						}
						if fetch.Commit == instruction.SourceCommit && fetch.Dest == instruction.SourceDest && jobs[source.ID] == stage.ID {
							t.Fatal("unvendored sysconfig fetch entered the disk stage")
						}
					}
				}
				// Probe the development boundary as a budget-only projection;
				// release and nightly omit the 36m destination-staging reserve.
				development := *plan
				development.Environment = plan.Environment.Clone()
				development.Environment.GitHubDevelopment = true
				boundary := stage
				boundary.Nodes = append([]Node(nil), stage.Nodes...)
				boundary.Nodes[sysconfig].Requirements = execution.Clone(stage.Nodes[sysconfig].Requirements)
				boundary.Nodes[sysconfig].Requirements.TimeoutSeconds += uint64((1440 - wantHelper - 61) * 60)
				_, minutes, err := githubDiskStageBudget(&development, boundary)
				if err != nil || minutes != 1440 {
					t.Fatalf("exact staged boundary: job %d: %v", minutes, err)
				}
				boundary.Nodes[boot].Requirements = execution.Clone(stage.Nodes[boot].Requirements)
				boundary.Nodes[boot].Requirements.TimeoutSeconds++
				_, _, err = githubDiskStageBudget(&development, boundary)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if err == nil || !strings.Contains(err.Error(), "has no provider/cleanup headroom") {
					t.Fatalf("expected provider/cleanup headroom rejection, got %v", err)
				}
				production := *plan
				production.Environment = plan.Environment.Clone()
				production.Environment.GitHubDevelopment = false
				budget, minutes, err := githubDiskStageBudget(&production, stage)
				if err != nil || budget != time.Duration(wantHelper)*time.Minute || minutes != wantHelper+25 {
					t.Fatalf("production helper %s/job %d: %v", budget, minutes, err)
				}
			}
			if disks != tc.disks {
				t.Fatalf("got %d native disk stages, want %d", disks, tc.disks)
			}
		})
	}
}
