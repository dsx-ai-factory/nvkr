// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package runir models provider-independent scheduling and result accounting.
// It does not authorize execution or artifact acceptance.
package runir

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ReduceDependencies computes the unique transitive reduction of a DAG.
// It computes ancestor sets once and removes only edges supplied by another
// direct dependency. Conditions, execution bodies and ancestry are unchanged.
func ReduceDependencies(ctx context.Context, full map[string][]string) (map[string][]string, error) {
	if err := CheckContext(ctx); err != nil {
		return nil, err
	}
	ordered := slices.Sorted(maps.Keys(full))
	dependencies := make(map[string][]string, len(full))
	for _, id := range ordered {
		if err := CheckContext(ctx); err != nil {
			return nil, err
		}
		if id == "" {
			return nil, e.New(e.CodeInvalidCatalog, "execution graph has an empty job")
		}
		dependencies[id] = uniqueSorted(full[id])
		if len(dependencies[id]) != len(full[id]) {
			return nil, e.New(e.CodeInvalidCatalog, "execution operation %q repeats a dependency", id)
		}
		for _, parent := range dependencies[id] {
			if _, exists := full[parent]; !exists || parent == id {
				return nil, e.New(e.CodeInvalidCatalog, "execution operation %q has an unknown or self dependency", id)
			}
		}
	}
	ancestors := make(map[string]map[string]bool, len(full))
	visiting := map[string]bool{}
	var visit func(string) error
	visit = func(id string) error {
		if err := CheckContext(ctx); err != nil {
			return err
		}
		if _, done := ancestors[id]; done {
			return nil
		}
		if visiting[id] {
			return e.New(e.CodeInvalidCatalog, "execution graph contains a cycle")
		}
		visiting[id] = true
		parents := map[string]bool{}
		for _, parent := range dependencies[id] {
			if err := visit(parent); err != nil {
				return err
			}
			parents[parent] = true
			for ancestor := range ancestors[parent] {
				if err := CheckContext(ctx); err != nil {
					return err
				}
				parents[ancestor] = true
			}
		}
		delete(visiting, id)
		ancestors[id] = parents
		return nil
	}
	for _, id := range ordered {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	reduced := make(map[string][]string, len(full))
	for _, id := range ordered {
		reduced[id] = nil
		for _, parent := range dependencies[id] {
			if err := CheckContext(ctx); err != nil {
				return nil, err
			}
			redundant := false
			for _, other := range dependencies[id] {
				if other != parent && ancestors[other][parent] {
					redundant = true
					break
				}
			}
			if !redundant {
				reduced[id] = append(reduced[id], parent)
			}
		}
	}
	return reduced, CheckContext(ctx)
}

func uniqueSorted(values []string) []string {
	ordered := append([]string{}, values...)
	slices.Sort(ordered)
	return slices.Compact(ordered)
}

// CheckContext rejects missing or canceled projection contexts.
func CheckContext(ctx context.Context) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "execution projection requires context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "execution projection canceled")
	}
	return nil
}

// Partition schedules jobs from one dependency depth. It does not replace
// their individual result slots or grant artifact acceptance.
type Partition struct {
	Jobs []string
}

// Partitioning shapes provider scheduling only. Bounds are declared
// per-operation time limits; they shape worker placement, not the operation set
// or artifact authority.
type Partitioning struct {
	Bounds  map[string]int
	Pinned  map[string]bool // operations the adapter runs outside every partition
	MaxJobs int
	Gap     int // positive adjacent finish-time gap that splits a capacity chunk; zero disables splitting
}

