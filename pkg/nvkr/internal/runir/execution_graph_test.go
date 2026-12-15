// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runir

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func assertCode(t *testing.T, err error, want e.Code) {
	t.Helper()
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
}

func TestReduceDependenciesPreservesCompleteReachability(t *testing.T) {
	for _, test := range []struct {
		name string
		full map[string][]string
		want map[string][]string
	}{
		{name: "diamond", full: map[string][]string{"bootstrap": nil, "a": {"bootstrap"}, "b": {"bootstrap"}, "c": {"bootstrap", "a", "b"}},
			want: map[string][]string{"bootstrap": nil, "a": {"bootstrap"}, "b": {"bootstrap"}, "c": {"a", "b"}}},
		{name: "chain and independent component", full: map[string][]string{"a": nil, "b": {"a"}, "c": {"b", "a"}, "d": {"a", "b", "c"}, "x": nil, "y": {"x"}},
			want: map[string][]string{"a": nil, "b": {"a"}, "c": {"b"}, "d": {"c"}, "x": nil, "y": {"x"}}},
		{name: "already reduced", full: map[string][]string{"a": nil, "b": {"a"}, "c": {"a"}},
			want: map[string][]string{"a": nil, "b": {"a"}, "c": {"a"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := cloneDependencies(test.full)
			got, err := ReduceDependencies(t.Context(), test.full)
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("reduction=%v want=%v error=%v", got, test.want, err)
			}
			if !reflect.DeepEqual(test.full, before) {
				t.Fatal("reduction mutated its original dependency map")
			}
			assertReachability(t, test.full, got)
			again, err := ReduceDependencies(t.Context(), got)
			if err != nil || !reflect.DeepEqual(got, again) {
				t.Fatalf("reduction is not idempotent: %v", err)
			}
		})
	}
	// A dense deterministic DAG covers overlapping alternate paths. Comparing
	// independent graph walks checks all ancestors, not just each removed edge.
	full := map[string][]string{}
	for index := range 80 {
		id := fmt.Sprintf("job-%02d", index)
		full[id] = nil
		for parent := 0; parent < index; parent++ {
			if (index+parent)%3 == 0 || parent+1 == index {
				full[id] = append(full[id], fmt.Sprintf("job-%02d", parent))
			}
		}
	}
	reduced, err := ReduceDependencies(t.Context(), full)
	if err != nil {
		t.Fatal(err)
	}
	assertReachability(t, full, reduced)
}

func cloneDependencies(input map[string][]string) map[string][]string {
	out := map[string][]string{}
	for id, values := range input {
		out[id] = slices.Clone(values)
	}
	return out
}

func assertReachability(t *testing.T, full, reduced map[string][]string) {
	t.Helper()
	ancestors := func(graph map[string][]string, id string) map[string]bool {
		seen := map[string]bool{}
		pending := slices.Clone(graph[id])
		for len(pending) > 0 {
			parent := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if !seen[parent] {
				seen[parent] = true
				pending = append(pending, graph[parent]...)
			}
		}
		return seen
	}
	for id := range full {
		if !maps.Equal(ancestors(full, id), ancestors(reduced, id)) {
			t.Fatalf("reduction changed ancestors of %s", id)
		}
	}
}

func TestReduceDependenciesRejectsInvalidGraphsAndContexts(t *testing.T) {
	for _, test := range []struct {
		name string
		full map[string][]string
	}{
		{name: "empty job", full: map[string][]string{"": nil}},
		{name: "unknown dependency", full: map[string][]string{"a": {"missing"}}},
		{name: "self dependency", full: map[string][]string{"a": {"a"}}},
		{name: "duplicate dependency", full: map[string][]string{"a": nil, "b": {"a", "a"}}},
		{name: "cycle", full: map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := ReduceDependencies(t.Context(), test.full)
			assertCode(t, err, e.CodeInvalidCatalog)
			if got != nil {
				t.Fatal("invalid graph returned a partial projection")
			}
		})
	}
	var nilContext context.Context // A typed nil keeps SA1012 quiet; runir may not import internal/testutil.
	_, err := ReduceDependencies(nilContext, nil)
	assertCode(t, err, e.CodeUsage)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = ReduceDependencies(ctx, map[string][]string{"a": nil})
	assertCode(t, err, e.CodeTimeout)
}

func unitExecutionLayout(graph map[string][]string, maxJobs, gap int) Partitioning {
	bounds := make(map[string]int, len(graph))
	for id := range graph {
		bounds[id] = 1
	}
	return Partitioning{Bounds: bounds, MaxJobs: maxJobs, Gap: gap}
}

