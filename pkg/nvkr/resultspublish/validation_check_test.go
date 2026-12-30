// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/resultspublish"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

const (
	checkRelease = "registry.example.test/nvkr/releases@sha256:" + "1111111111111111111111111111111111111111111111111111111111111111"
	checkTarget  = "e2e/forge-gb200"
	// otherTarget runs the same suite as checkTarget, so only metadata.target tells
	// their results apart.
	otherTarget = "e2e/forge-h100"
	checkSuite  = "nvke/e2e"
)

func e2eTarget(id string) validationplan.Target {
	return validationplan.Target{ID: id, Executor: validationplan.ExecutorNVKEE2EGoTest,
		Inputs: validationplan.Inputs{Suite: checkSuite, TestEnv: "forge", Components: map[string]validationplan.Component{
			"cli": {Reference: "registry.example.test/nvkectl@sha256:" + strings.Repeat("a", 64), Origin: validationplan.OriginRelease}}},
		Source: validationplan.Source{Planner: "nvke-qualify"}}
}

func encodedPlanOf(t *testing.T, targets ...validationplan.Target) []byte {
	t.Helper()
	raw, err := validationplan.Plan{SchemaVersion: validationplan.SchemaVersion, QualificationAuthority: validationplan.AuthorityNone,
		Release: validationplan.ReleaseRef{Reference: checkRelease}, Targets: targets}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func checkPlan(t *testing.T) []byte {
	return encodedPlanOf(t, e2eTarget(checkTarget), e2eTarget(otherTarget))
}

// e2eResult is an nvke-e2e-gotest result as its executor's job writes one: a
// passed suite with a report, and none of the fields NVKR binds.
func e2eResult() map[string]any {
	return map[string]any{
		"schemaVersion": validation.ResultSchemaVersion,
		"id":            "0123456789abcdef0123456789abcdef",
		"build":         map[string]any{"run": nil},
		"status":        "passed",
		"metadata":      map[string]any{"target": checkTarget},
		"suites": []any{map[string]any{
			"id": checkSuite,
			"execution": map[string]any{"state": "completed", "exitCode": 0,
				"startedAt": "2026-12-15T10:00:00Z", "finishedAt": "2026-12-15T11:00:00Z"},
			"results": map[string]any{"status": "passed", "testReport": map[string]any{
				"format": "junit-xml", "path": "junit.xml", "digest": "sha256:" + strings.Repeat("b", 64), "byteLength": 1024}},
		}},
	}
}

func suiteOf(d map[string]any) map[string]any     { return d["suites"].([]any)[0].(map[string]any) }
func executionOf(d map[string]any) map[string]any { return suiteOf(d)["execution"].(map[string]any) }
func resultsOf(d map[string]any) map[string]any   { return suiteOf(d)["results"].(map[string]any) }

func encodedResult(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCheckValidationReturnsTheBuildAResultPublishes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(map[string]any)
		verdict resultspublish.Verdict
		report  bool
	}{
		{"a passed run with a report", func(map[string]any) {}, resultspublish.VerdictPassed, true},
		{"a failed run", func(d map[string]any) {
			d["status"], resultsOf(d)["status"], executionOf(d)["exitCode"] = "failed", "failed", 1
		}, resultspublish.VerdictFailed, true},
		// A run whose tests never ran still ends, and records its times.
		{"a run that never ran its tests", func(d map[string]any) {
			d["status"], resultsOf(d)["status"] = "execution-error", "execution-error"
			delete(executionOf(d), "exitCode")
			delete(resultsOf(d), "testReport")
		}, resultspublish.VerdictExecutionError, false},
		{"a passed run with no report and no exit code", func(d map[string]any) {
			delete(executionOf(d), "exitCode")
			delete(resultsOf(d), "testReport")
		}, resultspublish.VerdictPassed, false},
		{"a run with a termination and a reason", func(d map[string]any) {
			executionOf(d)["termination"], resultsOf(d)["reason"] = "exited", "all specs passed"
		}, resultspublish.VerdictPassed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := e2eResult()
			tc.mutate(doc)
			checked, err := resultspublish.CheckValidation(checkPlan(t), checkTarget, encodedResult(t, doc))
			if err != nil {
				t.Fatal(err)
			}
			b := checked.Build
			if b.TargetID != checkTarget || b.Suite != checkSuite || b.Release != checkRelease || b.Verdict != tc.verdict ||
				!b.Started.Equal(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)) || !b.Finished.Equal(time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)) ||
				b.Dashboard != "" || b.Run != (resultspublish.RunIdentity{}) || b.Report != nil {
				t.Fatalf("build %+v", b)
			}
			if (checked.Report != nil) != tc.report {
				t.Fatalf("report %+v", checked.Report)
			}
			if tc.report && (checked.Report.Path != "junit.xml" || checked.Report.ByteLength != 1024) {
				t.Fatalf("report %+v", checked.Report)
			}
		})
	}
}

