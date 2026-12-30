// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func TestLocalNativeOnlyRefusesBeforeInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flags  []string
		reason string
	}{
		{"non-Linux execution", []string{"--native-only"}, "requires a Linux host"},
		{"publication", []string{"--native-only", "--dry-run", "--publish"}, "--publish"},
		{"non-Linux", []string{"--native-only", "--dry-run"}, "requires a Linux host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if strings.HasPrefix(tc.name, "non-Linux") && runtime.GOOS == "linux" {
				t.Skip("non-Linux host contract")
			}
			args := []string{"nvkr", "run", "local", "--definition", "missing", "--environment", "missing", "--attempt", "native-test"}
			for _, mode := range []struct {
				name  string
				flags []string
				json  bool
			}{
				{name: "default"},
				{name: "text", flags: []string{"--format=text"}},
				{name: "json", flags: []string{"--format=json"}, json: true},
				{name: "legacy json", flags: []string{"--json"}, json: true},
			} {
				t.Run(mode.name, func(t *testing.T) {
					var out bytes.Buffer
					execute := func(context.Context, *lifecycle.PreparedRun, lifecycle.LocalOptions) (*lifecycle.Run, error) {
						t.Fatal("refused mode reached executor")
						return nil, nil
					}
					app := localPresentationTestApp(execute, &out, defaultRunPresentationServices())
					err := app.RunContext(t.Context(), append(append(args, tc.flags...), mode.flags...))
					assertLifecycleCommandCode(t, err, e.CodeEngineCapability)
					if !strings.Contains(err.Error(), tc.reason) {
						t.Fatalf("wrong refusal: %v", err)
					}
					if !mode.json {
						if out.Len() != 0 {
							t.Fatalf("text refusal emitted output: %q", out.String())
						}
						return
					}
					var result localRunResult
					if err := json.Unmarshal(out.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(out.Bytes(), &fields); err != nil {
						t.Fatal(err)
					}
					for _, key := range []string{"attempt", "planDigest", "lane", "nativeSelection"} {
						if _, present := fields[key]; present {
							t.Fatalf("admission refusal emitted %s", key)
						}
					}
					for _, key := range []string{"recordAvailable", "cleanupIncomplete"} {
						value, present := fields[key]
						if !present {
							t.Fatalf("admission refusal omitted required field %s", key)
						}
						if string(value) != "false" {
							t.Fatalf("admission refusal %s = %s; want explicit false", key, value)
						}
					}
					if result.SchemaVersion != lifecycle.LocalRunResultSchemaVersion || result.Authority != "description-only" ||
						result.Status != "not-started" || result.FailureCode != string(e.CodeEngineCapability) ||
						result.ExitCode != factory.GitHubStepExitCode(err) || result.RecordAvailable || result.Attempt != "" ||
						result.PlanDigest != "" || result.Lane != "" || result.NativeSelection != nil ||
						result.RequiredOutputs == nil || result.ObservedOutputs == nil || result.CleanupIncomplete ||
						len(result.RequiredOutputs) != 0 || len(result.ObservedOutputs) != 0 {
						t.Fatalf("admission refusal invented execution: %+v", result)
					}
				})
			}
		})
	}
}

func TestLocalNativeAdmissionJSONWriteFailurePreservesCode(t *testing.T) {
	execute := func(context.Context, *lifecycle.PreparedRun, lifecycle.LocalOptions) (*lifecycle.Run, error) {
		t.Fatal("refused mode reached executor")
		return nil, nil
	}
	app := localPresentationTestApp(execute, failingRunWriter{err: io.ErrClosedPipe}, defaultRunPresentationServices())
	err := app.RunContext(t.Context(), []string{"nvkr", "run", "local", "--definition", "missing", "--attempt", "native-test", "--native-only", "--publish", "--format=json"})
	assertLifecycleCommandCode(t, err, e.CodeEngineCapability)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("reporting error was lost: %v", err)
	}
}

