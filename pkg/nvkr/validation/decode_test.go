// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// sentinel is placed in values a refusal must not repeat.
const sentinel = "SENTINEL-VALUE"

// externalDocument is a result an executor outside NVKR reported: no Run, no test
// environment and no field that describes what NVKR bound.
func externalDocument() map[string]any {
	return map[string]any{
		"schemaVersion": ResultSchemaVersion, "id": "0123456789abcdef0123456789abcdef", "status": "passed",
		"build":    map[string]any{"run": nil},
		"metadata": map[string]any{"target": "e2e/forge-gb200-amd64-ubuntu-24.04-kube-1.36"},
		"suites": []any{map[string]any{
			"id": "nvke/e2e",
			"execution": map[string]any{"state": "completed", "exitCode": 0,
				"startedAt": "2026-12-15T10:00:00Z", "finishedAt": "2026-12-15T11:00:00Z"},
			"results": map[string]any{"status": "passed", "testReport": map[string]any{"format": "junit-xml",
				"path": "qualify-e2e.junit.xml", "digest": "sha256:" + strings.Repeat("a", 64), "byteLength": 1234}},
		}},
	}
}

func suiteOf(doc map[string]any) map[string]any   { return doc["suites"].([]any)[0].(map[string]any) }
func resultsOf(doc map[string]any) map[string]any { return suiteOf(doc)["results"].(map[string]any) }
func executionOf(doc map[string]any) map[string]any {
	return suiteOf(doc)["execution"].(map[string]any)
}
func reportOf(doc map[string]any) map[string]any {
	return resultsOf(doc)["testReport"].(map[string]any)
}

// indented writes the document as a person or jq would: not canonical.
func indented(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDecodeResultReadsAnExternalResultThatIsNotCanonical(t *testing.T) {
	decoded, err := DecodeResult(indented(t, externalDocument()))
	if err != nil {
		t.Fatal(err)
	}
	result := decoded.Result
	if result.Build.Run != nil || result.TestEnvironment != nil || result.Metadata["target"] == "" || len(result.Suites) != 1 {
		t.Fatalf("decoded %+v", result)
	}
	if suite := result.Suites[0]; suite.TestOrigin != nil || suite.ExecutionImage != nil || suite.Cleanup != nil || suite.Inputs != nil ||
		suite.Results.TestReport == nil || suite.Results.TestReport.ByteLength != 1234 {
		t.Fatalf("decoded suite %+v", suite)
	}
}

func TestDecodeResultTellsAnAbsentFieldFromANullOne(t *testing.T) {
	absent, err := DecodeResult(indented(t, externalDocument()))
	if err != nil {
		t.Fatal(err)
	}
	doc := externalDocument()
	doc["testEnvironment"] = nil
	suiteOf(doc)["cleanup"] = nil
	suiteOf(doc)["inputs"] = nil
	resultsOf(doc)["interpreter"] = nil
	nulled, err := DecodeResult(indented(t, doc))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path         string
		absent, null Presence
	}{
		{"build.run", Null, Null},
		{"build", Value, Value},
		{"testEnvironment", Absent, Null},
		{"suites.0.cleanup", Absent, Null},
		{"suites.0.inputs", Absent, Null},
		{"suites.0.results.interpreter", Absent, Null},
		{"suites.0.testOrigin", Absent, Absent},
		{"suites.0.execution.startedAt", Value, Value},
		{"suites.0.execution.exitCode", Value, Value},
		{"suites.0.results.testReport.digest", Value, Value},
		{"metadata.target", Value, Value},
		{"suites.1", Absent, Absent},
	} {
		if got := absent.Presence(tc.path); got != tc.absent {
			t.Errorf("without nulls, %s is %d, want %d", tc.path, got, tc.absent)
		}
		if got := nulled.Presence(tc.path); got != tc.null {
			t.Errorf("with nulls, %s is %d, want %d", tc.path, got, tc.null)
		}
	}
}

