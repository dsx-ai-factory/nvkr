// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runir

import (
	"context"
	"errors"
	"fmt"
	"reflect"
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
	operations := map[string]Job{"a": {}, "b": {Needs: []string{"a"}}}
	graph, err := NewDAG(t.Context(), operations)
	if err != nil {
		t.Fatal(err)
	}
	operations["b"].Needs[0] = "unknown"
	job, err := graph.Job("b")
	if err != nil {
		t.Fatal(err)
	}
	job.Needs[0] = "substituted"
	_, err = graph.Job("missing")
	assertCode(t, err, e.CodeInvalidCatalog)
	parents, err := graph.PrerequisiteResults(t.Context(), "b")
	if err != nil || !reflect.DeepEqual(parents, []string{"a"}) {
		t.Fatalf("parents=%v err=%v", parents, err)
	}
	_, err = NewDAG(t.Context(), map[string]Job{"a": {Condition: 99}})
	assertCode(t, err, e.CodeEngineCapability)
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
