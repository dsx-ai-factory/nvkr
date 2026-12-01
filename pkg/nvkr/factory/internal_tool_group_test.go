// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestInternalToolNativeHostedPlanGeneration(t *testing.T) {
	for _, tc := range []struct {
		name, platform string
		native         bool
	}{
		{"legacy AMD", "linux/amd64", false}, {"legacy ARM", "linux/arm64", false},
		{"native AMD", "linux/amd64", true}, {"native ARM", "linux/arm64", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			platform := tc.platform
			base := arcTestPlan(t, platform)
			definition, environment := base.Definition.Clone(), base.Environment.Clone()
			if tc.native {
				environment.UtilityContainers = map[string]string{
					environment.UtilityPlatform: environment.UtilityContainer,
				}
				if platform != environment.UtilityPlatform {
					environment.UtilityContainers[platform] = strings.Split(environment.UtilityContainer, "@")[0] + "@sha256:" + strings.Repeat("b", 64)
				}
			}
			definition.InternalTools = []authored.InternalTool{{Name: "inspector", Platform: platform, Format: authored.OutputOCI, Components: []string{"helper"}, Result: "helper", SBOMTool: "helper-scanner"}}
			definition.Outputs[0].RuntimeTools = map[string]string{"image": "inspector"}
			root := base.CatalogSnapshot.Components["image"]
			root.ToolchainImage, root.ToolchainImages, root.ToolchainFromRun = "", nil, true
			base.CatalogSnapshot.Components["image"] = root
			environment.ToolchainAccess.PublicRoots = append(environment.ToolchainAccess.PublicRoots, "docker.io/moby/buildkit")
			slices.Sort(environment.ToolchainAccess.PublicRoots)
			environment.ToolchainAccess.PublicRoots = slices.Compact(environment.ToolchainAccess.PublicRoots)
			scanner := base.CatalogSnapshot.Tools["cosign"]
			scanner.Platform, scanner.ExecutablePath, scanner.ExecutableDigest = platform, "syft", scanner.ExecutableDigest
			base.CatalogSnapshot.Tools["helper-scanner"] = scanner
			component := base.CatalogSnapshot.Components["image"]
			component.BuilderType, component.OutputType = catalog.BuilderBuildKit, "oci-image"
			component.Disk, component.Packer, component.Materials, component.BuildRequirements = nil, nil, nil, nil
			component.BuildCommand, component.ArtifactPath, component.WriteDir = []string{"buildctl-daemonless.sh", "build"}, "bin/helper.tar", "bin"
			component.ToolchainFromRun, component.ToolchainImages = false, nil
			component.ToolchainImage = "docker.io/moby/buildkit@sha256:" + strings.Repeat("b", 64)
			base.CatalogSnapshot.Components["helper"] = component
			stack, err := catalog.ApplyStack(base.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, environment, stack, base.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			if tc.native {
				node := planNode(plan, "internal/inspector/sbom")
				wantScanner := utilityToolName(environment, "helper-scanner", platform)
				if node.Platform != platform || node.Container != environment.UtilityContainers[platform] || !containsString(node.Inputs, "tool/"+wantScanner) {
					t.Fatalf("internal scanner lost native binding: %+v", node)
				}
			}
			plan.DefinitionPath, plan.EnvironmentPath = base.DefinitionPath, base.EnvironmentPath
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
			stages, jobs, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			groups, helperNodes, fetches := 0, 0, 0
			for _, stage := range stages {
				if stage.DiskOutput != "" {
					groups++
				}
				for _, node := range stage.Nodes {
					if node.BuildTarget != plan.InternalTools[0].BuildTarget {
						continue
					}
					if node.Kind == NodeFetch {
						fetches++
						if stage.DiskOutput != "" || node.RunsOn != githubBootstrapRunner(githubARCRunner(platform)) {
							t.Fatal("helper source fetch entered native disk group")
						}
						if _, err := admitExecutionNode(t.Context(), plan, node.ID); err != nil {
							t.Fatal(err)
						}
					} else {
						helperNodes++
						if stage.DiskOutput != "node-image" || node.RunsOn != githubARCRunner(platform) || jobs[node.ID] != stage.ID {
							t.Fatal("helper evidence escaped original native owner")
						}
						_, err := admitOperation(t.Context(), plan, node.ID)
						assertFactoryErrorCode(t, err, e.CodeEngineCapability)
					}
				}
			}
			if groups != 1 || helperNodes < 3 || fetches == 0 {
				t.Fatalf("groups=%d helper operations=%d fetches=%d", groups, helperNodes, fetches)
			}
			if len(plan.LifecycleOutputs) != len(base.LifecycleOutputs) || !reflect.DeepEqual(plan.Routes, base.Routes) {
				t.Fatal("helper changed consumer delivery membership")
			}
		})
	}
}

func TestInternalToolNativeGroupKeepsFetchOutside(t *testing.T) {
	_, plan := internalToolPlanFixture(t)
	plan.Environment.GitHubARC = "native-kvm-v1"
	tool := plan.InternalTools[0]
	output, err := internalToolDiskOutput(plan, tool)
	if err != nil || output != "node-image" {
		t.Fatalf("group=%s error=%v", output, err)
	}
	fetches, grouped := 0, 0
	for _, node := range plan.Graph.Nodes {
		if node.BuildTarget != tool.BuildTarget {
			continue
		}
		want := output
		if node.Kind == NodeFetch {
			want = ""
			fetches++
		} else {
			grouped++
		}
		if got := githubDiskOutput(plan, node); got != want {
			t.Fatalf("%s group=%q want=%q", node.ID, got, want)
		}
	}
	if fetches == 0 || grouped < 3 {
		t.Fatal("fixture did not cover source fetch, production and both evidence operations")
	}
	nodes, _ := planIndex(plan)
	duplicate := nodes["node-image/build-image"]
	duplicate.ID = "foreign-consumer"
	duplicate.BuildTarget = "foreign-output"
	plan.Graph.Nodes = append(plan.Graph.Nodes, duplicate)
	_, err = internalToolDiskOutput(plan, tool)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
}

func TestInternalToolSBOMExecutesBeforeDiskCompletion(t *testing.T) {
	_, plan := internalToolPlanFixture(t)
	nodes, _ := planIndex(plan)
	stage := githubStage{DiskOutput: "node-image", Nodes: []Node{
		nodes["internal/inspector/terminal-observe"], nodes["internal/inspector/sbom"], nodes["node-image/sbom"],
	}}
	owner := &LocalRunResult{}
	var seen []string
	completed := false
	err := executeGitHubDiskNodes(t.Context(), plan, stage, owner, GitHubStepOptions{}, func(_ context.Context, node Node) error {
		seen = append(seen, node.ID)
		return nil
	}, func(context.Context) error { completed = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if !completed || !reflect.DeepEqual(seen, []string{"internal/inspector/terminal-observe", "internal/inspector/sbom"}) {
		t.Fatalf("dispatch=%v completed=%v", seen, completed)
	}
}
