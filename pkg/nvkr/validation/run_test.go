// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const fixtureResultID = "0123456789abcdef0123456789abcdef"

var bothSuites = []string{"nvke/nvkectl/contract", "nvke/nvkectl/cli"}

// runFixture wires Run to the shipped registrations, a fake completed Run and
// a fake executor, recording which Run access path was taken.
type runFixture struct {
	t        *testing.T
	run      *fakeRun
	executor *fakeExecutor
	opened   []string
	builds   []BuildRequest
	buildErr error
	userErr  error
	executed []string
}

func newRunFixture(t *testing.T) *runFixture {
	t.Helper()
	run := fixtureRun()
	run.payload = fixturePayload
	run.description.Outputs[0].BuildSubjects[0].Digest = payloadDigest(fixturePayload)
	run.provenance.Outputs[0].Producers[0].Members[0].Digest = payloadDigest(fixturePayload)
	return &runFixture{t: t, run: run, executor: &fakeExecutor{t: t, tick: time.Date(2026, 11, 30, 0, 0, 0, 0, time.FixedZone("PST", -8*3600))}}
}

func (f *runFixture) invocation() invocation {
	return invocation{
		admitUser: func() error { return f.userErr },
		bind: func(p *PreparedValidation, ctx context.Context, attempt string) (*BoundValidation, error) {
			return p.bind(ctx, attempt, opener(f.run, &f.opened))
		},
		build: func(p *PreparedValidation, ctx context.Context, request BuildRequest) (*BoundValidation, error) {
			f.builds = append(f.builds, request)
			if f.buildErr != nil {
				return nil, f.buildErr
			}
			return p.bind(ctx, ".nvkr/runs/"+request.Attempt, opener(f.run, &f.opened))
		},
		execute: func(b *BoundValidation, ctx context.Context, id string, options ExecuteOptions) (SuiteExecution, error) {
			f.executed = append(f.executed, id)
			return b.execute(ctx, id, options, f.executor.executor())
		},
		newID: func() (string, error) { return fixtureResultID, nil },
	}
}

func (f *runFixture) request(selections ...string) Request {
	return Request{Catalog: registrationFixture(f.t), Selections: selections, TestEnvironment: "local",
		Run: ".nvkr/runs/build-001", WorkspaceRoot: f.t.TempDir()}
}

