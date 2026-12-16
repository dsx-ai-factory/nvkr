// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationpolicy"
)

type smokeBundleDescriptions interface {
	ExecutableBundle(string) (delivery.BinaryBundle, error)
}

// qualificationSmokeMembers recomputes complete coverage from A's private held
// publication and frozen Plan. Returned fields are defensive diagnostics only.
// Consumers register beginOperation before using these descriptions for work.
func qualificationSmokeMembers(checks *ArtifactCheckReceipt, policy QualificationPolicy) ([]ToolSmokeMember, error) {
	description, err := checks.Description()
	if err != nil {
		return nil, err
	}
	state := checks.lifetime
	state.mu.RLock()
	defer state.mu.RUnlock()
	if state.closed || state.plan == nil || state.verified == nil {
		return nil, e.New(e.CodeGateUnmet, "smoke scope requires live retained artifact checks")
	}
	return deriveQualificationSmokeMembers(state.plan, description, state.verified.publication, policy)
}

func deriveQualificationSmokeMembers(plan *factory.Plan, description ArtifactCheckDescription, bundles smokeBundleDescriptions, policy QualificationPolicy) ([]ToolSmokeMember, error) {
	planned, err := qualificationSmokePlanScope(plan, policy)
	if err != nil {
		return nil, err
	}
	return deriveToolSmokeMembers(planned, description.Outputs, bundles)
}

// deriveToolSmokeMembers binds execution scope to exact checked bundle members.
// Callers authenticate their own source and retain payload ownership; these
// descriptions alone cannot grant execution or signing authority.
func deriveToolSmokeMembers(planned []plannedSmokeOutput, checkedOutputs []ArtifactCheckOutput, bundles smokeBundleDescriptions) ([]ToolSmokeMember, error) {
	if len(checkedOutputs) != len(planned) {
		return nil, e.New(e.CodeReleaseIncomplete, "smoke requires the complete planned output set")
	}
	outputs := make(map[string]ArtifactCheckOutput, len(checkedOutputs))
	for _, output := range checkedOutputs {
		if _, exists := outputs[output.Name]; exists || output.Overall != "pass" {
			return nil, e.New(e.CodeGateUnmet, "smoke requires unique successful artifact checks")
		}
		outputs[output.Name] = output
	}
	members := []ToolSmokeMember{}
	for _, output := range planned {
		checked, exists := outputs[output.name]
		if !exists || checked.Kind != output.kind || checked.BuildDigest != output.buildDigest {
			return nil, e.New(e.CodeReleaseIncomplete, "smoke output differs from frozen Plan")
		}
		if output.kind != OutputExecutable {
			continue
		}
		if len(output.children) == 0 {
			if checked.ExecutableIndex != nil {
				return nil, e.New(e.CodeVerifyFailed, "native smoke output claims an index")
			}
			bundle, err := bundles.ExecutableBundle(output.name)
			if err != nil {
				return nil, err
			}
			native, err := deriveNativeToolSmokeMembers(output, checked, bundle)
			if err != nil {
				return nil, err
			}
			members = append(members, native...)
			continue
		}
		if checked.ExecutableIndex == nil {
			return nil, e.New(e.CodeVerifyFailed, "index smoke output lacks native bindings")
		}
		natives, err := nativeExecutableChecks(checked)
		if err != nil {
			return nil, err
		}
		if len(natives) != len(output.children) {
			return nil, e.New(e.CodeReleaseIncomplete, "smoke native child set differs from frozen Plan")
		}
		platformBundles, ok := bundles.(executablePlatformBundles)
		if !ok {
			return nil, e.New(e.CodeEngineCapability, "smoke requires retained native executable children")
		}
		for i, child := range output.children {
			checkedChild := natives[i]
			if child.platform != checkedChild.Platform || child.buildDigest != checkedChild.BuildDigest {
				return nil, e.New(e.CodeVerifyFailed, "smoke native build differs from frozen Plan")
			}
			bundle, err := platformBundles.ExecutablePlatformBundle(output.name, child.platform)
			if err != nil {
				return nil, err
			}
			if !reflect.DeepEqual(bundle, checked.ExecutableIndex.Description.Children[i].Record) {
				return nil, e.New(e.CodeVerifyFailed, "retained native files differ from authenticated index")
			}
			// Companions stay authenticated in the complete record but never satisfy
			// a selected producer's tool or non-tool policy slot.
			selected := make(map[string]bool, len(checkedChild.BuildSubjects))
			for _, subject := range checkedChild.BuildSubjects {
				selected[subject.Component] = true
			}
			entries := make([]delivery.BinaryEntry, 0, len(selected))
			for _, entry := range bundle.Entries {
				if selected[entry.Name] {
					entries = append(entries, entry)
				}
			}
			bundle.Entries = entries
			native, err := deriveNativeToolSmokeMembers(child, checkedChild, bundle)
			if err != nil {
				return nil, err
			}
			members = append(members, native...)
		}
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].Output != members[j].Output {
			return members[i].Output < members[j].Output
		}
		if members[i].Member != members[j].Member {
			return members[i].Member < members[j].Member
		}
		return members[i].Platform < members[j].Platform
	})
	return members, nil
}

