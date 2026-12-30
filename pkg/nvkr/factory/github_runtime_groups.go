// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"
	"strconv"
	"strings"
)

type githubRuntimeGroup struct {
	platform string
	part     int
}

func (group githubRuntimeGroup) jobID() string {
	key := "runtime/" + group.platform
	if group.part != 0 {
		key += "/part-" + strconv.Itoa(group.part)
	}
	return githubJobID(key)
}

func (group githubRuntimeGroup) label(plan *Plan, nodes []Node) string {
	if group.part == 0 {
		return "Build runtime and execute consumers on " + group.platform
	}
	var names []string
	for _, node := range nodes {
		if tool, ok := plan.internalToolForTarget(node.BuildTarget); ok {
			names = append(names, tool.Name)
		}
	}
	return "Build " + strings.Join(uniqueSorted(names), ", ") + " and execute consumers on " +
		group.platform + " (part " + strconv.Itoa(group.part) + ")"
}

// Keep the existing single process and job ID wherever the platform fits.
// Only an overflowing platform needs to distinguish live production owners.
func githubRuntimeGroups(ordered []Node, targets map[string]string) (map[string]githubRuntimeGroup, error) {
	closure, owners, err := runtimeGroupClosure(ordered, targets)
	if err != nil {
		return nil, err
	}
	platforms := map[string][]Node{}
	for _, node := range ordered {
		if platform := closure[node.ID]; platform != "" {
			platforms[platform] = append(platforms[platform], node)
		}
	}
	groups := make(map[string]githubRuntimeGroup, len(closure))
	for _, platform := range sortedKeys(platforms) {
		nodes := platforms[platform]
		if len(nodes) <= githubMaximumStageNodes {
			for _, node := range nodes {
				groups[node.ID] = githubRuntimeGroup{platform: platform}
			}
			continue
		}
		for id, part := range runtimeOwnerParts(nodes, owners) {
			groups[id] = githubRuntimeGroup{platform: platform, part: part}
		}
	}
	return groups, nil
}

// Add two-way scheduling edges between each named runtime's production,
// evidence and exact uses. Contracting a strongly connected component is then
// mandatory: splitting it would either move a receipt or create a job cycle.
// A one-way dependency between owners needs only ordinary artifact transport.
func runtimeOwnerParts(nodes []Node, owners map[string]string) map[string]int {
	forward, reverse := map[string][]string{}, map[string][]string{}
	connect := func(from, to string) {
		forward[from] = append(forward[from], to)
		reverse[to] = append(reverse[to], from)
	}
	producers, firstUse := map[string]string{}, map[string]string{}
	for _, node := range nodes {
		for _, input := range node.Inputs {
			if producer, ok := producers[input]; ok {
				connect(producer, node.ID)
			}
		}
		for _, output := range node.Outputs {
			producers[output] = node.ID
		}
		name := owners[node.ID]
		if name == "" {
			continue
		}
		if first, ok := firstUse[name]; ok {
			connect(first, node.ID)
			connect(node.ID, first)
		} else {
			firstUse[name] = node.ID
		}
	}

	// Number only components containing a live owner, in stable Plan order.
	// The ordinary scheduler handles any intervening one-way dependencies.
	component := runtimeComponents(nodes, forward, reverse)
	parts, result := map[string]int{}, map[string]int{}
	for _, node := range nodes {
		root := component[node.ID]
		if owners[node.ID] != "" && parts[root] == 0 {
			parts[root] = len(parts) + 1
		}
	}
	for id, root := range component {
		if part := parts[root]; part != 0 {
			result[id] = part
		}
	}
	return result
}

// Kosaraju's algorithm: walk the reverse edges in decreasing finish order
// of the forward walk. Each new root identifies one indivisible component.
func runtimeComponents(nodes []Node, forward, reverse map[string][]string) map[string]string {
	seen := map[string]bool{}
	var finished []string
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, next := range forward[id] {
			visit(next)
		}
		finished = append(finished, id)
	}
	for _, node := range nodes {
		visit(node.ID)
	}
	component := map[string]string{}
	var assign func(string, string)
	assign = func(id, root string) {
		if _, ok := component[id]; ok {
			return
		}
		component[id] = root
		for _, prev := range reverse[id] {
			assign(prev, root)
		}
	}
	for _, id := range slices.Backward(finished) {
		assign(id, id)
	}
	return component
}
