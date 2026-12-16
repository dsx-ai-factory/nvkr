// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"
	"strconv"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// A stage is a scheduling choice, not a new graph or authority record. GitHub
// contracts operations that share one authority class, runner and subject
// (github_stage_authority.go). Tekton keeps the v1 grouping: offline consumers
// may stay with their sole producer, and other ordinary grouping follows one
// target's observation-to-SBOM edge. Neither uses global adjacency. A disk's
// operations share its live owner. Validate the complete contracted graph.
type githubStage struct {
	RuntimeGroup                    string
	DiskOutput                      string
	ID                              string
	Name                            string
	Nodes                           []Node
	diskExecutionBudget             time.Duration
	diskJobTimeoutMinutes           int
	objectPublicationTimeoutMinutes int
}

const (
	githubMaximumDiskJobTimeoutMinutes = 1440
	githubMaximumStepTimeoutMinutes    = 360
	githubDiskProviderOverheadMinutes  = githubSupportJobTimeoutMinutes
	githubDiskCleanupHeadroomMinutes   = 5
	githubDiskDiagnosticUploadMinutes  = 5
	// One provider job runs at most sixteen serial operations.
	githubMaximumStageNodes = 16
)

// GitHub limits an explicitly configured step timeout to six hours even on
// self-hosted runners. Longer disk work retains its full helper-owned deadline
// and enclosing job bound without emitting an unsupported step timeout.
func githubDiskStepTimeoutMinutes(stage githubStage) int {
	minutes := int((stage.diskExecutionBudget+time.Minute-1)/time.Minute) + githubDiskCleanupHeadroomMinutes
	if minutes > githubMaximumStepTimeoutMinutes {
		return 0
	}
	return minutes
}

// githubStageTimeoutMinutes projects the producer-owned per-node timeout into
// GitHub's whole-minute job limit. An ordinary job reserves each serial node's declared
// budget, or the bounded 60-minute adapter default, so co-location cannot
// shorten any operation's time.
func githubStageTimeoutMinutes(stage githubStage) (int, error) {
	// Runtime groups share the hosted six-hour ceiling. Each operation also
	// retains its own deadline; the shared bound includes all consumer uses.
	if stage.RuntimeGroup != "" {
		if len(stage.Nodes) > githubMaximumStageNodes {
			return 0, e.New(e.CodeEngineCapability, "runtime job %q on %q has %d operations, exceeding the hosted operation limit %d",
				stage.ID, stage.RuntimeGroup, len(stage.Nodes), githubMaximumStageNodes)
		}
		return githubMaximumJobTimeoutMinutes, nil
	}

	if stage.objectPublicationTimeoutMinutes > 0 {
		return stage.objectPublicationTimeoutMinutes, nil
	}
	if stage.DiskOutput != "" {
		if stage.diskExecutionBudget <= 0 || stage.diskJobTimeoutMinutes <= 0 {
			return 0, e.New(e.CodeEngineCapability, "GitHub disk stage %q has no derived execution budget", stage.ID)
		}
		return stage.diskJobTimeoutMinutes, nil
	}
	limit := uint64(githubMaximumJobTimeoutMinutes)
	var total uint64
	for _, node := range stage.Nodes {
		minutes := githubNodeTimeoutMinutes(node)
		if minutes > limit || total > limit-minutes {
			return 0, e.New(e.CodeEngineCapability,
				"GitHub stage %q timeout exceeds the %d-minute job limit",
				stage.ID, limit)
		}
		total += minutes
	}
	return int(total), nil
}