func TestPartitionJobs(t *testing.T) {
	split := map[string][]string{"a": nil, "b": nil, "c": nil, "d": {"a"}}
	bounded := unitExecutionLayout(split, 64, 3)
	bounded.Bounds["b"] = 10
	pinned := unitExecutionLayout(map[string][]string{"a": nil, "b": nil, "c": {"b"}}, 64, 0)
	pinned.Pinned = map[string]bool{"b": true}
	layer := map[string][]string{"a": nil, "b": nil, "c": nil, "d": nil}
	gaps := func(maxJobs, gap int, bounds map[string]int) Partitioning {
		return Partitioning{Bounds: bounds, MaxJobs: maxJobs, Gap: gap}
	}
	for _, test := range []struct {
		name   string
		graph  map[string][]string
		layout Partitioning
		want   []Partition
	}{
		{"empty", map[string][]string{}, unitExecutionLayout(nil, 2, 0), []Partition{}},
		{"diamond", map[string][]string{"a": nil, "b": {"a"}, "c": {"a"}, "d": {"b", "c"}},
			unitExecutionLayout(layer, 2, 0),
			[]Partition{{Jobs: []string{"a"}}, {Jobs: []string{"b", "c"}}, {Jobs: []string{"d"}}}},
		{"bounded layer", map[string][]string{"a": nil, "b": nil, "c": nil, "d": {"a", "c"}},
			unitExecutionLayout(layer, 2, 0),
			[]Partition{{Jobs: []string{"a", "b"}}, {Jobs: []string{"c"}}, {Jobs: []string{"d"}}}},
		{"long edge", map[string][]string{"a": nil, "b": {"a"}, "c": {"a", "b"}},
			unitExecutionLayout(map[string][]string{"a": nil, "b": nil, "c": nil}, 2, 0),
			[]Partition{{Jobs: []string{"a"}}, {Jobs: []string{"b"}}, {Jobs: []string{"c"}}}},
		{"long sibling ordered", split, unitExecutionLayout(split, 64, 0),
			[]Partition{{Jobs: []string{"a", "b", "c"}}, {Jobs: []string{"d"}}}},
		{"long sibling split", split, bounded,
			[]Partition{{Jobs: []string{"a", "c"}}, {Jobs: []string{"b"}}, {Jobs: []string{"d"}}}},
		{"threshold without bound gap", split, unitExecutionLayout(split, 64, 50),
			[]Partition{{Jobs: []string{"a", "b", "c"}}, {Jobs: []string{"d"}}}},
		{"equal gaps all split", layer, gaps(64, 1, map[string]int{"a": 1, "b": 2, "c": 3, "d": 4}),
			[]Partition{{Jobs: []string{"a"}}, {Jobs: []string{"b"}}, {Jobs: []string{"c"}}, {Jobs: []string{"d"}}}},
		{"threshold inclusive", layer, gaps(64, 2, map[string]int{"a": 1, "b": 5, "c": 20, "d": 22}),
			[]Partition{{Jobs: []string{"a"}}, {Jobs: []string{"b"}}, {Jobs: []string{"c"}}, {Jobs: []string{"d"}}}},
		{"smaller gaps stay together", layer, gaps(64, 15, map[string]int{"a": 1, "b": 5, "c": 20, "d": 22}),
			[]Partition{{Jobs: []string{"a", "b"}}, {Jobs: []string{"c", "d"}}}},
		{"gap boundary", layer, gaps(64, 30, map[string]int{"a": 1, "b": 31, "c": 60, "d": 90}),
			[]Partition{{Jobs: []string{"a"}}, {Jobs: []string{"b", "c"}}, {Jobs: []string{"d"}}}},
		{"cuts within capacity chunks", layer, gaps(2, 20, map[string]int{"a": 1, "b": 9, "c": 10, "d": 30}),
			[]Partition{{Jobs: []string{"a", "b"}}, {Jobs: []string{"c"}}, {Jobs: []string{"d"}}}},
		{"pinned operation", map[string][]string{"a": nil, "b": nil, "c": {"b"}}, pinned,
			[]Partition{{Jobs: []string{"a"}}, {Jobs: []string{"c"}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := cloneDependencies(test.graph)
			got, err := PartitionJobs(t.Context(), test.graph, test.layout)
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("partitions=%v want=%v error=%v", got, test.want, err)
			}
			if !reflect.DeepEqual(before, test.graph) {
				t.Fatal("partitioning mutated dependency graph")
			}
		})
	}
}