func TestRunRecordsEverySelectedSuite(t *testing.T) {
	f := newRunFixture(t)
	request := f.request(bothSuites...)
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.opened) != 1 || f.opened[0] != request.Run || len(f.builds) != 0 || f.run.closes != 1 {
		t.Fatalf("existing Run not bound once and released: opened=%v builds=%d closes=%d", f.opened, len(f.builds), f.run.closes)
	}
	if result.SchemaVersion != ResultSchemaVersion || result.ID != fixtureResultID || result.Status != ResultPassed ||
		result.TestEnvironment == nil || result.TestEnvironment.Name != "local" || result.Build.Run == nil || *result.Build.Run != (ResultRun{Attempt: "build-001", PlanDigest: f.run.description.PlanDigest, ContentSubject: fixtureContent}) {
		t.Fatalf("unexpected result header: %+v", result)
	}
	if len(result.Suites) != 2 || result.Suites[0].ID != bothSuites[0] || result.Suites[1].ID != bothSuites[1] {
		t.Fatalf("suites not recorded in selection order: %+v", result.Suites)
	}
	prepared := preparedFixture(t).Suites()
	for i, suite := range result.Suites {
		passed := StatusPassed
		if suite.DocumentDigest != "sha256:"+prepared[i].DocumentSHA256 || suite.Execution.State != ExecutionCompleted ||
			suite.Execution.Termination == nil || *suite.Execution.Termination != TerminationExited ||
			suite.Execution.ExitCode == nil || *suite.Execution.ExitCode != 0 ||
			suite.Results.Status == nil || *suite.Results.Status != passed || suite.Cleanup == nil || suite.Cleanup.State != CleanupComplete {
			t.Fatalf("suite %s execution not recorded: %+v", suite.ID, suite)
		}
		if suite.Execution.StartedAt == nil || suite.Execution.StartedAt.Location() != time.UTC || !suite.Execution.FinishedAt.After(*suite.Execution.StartedAt) {
			t.Fatalf("suite %s timing not recorded in UTC: %+v", suite.ID, suite.Execution)
		}
		if len(suite.Inputs) != 1 || suite.Inputs[0] != (ResultInput{Role: "executable", Output: "nvkectl", Component: "nvkectl", Format: "executable", Digest: payloadDigest(fixturePayload)}) ||
			suite.TestOrigin == nil || *suite.TestOrigin != (ResultTestOrigin{Repository: "https://github.com/dsx-ai-factory/nvke", Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40)}) ||
			suite.ExecutionImage == nil || suite.ExecutionImage.Reference != fixtureImage {
			t.Fatalf("suite %s bindings not recorded: %+v", suite.ID, suite)
		}
	}
	// The record is canonical JSON in the ValidationResult shape.
	raw, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	suite := document["suites"].([]any)[0].(map[string]any)
	for _, key := range []string{"id", "documentDigest", "execution", "inputs", "testOrigin", "executionImage", "results", "cleanup"} {
		if _, ok := suite[key]; !ok {
			t.Fatalf("suite record lacks %q: %s", key, raw)
		}
	}
	_, hasAPIVersion := document["apiVersion"]
	_, hasKind := document["kind"]
	if document["schemaVersion"] != ResultSchemaVersion || hasAPIVersion || hasKind || document["build"].(map[string]any)["run"] == nil {
		t.Fatalf("record header: %s", raw)
	}
	// The record names the interpreter that interpreted the output, as ADR-24 §7 requires.
	if interpreter := suite["results"].(map[string]any)["interpreter"]; interpreter != GoTestJSONInterpreter {
		t.Fatalf("results.interpreter must name %s: %s", GoTestJSONInterpreter, raw)
	}
	// Nothing skipped: the optional skip fields are omitted.
	for _, key := range []string{"skipped", "skippedCount"} {
		if _, ok := suite["results"].(map[string]any)[key]; ok {
			t.Fatalf("results.%s recorded without skips: %s", key, raw)
		}
	}
}

// Each suite's record holds the parameter values it received, verbatim, and
// omits the field when the suite declares none.
func TestRunRecordsParameterValues(t *testing.T) {
	f := newRunFixture(t)
	request := f.request(bothSuites...)
	declareParameters(t, request.Catalog, "nvke/nvkectl/contract", "parameters:\n  stage: {default: full}\n  gpu: {default: none}\n")
	request.Parameters = []ParameterValue{{Name: "gpu", Value: ""}}
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"gpu": "", "stage": "full"}; !reflect.DeepEqual(result.Suites[0].Parameters, want) {
		t.Fatalf("parameters %v, want %v", result.Suites[0].Parameters, want)
	}
	raw, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Suites []map[string]json.RawMessage `json:"suites"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if string(document.Suites[0]["parameters"]) != `{"gpu":"","stage":"full"}` {
		t.Fatalf("contract parameters recorded as %s", document.Suites[0]["parameters"])
	}
	if _, ok := document.Suites[1]["parameters"]; ok {
		t.Fatalf("cli declares no parameters but records them: %s", raw)
	}
}

// declareParameters appends a parameters block to one registration of a catalog.
func declareParameters(t *testing.T, catalog, id, block string) {
	t.Helper()
	file := filepath.Join(catalog, filepath.FromSlash(id)+".yaml")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writeCatalogFile(t, file, append(raw, block...))
}

// Skips an interpreter recorded reach the record with their total.
func TestResultRecordsSkippedTests(t *testing.T) {
	suite := preparedFixture(t).Suites()[0]
	skipped := []SkippedTest{{Name: "TestA", Reason: "needs a GPU"}, {Name: "TestB"}}
	record := resultSuite(BoundSuite{PreparedSuite: suite}, SuiteExecution{ID: suite.ID, State: ExecutionCompleted, Status: StatusPassed,
		Interpreter: JUnitXMLInterpreter, Skipped: skipped, SkippedCount: 70})
	raw, err := canonical.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"results":{"interpreter":"junit-xml/v1","skipped":[{"name":"TestA","reason":"needs a GPU"},{"name":"TestB"}],"skippedCount":70,"status":"passed"}`; !strings.Contains(string(raw), want) {
		t.Fatalf("record %s, want %s", raw, want)
	}
}