// Disk stages execute producers, then terminal observation and publication
// preparation under one shared reserve. Synthetic SBOM/package nodes are
// recorded by completion, not separate hour-long jobs.
// Bound each real producer and count the selected producers.
func githubDiskStageBudget(plan *Plan, stage githubStage) (time.Duration, int, error) {
	maximum := uint64(githubMaximumDiskJobTimeoutMinutes * 60)
	total := uint64(githubDefaultStageTimeoutMinutes * 60) // shared terminal observation and publication preparation
	members, roots := 0, 0
	for _, node := range stage.Nodes {
		internalSBOM := false
		if plan != nil {
			_, internal := plan.internalToolForTarget(node.BuildTarget)
			internalSBOM = internal && node.Kind == NodeSBOM
		}
		if node.Kind != NodeBuild && node.Kind != NodeAcquire && !internalSBOM {
			continue
		}
		seconds, err := githubDiskProducerTimeoutSeconds(node)
		if err != nil {
			return 0, 0, err
		}
		if seconds > maximum || total > maximum-seconds {
			return 0, 0, e.New(e.CodeEngineCapability, "GitHub disk stage %q exceeds its job duration bound", stage.ID)
		}
		total += seconds
		if internalSBOM {
			// Separate scanner budget; not another inspected disk member.
			continue
		}
		members++
		// Timed materials also bind a class. Only the VM requests KVM.
		if node.ExecutionBinding != nil && execution.RequiresKVM(node.Requirements) {
			roots++
		}
	}
	packageScan := plan != nil && plan.debianPublicationTarget(stage.DiskOutput)
	if (!packageScan && roots != 1) || (packageScan && roots != 0) || members == 0 || plan == nil {
		return 0, 0, e.New(e.CodeEngineCapability, "GitHub disk stage %q requires one bound VM producer", stage.ID)
	}
	// The helper returns before the provider boundary, leaving time for owner
	// cleanup and failure diagnostics. Earlier caller deadlines still win.
	uploadMinutes := githubDiskDiagnosticUploadMinutes // failed Packer diagnostics
	if packageScan {
		uploadMinutes = 0
	}
	if stagedDiskRoute(plan, outputPublicationRoute(stage.DiskOutput)) {
		uploadMinutes += 35 + githubDiskStagePreflightMinutes // fixed availability check and destination writer
	}
	overhead := uint64((githubDiskProviderOverheadMinutes + githubDiskCleanupHeadroomMinutes + uploadMinutes) * 60)
	if total > maximum-overhead {
		return 0, 0, e.New(e.CodeEngineCapability, "GitHub disk stage %q has no provider/cleanup headroom", stage.ID)
	}
	return time.Duration(total) * time.Second, int((total + overhead + 59) / 60), nil
}

func githubDiskProducerTimeoutSeconds(node Node) (uint64, error) {
	if (node.Requirements != nil || node.ExecutionBinding != nil) && !execution.RequiresKVM(node.Requirements) &&
		(node.Kind != NodeBuild || !producerTimeoutOnly(node.Requirements)) {
		return 0, e.New(e.CodeEngineCapability, "GitHub disk producer %q requires a bounded non-VM build timeout", node.ID)
	}
	seconds := uint64(githubDefaultStageTimeoutMinutes * 60)
	if node.Requirements != nil && node.Requirements.TimeoutSeconds != 0 {
		seconds = node.Requirements.TimeoutSeconds
	}
	if node.ExecutionBinding != nil {
		ceiling := node.ExecutionBinding.Class.MaxTimeoutSeconds
		if ceiling == 0 {
			return 0, e.New(e.CodeEngineCapability, "GitHub disk producer %q has no class timeout ceiling", node.ID)
		}
		if node.Requirements == nil || node.Requirements.TimeoutSeconds == 0 {
			seconds = ceiling
		}
		if seconds > ceiling {
			return 0, e.New(e.CodeEngineCapability, "GitHub disk producer %q exceeds its selected class timeout ceiling", node.ID)
		}
	}
	if seconds > uint64(githubMaximumDiskJobTimeoutMinutes*60) {
		return 0, e.New(e.CodeEngineCapability, "GitHub disk producer %q exceeds its duration bound", node.ID)
	}
	return seconds, nil
}

// githubNodeTimeoutMinutes is one operation's declared budget in whole minutes.
// An undeclared operation gets the bounded adapter default rather than zero.
func githubNodeTimeoutMinutes(node Node) uint64 {
	if node.Requirements == nil || node.Requirements.TimeoutSeconds == 0 {
		return githubDefaultStageTimeoutMinutes
	}
	minutes := node.Requirements.TimeoutSeconds / 60
	if node.Requirements.TimeoutSeconds%60 != 0 {
		minutes++
	}
	return minutes
}

func githubStages(plan *Plan) ([]githubStage, map[string]string, error) {
	return projectExecutionStages(plan, plan.GitHubExecutionFor, true)
}

