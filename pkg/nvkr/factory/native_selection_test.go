// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestClassifyNativeOperations(t *testing.T) {
	base := imageIndexTestPlan(t)
	for _, host := range []string{"linux/amd64", "linux/arm64"} {
		for _, perPlatform := range []bool{false, true} {
			name := host + "/single-utility"
			if perPlatform {
				name = host + "/native-utilities"
			}
			t.Run(name, func(t *testing.T) {
				fixture := cloneRuntimePlan(t, base)
				// The checked-in signer pin covers AMD64 only. This is a
				// synthetic classification fixture; no executable is acquired.
				pin := fixture.CatalogSnapshot.Tools[fixture.Definition.CosignTool]
				pin.Platform = host
				fixture.CatalogSnapshot.Tools[fixture.Definition.CosignTool] = pin
				env := fixture.Environment.Clone()
				env.UtilityPlatform = host
				env.UtilityContainers = nil
				if perPlatform {
					env.UtilityContainers = map[string]string{"linux/amd64": env.UtilityContainer, "linux/arm64": env.UtilityContainer}
				}
				plan := compileImageIndexFixture(t, fixture, env)
				before, err := canonical.Marshal(plan)
				if err != nil {
					t.Fatal(err)
				}
				digest, err := plan.Digest()
				if err != nil {
					t.Fatal(err)
				}
				selection, err := ClassifyNativeOperations(plan, host)
				if err != nil {
					t.Fatal(err)
				}
				if len(selection) != len(plan.Graph.Nodes) {
					t.Fatal("selection omitted operations")
				}
				byID := map[string]NativeOperation{}
				publicationKinds := map[string]bool{}
				for i, op := range selection {
					if op.Reason == "" || i > 0 && selection[i-1].ID >= op.ID {
						t.Fatal("missing reason or unstable ordering")
					}
					byID[op.ID] = op
					if requiresPublication(op.Kind) {
						if op.Class != OperationPublication {
							t.Fatalf("publication became %s: %s", op.Class, op.ID)
						}
						publicationKinds[op.Kind] = true
					}
				}
				for _, kind := range []string{NodePublish, NodeSign, NodeVerifyPublication, NodeAttestEvidence} {
					if !publicationKinds[kind] {
						t.Fatalf("fixture lacks publication kind %s", kind)
					}
				}
				if !perPlatform {
					op, ok := byID["tool/"+plan.Definition.CosignTool]
					if !ok || op.Platform != "" || op.Class != OperationNative {
						t.Fatalf("platform-free tool = %+v", op)
					}
				}
				foreign := "linux/arm64"
				if host == foreign {
					foreign = "linux/amd64"
				}
				for _, tc := range []struct {
					id     string
					class  NativeOperationClass
					reason string
				}{
					{"nvke-controller/" + host + "/build-nvke-controller", OperationNative, host},
					{"nvke-controller/" + foreign + "/build-nvke-controller", OperationForeign, foreign},
					{"nvke-controller/" + host + "/terminal-observe", OperationNative, host},
					{"package/nvke-controller", OperationBlocked, "requires skipped operation nvke-controller/" + foreign},
				} {
					op, ok := byID[tc.id]
					if !ok || op.Class != tc.class || !strings.Contains(op.Reason, tc.reason) {
						t.Fatalf("%s = %+v, want %s containing %s", tc.id, op, tc.class, tc.reason)
					}
				}
				wantUtility := OperationBlocked
				if perPlatform {
					wantUtility = OperationForeign
				}
				if op := byID["nvke-controller/"+foreign+"/terminal-observe"]; op.Class != wantUtility {
					t.Fatalf("foreign output utility = %+v", op)
				}
				if host == "linux/amd64" {
					op := byID["package/controller-chart"]
					if op.Class != OperationBlocked || !strings.Contains(op.Reason, "package/nvke-controller") {
						t.Fatalf("chart did not inherit blocked index: %+v", op)
					}
				}
				again, err := ClassifyNativeOperations(plan, host)
				if err != nil || !reflect.DeepEqual(selection, again) {
					t.Fatalf("unstable selection: %v", err)
				}
				after, err := canonical.Marshal(plan)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("selection mutated Plan bytes")
				}
				afterDigest, err := plan.Digest()
				if err != nil || afterDigest != digest {
					t.Fatal("selection changed Plan identity")
				}
			})
		}
	}
}

