// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// ResultSchemaVersion identifies a ValidationResult. It is a generated record,
// so it carries schemaVersion and no kind (ADR-01). Version 2 adds metadata and a
// suite's report reference, and makes optional the fields that describe what NVKR
// bound and observed, so an executor outside NVKR can report a result (ADR-35).
const ResultSchemaVersion = "nvkr.dev/validation-result/v2"

// Request is one validation invocation: ordered selections from one catalog,
// one test environment, and either an existing completed Run or a Run to build
// first. Exactly one of Run and Build is set.
type Request struct {
	Catalog         string
	Selections      []string
	TestEnvironment string
	// Parameters supplies run-scoped values by name; each selected suite
	// receives the names it declares. Values are recorded verbatim in every
	// selected suite's result, even one that does not run, so they must not
	// carry secrets.
	Parameters []ParameterValue
	// Metadata is recorded verbatim in the result: facts about the run that the
	// schema does not model, such as the plan target it ran. It is bounded by
	// metadataProblem, carries no authority and must not carry secrets.
	Metadata map[string]string
	// Run is an existing completed local attempt directory.
	Run string
	// Build compiles and builds a new local Run before binding it.
	Build *BuildRequest
	// WorkspaceRoot receives each suite's private workspace.
	WorkspaceRoot string
	// Stdout and Stderr receive the suites' raw output unchanged; nil discards it.
	// As with ExecuteOptions, writes must not block indefinitely.
	Stdout, Stderr io.Writer
}

// ResultStatus is an invocation's overall verdict.
type ResultStatus string

// Overall verdicts, in precedence order: a canceled invocation is canceled,
// then any execution error, failed cleanup or failed release of the Run is an
// execution error, then any failure; otherwise every suite passed and cleaned
// up and the Run was released.
const (
	ResultCanceled       ResultStatus = "canceled"
	ResultExecutionError ResultStatus = "execution-error"
	ResultFailed         ResultStatus = "failed"
	ResultPassed         ResultStatus = "passed"
)

// Result is a ValidationResult: one completed Run, the admitted test
// environment and every selected suite's execution, verdict and cleanup. It is
// a diagnostic description, not evidence. Fields are added within this version
// only as optional fields omitted when unset (ADR-01). A result NVKR produced
// carries every field. One an executor outside NVKR reported omits what NVKR
// did not bind: its build.run is null, and it has no test environment (ADR-35).
type Result struct {
	SchemaVersion   string                 `json:"schemaVersion"`
	ID              string                 `json:"id"`
	Build           ResultBuild            `json:"build"`
	TestEnvironment *ResultTestEnvironment `json:"testEnvironment,omitempty"`
	Status          ResultStatus           `json:"status"`
	Metadata        map[string]string      `json:"metadata,omitempty"`
	Suites          []ResultSuite          `json:"suites"`
}

// ResultBuild names the completed Run the suites tested. Run is null when no
// Run was bound; today a record is printed only for a bound Run.
type ResultBuild struct {
	Run *ResultRun `json:"run"`
}

// ResultRun is the bound Run's attempt, Plan digest and committed content.
type ResultRun struct {
	Attempt        string `json:"attempt"`
	PlanDigest     string `json:"planDigest"`
	ContentSubject string `json:"contentSubject"`
}

// ResultTestEnvironment names the admitted test environment.
type ResultTestEnvironment struct {
	Name string `json:"name"`
}

