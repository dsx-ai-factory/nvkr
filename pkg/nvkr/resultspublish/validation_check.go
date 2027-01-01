// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish

import (
	"errors"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

// metadataTarget is the result's metadata key that names the plan target it ran.
const metadataTarget = "target"

// resultRule is one executor's row of the result table (ADR-35 section 1): the
// result fields it must hold, those it must hold as null, and those it must omit,
// even as null. Paths are DecodedResult presence paths, with suites.0 the one suite.
type resultRule struct {
	required, null, omitted []string
}

// resultRules holds an entry for each executor a planner produces (ADR-32 section
// 4). A target of any other executor is refused, since nothing says what its
// result must hold.
var resultRules = map[string]resultRule{
	validationplan.ExecutorNVKEE2EGoTest: {
		required: []string{"metadata.target", "suites.0.execution.startedAt", "suites.0.execution.finishedAt", "suites.0.results.status"},
		null:     []string{"build.run"},
		omitted: []string{"testEnvironment", "suites.0.documentDigest", "suites.0.inputs", "suites.0.testOrigin",
			"suites.0.executionImage", "suites.0.cleanup", "suites.0.results.interpreter"},
	},
}

// CheckedValidation is a validation result checked against its plan target: the
// TestGrid build it publishes, with no run identity or dashboard yet, and the
// report the result names, which the caller reads from the reports directory.
type CheckedValidation struct {
	Build ValidationBuild
	// Report is the result's report reference, or nil when it names none.
	Report *validation.ResultReport
}

// CheckValidation checks the result of running one target of a validation plan
// before anything is published (ADR-35 sections 1 and 3). It decodes the plan and
// finds the target, admits the target's executor and id, decodes the result, and
// holds it to its executor's row of the result table and to the status rules. It
// returns the build the result publishes. A plan that does not decode keeps the
// plan's own code. An unknown target id is CodeUsage. An executor with no row, or
// a target id that metadata cannot carry, is CodeUnsupported. Any other refusal is
// CodeVerifyFailed. Its messages name no value from the plan or the result.
func CheckValidation(plan []byte, targetID string, result []byte) (checked CheckedValidation, err error) {
	decodedPlan, err := validationplan.DecodePlan(plan)
	if err != nil {
		return CheckedValidation{}, planRefusal(err)
	}
	target, ok := decodedPlan.Target(targetID)
	if !ok {
		return CheckedValidation{}, e.New(e.CodeUsage, "the validation plan lists no such target")
	}
	rule, ok := resultRules[target.Executor]
	if !ok {
		return CheckedValidation{}, e.New(e.CodeUnsupported, "the target's executor has no entry in the validation result table")
	}
	if !validation.ValidMetadataValue(targetID) {
		return CheckedValidation{}, e.New(e.CodeUnsupported, "the target id cannot be carried as a metadata value")
	}
	decoded, err := validation.DecodeResult(result)
	if err != nil {
		return CheckedValidation{}, err
	}
	r := decoded.Result
	if len(r.Suites) != 1 || r.Suites[0].ID != target.Inputs.Suite {
		return CheckedValidation{}, e.New(e.CodeVerifyFailed, "the validation result does not hold exactly the target's one suite")
	}
	for _, path := range rule.required {
		if decoded.Presence(path) != validation.Value {
			return CheckedValidation{}, e.New(e.CodeVerifyFailed, "the validation result lacks a field its executor requires")
		}
	}
	for _, path := range rule.null {
		switch decoded.Presence(path) {
		case validation.Null:
		case validation.Absent:
			return CheckedValidation{}, e.New(e.CodeVerifyFailed, "the validation result omits a field its executor requires to be present and null")
		default:
			return CheckedValidation{}, e.New(e.CodeVerifyFailed, "the validation result sets a field its executor requires to be null")
		}
	}
	for _, path := range rule.omitted {
		if decoded.Presence(path) != validation.Absent {
			return CheckedValidation{}, e.New(e.CodeVerifyFailed, "the validation result holds a field its executor must omit")
		}
	}
	if r.Metadata[metadataTarget] != targetID {
		return CheckedValidation{}, e.New(e.CodeVerifyFailed, "the validation result names another target")
	}
	suite := r.Suites[0]
	if r.Status == validation.ResultCanceled || suite.Execution.State != validation.ExecutionCompleted {
		return CheckedValidation{}, e.New(e.CodeVerifyFailed, "the validation result is canceled or its suite did not run to its end")
	}
	if err := checkStatuses(r.Status, suite); err != nil {
		return CheckedValidation{}, err
	}
	return CheckedValidation{
		Build: ValidationBuild{TargetID: targetID, Suite: suite.ID, Release: decodedPlan.Release.Reference,
			Verdict: Verdict(r.Status), Started: *suite.Execution.StartedAt, Finished: *suite.Execution.FinishedAt},
		Report: suite.Results.TestReport,
	}, nil
}

// planRefusal keeps the code of a plan that does not decode or validate and
// replaces its message, which can quote a schema version or a target id from the
// plan, with fixed text. The cause is not kept, so it is never printed.
func planRefusal(err error) error {
	code := e.CodeVerifyFailed
	var coded *e.Error
	if errors.As(err, &coded) {
		code = coded.Code
	}
	return e.New(code, "the validation plan does not decode or validate")
}

// checkStatuses refuses an overall status and a suite verdict that disagree as
// ADR-35 section 1 states for nvke-e2e-gotest: the overall status equals the
// suite's, a passed suite has no nonzero exit code and no termination other than
// exited, and a failed suite has no exit code of zero.
func checkStatuses(overall validation.ResultStatus, suite validation.ResultSuite) error {
	status := *suite.Results.Status
	if string(overall) != string(status) {
		return e.New(e.CodeVerifyFailed, "the validation result's overall status differs from its suite's")
	}
	code := suite.Execution.ExitCode
	switch {
	case status == validation.StatusPassed && code != nil && *code != 0:
		return e.New(e.CodeVerifyFailed, "a passed validation suite reports a nonzero exit code")
	case status == validation.StatusPassed && suite.Execution.Termination != nil && *suite.Execution.Termination != validation.TerminationExited:
		return e.New(e.CodeVerifyFailed, "a passed validation suite reports a termination other than exited")
	case status == validation.StatusFailed && code != nil && *code == 0:
		return e.New(e.CodeVerifyFailed, "a failed validation suite reports an exit code of zero")
	}
	return nil
}
