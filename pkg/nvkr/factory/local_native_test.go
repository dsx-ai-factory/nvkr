// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func nativeLocalFixture(t *testing.T) *Plan {
	t.Helper()
	base := githubTestPlan(t)
	d, env := base.Definition, base.Environment
	d.Outputs[0].Name = "amd64"
	d.Outputs[0].Components = []string{"containerd"}
	arm := d.Outputs[0]
	arm.Name, arm.Platform = "arm64", "linux/arm64"
	d.Outputs = append(d.Outputs, arm)
	env.UtilityContainers = map[string]string{"linux/amd64": env.UtilityContainer, "linux/arm64": env.UtilityContainer}
	stack, err := catalog.ApplyStack(base.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), d, env, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestNativeSelectionAdmissionAndOwnership(t *testing.T) {
	plan := nativeLocalFixture(t)
	for _, host := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(host, func(t *testing.T) {
			selection, err := selectLocalNative(plan, host)
			if err != nil {
				t.Fatal(err)
			}
			if err := selection.description.Validate(); err != nil {
				t.Fatal(err)
			}
			if got := localRunnerPlatforms(selection.nodes(plan.Graph.Nodes)); !reflect.DeepEqual(got, []string{host}) {
				t.Fatalf("helpers = %v", got)
			}
			result := &LocalRunResult{nativeSelection: selection}
			result.nativeOwner = result
			_, err = result.CompletedNativeOutputs(plan)
			assertFactoryErrorCode(t, err, e.CodeGateUnmet)
			result.nativeCompleted = true // Simulate only the scheduler's private completion for this owner contract.
			copied := &LocalRunResult{nativeSelection: selection, nativeOwner: result, nativeCompleted: true}
			_, err = copied.CompletedNativeOutputs(plan)
			assertFactoryErrorCode(t, err, e.CodeGateUnmet)
			names, err := result.CompletedNativeOutputs(plan)
			if err != nil || !reflect.DeepEqual(names, []string{strings.TrimPrefix(host, "linux/")}) {
				t.Fatalf("completed names = %v, %v", names, err)
			}
			description := result.NativeSelection()
			description.Skipped[0].ID = "forged"
			if result.NativeSelection().Skipped[0].ID == "forged" {
				t.Fatal("selection description aliases execution owner")
			}
			forged := &LocalRunResult{PlanDigest: selection.digest, Selection: description}
			_, err = forged.CompletedNativeOutputs(plan)
			assertFactoryErrorCode(t, err, e.CodeGateUnmet)
			other := cloneRuntimePlan(t, plan)
			other.GeneratorVersion = "other"
			_, err = result.CompletedNativeOutputs(other)
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
			if err := result.Close(); err != nil {
				t.Fatal(err)
			}
			_, err = result.CompletedNativeOutputs(plan)
			assertFactoryErrorCode(t, err, e.CodeGateUnmet)
		})
	}
}

func TestNativeSelectionRetainsProducerBuildDigests(t *testing.T) {
	plan := nativeLocalFixture(t)
	stack, err := catalog.ApplyStack(plan.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	for index, output := range plan.Definition.Outputs {
		t.Run(output.Platform, func(t *testing.T) {
			definition := plan.Definition.Clone()
			definition.Outputs = definition.Outputs[index : index+1]
			single, err := Compile(t.Context(), definition, plan.Environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if plan.LifecycleOutputs[index].BuildDigest != single.LifecycleOutputs[0].BuildDigest {
				t.Fatal("the full Definition changed native producer identity")
			}
		})
	}
}

func TestNativeSelectionRejectsNoProducerAndVM(t *testing.T) {
	for _, tc := range []struct {
		name         string
		plan         func(*testing.T) *Plan
		host, reason string
	}{
		{"foreign producers only", githubTestPlan, "linux/arm64", "no native producer"},
		{"tool download only", referenceTestPlan, "linux/arm64", "no native producer"},
		{"VM", func(t *testing.T) *Plan { return mixedLocalUtilityPlan(t) }, "linux/amd64", "disk outputs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			plan := tc.plan(t)
			selection, err := selectLocalNative(plan, tc.host)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if selection != nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("wrong refusal: %v", err)
			}
		})
	}
}