func TestRunBuildsFirst(t *testing.T) {
	f := newRunFixture(t)
	request := f.request("nvke/nvkectl/contract")
	build := BuildRequest{Definition: "def.yaml", Environment: "env.yaml", Attempt: "build-002", GeneratorVersion: "test"}
	request.Run, request.Build = "", &build
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.builds) != 1 || f.builds[0] != build || len(f.opened) != 1 || f.opened[0] != ".nvkr/runs/build-002" || result.Status != ResultPassed {
		t.Fatalf("build-first did not build, bind and run: builds=%v opened=%v %+v", f.builds, f.opened, result)
	}
	// A failed build binds nothing and writes no record.
	f = newRunFixture(t)
	f.buildErr = e.New(e.CodeBuildFailed, "build failed")
	request.Catalog, request.WorkspaceRoot = registrationFixture(t), t.TempDir()
	result, err = run(t.Context(), request, f.invocation())
	catalogCode(t, err, e.CodeBuildFailed)
	if result != nil || len(f.opened) != 0 || len(f.executed) != 0 {
		t.Fatalf("failed build produced a record or ran suites: %+v", result)
	}
}

func TestRunOverallStatusAndError(t *testing.T) {
	timedOut := e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "container execution canceled")
	for _, tc := range []struct {
		name     string
		results  func(*testing.T) []error // acquisition and test per suite, in selection order
		status   ResultStatus
		code     e.Code // empty: no error
		statuses []SuiteStatus
	}{
		{"all-passed", func(*testing.T) []error { return nil }, ResultPassed, "", []SuiteStatus{StatusPassed, StatusPassed}},
		{"failure-runs-the-rest", func(t *testing.T) []error { return []error{nil, exitStatus(t, 2), nil, nil} },
			ResultFailed, e.CodeBuildFailed, []SuiteStatus{StatusFailed, StatusPassed}},
		{"execution-error-over-failure", func(t *testing.T) []error { return []error{nil, exitStatus(t, 2), nil, exitStatus(t, 127)} },
			ResultExecutionError, e.CodeBuildFailed, []SuiteStatus{StatusFailed, StatusExecutionError}},
		{"first-error-is-returned", func(t *testing.T) []error { return []error{nil, timedOut, nil, exitStatus(t, 2)} },
			ResultExecutionError, e.CodeTimeout, []SuiteStatus{StatusExecutionError, StatusFailed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			f.executor.results = tc.results(t)
			result, err := run(t.Context(), f.request(bothSuites...), f.invocation())
			if tc.code == "" && err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				catalogCode(t, err, tc.code)
			}
			if result == nil || result.Status != tc.status || len(f.executed) != 2 {
				t.Fatalf("status %+v after executing %v", result, f.executed)
			}
			for i, want := range tc.statuses {
				if got := result.Suites[i].Results.Status; got == nil || *got != want {
					t.Fatalf("suite %d status %v, want %s", i, got, want)
				}
				// Only an exit-zero suite is interpreted; a process failure records a
				// null interpreter.
				interpreter := result.Suites[i].Results.Interpreter
				if want == StatusPassed && (interpreter == nil || *interpreter != GoTestJSONInterpreter) {
					t.Fatalf("suite %d interpreter %v for status %s", i, interpreter, want)
				}
				raw, err := canonical.Marshal(result.Suites[i].Results)
				if err != nil {
					t.Fatal(err)
				}
				if want != StatusPassed && (interpreter != nil || !strings.Contains(string(raw), `"interpreter":null`)) {
					t.Fatalf("suite %d recorded %s for status %s", i, raw, want)
				}
			}
		})
	}
}

