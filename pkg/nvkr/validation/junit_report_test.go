// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/iotest"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ReadJUnitReport judges a report exactly as the junit-xml/v1 interpreter does,
// and tells a malformed report from a failing one.
func TestReadJUnitReport(t *testing.T) {
	for _, tc := range []struct {
		name   string
		report string
		want   JUnitReport
	}{
		{"a passing report", junitReport(passingCase), JUnitReport{}},
		{"a real passing report", junitFixture(t, "nvke-site-dry-run.xml"), JUnitReport{}},
		{"a failing case", junitReport(testcase("TestFails", "<failure/>")), JUnitReport{Failure: "failure: TestFails"}},
		{"an erroring case", junitReport(testcase("TestErrs", "<error/>")), JUnitReport{Failure: "error: TestErrs"}},
		{"no test case", junitReport(), JUnitReport{Failure: "no tests"}},
		{"only skipped tests", junitReport(testcase("TestSkips", "<skipped/>")), JUnitReport{Failure: "no passing test"}},
		{"not XML", "not xml", JUnitReport{Malformed: true, Failure: reasonMalformedJUnit}},
		{"empty", "", JUnitReport{Malformed: true, Failure: reasonMalformedJUnit}},
		{"another root element", "<report/>", JUnitReport{Malformed: true, Failure: reasonNotJUnit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadJUnitReport(t.Context(), strings.NewReader(tc.report))
			if err != nil || got != tc.want {
				t.Fatalf("got %+v %v, want %+v", got, err, tc.want)
			}
			// The interpreter reaches the same verdict on the same bytes.
			if decided := interpretJUnit(t, tc.report); decided.reason != tc.want.Failure {
				t.Fatalf("interpreter reason %q, reader %q", decided.reason, tc.want.Failure)
			}
		})
	}
}

func TestReadJUnitReportErrors(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := ReadJUnitReport(canceled, strings.NewReader(junitReport(passingCase)))
	catalogCode(t, err, e.CodeTimeout)
	_, err = ReadJUnitReport(t.Context(), iotest.ErrReader(errors.New("disk")))
	catalogCode(t, err, e.CodeVerifyFailed)
	_, err = ReadJUnitReport(t.Context(), nil)
	catalogCode(t, err, e.CodeUsage)
}
