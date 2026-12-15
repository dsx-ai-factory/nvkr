// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"maps"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// OutputProducerRecord derives the producer record of every build of every
// output in plan, one entry per component, in canonical order. The record
// describes and never judges: a component without a catalog entry has no
// source or stamps, and a toolchain the Plan's toolchainAccess does not admit
// is recorded with Local false.
func OutputProducerRecord(plan *Plan) (delivery.OutputProducers, error) {
	record := delivery.OutputProducers{APIVersion: delivery.OutputProducersAPIVersion, Producers: []delivery.OutputProducer{}}
	if plan == nil {
		return record, e.New(e.CodeUsage, "output producer record requires a Plan")
	}
	formats := make(map[string]string, len(plan.Definition.Outputs))
	for _, declared := range plan.Definition.Outputs {
		formats[declared.Name] = declared.Format
	}
	var classifier *definition.ToolchainImageClassifier
	for i := range plan.Builds {
		build := &plan.Builds[i]
		for _, component := range slices.Sorted(slices.Values(build.Components)) {
			producer := delivery.OutputProducer{Output: build.Name, Component: component, Format: formats[build.Name],
				Platform: build.Platform, BuildDigest: build.BuildDigest}
			if build.CatalogSnapshot != nil {
				if entry, ok := build.CatalogSnapshot.Components[component]; ok {
					if entry.FromSource {
						producer.Source = &delivery.ProducerSource{Repository: entry.Repo, Commit: entry.Commit, Tree: entry.TreeHash}
					}
					producer.VersionStamps = maps.Clone(entry.VersionStamp)
				}
			}
			if producer.Format == definition.OutputExecutable {
				producer.ExecutableMember = executableBundleMember(plan, build.Name, component)
			}
			if node := hermeticBuildNode(build, component); node != nil {
				if classifier == nil {
					c, err := plan.Environment.ToolchainAccess.ImageClassifier()
					if err != nil {
						return record, err
					}
					classifier = &c
				}
				_, err := plan.resolveImageUse(*classifier, "local", ImageUse{
					ConsumerID: build.Name + "/diagnostic", Role: "diagnostic", Reference: node.Toolchain,
					Platform: node.ToolchainPlatform, Placement: "local",
				}, false)
				producer.Toolchain = &delivery.ProducerToolchain{Image: node.Toolchain, Local: err == nil}
				if err != nil {
					producer.Toolchain.LocalRefusal = e.Reason(err)
				}
			}
			record.Producers = append(record.Producers, producer)
		}
	}
	record.Sort()
	// A Plan is never trusted to be well formed: one that yields an invalid
	// record, such as two identical builds of an output, is refused.
	if err := record.Validate(); err != nil {
		return delivery.OutputProducers{}, err
	}
	return record, nil
}

// hermeticBuildNode returns the component's one hermetic container build node
// with a pinned toolchain, or nil.
func hermeticBuildNode(build *BuildPlan, component string) *ir.Node {
	if build.Graph == nil {
		return nil
	}
	var node *ir.Node
	for i := range build.Graph.Nodes {
		if candidate := &build.Graph.Nodes[i]; candidate.Kind == ir.KindBuild && candidate.Component == component {
			if node != nil {
				return nil
			}
			node = candidate
		}
	}
	if node == nil || node.BuilderType != ir.BuilderOCIHermetic || node.Toolchain == "" {
		return nil
	}
	return node
}

// executableBundleMember reports whether the binary bundle of output packages
// exactly one member named component and gives it an executable mode, by the
// same rules the packager applies, so the member can be staged as a program.
func executableBundleMember(plan *Plan, output, component string) bool {
	artifacts := make(map[string]Artifact, len(plan.Graph.Artifacts))
	for _, artifact := range plan.Graph.Artifacts {
		artifacts[artifact.ID] = artifact
	}
	members, executable := 0, false
	for _, node := range plan.Graph.Nodes {
		if node.Kind != NodePackage || node.PackageKind != PackageBinaryBundle || len(node.Outputs) != 1 ||
			artifacts[node.Outputs[0]].Name != output {
			continue
		}
		for _, id := range node.Inputs {
			planned, ok := artifacts[id]
			if !ok || !packagedInput(node, planned) || planned.Name != component {
				continue
			}
			members++
			executable = binaryBundleMemberMode(planned.Kind)&0o111 != 0
		}
	}
	return members == 1 && executable
}