// ResultSuite records one selected suite. DocumentDigest is the SHA-256 of its
// registration file's exact bytes. Parameters holds the suite's resolved
// parameter values, verbatim: those supplied or defaulted for each parameter it
// declares, whether or not the suite ran or a command referenced them. It is
// configuration, not evidence that a value reached a command, and is omitted
// when the suite declares none.
type ResultSuite struct {
	ID             string            `json:"id"`
	DocumentDigest string            `json:"documentDigest,omitempty"`
	Parameters     map[string]string `json:"parameters,omitempty"`
	Execution      ResultExecution   `json:"execution"`
	Inputs         []ResultInput     `json:"inputs,omitempty"`
	TestOrigin     *ResultTestOrigin `json:"testOrigin,omitempty"`
	// SourceMismatches lists every input of each repository whose inputs were
	// built at more than one commit. The verdict still comes from the tests.
	SourceMismatches []ResultSourceMismatch `json:"sourceMismatches,omitempty"`
	ExecutionImage   *ResultImage           `json:"executionImage,omitempty"`
	Results          ResultVerdict          `json:"results"`
	Cleanup          *ResultCleanup         `json:"cleanup,omitempty"`
}

// ResultExecution is how far a suite ran and how its command ended. Fields
// that were not observed are null.
type ResultExecution struct {
	State       ExecutionState `json:"state"`
	Termination *Termination   `json:"termination"`
	ExitCode    *int           `json:"exitCode"`
	StartedAt   *time.Time     `json:"startedAt"`
	FinishedAt  *time.Time     `json:"finishedAt"`
}

// ResultInput is one input role and the exact bytes it bound.
type ResultInput struct {
	Role      string `json:"role"`
	Output    string `json:"output"`
	Component string `json:"component"`
	Format    string `json:"format"`
	Digest    string `json:"digest"`
}

// ResultTestOrigin is the exact source the suite's tests came from.
// ResultSourceMismatch is an input role whose component was built from
// Repository at Commit, where the suite's inputs from Repository were built at
// more than one commit.
type ResultSourceMismatch struct {
	Repository string `json:"repository"`
	Role       string `json:"role"`
	Component  string `json:"component"`
	Commit     string `json:"commit"`
}

type ResultTestOrigin struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Tree       string `json:"tree"`
}

// ResultImage is the digest-pinned image the suite ran in.
type ResultImage struct {
	Reference string `json:"reference"`
}

// ResultVerdict is a suite's verdict; Status is null when the suite never ran.
// Interpreter names the versioned result interpreter that interpreted the
// output, even when a later execution error replaced its verdict; it is null
// when none did, and a result an executor outside NVKR reported omits it.
// Skipped lists the first skipped tests the interpreter
// recorded, and SkippedCount how many it found; both are omitted when it
// recorded none. TestReport names the report the suite wrote, and is omitted
// when it wrote none.
type ResultVerdict struct {
	Status       *SuiteStatus        `json:"status"`
	Reason       string              `json:"reason,omitempty"`
	Interpreter  *string             `json:"interpreter"`
	TestReport   *ResultReport       `json:"testReport,omitempty"`
	Skipped      []ResultSkippedTest `json:"skipped,omitempty"`
	SkippedCount int                 `json:"skippedCount,omitempty"`
}

// ResultReport names one report a suite wrote. Path is relative to the reports
// directory, Digest is sha256:<hex> of the report's exact bytes and ByteLength is
// their count, so a reader can check the bytes it later receives.
type ResultReport struct {
	Format     string `json:"format"`
	Path       string `json:"path"`
	Digest     string `json:"digest"`
	ByteLength int64  `json:"byteLength"`
}

// ResultSkippedTest is a skipped test and the reason its results gave.
type ResultSkippedTest struct {
	Name   string `json:"name"`
	Reason string `json:"reason,omitempty"`
}

// ResultCleanup records whether the suite's owned resources were removed.
type ResultCleanup struct {
	State CleanupState `json:"state"`
}

// invocation is the Run binding, building and suite execution Run delegates to.
type invocation struct {
	admitUser func() error
	bind      func(*PreparedValidation, context.Context, string) (*BoundValidation, error)
	build     func(*PreparedValidation, context.Context, BuildRequest) (*BoundValidation, error)
	execute   func(*BoundValidation, context.Context, string, ExecuteOptions) (SuiteExecution, error)
	newID     func() (string, error)
}