func TestRunCancellationStopsRemainingSuites(t *testing.T) {
	f := newRunFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.executor.results = []error{nil, e.Wrap(e.CodeTimeout, context.Canceled, "container execution canceled")}
	f.executor.during = func(command pipeline.IsolatedCommand) {
		if command.Offline {
			cancel()
		}
	}
	request := f.request(bothSuites...)
	declareParameters(t, request.Catalog, "nvke/nvkectl/cli", "parameters:\n  stage: {default: full}\n")
	result, err := run(ctx, request, f.invocation())
	catalogCode(t, err, e.CodeTimeout)
	if result == nil || result.Status != ResultCanceled || len(f.executed) != 1 || f.run.closes != 1 {
		t.Fatalf("cancellation did not stop the invocation: %+v executed=%v closes=%d", result, f.executed, f.run.closes)
	}
	first, second := result.Suites[0], result.Suites[1]
	if first.Execution.Termination == nil || *first.Execution.Termination != TerminationCanceled {
		t.Fatalf("canceled suite: %+v", first)
	}
	if second.Execution.State != ExecutionNotStarted || second.Results.Status != nil || second.Results.Reason == "" ||
		second.Execution.Termination != nil || second.Execution.ExitCode != nil || second.Execution.StartedAt != nil ||
		second.Cleanup == nil || second.Cleanup.State != CleanupNotRequired || len(second.Inputs) != 1 {
		t.Fatalf("remaining suite not recorded as not started: %+v", second)
	}
	// A suite that never started still records its resolved configuration.
	if want := map[string]string{"stage": "full"}; !reflect.DeepEqual(second.Parameters, want) {
		t.Fatalf("not-started suite parameters %v, want %v", second.Parameters, want)
	}
	// Canceled between suites, with no suite error, the invocation still fails.
	f = newRunFixture(t)
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	invocation := f.invocation()
	execute := invocation.execute
	invocation.execute = func(b *BoundValidation, ctx context.Context, id string, options ExecuteOptions) (SuiteExecution, error) {
		execution, err := execute(b, ctx, id, options)
		cancel()
		return execution, err
	}
	result, err = run(ctx, f.request(bothSuites...), invocation)
	catalogCode(t, err, e.CodeTimeout)
	if result == nil || result.Status != ResultCanceled || *result.Suites[0].Results.Status != StatusPassed || result.Suites[1].Execution.State != ExecutionNotStarted {
		t.Fatalf("cancellation between suites: %+v", result)
	}
}

// An interruption while the Run is released still cancels the invocation.
func TestRunCancellationDuringRelease(t *testing.T) {
	f := newRunFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.run.onClose = cancel
	result, err := run(ctx, f.request(bothSuites...), f.invocation())
	catalogCode(t, err, e.CodeTimeout)
	if result == nil || result.Status != ResultCanceled || f.run.closes != 1 {
		t.Fatalf("interruption during release not recorded: %+v closes=%d", result, f.run.closes)
	}
}

// A suite refused before it starts records the refusal, not a cancellation,
// including when the caller cancels right after the refusal.
func TestRunRecordsRefusedSuiteReason(t *testing.T) {
	for _, cancelAfter := range []bool{false, true} {
		f := newRunFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		invocation := f.invocation()
		invocation.execute = func(_ *BoundValidation, _ context.Context, id string, _ ExecuteOptions) (SuiteExecution, error) {
			if cancelAfter {
				defer cancel()
			}
			return SuiteExecution{ID: id, State: ExecutionNotStarted}, e.New(e.CodeGateUnmet, "bound Run released")
		}
		result, err := run(ctx, f.request(bothSuites...), invocation)
		cancel()
		catalogCode(t, err, e.CodeGateUnmet)
		want := map[bool]ResultStatus{false: ResultExecutionError, true: ResultCanceled}[cancelAfter]
		first := result.Suites[0]
		if result.Status != want || first.Results.Status != nil || !strings.Contains(first.Results.Reason, "bound Run released") ||
			strings.Contains(first.Results.Reason, "canceled") {
			t.Fatalf("cancelAfter=%t: refused suite reason %+v, status %s", cancelAfter, first.Results, result.Status)
		}
		// A suite never attempted because of the cancellation says so.
		if second := result.Suites[1]; cancelAfter && !strings.Contains(second.Results.Reason, "canceled") {
			t.Fatalf("unattempted suite reason: %+v", second.Results)
		}
	}
}

