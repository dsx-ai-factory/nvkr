// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// TestInputs projects the public outputs of a validated Plan. It describes
// producers, including those a particular suite cannot use. It never selects
// a suite, a native child of an index, or an internal tool as a public output.
func TestInputs(plan *Plan) (testinput.Record, error) {
	if plan == nil {
		return testinput.Record{}, e.New(e.CodeUsage, "test inputs require a Plan")
	}
	digest, err := plan.Digest() // Validates exact output, graph and catalog bindings, including order.
	if err != nil {
		return testinput.Record{}, err
	}
	classifier, err := plan.Environment.ToolchainAccess.ImageClassifier()
	if err != nil {
		return testinput.Record{}, err
	}
	builds := make(map[string]*BuildPlan, len(plan.Builds))
	for i := range plan.Builds {
		builds[plan.Builds[i].Name] = &plan.Builds[i]
	}
	nodes, artifacts := planIndex(plan)
	record := testinput.Record{SchemaVersion: testinput.SchemaVersion,
		Source: testinput.Source{Kind: testinput.SourceRun, PlanDigest: digest}}
	for i, slot := range plan.LifecycleOutputs {
		declared := plan.Definition.Outputs[i]
		out := testinput.Output{Name: slot.Name, Format: slot.Kind, BuildDigest: slot.BuildDigest,
			Platform: declared.Platform, MultiPlatform: slot.ImageIndex != nil || slot.ExecutableIndex != nil,
			Producers: make([]testinput.Producer, 0, len(slot.Components))}
		var members []Artifact
		if slot.Kind == definition.OutputExecutable && !out.MultiPlatform && declared.Imager == nil {
			node := nodes[artifacts[slot.ArtifactID].Producer]
			members, err = packageInputs(plan, node, artifacts)
			if err != nil {
				return testinput.Record{}, err
			}
		}
		selections := nativeOutputSelections(declared)
		// An image index lists its native builds; no producer fact is taken from one.
		if slot.ImageIndex != nil {
			for _, selection := range selections {
				build := builds[selection.Name]
				if build == nil {
					return testinput.Record{}, e.New(e.CodeInvalidCatalog, "image index %q has no %s build", slot.Name, selection.Platform)
				}
				out.Children = append(out.Children, testinput.Child{Platform: selection.Platform, BuildDigest: build.BuildDigest})
			}
			slices.SortFunc(out.Children, func(a, b testinput.Child) int { return strings.Compare(a.Platform, b.Platform) })
		}
		for _, component := range slot.Components {
			var producer testinput.Producer
			for j, selection := range selections {
				row, err := plan.describeTestProducer(builds[selection.Name], component, classifier)
				if err != nil {
					return testinput.Record{}, err
				}
				if j == 0 {
					producer = row
				} else {
					retainCommonFacts(&producer, row)
				}
			}
			producer.ExecutableMember = hasExecutableMember(members, component)
			out.Producers = append(out.Producers, producer)
		}
		record.Outputs = append(record.Outputs, out)
	}
	if err := record.Validate(); err != nil {
		return testinput.Record{}, err
	}
	return record, nil
}

func (plan *Plan) describeTestProducer(build *BuildPlan, component string, classifier definition.ToolchainImageClassifier) (testinput.Producer, error) {
	if build == nil || build.CatalogSnapshot == nil {
		return testinput.Producer{}, e.New(e.CodeInvalidCatalog, "missing producer snapshot for %q", component)
	}
	entry, ok := build.CatalogSnapshot.Components[component]
	if !ok {
		return testinput.Producer{}, e.New(e.CodeInvalidCatalog, "output %q lacks producer %q", build.Name, component)
	}
	row := testinput.Producer{Component: component, VersionStamps: maps.Clone(entry.VersionStamp)}
	if entry.FromSource {
		row.Source = &testinput.Revision{Repository: entry.Repo, Commit: entry.Commit, Tree: entry.TreeHash}
	}
	var node *ir.Node
	for i := range build.Graph.Nodes {
		candidate := &build.Graph.Nodes[i]
		if candidate.Kind == ir.KindBuild && candidate.Component == component {
			if node != nil {
				return row, nil // No single toolchain describes this component.
			}
			node = candidate
		}
	}
	if node != nil && node.BuilderType == ir.BuilderOCIHermetic && node.Toolchain != "" {
		_, err := plan.resolveImageUse(classifier, "local", ImageUse{
			ConsumerID: build.Name + "/diagnostic", Role: "diagnostic", Reference: node.Toolchain,
			Platform: node.ToolchainPlatform, Placement: "local",
		}, false)
		row.ToolchainImage, row.ToolchainLocal = node.Toolchain, err == nil
		if err != nil {
			row.ToolchainRefusal = e.Reason(err)
		}
	}
	return row, nil
}

// An index has no single native build. Never attribute one child's facts
// (especially its platform-specific toolchain) to the whole index.
func retainCommonFacts(p *testinput.Producer, next testinput.Producer) {
	if next.Source == nil || (p.Source != nil && *p.Source != *next.Source) {
		p.Source = nil
	}
	if p.ToolchainImage != next.ToolchainImage {
		p.ToolchainImage = ""
	}
	p.ToolchainLocal = p.ToolchainImage != "" && p.ToolchainLocal && next.ToolchainLocal
	// A refusal is kept only while one image is described and a native build refuses it.
	switch {
	case p.ToolchainImage == "" || p.ToolchainLocal:
		p.ToolchainRefusal = ""
	case p.ToolchainRefusal == "":
		p.ToolchainRefusal = next.ToolchainRefusal
	}
	for name, value := range p.VersionStamps {
		if other, ok := next.VersionStamps[name]; !ok || other != value {
			delete(p.VersionStamps, name)
		}
	}
	if len(p.VersionStamps) == 0 {
		p.VersionStamps = nil
	}
}

func hasExecutableMember(members []Artifact, component string) bool {
	found := false
	for _, member := range members {
		if member.Name == component {
			if found || member.Component != component || binaryBundleMemberMode(member.Kind)&0o111 == 0 {
				return false
			}
			found = true
		}
	}
	return found
}
