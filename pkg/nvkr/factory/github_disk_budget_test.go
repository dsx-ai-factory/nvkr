// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestGitHubDiskTimeoutSecondsRoundingAndMembership(t *testing.T) {
	for _, staged := range []bool{false, true} {
		for _, tc := range []struct {
			name       string
			seconds    []uint64
			root       uint64
			wantBudget time.Duration
			wantCode   e.Code
		}{
			{"sum before rounding", []uint64{1, 59}, 21540, 540 * time.Minute, ""},
			{"exact limit", []uint64{1, 59}, 0, 0, ""},
			{"one second over", []uint64{1, 60}, 0, 0, e.CodeEngineCapability},
		} {
			t.Run(fmt.Sprintf("%s/staged=%v", tc.name, staged), func(t *testing.T) {
				p := &Plan{Environment: definition.Environment{GitHubARC: "native-kvm-v1", GitHubDevelopment: staged,
					Publication: &definition.Publication{Mode: "per-output-v1"}},
					LifecycleOutputs: []LifecycleOutputPlan{{Name: "image", Kind: PackageDiskImage}},
					InternalTools:    []InternalToolPlan{{BuildTarget: "internal/runtime"}}}
				headroom := 25
				if staged {
					headroom = 61
				}
				root := tc.root
				if root == 0 {
					// Reserve, internal runtime build and SBOM, and 60 material seconds.
					root = uint64((1440-headroom-3*60)*60 - 60)
				}
				s := githubStage{ID: "disk", DiskOutput: "image", Nodes: []Node{
					{ID: "root", Kind: NodeBuild, Requirements: &execution.Requirements{TimeoutSeconds: root}, ExecutionBinding: &execution.Binding{Class: execution.Class{MaxTimeoutSeconds: root}}},
					{ID: "runtime", Kind: NodeBuild, BuildTarget: "internal/runtime"},
					{ID: "runtime/sbom", Kind: NodeSBOM, BuildTarget: "internal/runtime"},
					{Kind: NodeFetch}, {Kind: NodeSBOM}, {Kind: NodePackage},
				}}
				for _, seconds := range tc.seconds {
					s.Nodes = append(s.Nodes, Node{Kind: NodeAcquire, Requirements: &execution.Requirements{TimeoutSeconds: seconds}})
				}
				budget, minutes, err := githubDiskStageBudget(p, s)
				if tc.wantCode != "" {
					assertFactoryErrorCode(t, err, tc.wantCode)
					return
				}
				want := tc.wantBudget
				if want == 0 {
					want = time.Duration(1440-headroom) * time.Minute
				}
				if err != nil || budget != want || minutes != int(want/time.Minute)+headroom {
					t.Fatalf("budget=%s, minutes=%d, want=%s+%dm: %v", budget, minutes, want, headroom, err)
				}
			})
		}
	}
}