// PartitionJobs groups independent jobs by depth and bounded finish time.
// Members of one depth are independent and every edge increases depth, so any
// split of a layer remains an exact, acyclic cover. Splitting where the bounded
// finish times diverge stops short work from waiting on long siblings.
func PartitionJobs(ctx context.Context, dependencies map[string][]string, options Partitioning) ([]Partition, error) {
	if options.MaxJobs < 1 {
		return nil, e.New(e.CodeEngineCapability, "execution partition requires a positive job capacity")
	}
	// Reuse the complete provider-DAG admission, including cancellation and cycles.
	if _, err := ReduceDependencies(ctx, dependencies); err != nil {
		return nil, err
	}
	for id := range dependencies {
		if options.Bounds[id] < 1 {
			return nil, e.New(e.CodeInvalidCatalog, "execution operation %q has no positive time bound", id)
		}
	}
	for id := range options.Pinned {
		if _, known := dependencies[id]; !known {
			return nil, e.New(e.CodeInvalidCatalog, "pinned execution operation %q is unknown", id)
		}
	}
	depths := make(map[string]int, len(dependencies))
	finish := make(map[string]int, len(dependencies))
	var depth func(string) (int, error)
	depth = func(id string) (int, error) {
		if err := CheckContext(ctx); err != nil {
			return 0, err
		}
		if value, ok := depths[id]; ok {
			return value, nil
		}
		value, start := 0, 0
		for _, parent := range dependencies[id] {
			parentDepth, err := depth(parent)
			if err != nil {
				return 0, err
			}
			value, start = max(value, parentDepth+1), max(start, finish[parent])
		}
		depths[id], finish[id] = value, start+options.Bounds[id]
		return value, nil
	}
	layers := map[int][]string{}
	for _, id := range slices.Sorted(maps.Keys(dependencies)) {
		value, err := depth(id)
		if err != nil {
			return nil, err
		}
		if !options.Pinned[id] {
			layers[value] = append(layers[value], id)
		}
	}
	var groups [][]string
	for _, level := range slices.Sorted(maps.Keys(layers)) {
		jobs := layers[level]
		slices.SortStableFunc(jobs, func(a, b string) int { return cmp.Compare(finish[a], finish[b]) })
		for chunk := range slices.Chunk(jobs, options.MaxJobs) {
			start := 0
			for i := 1; i < len(chunk); i++ {
				if options.Gap > 0 && finish[chunk[i]]-finish[chunk[i-1]] >= options.Gap {
					groups = append(groups, chunk[start:i])
					start = i
				}
			}
			groups = append(groups, chunk[start:])
		}
	}
	partitions := make([]Partition, 0, len(groups))
	for _, jobs := range groups {
		partitions = append(partitions, Partition{Jobs: slices.Clone(jobs)})
	}
	return partitions, nil
}

// Condition describes scheduling, never artifact acceptance.
type Condition uint8

const (
	AfterSuccess Condition = iota
	AfterCompletion
)

// Job describes direct dependencies and the condition for scheduling.
type Job struct {
	Needs     []string
	Condition Condition
}

// DAG is derived from admitted operations, not from provider output.
// Its private copy prevents adapter rewrites from changing the admitted graph.
type DAG struct{ operations map[string]Job }

// NewDAG validates the complete job graph and takes a private copy.
func NewDAG(ctx context.Context, operations map[string]Job) (*DAG, error) {
	dependencies := make(map[string][]string, len(operations))
	owned := make(map[string]Job, len(operations))
	for id, operation := range operations {
		if operation.Condition != AfterSuccess && operation.Condition != AfterCompletion {
			return nil, e.New(e.CodeEngineCapability, "execution operation %q has an unsupported condition", id)
		}
		operation.Needs = slices.Clone(operation.Needs)
		owned[id] = operation
		dependencies[id] = operation.Needs
	}
	if _, err := ReduceDependencies(ctx, dependencies); err != nil {
		return nil, err
	}
	return &DAG{operations: owned}, nil
}

// Job returns a detached copy of an admitted job, before recovery expansion.
func (graph *DAG) Job(id string) (Job, error) {
	operation, ok := graph.operations[id]
	if !ok {
		return Job{}, e.New(e.CodeInvalidCatalog, "unknown execution operation %q", id)
	}
	operation.Needs = slices.Clone(operation.Needs)
	return operation, nil
}

// PrerequisiteResults carries failures through recovery operations. A successful
// recovery does not authorize ordinary descendants of its failed ancestors.
func (graph *DAG) PrerequisiteResults(ctx context.Context, id string) ([]string, error) {
	if err := CheckContext(ctx); err != nil {
		return nil, err
	}
	operation, err := graph.Job(id)
	if err != nil {
		return nil, err
	}
	parents := operation.Needs
	if operation.Condition == AfterCompletion {
		return uniqueSorted(parents), nil
	}
	seen := map[string]bool{}
	for i := 0; i < len(parents); i++ {
		if err := CheckContext(ctx); err != nil {
			return nil, err
		}
		parent := parents[i]
		if seen[parent] {
			continue
		}
		seen[parent] = true
		if graph.operations[parent].Condition == AfterCompletion {
			parents = append(parents, graph.operations[parent].Needs...)
		}
	}
	return uniqueSorted(parents), nil
}