func TestLocalPartialResultPreservesExitAndRequirements(t *testing.T) {
	lifecycleCommandRepo(t)
	for _, mode := range []string{"plain", "json"} {
		t.Run(mode, func(t *testing.T) {
			var out bytes.Buffer
			execute := func(_ context.Context, prepared *lifecycle.PreparedRun, _ lifecycle.LocalOptions) (*lifecycle.Run, error) {
				run := completedPresentationRun(prepared)
				run.Status = lifecycle.RunPartial
				run.Observed = run.Observed[:1]
				run.NativeSelection = &factory.NativeSelectionDescription{Platform: "linux/amd64", Native: 5,
					Skipped: []factory.NativeOperation{{ID: "arm64/build", Kind: factory.NodeBuild, Class: factory.OperationForeign, Platform: "linux/arm64", Reason: "requires linux/arm64; host is linux/amd64"}}}
				return run, nil
			}
			args := nativePresentationArgs(t, "--ui=plain")
			if mode == "json" {
				args = append(args, "--json")
			}
			if err := localPresentationTestApp(execute, &out, defaultRunPresentationServices()).RunContext(t.Context(), args); err != nil {
				t.Fatalf("partial success changed exit status: %v", err)
			}
			if mode == "json" {
				var result localRunResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Status != lifecycle.RunPartial || result.ExitCode != 0 || !result.RecordAvailable || len(result.RequiredOutputs) != 2 || len(result.ObservedOutputs) != 1 || result.NativeSelection == nil || len(result.NativeSelection.Skipped) != 1 {
					t.Fatalf("partial result lost requirements or selection: %+v", result)
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(out.Bytes(), &fields); err != nil {
					t.Fatal(err)
				}
				if value, present := fields["exitCode"]; !present || string(value) != "0" {
					t.Fatalf("partial result exitCode present=%v, value=%s; want explicit zero", present, value)
				}
			} else {
				for _, want := range []string{"status: partial", "not produced:", "linux/amd64"} {
					if !strings.Contains(out.String(), want) {
						t.Fatalf("partial result missing %q: %s", want, out.String())
					}
				}
			}
		})
	}
}

func TestLocalNativeFailureJSONSelection(t *testing.T) {
	lifecycleCommandRepo(t)
	selection := &factory.NativeSelectionDescription{Platform: "linux/amd64", Native: 5,
		Skipped: []factory.NativeOperation{{ID: "arm64/build", Kind: factory.NodeBuild, Class: factory.OperationForeign, Platform: "linux/arm64", Reason: "requires linux/arm64; host is linux/amd64"}}}
	for _, tc := range []struct {
		name        string
		selection   *factory.NativeSelectionDescription
		code        e.Code
		unavailable bool
		nativeOnly  bool
	}{
		{name: "recorded observation failure", selection: selection, code: e.CodeVerifyFailed},
		{name: "selected operation failed before capture", code: e.CodeBuildFailed},
		{name: "failed Run cannot be recorded", code: e.CodeImmutableViolation, unavailable: true},
		{name: "native-only recorded observation failure", selection: selection, code: e.CodeVerifyFailed, nativeOnly: true},
		{name: "native-only selected operation failed before capture", code: e.CodeBuildFailed, nativeOnly: true},
		{name: "native-only failed Run cannot be recorded", code: e.CodeImmutableViolation, unavailable: true, nativeOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.nativeOnly && (runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64")) {
				t.Skip("native-only command admission requires linux/amd64 or linux/arm64")
			}
			var out bytes.Buffer
			var expectedRequired []runResultOutput
			var expectedAttempt, expectedPlanDigest string
			cause := e.New(tc.code, "synthetic native failure")
			execute := func(_ context.Context, prepared *lifecycle.PreparedRun, options lifecycle.LocalOptions) (*lifecycle.Run, error) {
				if options.NativeOnly != tc.nativeOnly {
					t.Fatalf("NativeOnly = %v; want %v", options.NativeOnly, tc.nativeOnly)
				}
				run := prepared.Description()
				expectedAttempt, expectedPlanDigest = run.Attempt, run.PlanDigest
				for _, output := range run.Expected {
					expectedRequired = append(expectedRequired, runResultOutput{Name: output.Name, Kind: output.Kind})
				}
				sort.Slice(expectedRequired, func(i, j int) bool { return expectedRequired[i].Name < expectedRequired[j].Name })
				if tc.unavailable {
					return nil, cause
				}
				run.Status, run.Lane = lifecycle.RunFailed, factory.TierLocalExecution.String()
				run.NativeSelection = tc.selection.Clone()
				// Different returned identity and requirements prove JSON projects the prepared ones.
				run.Attempt, run.PlanDigest = expectedAttempt+"-returned", "sha256:"+strings.Repeat("b", 64)
				run.Expected[0].Name += "-returned"
				if run.PlanDigest == expectedPlanDigest {
					t.Fatal("returned plan digest must differ from the prepared digest")
				}
				return &run, cause
			}
			args := nativePresentationArgs(t, "--format=json")
			if tc.nativeOnly {
				args = append(args, "--native-only")
			}
			err := localPresentationTestApp(execute, &out, defaultRunPresentationServices()).RunContext(t.Context(), args)
			assertLifecycleCommandCode(t, err, tc.code)
			var result localRunResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			wantStatus := lifecycle.RunFailed
			if tc.unavailable {
				wantStatus = "unavailable"
			}
			if result.Status != wantStatus || result.FailureCode != string(tc.code) || result.ExitCode != e.ExitCode(cause) ||
				result.Attempt != expectedAttempt || result.PlanDigest != expectedPlanDigest ||
				result.RecordAvailable == tc.unavailable || !reflect.DeepEqual(result.RequiredOutputs, expectedRequired) || len(result.ObservedOutputs) != 0 ||
				!reflect.DeepEqual(result.NativeSelection, tc.selection) {
				t.Fatalf("failed JSON result lost selection or failure state: %+v", result)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(out.Bytes(), &fields); err != nil {
				t.Fatal(err)
			}
			if _, got := fields["nativeSelection"]; got != (tc.selection != nil) {
				t.Fatalf("nativeSelection field presence = %v; want %v", got, tc.selection != nil)
			}
		})
	}
}

func TestLocalNativeOnlyDryRun(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only dry-run requires linux/amd64 or linux/arm64")
	}
	lifecycleCommandRepo(t)
	for _, mode := range []string{"plain", "tui"} {
		t.Run(mode, func(t *testing.T) {
			root := ".nvkr/native-only-dry-run"
			var out bytes.Buffer
			foreign := "linux/amd64"
			if runtime.GOARCH == "amd64" {
				foreign = "linux/arm64"
			}
			assertForeignReason := func() {
				t.Helper()
				for _, line := range strings.Split(out.String(), "\n") {
					if strings.HasPrefix(line, "[skipped] ") && strings.HasSuffix(line, ": foreign — requires "+foreign+"; host is linux/"+runtime.GOARCH) {
						return
					}
				}
				t.Fatalf("missing foreign-operation reason: %s", out.String())
			}
			services := defaultRunPresentationServices()
			services.eligible = func(io.Writer) bool { return true }
			shown := false
			services.show = func(_ context.Context, _ runpresenter.Options, _ runSnapshotSource, work func(context.Context) error) runpresenter.Result {
				shown = true
				if work != nil || !strings.Contains(out.String(), "[run]") || !strings.Contains(out.String(), "[skipped]") {
					t.Fatalf("static TUI hid the operation listing: %s", out.String())
				}
				assertForeignReason()
				return runpresenter.Result{}
			}
			app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, services)
			args := nativePresentationArgs(t, "--native-only", "--dry-run", "--ui="+mode, "--attempts-root", root)
			if err := app.RunContext(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			if shown != (mode == "tui") {
				t.Fatalf("presenter called = %v for %s", shown, mode)
			}
			assertForeignReason()
			for _, want := range []string{"[run]", "[skipped]", ": native — "} {
				if !strings.Contains(out.String(), want) {
					t.Fatalf("dry-run missing %q: %s", want, out.String())
				}
			}
			if mode == "plain" {
				for _, want := range []string{"lane: static-unqualified", "status: pending", "observed outputs: 0"} {
					if !strings.Contains(out.String(), want) {
						t.Fatalf("dry-run missing %q: %s", want, out.String())
					}
				}
			}
			if strings.Contains(out.String(), "status: complete") || strings.Contains(out.String(), "not produced:") {
				t.Fatal("dry-run claims an execution outcome")
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("dry-run created attempt storage: %v", err)
			}
		})
	}
}