// Run prepares the selections, refuses root, binds the existing Run or builds
// and binds a new one, then executes every selected suite in order, even after
// a failure; once the context ends, remaining suites are recorded as not
// started. Refusals and a failed build return no Result. Otherwise the Run is
// released, and then the context is sampled once: the invocation is canceled
// if cancellation arrived by that sample, including during release. The Result
// is returned with the first error a suite returned, otherwise a timeout error
// when the invocation was canceled, otherwise the release error; a release
// error that is not primary is joined to it. The error is nil only when every
// suite passed and cleaned up and the Run was released.
func Run(ctx context.Context, request Request) (*Result, error) {
	return run(ctx, request, invocation{
		admitUser: pipeline.AdmitIsolatedCommandUser,
		bind:      (*PreparedValidation).Bind,
		build:     (*PreparedValidation).Build,
		execute:   (*BoundValidation).Execute,
		newID:     randomResultID,
	})
}

func run(ctx context.Context, request Request, x invocation) (*Result, error) {
	if ctx == nil {
		return nil, usage("validation requires context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "validation canceled before preparation")
	}
	if (request.Run == "") == (request.Build == nil) {
		return nil, usage("validation requires exactly one of an existing Run or a build")
	}
	if !pathText(request.WorkspaceRoot) {
		return nil, usage("validation requires a workspace root")
	}
	if problem := metadataProblem(request.Metadata); problem != "" {
		return nil, usage("validation metadata " + problem)
	}
	prepared, err := Prepare(ctx, request.Catalog, request.Selections, request.TestEnvironment, request.Parameters)
	if err != nil {
		return nil, err
	}
	// Suites never run as root; refuse before building or opening the Run.
	if err := x.admitUser(); err != nil {
		return nil, err
	}
	id, err := x.newID()
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "creating validation result ID")
	}
	var bound *BoundValidation
	if request.Build != nil {
		bound, err = x.build(prepared, ctx, *request.Build)
	} else {
		bound, err = x.bind(prepared, ctx, request.Run)
	}
	if err != nil {
		return nil, err
	}
	boundRun := ResultRun(bound.Run())
	result := &Result{SchemaVersion: ResultSchemaVersion, ID: id,
		Build:           ResultBuild{Run: &boundRun},
		TestEnvironment: &ResultTestEnvironment{Name: prepared.Environment()},
		Metadata:        maps.Clone(request.Metadata)}
	options := ExecuteOptions{WorkspaceRoot: request.WorkspaceRoot, Stdout: request.Stdout, Stderr: request.Stderr}
	for _, suite := range bound.Suites() {
		reportSourceMismatches(request.Stderr, suite)
	}
	var firstErr error
	for _, suite := range bound.Suites() {
		execution := SuiteExecution{ID: suite.ID, State: ExecutionNotStarted}
		if ctx.Err() == nil {
			execution, err = x.execute(bound, ctx, suite.ID, options)
			if err != nil && firstErr == nil {
				firstErr = err
			}
			// A suite refused before it started keeps its own cause, even when
			// cancellation follows; only suites never attempted say "canceled".
			if err != nil && execution.State == ExecutionNotStarted && execution.Reason == "" {
				execution.Reason = "not started: " + err.Error()
			}
		}
		result.Suites = append(result.Suites, resultSuite(suite, execution))
	}
	// Release, then sample cancellation once: this is where the invocation ends.
	var releaseErr error
	if err := bound.Close(); err != nil {
		releaseErr = keepCode(err, "releasing the bound Run")
	}
	stopped := ctx.Err()
	result.Status = overallStatus(stopped != nil, releaseErr == nil, result.Suites)
	if firstErr == nil && stopped != nil {
		firstErr = e.Wrap(e.CodeTimeout, stopped, "validation canceled")
	}
	switch {
	case releaseErr == nil:
	case firstErr == nil:
		firstErr = releaseErr
	default:
		firstErr = errors.Join(firstErr, releaseErr)
	}
	return result, firstErr
}

