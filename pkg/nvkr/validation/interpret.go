// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"io"
)

// resultInterpreter decides a suite's verdict from its kept output. Result
// interpreters are compiled in, because each decides what passed means, and are
// named with a version. Each owns one settings block of Results.
type resultInterpreter struct {
	// check validates the interpreter's own settings in a registration.
	check func(Results) error
	// decide returns why the results are rejected, or "" when they pass, and
	// an error when the output could not be read or ctx ended.
	decide func(ctx context.Context, output io.Reader, results Results) (string, error)
}

// resultInterpreters holds every interpreter a registration may declare.
var resultInterpreters = map[string]resultInterpreter{
	GoTestJSONInterpreter: {check: checkGoTestJSON, decide: decideGoTestJSON},
}

// maxSuiteOutputBytes bounds the copy of a test command's output kept for its
// interpreter. The output stream itself is not bounded.
const maxSuiteOutputBytes = 256 << 20