func TestLocalPartialResultRetainedWithErrors(t *testing.T) {
	lifecycleCommandRepo(t)
	for _, mode := range []string{"cleanup-json", "cleanup-complete-json", "presentation-tui", "cleanup-tui"} {
		t.Run(mode, func(t *testing.T) {
			var out bytes.Buffer
			cause := e.New(e.CodeImmutableViolation, "retained result cleanup")
			var expectedRequired, expectedObserved []runResultOutput
			wantStatus := lifecycle.RunPartial
			if mode == "cleanup-complete-json" {
				wantStatus = lifecycle.RunComplete
			}
			execute := func(_ context.Context, prepared *lifecycle.PreparedRun, _ lifecycle.LocalOptions) (*lifecycle.Run, error) {
				run := completedPresentationRun(prepared)
				run.Status = wantStatus
				for _, output := range run.Expected {
					expectedRequired = append(expectedRequired, runResultOutput{Name: output.Name, Kind: output.Kind})
				}
				sort.Slice(expectedRequired, func(i, j int) bool { return expectedRequired[i].Name < expectedRequired[j].Name })
				if wantStatus == lifecycle.RunPartial {
					run.Observed = run.Observed[1:2]
				}
				for i := range run.Observed {
					run.Observed[i].Digest = fmt.Sprintf("sha256:%064x", i+1)
				}
				for _, output := range run.Observed {
					expectedObserved = append(expectedObserved, runResultOutput{Name: output.Name, Kind: output.Kind, Digest: output.Digest})
				}
				sort.Slice(expectedObserved, func(i, j int) bool { return expectedObserved[i].Name < expectedObserved[j].Name })
				run.NativeSelection = &factory.NativeSelectionDescription{Platform: "linux/arm64", Native: 5}
				if strings.HasPrefix(mode, "cleanup") {
					return run, cause
				}
				return run, nil
			}
			services := defaultRunPresentationServices()
			services.eligible = func(io.Writer) bool { return true }
			services.show = func(ctx context.Context, _ runpresenter.Options, _ runSnapshotSource, work func(context.Context) error) runpresenter.Result {
				shown := runpresenter.Result{WorkErr: work(ctx)}
				if mode == "presentation-tui" {
					shown.PresentationErr = cause
				}
				return shown
			}
			flags := []string{"--ui=tui"}
			jsonMode := strings.HasSuffix(mode, "-json")
			if jsonMode {
				flags = []string{"--format=json"}
			}
			args := nativePresentationArgs(t, flags...)
			err := localPresentationTestApp(execute, &out, services).RunContext(t.Context(), args)
			assertLifecycleCommandCode(t, err, e.CodeImmutableViolation)
			if jsonMode {
				var result localRunResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Status != wantStatus || !result.RecordAvailable || !result.CleanupIncomplete ||
					result.ExitCode == 0 || result.ExitCode != e.ExitCode(cause) || result.FailureCode != string(e.CodeImmutableViolation) {
					t.Fatalf("lost retained %s or its error fields: %+v", wantStatus, result)
				}
				if !reflect.DeepEqual(result.RequiredOutputs, expectedRequired) {
					t.Fatalf("retained %s required outputs = %+v; want %+v", wantStatus, result.RequiredOutputs, expectedRequired)
				}
				if (len(expectedObserved) == len(expectedRequired)) != (wantStatus == lifecycle.RunComplete) ||
					!reflect.DeepEqual(result.ObservedOutputs, expectedObserved) {
					t.Fatalf("retained %s observed outputs = %+v; want %+v", wantStatus, result.ObservedOutputs, expectedObserved)
				}
			} else if !strings.Contains(out.String(), "native platform: linux/arm64") || !strings.Contains(out.String(), "status: partial") {
				t.Fatalf("partial summary replaced by failure summary: %s", out.String())
			}
		})
	}
}

