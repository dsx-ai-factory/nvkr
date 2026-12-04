// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"fmt"
	"strings"
	"testing"
)

const (
	contractPackage = "command-line-arguments"
	cliPackage      = "github.com/dsx-ai-factory/nvke/cli/cmd/nvkectl"
)

// goTestEvents renders one go test -json event per line.
func goTestEvents(events ...string) string {
	return strings.Join(events, "\n") + "\n"
}

func goTestEvent(action, pkg, test string) string {
	if test == "" {
		return fmt.Sprintf(`{"Action":%q,"Package":%q}`, action, pkg)
	}
	return fmt.Sprintf(`{"Action":%q,"Package":%q,"Test":%q}`, action, pkg, test)
}

// passingGoTests is a complete passing stream for the given packages: one
// top-level test with a subtest in each, then the package result.
func passingGoTests(packages ...string) string {
	var events []string
	for _, pkg := range packages {
		events = append(events,
			goTestEvent("start", pkg, ""),
			goTestEvent("run", pkg, "TestContract"),
			goTestEvent("run", pkg, "TestContract/case"),
			goTestEvent("output", pkg, "TestContract/case"),
			goTestEvent("pass", pkg, "TestContract/case"),
			goTestEvent("pass", pkg, "TestContract"),
			goTestEvent("pass", pkg, ""))
	}
	return goTestEvents(events...)
}

func interpretGoTests(required []string, output string) string {
	return interpretGoTestJSON(strings.NewReader(output), required)
}

func TestGoTestJSONAcceptsCompletePassingResults(t *testing.T) {
	for _, tc := range []struct {
		name     string
		required []string
		output   string
	}{
		{"one-package", []string{contractPackage}, passingGoTests(contractPackage)},
		{"several-required", []string{contractPackage, cliPackage}, passingGoTests(cliPackage, contractPackage)},
		{"other-packages-allowed", []string{cliPackage}, passingGoTests("example.com/other", cliPackage)},
		// A package without tests passes once it reports its result.
		{"other-package-without-tests", []string{cliPackage}, passingGoTests(cliPackage) + goTestEvents(goTestEvent("start", "example.com/other", ""), goTestEvent("pass", "example.com/other", ""))},
		// Make and the Go toolchain print lines that are not test events.
		{"non-event-lines", []string{cliPackage}, "go: downloading example.com/x v1.0.0\n[INFO] starting\n" + passingGoTests(cliPackage) + "ok  \tdone\n"},
		// Build output of a successful build is not a test event.
		{"build-output", []string{cliPackage}, goTestEvents(`{"ImportPath":"example.com/x [example.com/x.test]","Action":"build-output","Output":"# example.com/x\n"}`) + passingGoTests(cliPackage)},
		// go test -json -work reports the work directory without an import path.
		{"build-output-without-import-path", []string{cliPackage}, goTestEvents(`{"ImportPath":"","Action":"build-output","Output":"WORK=/tmp/go-build1\n"}`) + passingGoTests(cliPackage)},
		// -count and -cpu run a test more than once; each run passes.
		{"repeated-test", []string{cliPackage}, strings.Replace(passingGoTests(cliPackage), goTestEvent("pass", cliPackage, ""),
			goTestEvent("run", cliPackage, "TestContract")+"\n"+goTestEvent("pass", cliPackage, "TestContract")+"\n"+goTestEvent("pass", cliPackage, ""), 1)},
		{"no-trailing-newline", []string{cliPackage}, strings.TrimSuffix(passingGoTests(cliPackage), "\n")},
		{"crlf", []string{cliPackage}, strings.ReplaceAll(passingGoTests(cliPackage), "\n", "\r\n")},
		{"unknown-fields", []string{cliPackage}, strings.ReplaceAll(passingGoTests(cliPackage), `{"Action"`, `{"Time":"2026-12-01T00:00:00Z","Elapsed":0.1,"Action"`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if reason := interpretGoTests(tc.required, tc.output); reason != "" {
				t.Fatalf("complete passing results rejected: %s", reason)
			}
		})
	}
}

