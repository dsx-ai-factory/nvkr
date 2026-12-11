// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// GoTestJSONInterpreter decides a verdict from `go test -json` events on the
// suite command's standard output.
const GoTestJSONInterpreter = "go-test-json/v1"

// resultInterpreter decides a suite's verdict from its kept output or from a
// report it wrote. Result interpreters are compiled in, because each decides
// what passed means, and are named with a version. Each owns one settings block
// of Results.
type resultInterpreter struct {
	// check validates the interpreter's own settings in a registration.
	check func(Results) error
	// report names the file the test command writes to its report directory
	// for the interpreter to read; nil reads the command's standard output.
	report func(Results) string
	// decide returns its verdict, and an error when the output could not be
	// read or ctx ended.
	decide func(ctx context.Context, output io.Reader, results Results) (verdict, error)
}

// verdict is an interpreter's decision: why the results are rejected, or ""
// when they pass, and the tests the results skipped, of which skipped keeps
// at most maxRecordedSkips.
type verdict struct {
	reason       string
	skipped      []SkippedTest
	skippedCount int
}

// SkippedTest is a test the results skipped and the reason they gave, both
// scrubbed and bounded, since they are the suite's own text.
type SkippedTest struct {
	Name, Reason string
}

// maxRecordedSkips bounds the skipped tests a verdict keeps.
const maxRecordedSkips = 64

// resultInterpreters holds every interpreter a registration may declare.
var resultInterpreters = map[string]resultInterpreter{
	GoTestJSONInterpreter: {check: checkGoTestJSON, decide: decideGoTestJSON},
	JUnitXMLInterpreter:   {check: checkJUnitXML, report: junitXMLReport, decide: decideJUnitXML},
}

// checkGoTestJSON requires go-test-json/v1's settings block.
func checkGoTestJSON(results Results) error {
	if results.GoTestJSON == nil {
		return usage("results.goTestJSON is required by " + GoTestJSONInterpreter)
	}
	if !validList(results.GoTestJSON.RequiredPackages, false, validGoPackage) {
		return usage("results.goTestJSON.requiredPackages requires 1..64 unique Go package paths")
	}
	return nil
}

func decideGoTestJSON(ctx context.Context, output io.Reader, results Results) (verdict, error) {
	reason, err := interpretGoTestJSON(ctx, output, results.GoTestJSON.RequiredPackages)
	return verdict{reason: reason}, err
}

// maxGoTestEventBytes bounds one output line.
const maxGoTestEventBytes = 16 << 20

// maxSuiteOutputBytes bounds the copy of a test command's output kept for its
// interpreter. The output stream itself is not bounded.
const maxSuiteOutputBytes = 256 << 20

