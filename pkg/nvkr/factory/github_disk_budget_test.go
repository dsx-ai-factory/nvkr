// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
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
			stage := githubStage{ID: "package", DiskOutput: "agent", Nodes: []Node{{Kind: NodeBuild, Requirements: &execution.Requirements{TimeoutSeconds: seconds}}}}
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

func TestGitHubDiskBudgetRejectsSummedBounds(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, test := range []struct {
			name, wantMessage string
			strict            bool
			profileSeconds    uint64
			materialSeconds   []uint64
		}{
			{"summed producers under individual caps", `GitHub disk stage "disk" exceeds its job duration bound`, false, 600, []uint64{21600, 21600, 21600}},
		} {
			t.Run(platform+"/"+test.name, func(t *testing.T) {
				plan := &Plan{Environment: definition.Environment{DiskEvidence: sbom.DiskBuildProvenance}}
				stage := githubStage{ID: "disk", DiskOutput: "image", Nodes: []Node{{ID: "root", Kind: NodeBuild,
					Requirements:     &execution.Requirements{TimeoutSeconds: 21600},
					ExecutionBinding: &execution.Binding{Class: execution.Class{HostPlatform: execution.HostPlatform(platform), MaxTimeoutSeconds: 21600}}}}}
				for _, seconds := range test.materialSeconds {
					stage.Nodes = append(stage.Nodes, Node{ID: "material", Kind: NodeAcquire, Requirements: &execution.Requirements{TimeoutSeconds: seconds}})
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
					{ID: "root", Kind: NodeBuild, Requirements: &execution.Requirements{TimeoutSeconds: 21600}, ExecutionBinding: &execution.Binding{Class: execution.Class{HostPlatform: execution.HostPlatform(platform), MaxTimeoutSeconds: 21600}}},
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

// Exercise the maintained compiler and scheduler at the development provider
// boundary. Restoring the former VM deadline must fail, not consume a reserve.
func TestMaintainedNVKEDiskDeadlinesPreserveReserves(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	for _, family := range []string{"disks", "disks-ubuntu24"} {
		t.Run(family, func(t *testing.T) {
			definitionPath := "inputs/definitions/nvke/" + family + ".yaml"
			environmentPath := "inputs/environments/github-development.yaml"
			d, err := definition.LoadDefinition(t.Context(), definitionPath)
			if err != nil {
				t.Fatal(err)
			}
			env, err := definition.LoadEnvironment(t.Context(), environmentPath)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := CompileDocuments(t.Context(), definitionPath, d, environmentPath, env, "dev (unknown)")
			if err != nil {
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
				if stage.diskExecutionBudget != 1379*time.Minute || stage.diskJobTimeoutMinutes != 1440 {
					t.Fatalf("%s: helper %s/job %d; want 1379m/1440m", stage.ID, stage.diskExecutionBudget, stage.diskJobTimeoutMinutes)
				}
				sysconfig, root := false, -1
				for i, node := range stage.Nodes {
					if node.ExecutionBinding != nil {
						root = i
						if node.Requirements.TimeoutSeconds != 21540 || node.ExecutionBinding.Class.MaxTimeoutSeconds != 21600 {
							t.Fatalf("%s changed producer deadline or class ceiling", node.ID)
						}
					}
					if node.IRNode == "build-nvke-node-sysconfig" {
						sysconfig = true
						seconds, err := githubDiskProducerTimeoutSeconds(node)
						if err != nil || seconds != 3600 {
							t.Fatalf("sysconfig allowance: %d, %v", seconds, err)
						}
					}
				}
				if !sysconfig || root < 0 {
					t.Fatalf("%s lacks sysconfig or VM root", stage.ID)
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
						if fetch.Commit == instruction.SourceCommit && jobs[source.ID] == stage.ID {
							t.Fatal("unvendored sysconfig fetch entered the disk stage")
						}
					}
				}
				// Copy the mutable timeout so this probe cannot alter the admitted Plan.
				previous := stage
				previous.Nodes = append([]Node(nil), stage.Nodes...)
				previous.Nodes[root].Requirements = execution.Clone(stage.Nodes[root].Requirements)
				previous.Nodes[root].Requirements.TimeoutSeconds = 21600
				_, _, err = githubDiskStageBudget(plan, previous)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				// One additional second beyond the new whole-minute boundary still fails.
				previous.Nodes[root].Requirements.TimeoutSeconds = 21541
				_, _, err = githubDiskStageBudget(plan, previous)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				production := *plan
				production.Environment = plan.Environment.Clone()
				production.Environment.GitHubDevelopment = false
				budget, minutes, err := githubDiskStageBudget(&production, stage)
				if err != nil || budget != 1379*time.Minute || minutes != 1404 {
					t.Fatalf("production helper %s/job %d: %v", budget, minutes, err)
				}
			}
			if disks != 4 {
				t.Fatalf("got %d native disk stages, want four", disks)
			}
		})
	}
}