// projectExecutionStages is the common operation grouping used by CI adapters.
// Placement only resolves where an existing operation runs. Source cohorts,
// disk groups, artifact boundaries and the DAG check are shared. byAuthority
// selects GitHub's authority-and-runner contraction; Tekton passes false and
// keeps the v1 producer and observation-pair contraction.
func projectExecutionStages(plan *Plan, placement func(Node) (Node, error), byAuthority bool) ([]githubStage, map[string]string, error) {
	ordered, schedulingKeys, err := sourceSchedulingProjection(plan)
	if err != nil {
		return nil, nil, err
	}
	if byAuthority {
		ordered, err = githubSharedSourceProjection(plan, ordered, schedulingKeys)
		if err != nil {
			return nil, nil, err
		}
	}
	runtimeTargets, err := runtimeGroupTargets(plan)
	if err != nil {
		return nil, nil, err
	}
	runtimeGroups, err := githubRuntimeGroups(ordered, runtimeTargets)
	if err != nil {
		return nil, nil, err
	}
	runtimeStages := map[githubRuntimeGroup]int{}
	var stages []githubStage
	diskStages := make(map[string]int)
	observationStages := make(map[string]int)
	nodeStages := make(map[string]int, len(ordered))
	nodes, artifacts := planIndex(plan)
	grouping := &authorityStages{plan: plan, artifacts: artifacts, needs: map[int]map[int]bool{}}
	if byAuthority {
		// Derive seeds from the original stable ordering, before transport edges.
		original, _, err := sourceSchedulingProjection(plan)
		if err != nil {
			return nil, nil, err
		}
		seeds, err := githubSourceSeeds(plan, original)
		if err != nil {
			return nil, nil, err
		}
		grouping.sourceSeedOwners = map[string]bool{}
		for _, seed := range seeds {
			grouping.sourceSeedOwners[seed.ID] = true
		}
	}
	for _, node := range ordered {
		node, err := placement(node)
		if err != nil {
			return nil, nil, err
		}
		if group := runtimeGroups[node.ID]; group.platform != "" {
			if !byAuthority || node.Platform != group.platform || node.RunsOn != githubBootstrapRunner(node.RunsOn) || stageAuthorityFor(plan, node) != authorityProducer {
				return nil, nil, e.New(e.CodeEngineCapability, "runtime group requires credential-free native GitHub placement")
			}
			index, exists := runtimeStages[group]
			if !exists {
				index = len(stages)
				runtimeStages[group] = index
				stages = append(stages, githubStage{RuntimeGroup: group.platform})
			} else if stages[index].Nodes[0].RunsOn != node.RunsOn {
				return nil, nil, e.New(e.CodeEngineCapability, "runtime group changes its native runner")
			}
			stages[index].Nodes = append(stages[index].Nodes, node)
			nodeStages[node.ID] = index
			grouping.record(node, index, nodeStages)
			continue
		}
		if output := githubDiskOutput(plan, node); output != "" {
			index, exists := diskStages[output]
			if !exists {
				index = len(stages)
				diskStages[output] = index
				stages = append(stages, githubStage{DiskOutput: output})
			}
			stages[index].Nodes = append(stages[index].Nodes, node)
			nodeStages[node.ID] = index
			grouping.record(node, index, nodeStages)
			continue
		}
		if byAuthority {
			index, ok := grouping.join(node, stages, nodeStages)
			if ok {
				stages[index].Nodes = append(stages[index].Nodes, node)
			} else {
				index = len(stages)
				stages = append(stages, githubStage{Nodes: []Node{node}})
			}
			nodeStages[node.ID] = index
			grouping.record(node, index, nodeStages)
			continue
		}
		if index, ok := githubProducerStageFor(node, stages, nodeStages, artifacts); ok {
			stages[index].Nodes = append(stages[index].Nodes, node)
			nodeStages[node.ID] = index
			continue
		}
		if index, exists := observationStages[node.BuildTarget]; exists {
			stage := &stages[index]
			if githubObservationPair(*stage, node, nodes, artifacts) {
				stage.Nodes = append(stage.Nodes, node)
				nodeStages[node.ID] = index
				continue
			}
		}
		if node.Kind == NodeVerify && node.BuildTarget != "" {
			observationStages[node.BuildTarget] = len(stages)
		}
		stages = append(stages, githubStage{Nodes: []Node{node}})
		nodeStages[node.ID] = len(stages) - 1
	}
	jobs := make(map[string]string, len(plan.Graph.Nodes))
	jobOwners := map[string]string{"nvkr-lifecycle-run": "Run finalizer"}
	for i := range stages {
		stage := &stages[i]
		stage.ID = githubJobID(schedulingKeys[stage.Nodes[0].ID])
		stage.Name = githubStageLabel(plan, stage.Nodes)
		if len(stage.Nodes) > 1 {
			var ids []string
			for _, node := range stage.Nodes {
				ids = append(ids, schedulingKeys[node.ID])
			}
			stage.ID = githubJobID("process/" + strings.Join(ids, "+"))
			if githubProducerStage(*stage) {
				stage.Name = "Build and prepare " + stage.Nodes[0].BuildTarget
				if stage.Nodes[0].Kind == NodeAcquire {
					stage.Name = "Acquire and prepare " + stage.Nodes[0].BuildTarget
				}
			}
			if byAuthority {
				stage.Name = githubAuthorityStageLabel(plan, stage.Nodes)
			}
		}
		if stage.RuntimeGroup != "" {
			group := runtimeGroups[stage.Nodes[0].ID]
			stage.ID = group.jobID()
			stage.Name = group.label(plan, stage.Nodes)
			if _, err := githubStageTimeoutMinutes(*stage); err != nil {
				return nil, nil, err
			}
		}
		if stage.DiskOutput != "" {
			stage.ID = githubJobID("disk/" + stage.DiskOutput)
			stage.Name = "Build, inspect and package " + stage.DiskOutput
			if plan.debianPublicationTarget(stage.DiskOutput) {
				stage.Name = "Build and scan package " + stage.DiskOutput
			}
			if !plan.debianPublicationTarget(stage.DiskOutput) && diskProducerEvidence(plan, stage.DiskOutput) {
				stage.Name = "Build and package producer evidence for " + stage.DiskOutput
			}
			if GitHubDiskBuildOnly(plan) {
				stage.Name = "Build and retain unqualified disk " + stage.DiskOutput
			}
			var err error
			stage.diskExecutionBudget, stage.diskJobTimeoutMinutes, err = githubDiskStageBudget(plan, *stage)
			if err != nil {
				return nil, nil, err
			}
		}
		if IsObjectPublicationNode(plan, stage.Nodes[0].ID) {
			destination, err := objectPublicationDestination(plan, stage.Nodes[0].Target)
			if err != nil {
				return nil, nil, err
			}
			stage.objectPublicationTimeoutMinutes = int((destination.EffectiveTransfer().OperationTimeoutSeconds+60+59)/60) + githubSupportJobTimeoutMinutes
		}
		if previous, exists := jobOwners[stage.ID]; exists {
			return nil, nil, e.New(e.CodeEngineCapability,
				"GitHub job ID %q collides for %q and %q", stage.ID, previous, stage.Nodes[0].ID)
		}
		jobOwners[stage.ID] = stage.Nodes[0].ID
		for _, node := range stage.Nodes {
			jobs[node.ID] = stage.ID
		}
	}
	if byAuthority {
		numberRepeatedStageNames(stages)
	}
	if err := validateGitHubStageDAG(plan, stages, jobs); err != nil {
		return nil, nil, err
	}
	return stages, jobs, nil
}

