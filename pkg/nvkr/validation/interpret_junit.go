// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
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

// The reasons a report is not one JUnit document. A reader that must tell a
// malformed report from a failing one compares against these.
const (
	reasonMalformedJUnit = "malformed JUnit report"
	reasonNotJUnit       = "not a JUnit report"
)

// maxSkipTextBytes bounds the text read for one skip without a message; the
// recorded reason is bounded further when scrubbed.
const maxSkipTextBytes = 64 << 10

// xmlSpace is the whitespace XML allows between markup, outside the root.
const xmlSpace = " \t\r\n"

// utf8BOM is the byte-order mark XML allows before a UTF-8 document.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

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

// JUnitReport is what the junit-xml/v1 rules make of a report. Malformed is set
// when it is not one well-formed JUnit document. Otherwise Failure names why the
// interpreter would fail the report, and is empty when it passes.
type JUnitReport struct {
	Malformed bool
	Failure   string
}

// ReadJUnitReport reads a report with the junit-xml/v1 rules a suite's verdict
// follows, so a reader outside this package judges a report exactly as the
// interpreter does. The caller bounds the report. A report that could not be read
// is CodeVerifyFailed, and cancellation is CodeTimeout.
func ReadJUnitReport(ctx context.Context, report io.Reader) (read JUnitReport, err error) {
	if ctx == nil || report == nil {
		return JUnitReport{}, usage("reading a JUnit report requires context and a report")
	}
	decided, err := interpretJUnitXML(ctx, report)
	switch {
	case ctx.Err() != nil:
		return JUnitReport{}, e.Wrap(e.CodeTimeout, ctx.Err(), "reading a JUnit report canceled")
	case err != nil:
		return JUnitReport{}, e.Wrap(e.CodeVerifyFailed, err, "reading a JUnit report")
	case decided.reason == reasonMalformedJUnit || decided.reason == reasonNotJUnit:
		return JUnitReport{Malformed: true, Failure: decided.reason}, nil
	}
	return JUnitReport{Failure: decided.reason}, nil
}

// junitCase is the test case being read. skipText collects a skip's text only
// while it could become the recorded reason.
type junitCase struct {
	name                    string
	failure, error, skipped bool
	skipMessage             string
	skipText                strings.Builder
	hasSkipMessage          bool
	collectSkipText         bool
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
// <testsuite> document of unqualified elements, with test cases within suites,
// each failure, error and skip directly in its test case, and no attribute
// repeated or prefix bound to no namespace. A test case counts as a test only when it has a name other than
// spaces and is not one of Ginkgo's suite nodes; a passing test is one with
// neither a failure, an error nor a skip.
// Skipped tests do not fail the report; each is counted, and the first
// maxRecordedSkips are kept with their reasons. A report that cannot be read, or a canceled ctx, is an
// error rather than a verdict, even after a rejection was found. A report says
// nothing about the tests it left out, so completeness stays unknown.
func interpretJUnitXML(ctx context.Context, input io.Reader) (verdict, error) {
	// If already canceled, return before reading the byte-order mark.
	if err := ctx.Err(); err != nil {
		return verdict{}, err
	}
	source := &trackedReader{r: input}
	buffered := bufio.NewReader(source)
	if start, _ := buffered.Peek(len(utf8BOM)); bytes.Equal(start, utf8BOM) {
		_, _ = buffered.Discard(len(utf8BOM))
	}
	decoder := xml.NewDecoder(buffered)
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
	roots, cases, passed, tokens := 0, 0, 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return verdict{}, err
		}
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return failed(reasonMalformedJUnit)
		}
		tokens++
		switch t := token.(type) {
		case xml.Directive:
			return failed(reasonMalformedJUnit)
		case xml.ProcInst:
			// The decoder passes a declaration anywhere and in any case; XML
			// allows one lowercase declaration, first, and reserves every other
			// target spelled xml. Other instructions are not results.
			if strings.EqualFold(t.Target, "xml") && (t.Target != "xml" || tokens != 1) {
				return failed(reasonMalformedJUnit)
			}
		case xml.CharData:
			switch {
			case len(stack) == 0 && strings.Trim(string(t), xmlSpace) != "":
				return failed(reasonMalformedJUnit)
			case current != nil && current.collectSkipText:
				current.skipText.Write(t[:min(len(t), maxSkipTextBytes-current.skipText.Len())])
				current.collectSkipText = current.skipText.Len() < maxSkipTextBytes
			}
		case xml.StartElement:
			if forbiddenAttributes(t) {
				return failed(reasonMalformedJUnit)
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
					return failed(reasonMalformedJUnit)
				}
				if t.Name.Space != "" || (name != "testsuites" && name != "testsuite") {
					if err := decoder.Skip(); err != nil {
						return failed(reasonMalformedJUnit)
					}
					stack = stack[:len(stack)-1]
					reject(reasonNotJUnit)
					continue
				}
			// JUnit has no namespaces. Go leaves an undeclared prefix in
			// Space, so this also refuses a prefix no xmlns declares.
			case t.Name.Space != "":
				return failed(reasonMalformedJUnit)
			case name == "testsuites":
				return failed(reasonMalformedJUnit)
			case name == "testsuite" && parent != "testsuites" && parent != "testsuite":
				return failed(reasonMalformedJUnit)
			case name == "testcase":
				if parent != "testsuite" {
					return failed(reasonMalformedJUnit)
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
					current.skipped = true
					current.skipMessage, current.hasSkipMessage = attributeValue(t, "message")
					// Text, nested elements' included, is the reason only without a
					// message, and only while skips are still recorded.
					current.collectSkipText = !current.hasSkipMessage && isJUnitTest(current.name) &&
						len(result.skipped) < maxRecordedSkips && current.skipText.Len() == 0
				}
				continue
			case name == "failure" || name == "error" || name == "skipped":
				return failed(reasonMalformedJUnit)
			}
			if name == "testsuites" || name == "testsuite" {
				for _, count := range []string{"failures", "errors"} {
					text, present := attributeValue(t, count)
					if !present {
						continue
					}
					n, err := strconv.Atoi(text)
					if err != nil || n < 0 {
						return failed(reasonMalformedJUnit)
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
				current.collectSkipText = false
			case t.Name.Local == "testcase" && current != nil:
				cases++
				name := qualificationoutcome.Scrub(current.name, nil)
				isTest := isJUnitTest(current.name)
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
							why = strings.TrimSpace(current.skipText.String())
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
		reason = reasonMalformedJUnit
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

// isJUnitTest reports whether a test case's name makes it a test: one other
// than spaces that is not one of Ginkgo's suite nodes.
func isJUnitTest(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && !ginkgoSuiteNode.MatchString(name)
}

// forbiddenAttributes reports whether an element has attributes XML forbids
// but the decoder accepts: one attribute named twice, or a prefix bound to no
// namespace (xmlns:x=""), which the decoder would resolve to unqualified names.
// The default namespace may still be reset with xmlns="". It is linear in the
// attributes.
func forbiddenAttributes(element xml.StartElement) bool {
	seen := make(map[xml.Name]struct{}, len(element.Attr))
	for _, a := range element.Attr {
		if a.Name.Space == "xmlns" && a.Value == "" {
			return true
		}
		if _, ok := seen[a.Name]; ok {
			return true
		}
		seen[a.Name] = struct{}{}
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