func TestRunRefusesBeforeWork(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	build := &BuildRequest{Definition: "def.yaml", Environment: "env.yaml", Attempt: "build-002", GeneratorVersion: "test"}
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		change func(*Request, *runFixture)
		code   e.Code
	}{
		{"nil-context", nil, func(*Request, *runFixture) {}, e.CodeUsage},
		{"canceled", canceled, func(*Request, *runFixture) {}, e.CodeTimeout},
		{"run-and-build", t.Context(), func(r *Request, _ *runFixture) { r.Build = build }, e.CodeUsage},
		{"neither-run-nor-build", t.Context(), func(r *Request, _ *runFixture) { r.Run = "" }, e.CodeUsage},
		{"no-workspace-root", t.Context(), func(r *Request, _ *runFixture) { r.WorkspaceRoot = "" }, e.CodeUsage},
		{"no-selection", t.Context(), func(r *Request, _ *runFixture) { r.Selections = nil }, e.CodeUsage},
		{"unknown-suite", t.Context(), func(r *Request, _ *runFixture) { r.Selections = []string{"nvke/other"} }, e.CodeUnsupported},
		// Metadata is checked before any binding, so a refused run never starts a suite.
		{"metadata-key-not-lowercase", t.Context(), func(r *Request, _ *runFixture) { r.Metadata = map[string]string{"Target": "x"} }, e.CodeUsage},
		{"metadata-empty-value", t.Context(), func(r *Request, _ *runFixture) { r.Metadata = map[string]string{"target": ""} }, e.CodeUsage},
		{"metadata-control-character", t.Context(), func(r *Request, _ *runFixture) { r.Metadata = map[string]string{"target": "a\tb"} }, e.CodeUsage},
		{"metadata-over-the-entry-limit", t.Context(), func(r *Request, _ *runFixture) {
			r.Metadata = map[string]string{}
			for i := range MaxMetadataEntries + 1 {
				r.Metadata[fmt.Sprintf("k%02d", i)] = "v"
			}
		}, e.CodeUsage},
		{"unknown-environment", t.Context(), func(r *Request, _ *runFixture) { r.TestEnvironment = "forge" }, e.CodeUnsupported},
		// Parameters are refused before any build, so a misspelled name never runs a suite on its default.
		{"undeclared-parameter", t.Context(), func(r *Request, _ *runFixture) {
			r.Run, r.Build = "", build
			r.Parameters = []ParameterValue{{Name: "dryRun", Value: "true"}}
		}, e.CodeUsage},
		{"missing-parameter", t.Context(), func(r *Request, _ *runFixture) {
			r.Run, r.Build = "", build
			declareParameters(t, r.Catalog, "nvke/nvkectl/cli", "parameters:\n  kube: {}\n")
		}, e.CodeUsage},
		{"root", t.Context(), func(_ *Request, f *runFixture) {
			f.userErr = e.New(e.CodeEngineCapability, "isolated commands must not run as root")
		}, e.CodeEngineCapability},
		{"root-before-build", t.Context(), func(r *Request, f *runFixture) {
			r.Run, r.Build = "", build
			f.userErr = e.New(e.CodeEngineCapability, "isolated commands must not run as root")
		}, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			request := f.request(bothSuites...)
			tc.change(&request, f)
			result, err := run(tc.ctx, request, f.invocation())
			catalogCode(t, err, tc.code)
			if result != nil || len(f.opened) != 0 || len(f.builds) != 0 || len(f.executed) != 0 {
				t.Fatalf("refusal started work: result=%+v opened=%v builds=%v executed=%v", result, f.opened, f.builds, f.executed)
			}
		})
	}
}