// numberRepeatedStageNames keeps job display names distinct. Jobs that split
// one subject, such as a target's source fetches, would otherwise share one.
func numberRepeatedStageNames(stages []githubStage) {
	seen := map[string]int{}
	for index := range stages {
		name := stages[index].Name
		seen[name]++
		if seen[name] > 1 {
			stages[index].Name = name + " (part " + strconv.Itoa(seen[name]) + ")"
		}
	}
}

func githubProducerStage(stage githubStage) bool {
	if stage.RuntimeGroup != "" || stage.DiskOutput != "" || len(stage.Nodes) == 0 {
		return false
	}
	return stage.Nodes[0].Kind == NodeBuild || stage.Nodes[0].Kind == NodeAcquire
}

// Only append an offline consumer whose complete input set is already owned by
// one producer job. This leaves cross-output joins and independent producers as
// explicit job dependencies and cannot introduce a new contracted graph edge.
// Containers need not match: each logical node retains its admitted execution path.
// Credential-bearing operations are never candidates, and a full producer
// timeout never loses utility reserve.
func githubProducerStageFor(node Node, stages []githubStage, owners map[string]int, artifacts map[string]Artifact) (int, bool) {
	if !githubProducerUtilityNode(node) || len(node.Inputs) == 0 {
		return 0, false
	}
	index := -1
	for _, input := range node.Inputs {
		owner, ok := owners[artifacts[input].Producer]
		if !ok || index >= 0 && owner != index {
			return 0, false
		}
		index = owner
	}
	stage := stages[index]
	first := stage.Nodes[0]
	if !githubProducerStage(stage) || first.BuildTarget == "" || len(stage.Nodes) >= githubMaximumStageNodes ||
		first.RunsOn != node.RunsOn || first.Platform != node.Platform ||
		node.BuildTarget != "" && node.BuildTarget != first.BuildTarget {
		return 0, false
	}
	stage.Nodes = append(slices.Clone(stage.Nodes), node)
	if _, err := githubStageTimeoutMinutes(stage); err != nil {
		return 0, false
	}
	return index, true
}

func githubProducerUtilityNode(node Node) bool {
	if node.Network != ir.NetworkNone || node.Container == "" {
		return false
	}
	switch node.Kind {
	case NodeVerify, NodeSBOM, NodePackage:
		return true
	default:
		return false
	}
}