func TestDecodeResultReadsWhatNVKRProduces(t *testing.T) {
	passed, interpreter := StatusPassed, GoTestJSONInterpreter
	exited, zero := TerminationExited, 0
	in := Result{SchemaVersion: ResultSchemaVersion, ID: "0123456789abcdef0123456789abcdef", Status: ResultPassed,
		Build:           ResultBuild{Run: &ResultRun{Attempt: "build-001", PlanDigest: "sha256:" + strings.Repeat("1", 64), ContentSubject: "sha256:" + strings.Repeat("2", 64)}},
		TestEnvironment: &ResultTestEnvironment{Name: "local"}, Metadata: map[string]string{"target": "e2e/a"},
		Suites: []ResultSuite{{ID: "nvke/nvkectl/contract", DocumentDigest: "sha256:" + strings.Repeat("3", 64),
			Execution:      ResultExecution{State: ExecutionCompleted, Termination: &exited, ExitCode: &zero},
			Inputs:         []ResultInput{{Role: "executable", Output: "nvkectl", Component: "nvkectl", Format: "executable", Digest: "sha256:" + strings.Repeat("4", 64)}},
			TestOrigin:     &ResultTestOrigin{Repository: "https://github.com/dsx-ai-factory/nvke", Commit: strings.Repeat("5", 40), Tree: strings.Repeat("6", 40)},
			ExecutionImage: &ResultImage{Reference: "registry.example/image@sha256:" + strings.Repeat("7", 64)},
			Results:        ResultVerdict{Status: &passed, Interpreter: &interpreter}, Cleanup: &ResultCleanup{State: CleanupComplete}}}}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"testEnvironment", "build.run", "suites.0.documentDigest", "suites.0.inputs", "suites.0.testOrigin",
		"suites.0.executionImage", "suites.0.cleanup", "suites.0.results.interpreter"} {
		if decoded.Presence(path) != Value {
			t.Errorf("%s is not on the wire", path)
		}
	}
	if again, _ := json.Marshal(decoded.Result); !bytes.Equal(again, raw) {
		t.Fatalf("decoding changed the record:\n%s\n%s", raw, again)
	}
}