// Use this branch's complete closure, including boot and identity, and the real
// disk-group membership predicate. No catalog declarations are changed on disk.
func TestPR761DiskTimeoutFit(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	const dp = "inputs/definitions/nvke/disks.yaml"
	const ep = "inputs/environments/github-development.yaml"
	d, err := definition.LoadDefinition(t.Context(), dp)
	if err != nil {
		t.Fatal(err)
	}
	env, err := definition.LoadEnvironment(t.Context(), ep)
	if err != nil {
		t.Fatal(err)
	}
	p, err := CompileDocuments(t.Context(), dp, d, ep, env, "dev (unknown)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RenderGitHub(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	base := githubStage{ID: "nvkr-disk-nvke-node-fde-amd64", DiskOutput: "nvke-node-fde-amd64"}
	for _, raw := range p.Graph.Nodes {
		node, err := p.GitHubExecutionFor(raw)
		if err != nil {
			t.Fatal(err)
		}
		if githubDiskOutput(p, node) == base.DiskOutput {
			base.Nodes = append(base.Nodes, node)
		}
	}
	producers, internalSBOM, declared := 0, 0, 0
	total := uint64(githubDefaultStageTimeoutMinutes * 60)
	for _, n := range base.Nodes {
		if n.Kind == NodeBuild || n.Kind == NodeAcquire {
			producers++
			seconds, err := githubDiskProducerTimeoutSeconds(n)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("branch member %s (%s): %ds", n.ID, n.Kind, seconds)
			switch n.IRNode {
			case "build-nvke-node-boot", "build-nvke-node-identity", "build-nvke-node-sysconfig", "build-nvke-image-inputs", "build-nvke-patched-installer-iso-amd64":
				declared++
				if seconds != 1800 || !execution.TimeoutOnly(n.Requirements) || n.ExecutionBinding != nil {
					t.Fatalf("%s lost its timeout-only 1800-second declaration", n.ID)
				}
			}
			total += seconds
		}
		if _, internal := p.internalToolForTarget(n.BuildTarget); internal && n.Kind == NodeSBOM {
			internalSBOM++
			seconds, err := githubDiskProducerTimeoutSeconds(n)
			if err != nil {
				t.Fatal(err)
			}
			total += seconds
		}
	}
	if producers != 18 || internalSBOM != 1 || declared != 5 || total != 1349*60 || !stagedDiskRoute(p, outputPublicationRoute(base.DiskOutput)) {
		t.Fatalf("branch membership changed: producers=%d, internal SBOM=%d, declarations=%d, execution=%ds", producers, internalSBOM, declared, total)
	}
	for _, tc := range []struct {
		name        string
		staged      bool
		boot, id    uint64
		maintained  bool
		wantBudget  time.Duration
		wantMinutes int
	}{
		{"defaults", true, 0, 0, false, 0, 0},
		{"one declaration", false, 600, 0, false, 0, 0},
		{"two declarations without staging", false, 600, 600, false, 1399 * time.Minute, 1424},
		{"two declarations with staging", true, 600, 600, false, 0, 0},
		{"maintained staged", true, 0, 0, true, 1349 * time.Minute, 1410},
		{"maintained unstaged", false, 0, 0, true, 1349 * time.Minute, 1374},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := *p
			candidate.Environment = p.Environment.Clone()
			candidate.Environment.GitHubDevelopment = tc.staged
			s := base
			s.Nodes = append([]Node(nil), base.Nodes...)
			if !tc.maintained {
				for i := range s.Nodes {
					switch s.Nodes[i].IRNode {
					case "build-nvke-node-boot", "build-nvke-node-identity", "build-nvke-node-sysconfig", "build-nvke-image-inputs", "build-nvke-patched-installer-iso-amd64":
						s.Nodes[i].Requirements = nil
					}
					seconds := map[string]uint64{"build-nvke-node-boot": tc.boot, "build-nvke-node-identity": tc.id}[s.Nodes[i].IRNode]
					if seconds != 0 {
						s.Nodes[i].Requirements = &execution.Requirements{TimeoutSeconds: seconds}
					}
				}
			}
			budget, minutes, err := githubDiskStageBudget(&candidate, s)
			if tc.wantMinutes == 0 {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				t.Logf("rejected: %v", err)
			} else if err != nil || budget != tc.wantBudget || minutes != tc.wantMinutes {
				t.Fatalf("execution=%s, job=%d: %v", budget, minutes, err)
			}
		})
	}
}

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
// boundary. Exhausting its remaining slack must preserve every reserve.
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
				wantHelper := 1379
				if strings.HasSuffix(stage.DiskOutput, "-amd64") {
					wantHelper = 1349
				}
				if stage.diskExecutionBudget != time.Duration(wantHelper)*time.Minute || stage.diskJobTimeoutMinutes != wantHelper+61 {
					t.Fatalf("%s: helper %s/job %d; want %dm/%dm", stage.ID, stage.diskExecutionBudget, stage.diskJobTimeoutMinutes, wantHelper, wantHelper+61)
				}
				sysconfig, root := -1, -1
				for i, node := range stage.Nodes {
					if node.ExecutionBinding != nil {
						root = i
						if node.Requirements.TimeoutSeconds != 21540 || node.ExecutionBinding.Class.MaxTimeoutSeconds != 21600 {
							t.Fatalf("%s changed producer deadline or class ceiling", node.ID)
						}
					}
					if node.IRNode == "build-nvke-node-sysconfig" {
						sysconfig = i
						seconds, err := githubDiskProducerTimeoutSeconds(node)
						if err != nil || seconds != 1800 {
							t.Fatalf("sysconfig allowance: %d, %v", seconds, err)
						}
					}
				}
				if sysconfig < 0 || root < 0 {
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
						if fetch.Commit == instruction.SourceCommit && fetch.Dest == instruction.SourceDest && jobs[source.ID] == stage.ID {
							t.Fatal("unvendored sysconfig fetch entered the disk stage")
						}
					}
				}
				// Probe the scheduler's exact boundary without changing the VM deadline
				// or class ceiling. The AMD64 declarations leave 30 minutes of slack.
				boundary := stage
				boundary.Nodes = append([]Node(nil), stage.Nodes...)
				boundary.Nodes[sysconfig].Requirements = execution.Clone(stage.Nodes[sysconfig].Requirements)
				boundary.Nodes[sysconfig].Requirements.TimeoutSeconds += uint64((1440 - wantHelper - 61) * 60)
				_, minutes, err := githubDiskStageBudget(plan, boundary)
				if err != nil || minutes != 1440 {
					t.Fatalf("exact staged boundary: job %d: %v", minutes, err)
				}
				boundary.Nodes[sysconfig].Requirements.TimeoutSeconds++
				_, _, err = githubDiskStageBudget(plan, boundary)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				production := *plan
				production.Environment = plan.Environment.Clone()
				production.Environment.GitHubDevelopment = false
				budget, minutes, err := githubDiskStageBudget(&production, stage)
				if err != nil || budget != time.Duration(wantHelper)*time.Minute || minutes != wantHelper+25 {
					t.Fatalf("production helper %s/job %d: %v", budget, minutes, err)
				}
			}
			if disks != 4 {
				t.Fatalf("got %d native disk stages, want four", disks)
			}
		})
	}
}
