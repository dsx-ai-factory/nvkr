// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// TestInputProducer describes how a validated Plan builds one named output from
// one of its components: the facts a test of that output may derive from its
// producer. It authenticates neither the output's bytes nor membership in a Run.
type TestInputProducer struct {
	Output      string
	Format      string
	BuildDigest string
	Platform    string
	Component   string
	// FromSource reports a source-built component; only then are Repo, Commit
	// and TreeHash the exact source it was built from.
	FromSource bool
	Repo       string
	Commit     string
	TreeHash   string
	// ToolchainImage is the pinned container toolchain of the component's one
	// hermetic build node, or empty when it has none. ToolchainLocal reports
	// whether the Plan's toolchainAccess admits it for local use, and
	// ToolchainRefusal gives the access rule's reason when it does not; the
	// lookup describes and never refuses, so only a caller that runs the image
	// requires admission.
	ToolchainImage   string
	ToolchainLocal   bool
	ToolchainRefusal string
	// VersionStamps are the component's rendered build stamps by name.
	VersionStamps map[string]string
	// ExecutableMember reports, for an executable output, that its binary
	// bundle packages exactly one member named for the component, with the
	// executable mode the packager gives that member's artifact kind.
	ExecutableMember bool
}

// SelectTestInputProducer describes the producer of one explicitly named output
// built from the named component. It never infers the output or component and
// is not specific to any component.
func SelectTestInputProducer(plan *Plan, output, component string) (*TestInputProducer, error) {
	if plan == nil || output == "" || component == "" {
		return nil, e.New(e.CodeUsage, "test input producer selection requires a Plan, an explicit output and a component")
	}
	var selected *BuildPlan
	for i := range plan.Builds {
		if plan.Builds[i].Name != output {
			continue
		}
		if selected != nil {
			return nil, e.New(e.CodeUsage, "Plan has more than one build of output %q", output)
		}
		selected = &plan.Builds[i]
	}
	if selected == nil {
		return nil, e.New(e.CodeUsage, "Plan has no build of output %q", output)
	}
	if !slices.Contains(selected.Components, component) {
		return nil, e.New(e.CodeEngineCapability, "output %q is not built from %q", output, component)
	}
	if selected.CatalogSnapshot == nil {
		return nil, e.New(e.CodeInvalidCatalog, "output %q has no catalog snapshot", output)
	}
	entry, ok := selected.CatalogSnapshot.Components[component]
	if !ok {
		return nil, e.New(e.CodeInvalidCatalog, "output %q catalog snapshot lacks component %q", output, component)
	}
	format := ""
	for _, declared := range plan.Definition.Outputs {
		if declared.Name == output {
			format = declared.Format
		}
	}
	producer := &TestInputProducer{Output: output, Format: format, BuildDigest: selected.BuildDigest, Platform: selected.Platform,
		Component: component, FromSource: entry.FromSource, VersionStamps: maps.Clone(entry.VersionStamp)}
	if entry.FromSource {
		producer.Repo, producer.Commit, producer.TreeHash = entry.Repo, entry.Commit, entry.TreeHash
	}
	if format == definition.OutputExecutable {
		producer.ExecutableMember = executableBundleMember(plan, output, component)
	}
	var node *ir.Node
	nodes := 0
	if selected.Graph != nil {
		for i := range selected.Graph.Nodes {
			if candidate := &selected.Graph.Nodes[i]; candidate.Kind == ir.KindBuild && candidate.Component == component {
				nodes++
				node = candidate
			}
		}
	}
	if nodes == 1 && node.BuilderType == ir.BuilderOCIHermetic && node.Toolchain != "" {
		classifier, err := plan.Environment.ToolchainAccess.ImageClassifier()
		if err != nil {
			return nil, err
		}
		_, err = plan.resolveImageUse(classifier, "local", ImageUse{
			ConsumerID: selected.Name + "/diagnostic", Role: "diagnostic", Reference: node.Toolchain,
			Platform: node.ToolchainPlatform, Placement: "local",
		}, false)
		producer.ToolchainImage, producer.ToolchainLocal = node.Toolchain, err == nil
		if err != nil {
			producer.ToolchainRefusal = refusalReason(err)
		}
	}
	return producer, nil
}

// refusalReason is a refusal's text without its error code, for a description
// that records why a rule refused without being that refusal.
func refusalReason(err error) string {
	var coded *e.Error
	if errors.As(err, &coded) {
		return strings.TrimPrefix(err.Error(), "["+string(coded.Code)+"] ")
	}
	return err.Error()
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