func TestPartitionJobsRejectsInvalidGraph(t *testing.T) {
	for _, graph := range []map[string][]string{
		{"a": {"missing"}}, {"a": {"a"}}, {"a": {"b"}, "b": {"a"}}, {"a": nil, "b": {"a", "a"}}, {"": nil},
	} {
		_, err := PartitionJobs(t.Context(), graph, unitExecutionLayout(graph, 64, 0))
		assertCode(t, err, e.CodeInvalidCatalog)
	}
	_, err := PartitionJobs(t.Context(), nil, unitExecutionLayout(nil, 0, 0))
	assertCode(t, err, e.CodeEngineCapability)
	graph := map[string][]string{"a": nil, "b": {"a"}}
	unbounded := unitExecutionLayout(graph, 64, 0)
	delete(unbounded.Bounds, "b")
	_, err = PartitionJobs(t.Context(), graph, unbounded)
	assertCode(t, err, e.CodeInvalidCatalog)
	unknown := unitExecutionLayout(graph, 64, 0)
	unknown.Pinned = map[string]bool{"missing": true}
	_, err = PartitionJobs(t.Context(), graph, unknown)
	assertCode(t, err, e.CodeInvalidCatalog)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = PartitionJobs(ctx, graph, unitExecutionLayout(graph, 64, 0))
	assertCode(t, err, e.CodeTimeout)
}