// Dependencies returns the prerequisite results required for each job.
func (graph *DAG) Dependencies(ctx context.Context) (map[string][]string, error) {
	dependencies := make(map[string][]string, len(graph.operations))
	for _, id := range slices.Sorted(maps.Keys(graph.operations)) {
		parents, err := graph.PrerequisiteResults(ctx, id)
		if err != nil {
			return nil, err
		}
		dependencies[id] = parents
	}
	return dependencies, nil
}

// ValidatePartitions checks the final layout after an adapter moves jobs inline.
// Each group executes independent operations; contracting groups must stay acyclic.
func (graph *DAG) ValidatePartitions(ctx context.Context, groups [][]string) error {
	dependencies, err := graph.Dependencies(ctx)
	if err != nil {
		return err
	}
	owners := make(map[string]string, len(dependencies))
	contracted := make(map[string][]string, len(groups))
	for index, members := range groups {
		if len(members) == 0 {
			return e.New(e.CodeInvalidCatalog, "execution partition is empty")
		}
		owner := strconv.Itoa(index)
		contracted[owner] = nil
		for _, id := range members {
			if _, known := dependencies[id]; !known {
				return e.New(e.CodeInvalidCatalog, "execution partition contains an unknown operation")
			}
			if _, repeated := owners[id]; repeated {
				return e.New(e.CodeInvalidCatalog, "execution partitions repeat an operation")
			}
			owners[id] = owner
		}
	}
	if len(owners) != len(dependencies) {
		return e.New(e.CodeInvalidCatalog, "execution partitions omit a required operation")
	}
	for id, parents := range dependencies {
		for _, parent := range parents {
			if owners[id] == owners[parent] {
				return e.New(e.CodeInvalidCatalog, "execution partition contains dependent operations")
			}
			contracted[owners[id]] = append(contracted[owners[id]], owners[parent])
		}
	}
	for owner, parents := range contracted {
		contracted[owner] = uniqueSorted(parents)
	}
	_, err = ReduceDependencies(ctx, contracted)
	return err
}

// ValidateMembers accepts an exact disjoint cover, not aggregate success.
func ValidateMembers(expected []string, groups map[string][]string) error {
	unclaimed := make(map[string]bool, len(expected))
	for _, id := range expected {
		if id == "" || unclaimed[id] {
			return e.New(e.CodeInvalidCatalog, "execution membership contains an empty or duplicate operation")
		}
		unclaimed[id] = true
	}
	claimed := 0
	for id, members := range groups {
		if _, collision := unclaimed[id]; id == "" || collision || len(members) == 0 {
			return e.New(e.CodeInvalidCatalog, "execution groups require distinct names and nonempty membership")
		}
		for _, member := range members {
			if !unclaimed[member] {
				return e.New(e.CodeInvalidCatalog, "execution groups contain an unknown or repeated operation")
			}
			unclaimed[member] = false
			claimed++
		}
	}
	if claimed != len(expected) {
		return e.New(e.CodeInvalidCatalog, "execution groups omit a required operation")
	}
	return nil
}

// Outcome describes observed execution. Even a complete successful set grants no
// artifact or release authority without the owning evidence checks.
type Outcome uint8

const (
	Succeeded Outcome = iota + 1
	Failed
	Canceled
	Skipped
)

// Result binds one reported outcome to its original operation.
type Result struct {
	Operation string
	Outcome   Outcome
}

// AccountResults requires one known outcome per expected operation and no extras.
func AccountResults(ctx context.Context, expected []string, results []Result) (map[string]Outcome, error) {
	if err := CheckContext(ctx); err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, id := range expected {
		if id == "" || allowed[id] {
			return nil, e.New(e.CodeInvalidCatalog, "execution results require unique nonempty expected operations")
		}
		allowed[id] = true
	}
	accounted := make(map[string]Outcome, len(expected))
	for _, result := range results {
		if err := CheckContext(ctx); err != nil {
			return nil, err
		}
		if !allowed[result.Operation] || accounted[result.Operation] != 0 {
			return nil, e.New(e.CodeInvalidCatalog, "execution results contain an unknown or duplicate operation")
		}
		if result.Outcome < Succeeded || result.Outcome > Skipped {
			return nil, e.New(e.CodeInvalidCatalog, "execution result has an unknown outcome")
		}
		accounted[result.Operation] = result.Outcome
	}
	if len(accounted) != len(expected) {
		return nil, e.New(e.CodeInvalidCatalog, "execution results omit a required operation")
	}
	return accounted, nil
}