func TestRunReportsReleaseFailure(t *testing.T) {
	f := newRunFixture(t)
	f.run.closeErr = e.New(e.CodeGateUnmet, "release failed")
	result, err := run(t.Context(), f.request("nvke/nvkectl/contract"), f.invocation())
	catalogCode(t, err, e.CodeGateUnmet)
	if result == nil || result.Status != ResultExecutionError || *result.Suites[0].Results.Status != StatusPassed {
		t.Fatalf("release failure replaced the record or reads as passed: %+v", result)
	}
}

// A suite that passed but whose cleanup failed never makes the invocation passed.
func TestRunCleanupFailureIsNotPassed(t *testing.T) {
	f := newRunFixture(t)
	invocation := f.invocation()
	invocation.execute = func(_ *BoundValidation, _ context.Context, id string, _ ExecuteOptions) (SuiteExecution, error) {
		return SuiteExecution{ID: id, State: ExecutionCompleted, Status: StatusPassed, Cleanup: CleanupFailed},
			e.New(e.CodeBuildFailed, "removing validation workspace")
	}
	result, err := run(t.Context(), f.request("nvke/nvkectl/contract"), invocation)
	catalogCode(t, err, e.CodeBuildFailed)
	if result == nil || result.Status != ResultExecutionError || *result.Suites[0].Results.Status != StatusPassed {
		t.Fatalf("cleanup failure reads as passed: %+v", result)
	}
}

// A release error never replaces the outcome that decides the exit status: a
// suite error, or the cancellation when no suite failed. It is kept alongside.
func TestRunReleaseErrorIsSecondary(t *testing.T) {
	released := e.New(e.CodeGateUnmet, "release failed")
	for _, tc := range []struct {
		name   string
		setup  func(*testing.T, *runFixture, context.CancelFunc)
		status ResultStatus
		code   e.Code
	}{
		{"canceled-during-release", func(_ *testing.T, f *runFixture, cancel context.CancelFunc) { f.run.onClose = cancel }, ResultCanceled, e.CodeTimeout},
		{"suite-failed", func(t *testing.T, f *runFixture, _ context.CancelFunc) {
			f.executor.results = []error{nil, exitStatus(t, 2)}
		}, ResultExecutionError, e.CodeBuildFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.run.closeErr = released
			tc.setup(t, f, cancel)
			result, err := run(ctx, f.request("nvke/nvkectl/contract"), f.invocation())
			catalogCode(t, err, tc.code)
			if result == nil || result.Status != tc.status || !errors.Is(err, released) {
				t.Fatalf("status %v, error %v", result, err)
			}
		})
	}
}

// A reason quoting invalid UTF-8, such as a path, still yields a canonical record.
func TestRunKeepsReasonsValidUTF8(t *testing.T) {
	f := newRunFixture(t)
	invocation := f.invocation()
	invocation.execute = func(_ *BoundValidation, _ context.Context, id string, _ ExecuteOptions) (SuiteExecution, error) {
		return SuiteExecution{ID: id, State: ExecutionNotStarted}, e.New(e.CodeBuildFailed, "creating /work/\xffbad")
	}
	result, _ := run(t.Context(), f.request("nvke/nvkectl/contract"), invocation)
	if _, err := canonical.Marshal(result); err != nil {
		t.Fatalf("record not canonical: %v", err)
	}
	if reason := result.Suites[0].Results.Reason; !strings.Contains(reason, "/work/\uFFFDbad") {
		t.Fatalf("reason %q", reason)
	}
}

func TestRandomResultID(t *testing.T) {
	first, err := randomResultID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := randomResultID()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(first) || first == second {
		t.Fatalf("IDs %q %q", first, second)
	}
}