// Each refusal happens before anything is published, with the code ADR-35 section
// 3 gives it, and its message names nothing from the plan or the result.
func TestCheckValidationRefuses(t *testing.T) {
	present := func(path ...string) func(map[string]any) {
		return func(d map[string]any) {
			switch path[0] {
			case "testEnvironment":
				d["testEnvironment"] = map[string]any{"name": "local"}
			case "documentDigest":
				suiteOf(d)["documentDigest"] = "sha256:" + strings.Repeat("c", 64)
			case "inputs":
				suiteOf(d)["inputs"] = []any{map[string]any{"role": "executable", "output": "nvkectl", "component": "nvkectl",
					"format": "executable", "digest": "sha256:" + strings.Repeat("d", 64)}}
			case "testOrigin":
				suiteOf(d)["testOrigin"] = map[string]any{"repository": "https://example.test/nvke", "commit": strings.Repeat("e", 40), "tree": strings.Repeat("f", 40)}
			case "executionImage":
				suiteOf(d)["executionImage"] = map[string]any{"reference": "golang@sha256:" + strings.Repeat("1", 64)}
			case "cleanup":
				suiteOf(d)["cleanup"] = map[string]any{"state": "complete"}
			case "interpreter":
				resultsOf(d)["interpreter"] = "junit-xml/v1"
			}
		}
	}
	null := func(path string) func(map[string]any) {
		return func(d map[string]any) {
			switch path {
			case "testEnvironment":
				d["testEnvironment"] = nil
			case "interpreter":
				resultsOf(d)["interpreter"] = nil
			default:
				suiteOf(d)[path] = nil
			}
		}
	}
	type row struct {
		name   string
		mutate func(map[string]any)
		code   e.Code
		// message, when set, is part of the refusal, which tells checks that would
		// both refuse the same result apart.
		message string
	}
	rows := []row{
		{"no suites", func(d map[string]any) { d["suites"] = []any{} }, e.CodeVerifyFailed, ""},
		{"a second suite", func(d map[string]any) { d["suites"] = append(d["suites"].([]any), suiteOf(e2eResult())) }, e.CodeVerifyFailed, ""},
		{"another suite", func(d map[string]any) { suiteOf(d)["id"] = "nvke/other" }, e.CodeVerifyFailed, ""},
		{"no target in the metadata", func(d map[string]any) { delete(d, "metadata") }, e.CodeVerifyFailed, "lacks a field its executor requires"},
		{"another target of the same plan and suite", func(d map[string]any) { d["metadata"] = map[string]any{"target": otherTarget} }, e.CodeVerifyFailed,
			"names another target"},
		{"no build run", func(d map[string]any) { delete(d["build"].(map[string]any), "run") }, e.CodeVerifyFailed, "omits a field its executor requires to be present and null"},
		{"a build run NVKR bound", func(d map[string]any) {
			d["build"] = map[string]any{"run": map[string]any{"attempt": "a1", "planDigest": "sha256:" + strings.Repeat("2", 64),
				"contentSubject": "sha256:" + strings.Repeat("3", 64)}}
		}, e.CodeVerifyFailed, "sets a field its executor requires to be null"},
		{"no start", func(d map[string]any) { delete(executionOf(d), "startedAt") }, e.CodeVerifyFailed, ""},
		{"a null finish", func(d map[string]any) { executionOf(d)["finishedAt"] = nil }, e.CodeVerifyFailed, ""},
		{"no suite verdict", func(d map[string]any) { delete(resultsOf(d), "status") }, e.CodeVerifyFailed, "lacks a field its executor requires"},
		{"a null suite verdict", func(d map[string]any) { resultsOf(d)["status"] = nil }, e.CodeVerifyFailed, "lacks a field its executor requires"},
		{"a canceled result", func(d map[string]any) { d["status"] = "canceled" }, e.CodeVerifyFailed, "is canceled"},
		{"a suite still running", func(d map[string]any) { executionOf(d)["state"] = "running" }, e.CodeVerifyFailed, ""},
		{"an overall status that differs from the suite's", func(d map[string]any) { resultsOf(d)["status"] = "failed" }, e.CodeVerifyFailed, ""},
		// Only the comparison of the two statuses refuses this one: the suite passed with
		// an exit code of zero, and the overall status is an execution error.
		{"an overall execution error over a passed suite", func(d map[string]any) { d["status"] = "execution-error" }, e.CodeVerifyFailed,
			"overall status differs from its suite's"},
		{"a passed suite with a nonzero exit code", func(d map[string]any) { executionOf(d)["exitCode"] = 2 }, e.CodeVerifyFailed, ""},
		{"a passed suite that timed out", func(d map[string]any) { executionOf(d)["termination"] = "timeout" }, e.CodeVerifyFailed, "termination other than exited"},
		{"a passed suite that could not launch", func(d map[string]any) { executionOf(d)["termination"] = "launch-error" }, e.CodeVerifyFailed, "termination other than exited"},
		{"a passed suite that was canceled", func(d map[string]any) { executionOf(d)["termination"] = "canceled" }, e.CodeVerifyFailed, "termination other than exited"},
		{"a failed suite with an exit code of zero", func(d map[string]any) { d["status"], resultsOf(d)["status"] = "failed", "failed" }, e.CodeVerifyFailed, ""},
	}
	for _, field := range []string{"testEnvironment", "documentDigest", "inputs", "testOrigin", "executionImage", "cleanup", "interpreter"} {
		rows = append(rows, row{"a " + field + " the executor must omit", present(field), e.CodeVerifyFailed, ""},
			row{"a null " + field + " the executor must omit", null(field), e.CodeVerifyFailed, ""})
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			doc := e2eResult()
			tc.mutate(doc)
			_, err := resultspublish.CheckValidation(checkPlan(t), checkTarget, encodedResult(t, doc))
			requireCode(t, err, tc.code)
			if strings.Contains(err.Error(), checkTarget) || strings.Contains(err.Error(), otherTarget) {
				t.Fatalf("the refusal names a target: %v", err)
			}
			if tc.message != "" && !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("the refusal is not the expected one: %v", err)
			}
		})
	}
}