func TestNativeSelectionSingleForeignUtilityPlatform(t *testing.T) {
	base := nativeLocalFixture(t)
	env := base.Environment
	env.UtilityContainers = nil
	env.UtilityPlatform = "linux/arm64"
	stack, err := catalog.ApplyStack(base.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), base.Definition, env, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host           string
		build, observe NativeOperationClass
	}{
		{"linux/amd64", OperationNative, OperationForeign},
		{"linux/arm64", OperationForeign, OperationBlocked},
	} {
		t.Run(tc.host, func(t *testing.T) {
			selection, err := selectLocalNative(plan, tc.host)
			if err != nil {
				t.Fatal(err)
			}
			if selection.operations["amd64/build-containerd"].Class != tc.build || selection.operations["amd64/terminal-observe"].Class != tc.observe {
				t.Fatal("single utility platform did not govern observations")
			}
		})
	}
}

func TestNativeLocalSchedulerRunsOnlySelection(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native local execution requires linux/amd64 or linux/arm64")
	}
	for _, tc := range []struct {
		name string
		plan func(*testing.T) *Plan
	}{
		{"independent outputs", nativeLocalFixture},
		{"blocked image index", func(t *testing.T) *Plan {
			base := imageIndexTestPlan(t)
			env := nativeLocalFixture(t).Environment
			env.ToolchainAccess = base.Environment.ToolchainAccess
			env.UtilityPlatform = "linux/" + runtime.GOARCH
			return compileImageIndexFixture(t, base, env)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := tc.plan(t)
			for _, verbose := range []bool{false, true} {
				t.Run(fmt.Sprintf("verbose=%v", verbose), func(t *testing.T) { testNativeLocalScheduler(t, plan, verbose) })
			}
		})
	}
}

func testNativeLocalScheduler(t *testing.T, plan *Plan, verbose bool) {
	t.Helper()
	t.Chdir(t.TempDir())
	host := "linux/" + runtime.GOARCH
	selection, err := selectLocalNative(plan, host)
	if err != nil {
		t.Fatal(err)
	}
	var executed []string
	var stdout bytes.Buffer
	options := withLocalDefaults(LocalRunOptions{NativeOnly: true, Workspace: ".nvkr/native-test", Verbose: verbose, Stdout: &stdout})
	result, err := runLocal(t.Context(), plan, options, localRunDeps{
		prepareRunner: func(_ context.Context, _ *Plan, _ LocalRunOptions, platforms []string) (map[string]string, error) {
			if !reflect.DeepEqual(platforms, []string{host}) {
				return nil, fmt.Errorf("prepared foreign helper: %v", platforms)
			}
			return nil, nil
		},
		executeNode: func(_ context.Context, _ *Plan, node Node, options LocalRunOptions, _ map[string]string) error {
			if !selection.includes(node.ID) {
				return fmt.Errorf("executed skipped operation %s", node.ID)
			}
			executed = append(executed, node.ID)
			_, artifacts := planIndex(plan)
			for _, id := range node.Outputs {
				path, err := relocatedFactoryPath(artifacts[id].Path, options.Workspace)
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(path, []byte("synthetic operation output"), 0o600); err != nil {
					return err
				}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = result.Close() }()
	if len(executed) != selection.description.Native || len(result.Nodes) != len(plan.Graph.Nodes) {
		t.Fatal("scheduler omitted selected work or skipped records")
	}
	for _, node := range result.Nodes {
		operation := selection.operations[node.ID]
		if node.Class != operation.Class || node.Reason != operation.Reason {
			t.Fatalf("node %s recorded class=%q reason=%q; want class=%q reason=%q", node.ID, node.Class, node.Reason, operation.Class, operation.Reason)
		}
	}
	var skipLines []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(line, "[skipped] ") {
			skipLines = append(skipLines, line)
		}
	}
	if len(skipLines) != len(selection.description.Skipped) {
		t.Fatalf("skip lines=%d; want %d", len(skipLines), len(selection.description.Skipped))
	}
	nodes, _ := planIndex(plan)
	for i, operation := range selection.description.Skipped {
		want := fmt.Sprintf("[skipped] %s: %s", localNodeLabel(plan, nodes[operation.ID], false), operation.Class)
		if verbose {
			want = fmt.Sprintf("[skipped] %s (%s): %s — %s", operation.ID, operation.Kind, operation.Class, operation.Reason)
		}
		if skipLines[i] != want {
			t.Fatalf("skip line=%q; want %q", skipLines[i], want)
		}
	}
	names, err := result.CompletedNativeOutputs(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range plan.LifecycleOutputs {
		if output.ImageIndex != nil {
			producer := artifactProducers(plan.Graph.Artifacts)[output.ArtifactID]
			if selection.operations[producer].Class != OperationBlocked || slices.Contains(names, output.Name) {
				t.Fatalf("index %s class=%s completed outputs=%v", output.Name, selection.operations[producer].Class, names)
			}
		}
	}
	_, artifacts := planIndex(plan)
	for _, operation := range selection.description.Skipped {
		node := planNode(plan, operation.ID)
		for _, id := range node.Outputs {
			path, err := relocatedFactoryPath(artifacts[id].Path, options.Workspace)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("skipped operation produced %s: %v", id, err)
			}
		}
	}
}

func TestNativeSelectionHintMatchesHost(t *testing.T) {
	for _, tc := range []struct {
		platform string
		want     bool
	}{
		{"linux/amd64", true}, {"linux/arm64", true},
		{"linux/386", false}, {"linux/ppc64le", false},
		{"darwin/arm64", false}, {"windows/amd64", false}, {"linux", false},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			if got := strings.Contains(nativeSelectionHint(tc.platform), "--native-only"); got != tc.want {
				t.Fatalf("hint present=%v; want %v", got, tc.want)
			}
		})
	}
}