func TestLocalNativeOnlyDryRunJSONIncludesSelection(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only dry-run requires linux/amd64 or linux/arm64")
	}
	lifecycleCommandRepo(t)
	var out bytes.Buffer
	args := nativePresentationArgs(t, "--native-only", "--dry-run", "--format=json", "--attempts-root", ".nvkr/native-json")
	app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, defaultRunPresentationServices())
	if err := app.RunContext(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	var result localRunResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != lifecycle.RunPending || result.RecordAvailable || len(result.ObservedOutputs) != 0 || result.NativeSelection == nil || result.NativeSelection.Native == 0 || result.NativeSelection.Platform != "linux/"+runtime.GOARCH {
		t.Fatalf("dry-run JSON lost descriptive selection: %+v", result)
	}
}

func nativePresentationArgs(t *testing.T, flags ...string) []string {
	t.Helper()
	catalog, err := filepath.Abs("testdata/catalogs/kubernetes-layered")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	definition := fmt.Sprintf(`apiVersion: nvkr.dev/definition/v5
kind: Definition
metadata: {name: native-test}
catalog: {base: %q}
outputs:
- {name: amd64, platform: linux/amd64, format: executable, components: [containerd]}
- {name: arm64, platform: linux/arm64, format: executable, components: [containerd]}
`, catalog)
	environment := fmt.Sprintf(`apiVersion: nvkr.dev/environment/v1
kind: Environment
metadata: {name: native-test}
toolchainAccess:
  publicRoots: [docker.io/library/golang, example.test/toolchains]
runtime:
  imageLocations:
    nvkr-toolchain-go: example.test/toolchains/go
    nvkr-toolchain-cgo: example.test/toolchains/cgo
utilityPlatform: linux/%[1]s
utilityContainer: golang@sha256:%[2]s
utilityContainers:
  linux/amd64: golang@sha256:%[2]s
  linux/arm64: golang@sha256:%[2]s
`, runtime.GOARCH, strings.Repeat("1", 64))
	for name, raw := range map[string]string{"definition.yaml": definition, "environment.yaml": environment} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	return append([]string{"nvkr", "run", "local", "--definition", "definition.yaml", "--environment", "environment.yaml", "--attempt", "native-test"}, flags...)
}

func TestLocalNativeOnlyHelpListsHostPlatforms(t *testing.T) {
	var out bytes.Buffer
	app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, defaultRunPresentationServices())
	if err := app.RunContext(t.Context(), []string{"nvkr", "run", "local", "--help"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "linux/amd64 or linux/arm64") {
		t.Fatalf("native-only help omits supported hosts: %s", out.String())
	}
}