// reportSourceMismatches writes one error naming, by repository, every input of
// suite from a repository whose inputs were built at more than one commit. The
// suite still runs; its result records the same list.
func reportSourceMismatches(w io.Writer, suite BoundSuite) {
	if w == nil || len(suite.SourceMismatches) == 0 {
		return
	}
	var groups []string
	for i := 0; i < len(suite.SourceMismatches); {
		repository := cleanRepository(suite.SourceMismatches[i].Repository)
		var parts []string
		for ; i < len(suite.SourceMismatches) && cleanRepository(suite.SourceMismatches[i].Repository) == repository; i++ {
			mismatch := suite.SourceMismatches[i]
			parts = append(parts, fmt.Sprintf("%s (%s) at %s", mismatch.Role, mismatch.Component, mismatch.Commit))
		}
		groups = append(groups, repository+": "+strings.Join(parts, ", "))
	}
	_, _ = fmt.Fprintf(w, "error: suite %q: inputs from one repository built at different commits: %s\n",
		suite.ID, strings.Join(groups, "; "))
}

func overallStatus(canceled, released bool, suites []ResultSuite) ResultStatus {
	if canceled {
		return ResultCanceled
	}
	if !released {
		return ResultExecutionError
	}
	status := ResultPassed
	for _, suite := range suites {
		switch {
		case suite.Results.Status == nil || *suite.Results.Status == StatusExecutionError || (suite.Cleanup != nil && suite.Cleanup.State == CleanupFailed):
			return ResultExecutionError
		case *suite.Results.Status == StatusFailed:
			status = ResultFailed
		}
	}
	return status
}

func resultSuite(suite BoundSuite, execution SuiteExecution) ResultSuite {
	record := ResultSuite{ID: suite.ID, DocumentDigest: "sha256:" + suite.DocumentSHA256, Parameters: maps.Clone(suite.ParameterValues),
		Execution: ResultExecution{State: execution.State, ExitCode: execution.ExitCode,
			StartedAt: timestamp(execution.StartedAt), FinishedAt: timestamp(execution.FinishedAt)},
		TestOrigin:     &ResultTestOrigin{Repository: suite.TestOrigin.Repository, Commit: suite.TestOrigin.Commit, Tree: suite.TestOrigin.Tree},
		ExecutionImage: &ResultImage{Reference: suite.Image},
		// Reasons can quote paths; keep the record valid canonical JSON.
		Results: ResultVerdict{Reason: strings.ToValidUTF8(execution.Reason, "\uFFFD")},
		Cleanup: &ResultCleanup{State: execution.Cleanup}}
	if execution.Termination != "" {
		termination := execution.Termination
		record.Execution.Termination = &termination
	}
	if execution.Status != "" {
		status := execution.Status
		record.Results.Status = &status
	}
	if execution.Interpreter != "" {
		interpreter := execution.Interpreter
		record.Results.Interpreter = &interpreter
	}
	for _, skipped := range execution.Skipped {
		record.Results.Skipped = append(record.Results.Skipped, ResultSkippedTest(skipped))
	}
	record.Results.SkippedCount = execution.SkippedCount
	if execution.State == ExecutionNotStarted && execution.Reason == "" {
		record.Results.Reason = "not started: validation was canceled"
	}
	if record.Cleanup.State == "" {
		record.Cleanup.State = CleanupNotRequired
	}
	for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
		input := suite.Inputs[role]
		record.Inputs = append(record.Inputs, ResultInput{Role: role, Output: input.Output, Component: input.Component, Format: input.Format, Digest: input.Digest})
	}
	for _, mismatch := range suite.SourceMismatches {
		record.SourceMismatches = append(record.SourceMismatches, ResultSourceMismatch(mismatch))
	}
	return record
}

func timestamp(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	utc := t.UTC()
	return &utc
}

func randomResultID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", errors.Join(errors.New("reading random bytes"), err)
	}
	return hex.EncodeToString(raw[:]), nil
}