func TestNativeSelectionHintMatchesPlan(t *testing.T) {
	native := nativeLocalFixture(t)
	definition, environment, stack := vmFactoryInputs(t, "linux/amd64", execution.CapabilityPreferred)
	_, _, nativeStack := rawDebianInputs(t)
	producer := nativeStack.Catalog.Components["agent"]
	producer.Platforms = []string{"linux/amd64", "linux/arm64"}
	stack.Catalog.Components["independent"] = producer
	for _, arch := range []string{"amd64", "arm64"} {
		definition.Outputs = append(definition.Outputs, authored.DefinitionOutput{
			Name: "z-native-" + arch, Platform: "linux/" + arch, Format: authored.OutputExecutable, Components: []string{"independent"},
		})
	}
	stack, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		plan   *Plan
		want   map[string]bool
		reason string
	}{
		{name: "eligible", plan: native, want: map[string]bool{"linux/amd64": true, "linux/arm64": true}},
		{name: "amd64 producers only", plan: githubTestPlan(t), want: map[string]bool{"linux/amd64": true}},
		{name: "disk with native producers", plan: disk, reason: "does not support disk outputs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.plan.Validate(); err != nil {
				t.Fatalf("invalid fixture: %v", err)
			}
			for _, host := range []string{"linux/amd64", "linux/arm64"} {
				if tc.reason != "" {
					_, err := selectLocalNative(tc.plan, host)
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
					if !strings.Contains(err.Error(), tc.reason) {
						t.Fatalf("%s refusal = %v; want %q", host, err, tc.reason)
					}
				}
				if got := strings.Contains(nativeSelectionHintFor(tc.plan, host), "--native-only"); got != tc.want[host] {
					t.Fatalf("%s hint present=%v; want %v", host, got, tc.want[host])
				}
			}
		})
	}
}

