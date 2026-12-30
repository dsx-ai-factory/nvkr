// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"io"
)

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

// maxSuiteOutputBytes bounds the copy of a test command's output kept for its
// interpreter. The output stream itself is not bounded.
const maxSuiteOutputBytes = 256 << 20