func TestClassifyNativeCrossTarget(t *testing.T) {
	component := catalog.Component{Platforms: []string{"darwin/arm64"}, FromSource: true,
		Repo: "https://example.test/source", Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40),
		ToolchainImage: "example.test/go@sha256:" + strings.Repeat("c", 64), OutputType: "host-package",
		BuildCommand: []string{"go", "build", "-o", "bin/tool", "./cmd/tool"}, WriteDir: "bin", ArtifactPath: "bin/tool", SourceDate: 1,
		VendorCommand: []string{"go", "mod", "vendor"}}
	stack, err := catalog.ApplyStack(&catalog.Catalog{Components: map[string]catalog.Component{"tool": component}})
	if err != nil {
		t.Fatal(err)
	}
	d, env := fixtureInputs("cross-target", "tools", "")
	d.Outputs = []authored.DefinitionOutput{{Name: "tools", Format: authored.OutputExecutable, Platform: "darwin/arm64", Components: []string{"tool"}}}
	env.UtilityPlatform = "linux/arm64"
	plan, err := Compile(t.Context(), d, env, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host string
		want NativeOperationClass
	}{{"linux/amd64", OperationForeign}, {"linux/arm64", OperationNative}} {
		t.Run(tc.host, func(t *testing.T) {
			selection, err := ClassifyNativeOperations(plan, tc.host)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, op := range selection {
				if op.Kind == NodeBuild || op.Kind == NodeFetch {
					found = true
					if op.Platform != "linux/arm64" || op.Class != tc.want {
						t.Fatalf("cross-target classified by output platform: %+v", op)
					}
				}
			}
			if !found {
				t.Fatal("missing cross-target producer")
			}
		})
	}
}

func TestClassifyNativeValidatesSkippedBranches(t *testing.T) {
	plan := githubTestPlan(t)
	for _, tc := range []struct {
		name, host string
		corrupt    bool
		code       e.Code
	}{
		{"non-Linux", "darwin/arm64", false, e.CodeEngineCapability},
		{"unknown architecture", "linux/s390x", false, e.CodeEngineCapability},
		{"missing host", "", false, e.CodeEngineCapability},
		{"foreign producer corruption", "linux/arm64", true, e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := cloneRuntimePlan(t, plan)
			if tc.corrupt {
				corrupted := false
				for i := range p.Graph.Nodes {
					if p.Graph.Nodes[i].Kind == NodeBuild {
						p.Graph.Nodes[i].Platform = "linux/arm64"
						resolved, err := p.ExecutionFor(p.Graph.Nodes[i])
						if err != nil || resolved.Platform == tc.host {
							t.Fatalf("fixture must remain a resolvable foreign producer: %+v, %v", resolved, err)
						}
						corrupted = true
						break
					}
				}
				if !corrupted {
					t.Fatal("fixture has no foreign build to corrupt")
				}
				assertFactoryErrorCode(t, p.Validate(), tc.code)
			}
			selection, err := ClassifyNativeOperations(p, tc.host)
			assertFactoryErrorCode(t, err, tc.code)
			if selection != nil {
				t.Fatal("invalid Plan exposed partial selection")
			}
		})
	}
}

func TestNativeOnlyAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, host           string
		native, dry, publish bool
		want                 string
	}{
		{"ordinary unchanged", "darwin/arm64", false, false, true, ""},
		{"amd dry-run", "linux/amd64", true, true, false, ""},
		{"arm dry-run", "linux/arm64", true, true, false, ""},
		{"native execution", "linux/amd64", true, false, false, ""},
		{"publication refused", "linux/arm64", true, true, true, "--publish"},
		{"Mac refused", "darwin/arm64", true, true, false, "requires a Linux host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := admitLocalSelection(LocalRunOptions{NativeOnly: tc.native, DryRun: tc.dry, Publish: tc.publish}, tc.host)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wrong refusal: %v", err)
			}
		})
	}
}

