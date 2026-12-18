// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"regexp"
	"strconv"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// MaxResultBytes bounds a ValidationResult document a reader will decode.
const MaxResultBytes = 4 << 20

// ReportFormatJUnitXML is the only report format a result names (ADR-35).
const ReportFormatJUnitXML = "junit-xml"

var reportDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// sourceCommit is a Git commit ID in lowercase hex, as provenance records it.
var sourceCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Presence says whether a field was on the wire. A Go value cannot tell an absent
// field from a null one, and the contract for a result an executor outside NVKR
// reports does: a field it must omit is refused even as null.
type Presence int

// Presences.
const (
	Absent Presence = iota
	Null
	Value
)

// DecodedResult is a ValidationResult read from bytes that something else wrote,
// with the fields that were on the wire.
type DecodedResult struct {
	Result Result
	fields map[string]Presence
}

// Presence reports a field by its path from the document root. Object members are
// joined by '.' and an array element is its index, as in "build.run",
// "suites.0.cleanup" or "suites.0.results.interpreter". A path that is not on the
// wire is Absent, and so is the child of a field that is null.
func (d DecodedResult) Presence(path string) Presence { return d.fields[path] }

// DecodeResult reads a version 2 ValidationResult. The bytes need not be canonical,
// because an executor outside NVKR writes its own, but they must be valid UTF-8
// with no duplicate member name and nothing after the document, and every member
// must be a field the schema knows by its exact name, of its type. Keys of a map
// such as a suite's parameters are data, so two that differ only by case are
// distinct. The result must be of this version and its enumerations, metadata and
// report reference must be valid, and a report reference must state its length. It checks what a result is. What a result must hold or
// omit for the executor that produced it is the publisher's table, which reads
// Presence. Every refusal is a coded error whose text names no value from the
// document.
func DecodeResult(raw []byte) (DecodedResult, error) {
	if len(raw) > MaxResultBytes {
		return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result is larger than %d bytes", MaxResultBytes)
	}
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result is not one valid JSON document with distinct member names")
	}
	var result Result
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result does not match its schema")
	}
	if err := canonical.RejectFieldAliases(raw, &result); err != nil {
		return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result has a member that matches a field only by case")
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result is not a JSON object")
	}
	if _, ok := generic.(map[string]any); !ok {
		return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result is not a JSON object")
	}
	fields := map[string]Presence{}
	walkPresence("", generic, fields)
	if problem := resultProblem(result); problem != "" {
		return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result %s", problem)
	}
	// A length of zero is a valid empty report, so only the wire shows that it was stated.
	for i, suite := range result.Suites {
		if suite.Results.TestReport != nil && fields["suites."+strconv.Itoa(i)+".results.testReport.byteLength"] != Value {
			return DecodedResult{}, e.New(e.CodeVerifyFailed, "a validation result has a suite whose report reference states no length")
		}
	}
	return DecodedResult{Result: result, fields: fields}, nil
}

// walkPresence records every object member and array element below value.
func walkPresence(path string, value any, fields map[string]Presence) {
	child := func(name string, v any) {
		next := name
		if path != "" {
			next = path + "." + name
		}
		if v == nil {
			fields[next] = Null
			return
		}
		fields[next] = Value
		walkPresence(next, v, fields)
	}
	switch typed := value.(type) {
	case map[string]any:
		for name, v := range typed {
			child(name, v)
		}
	case []any:
		for i, v := range typed {
			child(strconv.Itoa(i), v)
		}
	}
}

// resultProblem says what is wrong with a decoded result, or returns "".
func resultProblem(r Result) string {
	switch {
	case r.SchemaVersion != ResultSchemaVersion:
		return "is not of schema version " + ResultSchemaVersion
	case !validText(r.ID):
		return "has no valid id"
	}
	switch r.Status {
	case ResultCanceled, ResultExecutionError, ResultFailed, ResultPassed:
	default:
		return "has an unknown status"
	}
	if problem := metadataProblem(r.Metadata); problem != "" {
		return "metadata " + problem
	}
	for i := range r.Suites {
		if problem := suiteProblem(r.Suites[i]); problem != "" {
			return "has a suite that " + problem
		}
	}
	return ""
}

func suiteProblem(s ResultSuite) string {
	switch {
	case !validText(s.ID):
		return "has no valid id"
	case !knownState(s.Execution.State):
		return "has an unknown execution state"
	case s.Execution.Termination != nil && !knownTermination(*s.Execution.Termination):
		return "has an unknown termination"
	case s.Results.Status != nil && !knownSuiteStatus(*s.Results.Status):
		return "has an unknown verdict"
	case s.Cleanup != nil && !knownCleanup(s.Cleanup.State):
		return "has an unknown cleanup state"
	}
	for _, mismatch := range s.SourceMismatches {
		if !validText(mismatch.Repository) || !validText(mismatch.Role) || !validText(mismatch.Component) || !sourceCommit.MatchString(mismatch.Commit) {
			return "names a source mismatch without a repository, role, component and commit"
		}
	}
	if report := s.Results.TestReport; report != nil {
		switch {
		case report.Format != ReportFormatJUnitXML:
			return "names a report of an unknown format"
		case !fs.ValidPath(report.Path) || report.Path == "." || !validText(report.Path):
			return "names a report path that is not relative to the reports directory"
		case !reportDigest.MatchString(report.Digest):
			return "names a report digest that is not sha256 in lowercase hex"
		case report.ByteLength < 0:
			return "names a report of negative length"
		}
	}
	return ""
}

func knownState(s ExecutionState) bool {
	return s == ExecutionNotStarted || s == ExecutionPreparing || s == ExecutionRunning || s == ExecutionCompleted
}

func knownTermination(t Termination) bool {
	return t == TerminationExited || t == TerminationLaunchError || t == TerminationTimeout || t == TerminationCanceled
}

func knownSuiteStatus(s SuiteStatus) bool {
	return s == StatusPassed || s == StatusFailed || s == StatusExecutionError
}

func knownCleanup(c CleanupState) bool {
	return c == CleanupNotRequired || c == CleanupComplete || c == CleanupFailed
}