func validateGitHubStageDAG(plan *Plan, stages []githubStage, jobs map[string]string) error {
	_, artifacts := planIndex(plan)
	// Reuse the artifact scheduler's topological walk over the projected stage
	// edges; this description does not replace or weaken complete Plan admission.
	graph := ArtifactGraph{Artifacts: append([]Artifact(nil), plan.Graph.Artifacts...)}
	for i := range graph.Artifacts {
		graph.Artifacts[i].Producer = jobs[graph.Artifacts[i].Producer]
	}
	for _, stage := range stages {
		graph.Nodes = append(graph.Nodes, Node{ID: stage.ID, Inputs: stage.inputs(artifacts, jobs)})
	}
	if len(topologicalFactoryNodes(graph)) != len(stages) {
		return e.New(e.CodeEngineCapability, "GitHub grouped stages introduce a dependency cycle")
	}
	return nil
}

// Only pair the exact target's observation and SBOM. Additional SBOM inputs may
// come from independent root tool acquisition, never another output's work.
// This cannot create a dependency that leaves and reenters the pair. Packaging
// never joins this pair, and the complete contracted DAG is still checked.
func githubObservationPair(stage githubStage, node Node, nodes map[string]Node, artifacts map[string]Artifact) bool {
	if stage.DiskOutput != "" || len(stage.Nodes) != 1 {
		return false
	}
	first := stage.Nodes[0]
	if first.Kind != NodeVerify || node.Kind != NodeSBOM || first.BuildTarget == "" || first.BuildTarget != node.BuildTarget ||
		first.Network != ir.NetworkNone || node.Network != ir.NetworkNone || first.Container == "" ||
		first.RunsOn != node.RunsOn || first.Container != node.Container || first.Platform != node.Platform {
		return false
	}
	observed := false
	for _, input := range node.Inputs {
		if slices.Contains(first.Outputs, input) {
			observed = true
		} else if !slices.Contains(first.Inputs, input) {
			artifact := artifacts[input]
			producer := nodes[artifact.Producer]
			if artifact.Kind != "pipeline-tool" || producer.Kind != NodeAcquire || producer.BuildTarget != "" ||
				producer.IRNode != "" || len(producer.Inputs) != 0 {
				return false
			}
		}
	}
	return observed
}

func (stage githubStage) inputs(artifacts map[string]Artifact, nodeJobs map[string]string) []string {
	var inputs []string
	for _, node := range stage.Nodes {
		for _, input := range node.Inputs {
			if nodeJobs[artifacts[input].Producer] != stage.ID {
				inputs = append(inputs, input)
			}
		}
	}
	return uniqueSorted(inputs)
}

// carrierInputs projects logical dependencies onto transported bytes. A compiled
// disk's raw subject remains a graph input, but its bytes travel in the exact
// publication wrapper, which publication observation rehashes against the raw
// producer result. Never omit a raw subject unless both are also selected.
func (stage githubStage) carrierInputs(plan *Plan, artifacts map[string]Artifact, nodeJobs map[string]string) ([]string, error) {
	inputs := stage.inputs(artifacts, nodeJobs)
	carriers := make([]string, 0, len(inputs))
	for _, id := range inputs {
		if output, raw := diskPublicationRequirement(plan, artifacts[id]); raw {
			if !slices.Contains(inputs, diskPublicationWrapperID(output)) ||
				!slices.Contains(inputs, diskPublicationProducerResultID(output, artifacts[id])) {
				return nil, e.New(e.CodeEngineCapability,
					"GitHub stage %q consumes raw disk %q without its publication wrapper and producer record", stage.ID, id)
			}
			continue
		}
		carriers = append(carriers, id)
	}
	return carriers, nil
}

func (stage githubStage) needs(artifacts map[string]Artifact, nodeJobs map[string]string, bootstrap string) []string {
	needs := []string{bootstrap}
	for _, input := range stage.inputs(artifacts, nodeJobs) {
		needs = append(needs, nodeJobs[artifacts[input].Producer])
	}
	return uniqueSorted(needs)
}

func (stage githubStage) condition(plan *Plan, preflightJobs ...string) string {
	if stage.executionCondition() == runir.AfterCompletion {
		return githubCompletionCondition(plan, preflightJobs)
	}
	return "${{ " + githubDispatchCondition(plan) + " }}"
}

func githubCompletionCondition(plan *Plan, preflightJobs []string) string {
	guard := "always() && " + githubDispatchCondition(plan)
	for _, id := range preflightJobs {
		guard += " && needs" + githubIndex(id) + ".result == 'success'"
	}
	return "${{ " + guard + " }}"
}