// The plan and the target are admitted before the result is read, each refusal
// with its own code.
func TestCheckValidationAdmitsThePlanAndTargetFirst(t *testing.T) {
	result := func(t *testing.T) []byte { return encodedResult(t, e2eResult()) }
	long := strings.Repeat("t", validation.MaxMetadataValueBytes+1)
	for _, tc := range []struct {
		name            string
		plan            func(t *testing.T) []byte
		target          string
		result          func(t *testing.T) []byte
		code            e.Code
		messageMentions string
	}{
		{"a plan that does not decode", func(*testing.T) []byte { return []byte("{}\n") }, checkTarget, result, e.CodeUnsupported, ""},
		// A plan's own refusal can quote what it holds, so its message is replaced and
		// its code kept.
		{"a plan of a schema the decoder quotes", func(*testing.T) []byte { return []byte(`{"schemaVersion":"private-release-name"}` + "\n") },
			checkTarget, result, e.CodeUnsupported, "does not decode or validate"},
		{"a plan Validate refuses by quoting target ids", func(t *testing.T) []byte {
			raw := string(checkPlan(t))
			return []byte(strings.Replace(raw, `"id":"`+otherTarget+`"`, `"id":"`+"e2e/a-private-target"+`"`, 1))
		}, checkTarget, result, e.CodeUsage, "does not decode or validate"},
		{"a plan in another encoding", func(t *testing.T) []byte { return []byte(strings.TrimSuffix(string(checkPlan(t)), "\n")) }, checkTarget, result,
			e.CodeVerifyFailed, ""},
		{"a target the plan does not list", checkPlan, "e2e/missing", result, e.CodeUsage, "lists no such target"},
		{"a target id that metadata cannot carry", func(t *testing.T) []byte { return encodedPlanOf(t, e2eTarget(long)) }, long, result,
			e.CodeUnsupported, "cannot be carried"},
		{"a short target id with an internal tab", func(t *testing.T) []byte { return encodedPlanOf(t, e2eTarget("e2e/a\tb")) }, "e2e/a\tb", result,
			e.CodeUnsupported, "cannot be carried"},
		// The target is refused before the result is read, so a result that would
		// not decode is never reached.
		{"an uncarriable target before an unreadable result", func(t *testing.T) []byte { return encodedPlanOf(t, e2eTarget(long)) }, long,
			func(*testing.T) []byte { return []byte("not json") }, e.CodeUnsupported, "cannot be carried"},
		{"a result that does not decode", checkPlan, checkTarget, func(*testing.T) []byte { return []byte("not json") }, e.CodeVerifyFailed, ""},
		{"a version 1 result", checkPlan, checkTarget, func(t *testing.T) []byte {
			doc := e2eResult()
			doc["schemaVersion"] = "nvkr.dev/validation-result/v1"
			return encodedResult(t, doc)
		}, e.CodeVerifyFailed, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resultspublish.CheckValidation(tc.plan(t), tc.target, tc.result(t))
			requireCode(t, err, tc.code)
			if tc.messageMentions != "" && !strings.Contains(err.Error(), tc.messageMentions) {
				t.Fatalf("%v", err)
			}
			for _, quoted := range []string{"private-release-name", "private-target", checkTarget} {
				if strings.Contains(err.Error(), quoted) {
					t.Fatalf("the refusal quotes %q: %v", quoted, err)
				}
			}
			// A plan refusal keeps no cause, so no later wrapper can print what the
			// plan's own diagnostic quoted.
			if tc.messageMentions == "does not decode or validate" && errors.Unwrap(err) != nil {
				t.Fatalf("the plan refusal keeps a cause: %v", errors.Unwrap(err))
			}
		})
	}
}