// interpretGoTestJSON returns why the report is rejected, or "" when it
// passes: any failed or skipped test, a failed package, a skipped package
// invocation that reported tests, no top-level test, a top-level test run or
// package start without its own pass within that invocation, a pass without a
// run or start, a test event outside a started package, a failed build, a
// malformed event, or a required package without a passing top-level test. Go reports a package without test files as
// skipped, which skips no test. Benchmarks are not top-level tests. Lines that
// do not start with '{' are ignored, and so is build output, which names an
// import path, not a package. A report that cannot be read, or a canceled ctx,
// is an error rather than a rejection, even after a rejection was found.
// Package membership is a guard, not an upstream inventory of required tests,
// so completeness stays unknown.
func interpretGoTestJSON(ctx context.Context, input io.Reader, required []string) (string, error) {
	type key struct{ Package, Test string }
	// Each run or start awaits its own pass, since -count and -cpu repeat
	// tests and a combined report can repeat packages. A package's open
	// invocation tracks whether it reported tests and its unfinished runs;
	// tested keeps the passing evidence across invocations.
	runs, starts, pending := map[key]int{}, map[string]int{}, map[string]int{}
	tested, reported := map[string]bool{}, map[string]bool{}
	reason := ""
	reject := func(why string) {
		if reason == "" {
			reason = why
		}
	}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), maxGoTestEventBytes)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// The scan continues after a rejection, so a read error still wins.
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		event, ok := parseGoTestEvent(line)
		switch {
		case !ok:
			reject("malformed test event")
			continue
		case event.Action == "build-output":
			continue
		case event.Action == "build-fail":
			reject("build-fail: " + event.ImportPath)
			continue
		case event.Package == "":
			reject("malformed test event")
			continue
		}
		if !event.HasTest {
			switch event.Action {
			case "start":
				starts[event.Package]++
			case "pass", "skip":
				// A package-level skip means no test files; one whose invocation
				// reported tests skipped them. An invocation's result also closes
				// its test runs.
				switch {
				case event.Action == "skip" && reported[event.Package]:
					reject("skip: " + event.Package)
				case starts[event.Package] == 0 || pending[event.Package] != 0:
					reject("incomplete test or package results")
				}
				starts[event.Package]--
				if starts[event.Package] == 0 {
					reported[event.Package] = false
				}
			case "fail":
				reject("fail: " + event.Package)
			}
			continue
		}
		if event.Action == "fail" || event.Action == "skip" {
			reject(event.Action + ": " + event.Package)
			continue
		}
		// Tests run inside a started package that has not yet reported.
		if starts[event.Package] == 0 {
			reject("incomplete test or package results")
			continue
		}
		reported[event.Package] = true
		// A passing benchmark reports a run but no pass, so benchmarks are not
		// top-level tests; a failed or skipped one was rejected above.
		if strings.HasPrefix(event.Test, "Benchmark") || strings.Contains(event.Test, "/") {
			continue
		}
		k := key{event.Package, event.Test}
		switch event.Action {
		case "run":
			runs[k]++
			pending[event.Package]++
		case "pass":
			if runs[k] == 0 {
				reject("incomplete test or package results")
				continue
			}
			runs[k]--
			pending[event.Package]--
			tested[event.Package] = true
		}
	}
	if err := scanner.Err(); err != nil {
		if !errors.Is(err, bufio.ErrTooLong) {
			return "", err
		}
		reject("reading test events: " + err.Error())
	}
	// Cancellation also wins over a verdict reached without another event.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if reason != "" {
		return reason, nil
	}
	if len(runs) == 0 {
		return "no tests ran", nil
	}
	for _, outstanding := range runs {
		if outstanding != 0 {
			return "incomplete test or package results", nil
		}
	}
	for _, outstanding := range starts {
		if outstanding != 0 {
			return "incomplete test or package results", nil
		}
	}
	for _, pkg := range required {
		if !tested[pkg] {
			return "required package has no passing test: " + pkg, nil
		}
	}
	return "", nil
}

// goTestRecord is one go test -json event, read by exact field name as
// test2json writes them.
type goTestRecord struct {
	Action, Package, Test, ImportPath string
	// HasTest reports a Test field, which names a test and is never empty.
	HasTest bool
}

// parseGoTestEvent reads one event, or reports it malformed: it must be one
// JSON object without repeated keys, Action a non-empty string and Test, when
// present, a non-empty string. A field that is not a string reads as empty.
func parseGoTestEvent(line string) (goTestRecord, bool) {
	decoder := json.NewDecoder(strings.NewReader(line))
	if open, err := decoder.Token(); err != nil || open != json.Delim('{') {
		return goTestRecord{}, false
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		name, err := decoder.Token()
		var value json.RawMessage
		if err != nil || decoder.Decode(&value) != nil {
			return goTestRecord{}, false
		}
		if _, repeated := fields[name.(string)]; repeated {
			return goTestRecord{}, false
		}
		fields[name.(string)] = value
	}
	if close, err := decoder.Token(); err != nil || close != json.Delim('}') {
		return goTestRecord{}, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return goTestRecord{}, false
	}
	text := func(name string) (string, bool) {
		raw, present := fields[name]
		var value string
		_ = json.Unmarshal(raw, &value)
		return value, present
	}
	var event goTestRecord
	event.Action, _ = text("Action")
	event.Package, _ = text("Package")
	event.ImportPath, _ = text("ImportPath")
	event.Test, event.HasTest = text("Test")
	if event.Action == "" || event.HasTest && event.Test == "" {
		return goTestRecord{}, false
	}
	return event, true
}