// The production wiring refuses before any Run access or container work.
func TestRunProductionRefusesBeforeWork(t *testing.T) {
	_, err := Run(t.Context(), Request{Catalog: registrationFixture(t), Selections: bothSuites, TestEnvironment: "local",
		Run: ".nvkr/runs/build-001", Build: &BuildRequest{}, WorkspaceRoot: t.TempDir()})
	catalogCode(t, err, e.CodeUsage)
	var status *exec.ExitError
	if errors.As(err, &status) {
		t.Fatal("refusal reached execution")
	}
}

func TestRunRecordsMetadata(t *testing.T) {
	f := newRunFixture(t)
	request := f.request(bothSuites...)
	request.Metadata = map[string]string{"target": "e2e/forge-gb200-amd64-ubuntu-24.04-kube-1.36", "note": "a=b"}
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	// The record owns its metadata: a caller that changes its map later changes nothing.
	request.Metadata["target"] = "changed"
	if want := "e2e/forge-gb200-amd64-ubuntu-24.04-kube-1.36"; result.Metadata["target"] != want || len(result.Metadata) != 2 {
		t.Fatalf("metadata %v, want the request's entries as supplied", result.Metadata)
	}
	raw, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"metadata":{"note":"a=b","target":"e2e/forge-gb200-amd64-ubuntu-24.04-kube-1.36"}`) ||
		!strings.Contains(string(raw), `"schemaVersion":"nvkr.dev/validation-result/v2"`) {
		t.Fatalf("record: %s", raw)
	}
	t.Run("a run without metadata records none", func(t *testing.T) {
		f := newRunFixture(t)
		result, err := run(t.Context(), f.request(bothSuites...), f.invocation())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := canonical.Marshal(result)
		if err != nil || strings.Contains(string(raw), `"metadata"`) || result.Metadata != nil {
			t.Fatalf("record: %s, %v", raw, err)
		}
	})
}

// Suite parameters are data, so a record whose parameter names differ only by case
// is one that NVKR produces and DecodeResult reads.
func TestRunResultWithCaseDistinctParametersDecodes(t *testing.T) {
	root := t.TempDir()
	raw := shippedContract(t)
	if !bytes.Contains(raw, []byte("timeout: 30m")) {
		t.Fatal("shipped contract no longer declares its timeout")
	}
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"),
		bytes.Replace(raw, []byte("timeout: 30m"), []byte("timeout: 30m\nparameters:\n  dryRun: {default: a}\n  dryrun: {default: b}"), 1))
	f := newRunFixture(t)
	request := f.request("nvke/nvkectl/contract")
	request.Catalog = root
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Suites[0].Parameters; got["dryRun"] != "a" || got["dryrun"] != "b" {
		t.Fatalf("parameters %v", got)
	}
	encoded, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeResult(encoded)
	if err != nil || !reflect.DeepEqual(decoded.Result.Suites[0].Parameters, result.Suites[0].Parameters) {
		t.Fatalf("a record NVKR produced did not decode with both parameters: %v", err)
	}
}

// A record NVKR produces is one DecodeResult reads, with every field NVKR binds
// on the wire.

func TestRunResultDecodes(t *testing.T) {
	f := newRunFixture(t)
	request := f.request(bothSuites...)
	request.Metadata = map[string]string{"target": "e2e/a"}
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	for i := range result.Suites {
		for _, field := range []string{"documentDigest", "inputs", "testOrigin", "executionImage", "cleanup", "results.interpreter"} {
			if path := fmt.Sprintf("suites.%d.%s", i, field); decoded.Presence(path) != Value {
				t.Errorf("%s is not on the wire of a record NVKR produced", path)
			}
		}
	}
	if decoded.Presence("testEnvironment") != Value || decoded.Presence("build.run") != Value || decoded.Result.Metadata["target"] != "e2e/a" {
		t.Fatalf("decoded header %+v", decoded.Result)
	}
}
