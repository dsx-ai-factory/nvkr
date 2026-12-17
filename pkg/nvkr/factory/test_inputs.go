// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"maps"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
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
		facts := provenance.Output{Name: out.Name, Format: out.Format, BuildDigest: out.BuildDigest, Platform: out.Platform}
		if out.MultiPlatform {
			for _, selection := range selections {
				build := builds[selection.Name]
				facts.Children = append(facts.Children, provenance.Child{Platform: build.Platform, BuildDigest: build.BuildDigest})
			}
		}
		for _, component := range slot.Components {
			var producer testinput.Producer
			for j, selection := range selections {
				build := builds[selection.Name]
				native, node, err := nativeProducer(build, component)
				if err != nil {
					return nil, testinput.Record{}, err
				}
				if out.MultiPlatform {
					child := &facts.Children[j]
					child.Producers = append(child.Producers, native)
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

func nativeProducer(build *BuildPlan, component string) (provenance.Producer, *ir.Node, error) {
	// Resolve and Plan validation keep these two lists in the same name order.
	i, ok := slices.BinarySearch(build.Components, component)
	if !ok || i >= len(build.ResolvedComponents) || build.ResolvedComponents[i].Name != component {
		return provenance.Producer{}, nil, e.New(e.CodeInvalidCatalog, "output %q lacks producer %q", build.Name, component)
	}
	p := buildgraph.ProducerFacts(build.ResolvedComponents[i])
	var node *ir.Node
	builds := 0
	for i := range build.Graph.Nodes {
		candidate := &build.Graph.Nodes[i]
		if candidate.Component != component {
			continue
		}
		switch candidate.Kind {
		case ir.KindPull:
			if !mergeIdentity(&p.AcquisitionDigest, candidate.Digest) {
				return provenance.Producer{}, nil, e.New(e.CodeVerifyFailed, "conflicting acquisitions for %q", component)
			}
		case ir.KindBuild:
			if err := collectBuildFacts(&p, candidate); err != nil {
				return provenance.Producer{}, nil, err
			}
			builds++
			node = candidate
		}
	}
	if builds != 1 {
		node = nil // v1 reported a toolchain only for a single build node.
	}
	return p, node, nil
}

func mergeIdentity(current *string, next string) bool {
	if *current == "" {
		*current = next
	}
	return next == "" || *current == next
}

func collectBuildFacts(p *provenance.Producer, node *ir.Node) error {
	if len(node.Materials) != 0 && p.Materials == nil {
		p.Materials = make(map[string]string, len(node.Materials))
	}
	for _, m := range node.Materials {
		if prior, ok := p.Materials[m.Binding]; ok && prior != m.Component {
			return e.New(e.CodeVerifyFailed, "conflicting material %q for %q", m.Binding, p.Component)
		}
		p.Materials[m.Binding] = m.Component
	}
	if node.BuilderType == ir.BuilderPinnedTool && !mergeIdentity(&p.ToolDigest, node.Digest) {
		return e.New(e.CodeVerifyFailed, "conflicting tools for %q", p.Component)
	}
	var image, build string
	switch {
	case node.ProducedToolchain != nil:
		build = node.ProducedToolchain.BuildDigest
	case node.ToolchainProducer != nil:
		build = node.ToolchainProducer.BuildDigest
	default:
		image = node.Toolchain
	}
	if !mergeIdentity(&p.ToolchainImage, image) || !mergeIdentity(&p.ToolchainBuild, build) ||
		p.ToolchainImage != "" && p.ToolchainBuild != "" {
		return e.New(e.CodeVerifyFailed, "conflicting toolchains for %q", p.Component)
	}
	return nil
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