func TestNativeOnlyRejectsVMBeforeSelection(t *testing.T) {
	for _, guest := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(guest, func(t *testing.T) {
			definition, environment, stack := vmFactoryInputs(t, guest, execution.CapabilityPreferred)
			// Preferred KVM permits a guest architecture different from the
			// selected host. Do not present guest placement as native execution.
			environment.ExecutionClasses = environment.ExecutionClasses[:1]
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, build := range plan.Builds {
				for _, instruction := range build.Graph.Nodes {
					if instruction.BuilderType == ir.BuilderVMImage {
						found = true
						if instruction.Platform != guest || instruction.ToolchainPlatform != "linux/amd64" {
							t.Fatalf("fixture lost guest/host placement: %+v", instruction)
						}
					}
				}
			}
			if !found {
				t.Fatal("fixture has no VM producer")
			}
			for _, host := range []string{"linux/amd64", "linux/arm64"} {
				selection, err := ClassifyNativeOperations(plan, host)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if selection != nil || !strings.Contains(err.Error(), "does not support disk outputs") {
					t.Fatalf("VM preview exposed a selection: %+v, %v", selection, err)
				}
			}
		})
	}
}

func TestNativeOnlyVMExecutionRefusesBeforeWork(t *testing.T) {
	plan, _ := compiledVMNode(t, execution.CapabilityPreferred)
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	want := "requires a Linux host"
	if runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
		want = "does not support disk outputs"
	}
	result, err := RunLocal(t.Context(), plan, LocalRunOptions{NativeOnly: true, Stdout: &out})
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if result != nil || out.Len() != 0 || !strings.Contains(err.Error(), want) {
		t.Fatalf("VM route bypassed selection admission: %v, %v, %q", result, err, out.String())
	}
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused VM execution wrote files: %v, %v", entries, err)
	}
}

func TestNativePlanKindsRejectsVMProducerWithoutDiskOutput(t *testing.T) {
	// Isolate the capability check: full compilation normally also declares a
	// disk output, whose independent guard would otherwise mask this one.
	plan := &Plan{Builds: []BuildPlan{{Graph: &ir.Graph{Nodes: []ir.Node{{BuilderType: ir.BuilderVMImage}}}}}}
	err := admitNativePlanKinds(plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "does not support VM builds") {
		t.Fatalf("wrong VM refusal: %v", err)
	}
}

func TestNativeOnlyDiskDryRunRefusesBeforeWork(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only dry-run requires linux/amd64 or linux/arm64")
	}
	plan, _ := compiledVMNode(t, execution.CapabilityPreferred)
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	result, err := RunLocal(t.Context(), plan, LocalRunOptions{NativeOnly: true, DryRun: true, Stdout: &out})
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if result != nil || out.Len() != 0 || !strings.Contains(err.Error(), "does not support disk outputs") {
		t.Fatalf("dry-run bypassed disk admission: %v, %v, %q", result, err, out.String())
	}
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused disk preview wrote files: %v, %v", entries, err)
	}
}

func TestNativeOnlyDryRunNoIO(t *testing.T) {
	plan := nativeLocalFixture(t)
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	result, err := RunLocal(t.Context(), plan, LocalRunOptions{NativeOnly: true, DryRun: true, Stdout: &out, Runtime: "docker", Go: "missing-go"})
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		if result != nil || out.Len() != 0 {
			t.Fatal("unsupported host exposed output")
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = result.Close() }()
		selection, err := ClassifyNativeOperations(plan, runtime.GOOS+"/"+runtime.GOARCH)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Nodes) != len(selection) {
			t.Fatal("dry-run omitted operations")
		}
		for _, op := range selection {
			action := "skipped"
			if op.Class == OperationNative {
				action = "run"
			}
			if !strings.Contains(out.String(), "["+action+"] "+op.ID+" ("+op.Kind+"): "+string(op.Class)+" — "+op.Reason) {
				t.Fatalf("missing selection reason: %+v", op)
			}
		}
	}
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("dry-run wrote files: %v, %v", entries, err)
	}
}