func TestNativeAdmissionSkipsForeignProducers(t *testing.T) {
	_, _, nativeStack := rawDebianInputs(t)
	host, foreign := "linux/arm64", "linux/amd64"
	if runtime.GOARCH == "amd64" {
		host, foreign = "linux/amd64", "linux/arm64"
	}
	for _, kind := range []string{"Debian", "pinned tool", "native Go"} {
		t.Run(kind, func(t *testing.T) {
			definition, environment, stack := rawDebianInputs(t)
			if kind == "pinned tool" {
				definition, environment, stack = pinnedToolFactoryInputs(t, nil)
			}
			definition.Outputs[0].Platform = foreign
			for name, component := range stack.Catalog.Components {
				component.Platforms = []string{foreign}
				if component.ToolExecutable != nil {
					component.ToolExecutable.Platform = foreign
				}
				if kind == "native Go" {
					identity := "sha256:" + strings.Repeat("a", 64)
					component.BuilderType, component.CGO = catalog.BuilderNativeGo, true
					component.ToolchainImage = identity
					component.ToolchainImages = map[string]string{strings.TrimPrefix(foreign, "linux/"): fixtureUtilityContainer}
					component.BuildNetwork = ir.NetworkDefault
					component.BuildCommand, component.ArtifactPath = []string{"go", "build", "-o", "out/agent", "."}, "out/agent"
					definition.Outputs[0].Format = authored.OutputExecutable
					environment.Runtime.BuildNetworkPolicy = authored.BuildNetworkProducerDeclared
					missing := t.TempDir()
					// Missing paths make unfiltered admission fail without probing an installed compiler.
					environment.Runtime.NativeToolchains = map[string]authored.NativeToolchain{identity: {
						GoManifest: filepath.Join(missing, "manifest"), GoRoot: filepath.Join(missing, "sdk"), Compiler: filepath.Join(missing, "cc"),
					}}
				}
				stack.Catalog.Components[name] = component
			}
			native := nativeStack.Catalog.Components["agent"]
			native.Platforms = []string{host}
			stack.Catalog.Components["independent"] = native
			definition.Outputs = append(definition.Outputs, authored.DefinitionOutput{
				Name: "z-native", Platform: host, Format: authored.OutputExecutable, Components: []string{"independent"},
			})
			stack, err := catalog.ApplyStack(stack.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			selection, err := selectLocalNative(plan, host)
			if err != nil {
				t.Fatal(err)
			}
			admit := func(selection *localNativeSelection) error {
				switch kind {
				case "Debian":
					return admitLocalDebianHost(plan, LocalRunOptions{nativeSelection: selection})
				case "pinned tool":
					return admitLocalPinnedToolsFor(plan, selection)
				default:
					tools, err := admitLocalNativeGoFor(t.Context(), plan, selection)
					closeLocalNativeGo(tools)
					return err
				}
			}
			assertFactoryErrorCode(t, admit(nil), e.CodeEngineCapability)
			if err := admit(selection); err != nil {
				t.Fatalf("foreign %s producer reached capability admission: %v", kind, err)
			}
		})
	}
}

func TestNativeAdmissionSkipsForeignUtilityHelpers(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only admission requires linux/amd64 or linux/arm64")
	}
	base := nativeLocalFixture(t)
	environment := base.Environment.Clone()
	environment.UtilityContainers = nil
	environment.UtilityPlatform = "linux/amd64"
	if runtime.GOARCH == "amd64" {
		environment.UtilityPlatform = "linux/arm64"
	}
	stack, err := catalog.ApplyStack(base.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), base.Definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	selection, err := selectLocalNative(plan, "linux/"+runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if len(localRunnerPlatforms(plan.Graph.Nodes)) == 0 || len(localRunnerPlatforms(selection.nodes(plan.Graph.Nodes))) != 0 {
		t.Fatal("fixture must have only foreign utility work")
	}
	root := t.TempDir()
	t.Chdir(root)
	runtimePath := filepath.Join(root, "docker")
	if err := os.WriteFile(runtimePath, []byte("#!/bin/sh\n[ \"$1\" = version ] || exit 1\necho synthetic-version\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	options := LocalRunOptions{NativeOnly: true, Runtime: runtimePath, Go: filepath.Join(root, "missing-go"), Workspace: ".nvkr/attempt"}
	if err := AdmitLocal(t.Context(), plan, options); err != nil {
		t.Fatalf("foreign utility helpers required a compiler: %v", err)
	}
	options.NativeOnly = false
	err = AdmitLocal(t.Context(), plan, options)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "finding Go compiler") {
		t.Fatalf("whole Plan did not require helper compilation: %v", err)
	}
	if _, err := os.Stat(".nvkr"); !os.IsNotExist(err) {
		t.Fatalf("admission created a workspace: %v", err)
	}
}

func TestNativeDebianRequiresUtilityClosure(t *testing.T) {
	for _, utility := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(utility, func(t *testing.T) {
			definition, environment, stack := rawDebianInputs(t)
			environment.UtilityPlatform = utility
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			selection, err := selectLocalNative(plan, "linux/amd64")
			if err != nil {
				t.Fatal(err)
			}
			owner := &LocalRunResult{nativeSelection: selection, nativeCompleted: true}
			owner.nativeOwner = owner
			names, err := owner.CompletedNativeOutputs(plan)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(names, plan.LifecycleOutputs[0].Name); got != (utility == "linux/amd64") {
				t.Fatalf("raw Debian output completion bypassed utility closure: %v", names)
			}
			// This raw output has no package node. Its selected producer must
			// still reach the host check on non-amd64 hosts.
			err = admitLocalDebianHost(plan, LocalRunOptions{nativeSelection: selection})
			if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