func TestDecodeResultAcceptsTheLimitsItAllows(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"no metadata", func(d map[string]any) { delete(d, "metadata") }},
		{"null metadata", func(d map[string]any) { d["metadata"] = nil }},
		{"16 entries", func(d map[string]any) {
			m := map[string]any{}
			for i := range 16 {
				m[fmt.Sprintf("k%02d", i)] = "v"
			}
			d["metadata"] = m
		}},
		{"a 64 character key", func(d map[string]any) { d["metadata"] = map[string]any{strings.Repeat("k", 64): "v"} }},
		{"a 256 byte ASCII value", func(d map[string]any) { d["metadata"] = map[string]any{"k": strings.Repeat("v", 256)} }},
		{"a 256 byte value of 128 characters", func(d map[string]any) { d["metadata"] = map[string]any{"k": strings.Repeat("é", 128)} }},
		{"every key character", func(d map[string]any) { d["metadata"] = map[string]any{"a0._-/z": "v"} }},
		{"a canceled result without suites", func(d map[string]any) { d["status"], d["suites"] = "canceled", []any{} }},
		{"a nested report path", func(d map[string]any) { reportOf(d)["path"] = "reports/junit.xml" }},
		{"a report of stated length zero", func(d map[string]any) { reportOf(d)["byteLength"] = 0 }},
		{"suite parameters that differ only by case", func(d map[string]any) { suiteOf(d)["parameters"] = map[string]any{"dryRun": "a", "dryrun": "b"} }},
		{"a metadata value with an ASCII space", func(d map[string]any) { d["metadata"] = map[string]any{"k": "a b"} }},
		{"a skipped test", func(d map[string]any) {
			resultsOf(d)["skipped"] = []any{map[string]any{"name": "t", "reason": "r"}}
			resultsOf(d)["skippedCount"] = 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := externalDocument()
			tc.mutate(doc)
			if _, err := DecodeResult(indented(t, doc)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDecodeResultRefuses(t *testing.T) {
	const controlValue = "v\u0007" + sentinel
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"version 1", func(d map[string]any) { d["schemaVersion"] = "nvkr.dev/validation-result/v1" }},
		{"another schema", func(d map[string]any) { d["schemaVersion"] = "nvkr.dev/validation-result/" + sentinel }},
		{"no id", func(d map[string]any) { d["id"] = "" }},
		{"an unknown status", func(d map[string]any) { d["status"] = sentinel }},
		{"an unknown top-level member", func(d map[string]any) { d[sentinel] = 1 }},
		{"an unknown suite member", func(d map[string]any) { suiteOf(d)[sentinel] = 1 }},
		{"a suite with no id", func(d map[string]any) { suiteOf(d)["id"] = "" }},
		{"an unknown execution state", func(d map[string]any) { executionOf(d)["state"] = sentinel }},
		{"an unknown termination", func(d map[string]any) { executionOf(d)["termination"] = sentinel }},
		{"an unknown verdict", func(d map[string]any) { resultsOf(d)["status"] = sentinel }},
		{"an unknown cleanup state", func(d map[string]any) { suiteOf(d)["cleanup"] = map[string]any{"state": sentinel} }},
		{"a time that is not RFC 3339", func(d map[string]any) { executionOf(d)["startedAt"] = sentinel }},
		{"an exit code that is not a number", func(d map[string]any) { executionOf(d)["exitCode"] = sentinel }},
		{"a metadata value that is not a string", func(d map[string]any) { d["metadata"] = map[string]any{"target": 5} }},
		{"17 metadata entries", func(d map[string]any) {
			m := map[string]any{}
			for i := range 17 {
				m[fmt.Sprintf("k%02d", i)] = "v"
			}
			d["metadata"] = m
		}},
		{"an uppercase metadata key", func(d map[string]any) { d["metadata"] = map[string]any{"Target" + sentinel: "v"} }},
		{"a metadata key with a space", func(d map[string]any) { d["metadata"] = map[string]any{"a b" + sentinel: "v"} }},
		{"an empty metadata key", func(d map[string]any) { d["metadata"] = map[string]any{"": "v"} }},
		{"a 65 character metadata key", func(d map[string]any) { d["metadata"] = map[string]any{strings.Repeat("k", 65): "v"} }},
		{"an empty metadata value", func(d map[string]any) { d["metadata"] = map[string]any{"k": ""} }},
		{"a 257 byte metadata value", func(d map[string]any) { d["metadata"] = map[string]any{"k": strings.Repeat("v", 257)} }},
		{"a metadata value of 256 bytes and one more", func(d map[string]any) {
			d["metadata"] = map[string]any{"k": strings.Repeat("é", 128) + "a"}
		}},
		{"a metadata value with a control character", func(d map[string]any) { d["metadata"] = map[string]any{"k": controlValue} }},
		{"a metadata value with DEL", func(d map[string]any) { d["metadata"] = map[string]any{"k": "v\u007f" + sentinel} }},
		{"a report of another format", func(d map[string]any) { reportOf(d)["format"] = "ctrf-json" }},
		{"an absolute report path", func(d map[string]any) { reportOf(d)["path"] = "/etc/" + sentinel }},
		{"a report path that leaves the directory", func(d map[string]any) { reportOf(d)["path"] = "../" + sentinel }},
		{"an empty report path", func(d map[string]any) { reportOf(d)["path"] = "" }},
		{"a dot report path", func(d map[string]any) { reportOf(d)["path"] = "." }},
		{"a report path with an empty element", func(d map[string]any) { reportOf(d)["path"] = "a//b" }},
		{"a report path with a control character", func(d map[string]any) { reportOf(d)["path"] = "reports/a\nb" + sentinel }},
		{"an uppercase report digest", func(d map[string]any) { reportOf(d)["digest"] = "sha256:" + strings.Repeat("A", 64) }},
		{"a report digest without its algorithm", func(d map[string]any) { reportOf(d)["digest"] = strings.Repeat("a", 64) }},
		{"a short report digest", func(d map[string]any) { reportOf(d)["digest"] = "sha256:" + strings.Repeat("a", 63) }},
		{"a negative report length", func(d map[string]any) { reportOf(d)["byteLength"] = -1 }},
		{"a report with no length", func(d map[string]any) { delete(reportOf(d), "byteLength") }},
		{"a second suite whose report states no length", func(d map[string]any) {
			encoded, err := json.Marshal(suiteOf(d))
			if err != nil {
				t.Fatal(err)
			}
			var second map[string]any
			if err := json.Unmarshal(encoded, &second); err != nil {
				t.Fatal(err)
			}
			second["id"] = "nvke/second"
			delete(second["results"].(map[string]any)["testReport"].(map[string]any), "byteLength")
			d["suites"] = append(d["suites"].([]any), second)
		}},
		{"a report with a null length", func(d map[string]any) { reportOf(d)["byteLength"] = nil }},
		{"a report whose length is not a number", func(d map[string]any) { reportOf(d)["byteLength"] = sentinel }},
		{"a metadata value with a bidirectional override", func(d map[string]any) { d["metadata"] = map[string]any{"k": "a\u202e" + sentinel} }},
		{"a metadata value with a zero-width space", func(d map[string]any) { d["metadata"] = map[string]any{"k": "a\u200b" + sentinel} }},
		{"a metadata value with a no-break space", func(d map[string]any) { d["metadata"] = map[string]any{"k": "a\u00a0" + sentinel} }},
		{"a metadata value with a line separator", func(d map[string]any) { d["metadata"] = map[string]any{"k": "a\u2028" + sentinel} }},
		{"a suite member that matches a field only by case", func(d map[string]any) { suiteOf(d)["ID"] = sentinel }},
		{"an execution member that matches a field only by case", func(d map[string]any) { executionOf(d)["State"] = sentinel }},
		{"a report member that matches a field only by case", func(d map[string]any) { reportOf(d)["Path"] = sentinel }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := externalDocument()
			tc.mutate(doc)
			_, err := DecodeResult(indented(t, doc))
			catalogCode(t, err, e.CodeVerifyFailed)
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("the refusal repeats a value from the document: %v", err)
			}
		})
	}
}

