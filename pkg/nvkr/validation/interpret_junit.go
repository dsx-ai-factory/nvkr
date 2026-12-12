// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationoutcome"
)

// JUnitXMLInterpreter decides a verdict from a JUnit XML report the suite
// command writes to its report directory.
const JUnitXMLInterpreter = "junit-xml/v1"

var (
	// reportName admits one file name in the report directory, never a path.
	reportName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)
	// ginkgoSuiteNode matches the test cases Ginkgo reports for its suite-level
	// setup, cleanup and reporting nodes, which are not tests.
	ginkgoSuiteNode = regexp.MustCompile(`^\[(BeforeSuite|SynchronizedBeforeSuite|AfterSuite|SynchronizedAfterSuite|` +
		`ReportBeforeSuite|ReportAfterSuite|DeferCleanup \(Suite\)|DeferOnFailure \(Suite\))\]( |$)`)
)

// maxSkipTextBytes bounds the text read for one skip without a message; the
// recorded reason is bounded further when scrubbed.
const maxSkipTextBytes = 64 << 10

// checkJUnitXML requires junit-xml/v1's settings block.
func checkJUnitXML(results Results) error {
	if results.JUnitXML == nil {
		return usage("results.junitXML is required by " + JUnitXMLInterpreter)
	}
	if !reportName.MatchString(results.JUnitXML.Report) {
		return usage("results.junitXML.report must be one file name of at most 255 letters, digits, '.', '_' or '-', starting with a letter or digit")
	}
	return nil
}

func junitXMLReport(results Results) string { return results.JUnitXML.Report }

func decideJUnitXML(ctx context.Context, report io.Reader, _ Results) (verdict, error) {
	return interpretJUnitXML(ctx, report)
}

// junitCase is the test case being read.
type junitCase struct {
	name                      string
	failure, error, skipped   bool
	skipMessage, skipText     string
	hasSkipMessage, inSkipped bool
}

// trackedReader records the first error its reader returns other than io.EOF,
// so a report that could not be read is told apart from a malformed one.
type trackedReader struct {
	r   io.Reader
	err error
}

func (t *trackedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF && t.err == nil {
		t.err = err
	}
	return n, err
}