func TestGoTestJSONRejectsIncompleteResults(t *testing.T) {
	pass := passingGoTests(cliPackage)
	insertBefore := func(event, before string) string {
		if !strings.Contains(pass, before) {
			t.Fatalf("fixture lacks %q", before)
		}
		return strings.Replace(pass, before, event+"\n"+before, 1)
	}
	packagePass := goTestEvent("pass", cliPackage, "")
	for _, tc := range []struct {
		name, output, reason string
		required             []string
	}{
		{"test-fail", insertBefore(goTestEvent("fail", cliPackage, "TestOther"), packagePass), "fail", nil},
		{"package-fail", strings.Replace(pass, packagePass, goTestEvent("fail", cliPackage, ""), 1), "fail", nil},
		{"test-skip", insertBefore(goTestEvent("skip", cliPackage, "TestOther"), packagePass), "skip", nil},
		{"subtest-skip", strings.Replace(pass, goTestEvent("pass", cliPackage, "TestContract/case"), goTestEvent("skip", cliPackage, "TestContract/case"), 1), "skip", nil},
		{"package-skip", strings.Replace(pass, packagePass, goTestEvent("skip", cliPackage, ""), 1), "skip", nil},
		{"empty-output", "", "no tests", nil},
		{"no-events", "make: Nothing to be done for 'test-artifact'.\n", "no tests", nil},
		// Subtests do not count as top-level tests.
		{"only-subtests", goTestEvents(goTestEvent("run", cliPackage, "TestContract/case"), goTestEvent("pass", cliPackage, "TestContract/case"), packagePass), "no tests", nil},
		{"package-without-tests", goTestEvents(goTestEvent("start", cliPackage, ""), packagePass), "no tests", nil},
		{"test-started-not-passed", insertBefore(goTestEvent("run", cliPackage, "TestOther"), packagePass), "incomplete", nil},
		{"test-passed-not-started", insertBefore(goTestEvent("pass", cliPackage, "TestOther"), packagePass), "incomplete", nil},
		// Equal counts do not hide a started test that never passed.
		{"started-and-passed-differ", insertBefore(goTestEvent("run", cliPackage, "TestOther")+"\n"+goTestEvent("pass", cliPackage, "TestThird"), packagePass), "incomplete", nil},
		{"package-not-passed", strings.Replace(pass, packagePass, "", 1), "incomplete", nil},
		// One pass does not complete a test that started twice.
		{"repeated-test-passed-once", insertBefore(goTestEvent("run", cliPackage, "TestContract"), packagePass), "incomplete", nil},
		{"package-started-not-finished", pass + goTestEvents(goTestEvent("start", "example.com/other", "")), "incomplete", nil},
		{"required-package-missing", pass, "required package", []string{contractPackage}},
		{"one-required-package-missing", pass, "required package", []string{cliPackage, contractPackage}},
		// A required package that ran only subtests or no tests does not count.
		{"required-package-without-tests", pass + goTestEvents(goTestEvent("start", contractPackage, ""), goTestEvent("pass", contractPackage, "")),
			"required package", []string{cliPackage, contractPackage}},
		{"malformed-event", insertBefore(`{"Action":`, packagePass), "malformed", nil},
		{"build-fail", insertBefore(`{"ImportPath":"example.com/x [example.com/x.test]","Action":"build-fail"}`, packagePass), "build-fail", nil},
		{"null-test", insertBefore(`{"Action":"run","Package":"`+cliPackage+`","Test":null}`, packagePass), "malformed", nil},
		{"missing-action", insertBefore(`{"Package":"`+cliPackage+`","Test":"TestOther"}`, packagePass), "malformed", nil},
		{"missing-package", insertBefore(`{"Action":"run","Test":"TestOther"}`, packagePass), "malformed", nil},
		{"line-too-long", insertBefore(`{"Action":"output","Package":"p","Output":"`+strings.Repeat("x", maxGoTestEventBytes)+`"}`, packagePass), "reading", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			required := tc.required
			if required == nil {
				required = []string{cliPackage}
			}
			if reason := interpretGoTests(required, tc.output); !strings.Contains(reason, tc.reason) {
				t.Fatalf("reason %q, want it to mention %q", reason, tc.reason)
			}
		})
	}
}