func TestDecodeResultRefusesBytesThatAreNotOneStrictDocument(t *testing.T) {
	base := string(indented(t, externalDocument()))
	replace := func(old, replacement string) string {
		if !strings.Contains(base, old) {
			t.Fatalf("fixture lacks %q", old)
		}
		return strings.Replace(base, old, replacement, 1)
	}
	for _, tc := range []struct{ name, raw string }{
		{"empty input", ""},
		{"an array", "[]"},
		{"null", "null"},
		{"a string", `"v2"`},
		{"truncated JSON", base[:len(base)/2]},
		{"a second value", base + " {}"},
		{"text after the document", base + " x"},
		{"a repeated top-level member", replace(`"status": "passed"`, `"status": "passed", "status": "failed"`)},
		{"a repeated metadata member", replace(`"target": "e2e`, `"target": "x", "target": "e2e`)},
		{"a repeated suite member", replace(`"id": "nvke/e2e"`, `"id": "nvke/e2e", "id": "nvke/other"`)},
		{"a member that matches a field only by case", replace(`"status": "passed",`+"\n  \"suites\"", `"Status": "passed",`+"\n  \"suites\"")},
		{"two members that differ only by case", replace(`"status": "passed"`, `"status": "passed", "STATUS": "failed"`)},
		{"invalid UTF-8 in a value", replace(`"nvke/e2e"`, "\"nvke/\xffe2e\"")},
		{"invalid UTF-8 in a member name", replace(`"metadata"`, "\"meta\xffdata\"")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeResult([]byte(tc.raw))
			catalogCode(t, err, e.CodeVerifyFailed)
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("the refusal repeats a value from the document: %v", err)
			}
		})
	}
	t.Run("a document over the bound", func(t *testing.T) {
		_, err := DecodeResult(append(bytes.Repeat([]byte(" "), MaxResultBytes), base...))
		catalogCode(t, err, e.CodeVerifyFailed)
	})
}

// A malformed or duplicated document is refused with the fixed message, so a
// member name or text from the document never reaches the error. The syntax error
// of trailing text names only its first character, so the message is asserted and
// not only the absence of the marker.
func TestDecodeResultRefusesMarkedDocumentsWithTheFixedMessage(t *testing.T) {
	base := string(indented(t, externalDocument()))
	for name, raw := range map[string]string{
		"a repeated member":       strings.Replace(base, `"status": "passed"`, `"status": "passed", "`+sentinel+`": 1, "`+sentinel+`": 2`, 1),
		"text after the document": base + " " + sentinel,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeResult([]byte(raw))
			catalogCode(t, err, e.CodeVerifyFailed)
			if !strings.Contains(err.Error(), "is not one valid JSON document with distinct member names") || strings.Contains(err.Error(), sentinel) {
				t.Fatalf("not the fixed refusal: %v", err)
			}
		})
	}
}