func TestDAGAdmission(t *testing.T) {
	for _, test := range []struct {
		name string
		jobs map[string]Job
	}{
		{"unknown", map[string]Job{"a": {Needs: []string{"b"}}}},
		{"repeated", map[string]Job{"a": {}, "b": {Needs: []string{"a", "a"}}}},
		{"cycle", map[string]Job{"a": {Needs: []string{"b"}}, "b": {Needs: []string{"a"}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewDAG(t.Context(), test.jobs)
			assertCode(t, err, e.CodeInvalidCatalog)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NewDAG(ctx, nil)
	assertCode(t, err, e.CodeTimeout)
}

// The reference traverses the full ancestor graph. The partitioned evaluator
// consumes only transported prerequisite results, including recovery ancestry.
func TestExecutionGraphPartitionSemanticEquivalence(t *testing.T) {
	operations := map[string]Job{
		"source": {}, "independent": {},
		"recovery": {Needs: []string{"source"}, Condition: AfterCompletion},
		"consumer": {Needs: []string{"recovery"}},
		"verify":   {Needs: []string{"consumer", "independent"}, Condition: AfterCompletion},
	}
	graph, err := NewDAG(t.Context(), operations)
	if err != nil {
		t.Fatal(err)
	}
	dependencies, err := graph.Dependencies(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	order := []string{"independent", "source", "recovery", "consumer", "verify"}
	bounds := make(map[string]int, len(order))
	for _, id := range order {
		bounds[id] = 1
	}
	for _, capacity := range []int{1, 2, 64} {
		t.Run(fmt.Sprintf("capacity-%d", capacity), func(t *testing.T) {
			partitions, err := PartitionJobs(t.Context(), dependencies, Partitioning{Bounds: bounds, MaxJobs: capacity})
			if err != nil {
				t.Fatal(err)
			}
			for _, canceled := range []bool{false, true} {
				for mask := 0; mask < 1<<(2*len(order)); mask++ {
					injected := map[string]Outcome{}
					for i, id := range order {
						injected[id] = Outcome(1 + (mask>>(2*i))&3)
					}
					flat := map[string]Outcome{}
					var ancestorsSucceeded func(string) bool
					ancestorsSucceeded = func(id string) bool {
						for _, parent := range operations[id].Needs {
							if flat[parent] != Succeeded || !ancestorsSucceeded(parent) {
								return false
							}
						}
						return true
					}
					for _, id := range order {
						flat[id] = injected[id]
						if operations[id].Condition == AfterSuccess {
							if canceled {
								flat[id] = Canceled
							} else if !ancestorsSucceeded(id) {
								flat[id] = Skipped
							}
						}
					}
					projected := map[string]Outcome{}
					var reports []Result
					for _, partition := range partitions {
						for _, id := range partition.Jobs {
							result := injected[id]
							if operations[id].Condition == AfterSuccess {
								if canceled {
									result = Canceled
								} else {
									for _, parent := range dependencies[id] {
										if projected[parent] != Succeeded {
											result = Skipped
										}
									}
								}
							}
							projected[id] = result
							reports = append(reports, Result{id, result})
						}
					}
					accounted, err := AccountResults(t.Context(), order, reports)
					if err != nil || !reflect.DeepEqual(accounted, flat) {
						t.Fatalf("cancel=%v outcomes=%010b: flat=%v partitioned=%v err=%v", canceled, mask, flat, accounted, err)
					}
				}
			}
		})
	}
}

func TestExecutionResultsRefuseInexactMembership(t *testing.T) {
	for _, test := range []struct {
		name     string
		expected []string
		results  []Result
	}{
		{"missing", []string{"a"}, nil},
		{"unknown", []string{"a"}, []Result{{"b", Succeeded}}},
		{"duplicate", []string{"a"}, []Result{{"a", Succeeded}, {"a", Failed}}},
		{"unknown outcome", []string{"a"}, []Result{{"a", 0}}},
		{"duplicate expectation", []string{"a", "a"}, []Result{{"a", Succeeded}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := AccountResults(t.Context(), test.expected, test.results)
			assertCode(t, err, e.CodeInvalidCatalog)
		})
	}
}

func TestExecutionGraphOwnsConditionsAndDependencies(t *testing.T) {
	operations := map[string]Job{
		"source":   {},
		"recovery": {Needs: []string{"source"}, Condition: AfterCompletion},
		"consumer": {Needs: []string{"recovery"}},
	}
	graph, err := NewDAG(t.Context(), operations)
	if err != nil {
		t.Fatal(err)
	}
	operations["consumer"].Needs[0] = "unknown"
	job, err := graph.Job("consumer")
	if err != nil || !slices.Equal(job.Needs, []string{"recovery"}) {
		t.Fatalf("direct needs=%v err=%v, want only recovery", job.Needs, err)
	}
	job.Needs[0] = "substituted"
	_, err = graph.Job("missing")
	assertCode(t, err, e.CodeInvalidCatalog)
	parents, err := graph.PrerequisiteResults(t.Context(), "consumer")
	if err != nil || !slices.Equal(parents, []string{"recovery", "source"}) {
		t.Fatalf("prerequisites=%v err=%v, want recovery and source", parents, err)
	}
	_, err = NewDAG(t.Context(), map[string]Job{"a": {Condition: 99}})
	assertCode(t, err, e.CodeEngineCapability)
}

func TestValidateMembersRequiresExactPartition(t *testing.T) {
	if err := ValidateMembers([]string{"a", "b", "c"}, map[string][]string{"x": {"b", "c"}, "y": {"a"}}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		expected []string
		groups   map[string][]string
	}{
		{"duplicate operation", []string{"a", "a"}, map[string][]string{"x": {"a"}}},
		{"empty operation", []string{""}, map[string][]string{"x": {""}}},
		{"unknown member", []string{"a"}, map[string][]string{"x": {"other"}}},
		{"duplicate member", []string{"a"}, map[string][]string{"x": {"a", "a"}}},
		{"shared member", []string{"a"}, map[string][]string{"x": {"a"}, "y": {"a"}}},
		{"empty group", []string{"a"}, map[string][]string{"x": {}, "y": {"a"}}},
		{"empty name", []string{"a"}, map[string][]string{"": {"a"}}},
		{"group name collision", []string{"a", "b"}, map[string][]string{"a": {"a", "b"}}},
		{"missing member", []string{"a", "b"}, map[string][]string{"x": {"a"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertCode(t, ValidateMembers(test.expected, test.groups), e.CodeInvalidCatalog)
		})
	}
}

func TestExecutionPartitionAdmission(t *testing.T) {
	graph, err := NewDAG(t.Context(), map[string]Job{
		"a": {}, "b": {}, "c": {Needs: []string{"a"}}, "d": {Needs: []string{"b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		groups [][]string
		valid  bool
	}{
		{"layers", [][]string{{"a", "b"}, {"c", "d"}}, true},
		{"inline", [][]string{{"a"}, {"b"}, {"c", "d"}}, true},
		{"missing", [][]string{{"a", "b"}, {"c"}}, false},
		{"duplicate", [][]string{{"a", "b"}, {"c", "d", "a"}}, false},
		{"unknown", [][]string{{"a", "b"}, {"c", "d", "unknown"}}, false},
		{"empty", [][]string{{"a", "b"}, {"c", "d"}, {}}, false},
		{"internal dependency", [][]string{{"a", "c"}, {"b", "d"}}, false},
		{"contracted cycle", [][]string{{"a", "d"}, {"b", "c"}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := graph.ValidatePartitions(t.Context(), test.groups)
			if test.valid {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertCode(t, err, e.CodeInvalidCatalog)
			}
		})
	}
}