func deriveNativeToolSmokeMembers(output plannedSmokeOutput, checked ArtifactCheckOutput, bundle delivery.BinaryBundle) ([]ToolSmokeMember, error) {
	if checked.Platform != output.platform {
		return nil, e.New(e.CodeVerifyFailed, "executable output has inconsistent native build platform")
	}
	members := []ToolSmokeMember{}
	if err := bundle.Validate(); err != nil {
		return nil, err
	}
	if bundle.OS+"/"+bundle.Arch != output.platform || len(bundle.Entries) != len(output.members) {
		return nil, e.New(e.CodeReleaseIncomplete, "executable bundle differs from exact selected members or platform")
	}
	for _, entry := range bundle.Entries {
		member, exists := output.members[entry.Name]
		if !exists || entry.Size <= 0 || entry.Size > pipeline.MaxToolSmokeExecutableBytes {
			return nil, e.New(e.CodeEngineCapability, "output %q has an unselected, non-executable or unsupported-size member", output.name)
		}
		if !canonical.IsDigest(checked.Subject) {
			return nil, e.New(e.CodeVerifyFailed, "smoke output has no exact subject")
		}
		if member.nonToolReason != "" {
			if member.nonToolReason != "runtime-assets-archive" || entry.Mode&0o111 != 0 {
				return nil, e.New(e.CodeGateUnmet, "non-tool archive member is executable or has an unsupported role")
			}
			continue
		}
		if entry.Mode&0o111 == 0 {
			return nil, e.New(e.CodeEngineCapability, "selected smoke tool is not executable")
		}
		members = append(members, ToolSmokeMember{Output: output.name, Member: entry.Name, Subject: checked.Subject, BuildDigest: output.buildDigest, Platform: output.platform, PayloadDigest: entry.SHA256, Size: entry.Size, Profile: member.profile, ExpectedVersion: member.version, ExpectedCommit: member.commit})
	}
	return members, nil
}

func sameSmokeComponents(left, right []string) bool {
	left, right = slices.Clone(left), slices.Clone(right)
	sort.Strings(left)
	sort.Strings(right)
	return slices.Equal(left, right)
}
func smokeOutputBuild(plan *factory.Plan, name string) (factory.BuildPlan, error) {
	var found *factory.BuildPlan
	for i := range plan.Builds {
		if plan.Builds[i].Name == name {
			if found != nil {
				return factory.BuildPlan{}, e.New(e.CodeReleaseIncomplete, "ambiguous smoke output build")
			}
			found = &plan.Builds[i]
		}
	}
	if found == nil || found.Graph == nil {
		return factory.BuildPlan{}, e.New(e.CodeReleaseIncomplete, "smoke output has no frozen execution graph")
	}
	return *found, nil
}
func smokeComponentNode(build factory.BuildPlan, component string) (ir.Node, error) {
	node, err := smokeProducerNode(build, component)
	if err != nil {
		return ir.Node{}, err
	}
	// Raw source-built tools are packaged as executable members too. Admission
	// here does not replace delivered mode or native ELF checks at execution.
	if node.OutputType != "host-package" && node.OutputType != "raw" {
		return ir.Node{}, e.New(e.CodeVerifyFailed, "smoke component has no matching executable producer")
	}
	return node, nil
}