// interpretJUnitXML returns its verdict on a JUnit XML report: rejected for a
// test case with a failure or an error, a testsuite or testsuites element
// counting failures or errors, no test cases, or no passing test, and as
// malformed or not a JUnit report when it is not one <testsuites> or
// <testsuite> document of test cases within suites, with each failure, error
// and skip directly in its test case and no attribute repeated. A test case
// counts as a test only when it is named and is not one of Ginkgo's suite
// nodes; a passing test is one with neither a failure, an error nor a skip.
// Skipped tests do not fail the report; each is counted, and the first
// maxRecordedSkips are kept with their reasons. A report that cannot be read, or a canceled ctx, is an
// error rather than a verdict, even after a rejection was found. A report says
// nothing about the tests it left out, so completeness stays unknown.
func interpretJUnitXML(ctx context.Context, input io.Reader) (verdict, error) {
	source := &trackedReader{r: input}
	decoder := xml.NewDecoder(source)
	var result verdict
	var reason, countReason string
	reject := func(why string) {
		if reason == "" {
			reason = why
		}
	}
	// failed ends the scan once the document is known to be malformed, unless
	// the cause was the reader.
	failed := func(why string) (verdict, error) {
		if source.err != nil {
			return verdict{}, source.err
		}
		if err := ctx.Err(); err != nil {
			return verdict{}, err
		}
		result.reason = why
		return result, nil
	}
	var stack []string
	var current *junitCase
	roots, cases, passed := 0, 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return verdict{}, err
		}
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return failed("malformed JUnit report")
		}
		switch t := token.(type) {
		case xml.Directive:
			return failed("malformed JUnit report")
		case xml.CharData:
			switch {
			case len(stack) == 0 && strings.TrimSpace(string(t)) != "":
				return failed("malformed JUnit report")
			case current != nil && current.inSkipped && len(current.skipText) < maxSkipTextBytes:
				current.skipText += string(t[:min(len(t), maxSkipTextBytes-len(current.skipText))])
			}
		case xml.StartElement:
			if repeatsAttribute(t) {
				return failed("malformed JUnit report")
			}
			name, parent := t.Name.Local, ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			stack = append(stack, name)
			switch {
			case parent == "":
				roots++
				if roots > 1 {
					return failed("malformed JUnit report")
				}
				if name != "testsuites" && name != "testsuite" {
					if err := decoder.Skip(); err != nil {
						return failed("malformed JUnit report")
					}
					stack = stack[:len(stack)-1]
					reject("not a JUnit report")
					continue
				}
			case name == "testsuites":
				return failed("malformed JUnit report")
			case name == "testsuite" && parent != "testsuites" && parent != "testsuite":
				return failed("malformed JUnit report")
			case name == "testcase":
				if parent != "testsuite" {
					return failed("malformed JUnit report")
				}
				current = &junitCase{name: attribute(t, "name")}
				continue
			case current != nil && parent == "testcase":
				// A result element elsewhere is malformed, below.
				switch name {
				case "failure":
					current.failure = true
				case "error":
					current.error = true
				case "skipped":
					current.skipped, current.inSkipped = true, true
					current.skipMessage, current.hasSkipMessage = attributeValue(t, "message")
				}
				continue
			case name == "failure" || name == "error" || name == "skipped":
				return failed("malformed JUnit report")
			}
			if name == "testsuites" || name == "testsuite" {
				for _, count := range []string{"failures", "errors"} {
					text, present := attributeValue(t, count)
					if !present {
						continue
					}
					n, err := strconv.Atoi(text)
					if err != nil || n < 0 {
						return failed("malformed JUnit report")
					}
					if n > 0 && countReason == "" {
						countReason = strings.TrimSpace(name+" "+qualificationoutcome.Scrub(attribute(t, "name"), nil)) + " reports " + count
					}
				}
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			switch {
			case t.Name.Local == "skipped" && current != nil:
				current.inSkipped = false
			case t.Name.Local == "testcase" && current != nil:
				cases++
				name := qualificationoutcome.Scrub(current.name, nil)
				isTest := current.name != "" && !ginkgoSuiteNode.MatchString(current.name)
				switch {
				case current.failure:
					reject("failure: " + name)
				case current.error:
					reject("error: " + name)
				case current.skipped && !isTest:
				case current.skipped:
					result.skippedCount++
					if len(result.skipped) < maxRecordedSkips {
						why := current.skipMessage
						if !current.hasSkipMessage {
							why = strings.TrimSpace(current.skipText)
						}
						result.skipped = append(result.skipped, SkippedTest{Name: name, Reason: qualificationoutcome.Scrub(why, nil)})
					}
				case isTest:
					passed++
				}
				current = nil
			}
		}
	}
	if source.err != nil {
		return verdict{}, source.err
	}
	// Cancellation also wins over a verdict reached without another token.
	if err := ctx.Err(); err != nil {
		return verdict{}, err
	}
	switch {
	case roots == 0:
		reason = "malformed JUnit report"
	case reason != "":
	case countReason != "":
		reason = countReason
	case cases == 0:
		reason = "no tests"
	case passed == 0:
		reason = "no passing test"
	}
	result.reason = reason
	return result, nil
}

// repeatsAttribute reports whether an element names one attribute twice, which
// XML forbids but the decoder accepts.
func repeatsAttribute(element xml.StartElement) bool {
	for i, a := range element.Attr {
		for _, b := range element.Attr[:i] {
			if a.Name == b.Name {
				return true
			}
		}
	}
	return false
}

// attributeValue returns an element's attribute by local name and whether it is present.
func attributeValue(element xml.StartElement, name string) (string, bool) {
	for _, a := range element.Attr {
		if a.Name.Local == name && a.Name.Space == "" {
			return a.Value, true
		}
	}
	return "", false
}

func attribute(element xml.StartElement, name string) string {
	value, _ := attributeValue(element, name)
	return value
}
