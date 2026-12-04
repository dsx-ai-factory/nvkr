// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
)

// GoTestJSONInterpreter decides a verdict from `go test -json` events on the
// suite command's standard output.
const GoTestJSONInterpreter = "go-test-json/v1"

// maxGoTestEventBytes bounds one output line.
const maxGoTestEventBytes = 16 << 20

// maxSuiteOutputBytes bounds the copy of a test command's output kept for its
// interpreter. The output stream itself is not bounded.
const maxSuiteOutputBytes = 256 << 20

// interpretGoTestJSON returns why the results are rejected, or "" when they
// pass: any failed or skipped test or package, no top-level test, a top-level
// test or started package that did not pass, a failed build, or a required package
// without a passing top-level test. Lines that do not start with '{' are
// ignored, and so is build output, which names an import path, not a package. Package
// membership is a guard, not an upstream inventory of required tests, so
// completeness stays unknown.
func interpretGoTestJSON(input io.Reader, required []string) string {
	type key struct{ Package, Test string }
	// Tests count runs and passes, since -count and -cpu repeat them.
	started, passed := map[key]int{}, map[key]int{}
	packagesStarted, packages := map[string]bool{}, map[string]bool{}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), maxGoTestEventBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event struct {
			Action, Package string
			Test            *string
		}
		var build struct{ Action, ImportPath string }
		if json.Unmarshal([]byte(line), &build) == nil {
			switch build.Action {
			case "build-output":
				continue
			case "build-fail":
				return "build-fail: " + build.ImportPath
			}
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &fields) != nil || string(fields["Test"]) == "null" ||
			json.Unmarshal([]byte(line), &event) != nil || event.Action == "" || event.Package == "" {
			return "malformed test event"
		}
		if event.Action == "fail" || event.Action == "skip" {
			return event.Action + ": " + event.Package
		}
		if event.Test != nil && *event.Test != "" && !strings.Contains(*event.Test, "/") {
			k := key{event.Package, *event.Test}
			if event.Action == "run" {
				started[k]++
			}
			if event.Action == "pass" {
				passed[k]++
			}
		} else if event.Test == nil && event.Action == "start" {
			packagesStarted[event.Package] = true
		} else if event.Test == nil && event.Action == "pass" {
			packages[event.Package] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return "reading test events: " + err.Error()
	}
	if len(started) == 0 {
		return "no tests ran"
	}
	tested := map[string]bool{}
	for test, runs := range started {
		if passed[test] != runs || !packages[test.Package] {
			return "incomplete test or package results"
		}
		tested[test.Package] = true
	}
	if len(started) != len(passed) {
		return "incomplete test or package results"
	}
	for pkg := range packagesStarted {
		if !packages[pkg] {
			return "incomplete test or package results"
		}
	}
	for _, pkg := range required {
		if !tested[pkg] {
			return "required package has no passing test: " + pkg
		}
	}
	return ""
}