func smokeProducerNode(build factory.BuildPlan, component string) (ir.Node, error) {
	var found *ir.Node
	for i := range build.Graph.Nodes {
		node := &build.Graph.Nodes[i]
		if node.Component == component && (node.Kind == ir.KindBuild || node.Kind == ir.KindPull) {
			if found != nil {
				return ir.Node{}, e.New(e.CodeReleaseIncomplete, "ambiguous smoke component producer")
			}
			found = node
		}
	}
	if found == nil || found.Platform != build.Platform {
		return ir.Node{}, e.New(e.CodeVerifyFailed, "smoke component has no matching executable producer")
	}
	return *found, nil
}
func expectedSmokeVersion(node ir.Node, profile string) (string, string, error) {
	if _, err := nativeSmokeProfile(profile); err != nil {
		return "", "", err
	}
	if node.Version == "" || len(node.Version) > 255 || strings.ContainsAny(node.Version, " \t\r\n\x00") || strings.HasPrefix(node.Version, "v") {
		return "", "", e.New(e.CodeVerifyFailed, "smoke producer version is not the normalized pinned version")
	}
	version := "v" + node.Version
	if profile == "helm-version" || profile == "kubectl-client-version-json" {
		return version, "", nil
	}
	stamps := map[string]string{}
	for _, item := range node.Env {
		if _, exists := stamps[item.Name]; exists {
			return "", "", e.New(e.CodeVerifyFailed, "duplicate smoke version stamp")
		}
		stamps[item.Name] = item.Value
	}
	if profile == "nicosim-version-json" || profile == "nicosim-patched-version-json" {
		tree := "clean"
		patched := profile == "nicosim-patched-version-json"
		if patched {
			tree = "patched"
		}
		if node.Kind != ir.KindBuild || len(node.SourceCommit) != 40 || !smokeHexCommit(node.SourceCommit) || stamps["NICO_SIM_VERSION"] != version || stamps["NICO_SIM_COMMIT"] != node.SourceCommit || stamps["NICO_SIM_TREE"] != tree || patched != (len(node.Patches) != 0) {
			return "", "", e.New(e.CodeVerifyFailed, "NICoSim stamps or patch state differ from the frozen producer")
		}
		return version, node.SourceCommit, nil
	}
	if profile != "nvkectl-version-json" {
		if node.Kind != ir.KindBuild || len(node.SourceCommit) != 40 || !smokeHexCommit(node.SourceCommit) || stamps["GIT_VERSION"] != node.SourceCommit {
			return "", "", e.New(e.CodeVerifyFailed, "installer tool stamps differ from the frozen source commit")
		}
		switch profile {
		case "kind-version":
			if stamps["BUILD_VERSION"] != node.Version {
				return "", "", e.New(e.CodeVerifyFailed, "kind version stamp differs from frozen producer")
			}
			return node.Version, "", nil
		case "oras-version":
			return node.Version, node.SourceCommit, nil
		case "clusterctl-version-json":
			if stamps["BUILD_VERSION"] != version {
				return "", "", e.New(e.CodeVerifyFailed, "clusterctl version stamp differs from frozen producer")
			}
			return version, node.SourceCommit, nil
		}
	}
	prefix := "NKECTL_"
	_, currentVersion := stamps["NVKECTL_VERSION"]
	_, currentCommit := stamps["NVKECTL_COMMIT"]
	if currentVersion || currentCommit {
		if _, legacy := stamps["NKECTL_VERSION"]; legacy {
			return "", "", e.New(e.CodeVerifyFailed, "ambiguous nvkectl version stamp family")
		}
		if _, legacy := stamps["NKECTL_COMMIT"]; legacy {
			return "", "", e.New(e.CodeVerifyFailed, "ambiguous nvkectl commit stamp family")
		}
		prefix = "NVKECTL_"
	}
	commit := stamps[prefix+"COMMIT"]
	if len(node.Version) == 40 && node.Version == node.SourceCommit && smokeHexCommit(node.Version) {
		// Commit-selected CLI producers stamp the exact commit without a v prefix.
		version = node.Version
	}
	if node.Kind != ir.KindBuild || stamps[prefix+"VERSION"] != version || len(node.SourceCommit) != 40 || !smokeHexCommit(node.SourceCommit) || !smokeHexCommit(commit) || !strings.HasPrefix(node.SourceCommit, commit) {
		return "", "", e.New(e.CodeVerifyFailed, "nvkectl stamps differ from frozen producer version or commit")
	}
	return version, commit, nil
}
func nativeSmokeProfile(profile string) (pipeline.ToolSmokeProfile, error) {
	value, err := qualificationpolicy.Profile(profile)
	return pipeline.ToolSmokeProfile(value), err
}
