// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"maps"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// TestInputs projects the public outputs of a validated Plan. It describes
// producers, including those a particular suite cannot use. It never selects
// a suite, a native child of an index, or an internal tool as a public output.
func TestInputs(plan *Plan) (testinput.Record, error) {
	_, record, err := PlanProducers(plan)
	return record, err
}

// PlanProducers projects the native producers and the historical v1 projection
// from one traversal of the same checked builds. Neither includes observations.
// Only the historical projection records the original local admission decision.
func PlanProducers(plan *Plan) ([]provenance.Output, testinput.Record, error) {
	if plan == nil {
		return nil, testinput.Record{}, e.New(e.CodeUsage, "producer facts require a Plan")
	}
	digest, err := plan.Digest() // Validates exact output, graph and catalog bindings, including order.
	if err != nil {
		return nil, testinput.Record{}, err
	}
	classifier, err := plan.Environment.ToolchainAccess.ImageClassifier()
	if err != nil {
		return nil, testinput.Record{}, err
	}
	builds := make(map[string]*BuildPlan, len(plan.Builds))
	for i := range plan.Builds {
		builds[plan.Builds[i].Name] = &plan.Builds[i]
	}
	nodes, artifacts := planIndex(plan)
	outputs := make([]provenance.Output, 0, len(plan.LifecycleOutputs))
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
				return nil, testinput.Record{}, err
			}
		}
		selections := nativeOutputSelections(declared)
		natives := make([]*BuildPlan, 0, len(selections))
		facts := provenance.Output{Name: out.Name, Format: out.Format, BuildDigest: out.BuildDigest, Platform: out.Platform}
		for _, selection := range selections {
			build := builds[selection.Name]
			natives = append(natives, build)
			if out.MultiPlatform {
				facts.Children = append(facts.Children, provenance.Child{Platform: build.Platform, BuildDigest: build.BuildDigest})
			}
		}
		for _, component := range slot.Components {
			producer, err := plan.projectProducer(&facts, natives, component, classifier)
			if err != nil {
				return nil, testinput.Record{}, err
			}
			producer.ExecutableMember = hasExecutableMember(members, component)
			out.Producers = append(out.Producers, producer)
		}
		outputs = append(outputs, facts)
		record.Outputs = append(record.Outputs, out)
	}
	if err := record.Validate(); err != nil {
		return nil, testinput.Record{}, err
	}
	return outputs, record, nil
}

// projectProducer appends each native build's facts for one component to the
// output, or to its children in order for an index, and returns the v1 row,
// which keeps only the facts every native build shares.
func (plan *Plan) projectProducer(facts *provenance.Output, natives []*BuildPlan, component string, classifier definition.ToolchainImageClassifier) (testinput.Producer, error) {
	var producer testinput.Producer
	for j, build := range natives {
		native, node, err := nativeProducer(build, component)
		if err != nil {
			return testinput.Producer{}, err
		}
		if len(facts.Children) != 0 {
			facts.Children[j].Producers = append(facts.Children[j].Producers, native)
		} else {
			facts.Producers = append(facts.Producers, native)
		}
		row := plan.legacyProducer(build.Name, native, node, classifier)
		if j == 0 {
			producer = row
		} else {
			retainCommonFacts(&producer, row)
		}
	}
	return producer, nil
}

func nativeProducer(build *BuildPlan, component string) (provenance.Producer, *ir.Node, error) {
	// Resolve and Plan validation keep these two lists in the same name order.
	i, ok := slices.BinarySearch(build.Components, component)
	if !ok || i >= len(build.ResolvedComponents) || build.ResolvedComponents[i].Name != component {
		return provenance.Producer{}, nil, e.New(e.CodeInvalidCatalog, "output %q lacks producer %q", build.Name, component)
	}
	p := provenance.ProducerFacts(build.ResolvedComponents[i])
	// Graph admission (ir.Graph.Validate) allows one build or pull node per
	// component, so a second one here is an internal error, not a conflict.
	var node *ir.Node
	for i := range build.Graph.Nodes {
		candidate := &build.Graph.Nodes[i]
		if candidate.Component != component || candidate.Kind != ir.KindBuild && candidate.Kind != ir.KindPull {
			continue
		}
		if node != nil {
			return provenance.Producer{}, nil, e.New(e.CodeInternal, "admitted graph %q has two producers for %q", build.Name, component)
		}
		node = candidate
	}
	switch {
	case node == nil:
		return p, nil, nil
	case node.Kind == ir.KindPull:
		p.AcquisitionDigest = node.Digest
		return p, nil, nil // v1 reported a toolchain only for a build node.
	}
	for _, m := range node.Materials {
		if p.Materials == nil {
			p.Materials = make(map[string]string, len(node.Materials))
		}
		p.Materials[m.Binding] = m.Component
	}
	if node.BuilderType == ir.BuilderPinnedTool {
		p.ToolDigest = node.Digest
	}
	switch {
	case node.ProducedToolchain != nil:
		p.ToolchainBuild = node.ProducedToolchain.BuildDigest
	case node.ToolchainProducer != nil:
		p.ToolchainBuild = node.ToolchainProducer.BuildDigest
	default:
		p.ToolchainImage = node.Toolchain
	}
	return p, node, nil
}

func (plan *Plan) legacyProducer(target string, p provenance.Producer, node *ir.Node, classifier definition.ToolchainImageClassifier) testinput.Producer {
	row := testinput.Producer{Component: p.Component, VersionStamps: maps.Clone(p.VersionStamps)}
	if p.Source != nil {
		source := testinput.Revision(*p.Source)
		row.Source = &source
	}
	if node != nil && node.BuilderType == ir.BuilderOCIHermetic && node.Toolchain != "" {
		_, err := plan.resolveImageUse(classifier, "local", ImageUse{
			ConsumerID: target + "/diagnostic", Role: "diagnostic", Reference: node.Toolchain,
			Platform: node.ToolchainPlatform, Placement: "local",
		}, false)
		row.ToolchainImage, row.ToolchainLocal = node.Toolchain, err == nil
	}
	return row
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
