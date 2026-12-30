// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
)

func report(cases ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n<testsuites>\n<testsuite name=\"s\">\n" +
		strings.Join(cases, "\n") + "\n</testsuite>\n</testsuites>\n"
}

const passingCase = `<testcase name="TestPasses" classname="s"></testcase>`

// longText is a failure body as Ginkgo writes one: a location, a message and a
// trace across lines, longer than TestGrid keeps.
var longText = "[FAILED] Timed out after 600.000s.\nExpected the site controller to report Ready\n" +
	strings.Repeat("  /src/controller/test/e2e/site_test.go:142 +0x1f4\n", 6)

// parsedCase is one test case of a rewritten report, as a JUnit reader sees it.
type parsedCase struct {
	Name     string `xml:"name,attr"`
	Failures []struct {
		Message string `xml:"message,attr"`
		Body    string `xml:",chardata"`
	} `xml:"failure"`
	Errors []struct {
		Message string `xml:"message,attr"`
		Body    string `xml:",chardata"`
	} `xml:"error"`
	SystemErr []string `xml:"system-err"`
	SystemOut []string `xml:"system-out"`
}

func parseCases(t *testing.T, raw []byte) []parsedCase {
	t.Helper()
	var doc struct {
		Suites []struct {
			Cases []parsedCase `xml:"testcase"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("the rewrite is not XML: %v\n%s", err, raw)
	}
	var cases []parsedCase
	for _, suite := range doc.Suites {
		cases = append(cases, suite.Cases...)
	}
	return cases
}

func rewrite(t *testing.T, in string) []byte {
	t.Helper()
	out, err := rewriteJUnitReport([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRewriteJUnitReportMovesFailureText(t *testing.T) {
	for _, tc := range []struct {
		name, testcase, wantSummary, wantSystemErr string
	}{
		{"a Ginkgo failure: short message, full body, own timeline",
			`<testcase name="Site is ready"><failure message="Timed out after 600.000s." type="failed">` + escapeText(longText) +
				`</failure><system-out>report entries</system-out><system-err>timeline</system-err></testcase>`,
			"Timed out after 600.000s.", strings.TrimSpace(longText) + "\n\ntimeline"},
		{"a long message and no body",
			`<testcase name="T"><failure message="` + escapeAttr(longText) + `"></failure></testcase>`,
			"[FAILED] Timed out after 600.000s.", strings.TrimSpace(longText)},
		{"a body and no message",
			`<testcase name="T"><failure>` + escapeText(longText) + `</failure></testcase>`,
			"[FAILED] Timed out after 600.000s.", strings.TrimSpace(longText)},
		{"lines split by carriage returns",
			`<testcase name="T"><failure message="first&#xD;second"></failure></testcase>`,
			"first", "first\rsecond"},
		{"a short message whose body adds to it",
			`<testcase name="T"><failure message="boom">boom extra</failure></testcase>`,
			"boom", "boom extra"},
		{"a message the body repeats",
			`<testcase name="T"><failure message="boom">boom` + "\n" + `at line 3</failure></testcase>`,
			"boom", "boom\nat line 3"},
		{"an error element",
			`<testcase name="T"><error message="panic">` + escapeText(longText) + `</error></testcase>`,
			"panic", "panic\n" + strings.TrimSpace(longText)},
		{"one long line",
			`<testcase name="T"><failure message="` + strings.Repeat("x", 300) + `"></failure></testcase>`,
			strings.Repeat("x", maxSummaryBytes-len(summaryEllipsis)) + summaryEllipsis, strings.Repeat("x", 300)},
		{"multibyte text cut at a character boundary",
			`<testcase name="T"><failure message="` + strings.Repeat("é", 100) + `"></failure></testcase>`,
			strings.Repeat("é", 68) + summaryEllipsis, strings.Repeat("é", 100)},
		{"markup characters",
			`<testcase name="T"><failure message="a &lt; b &amp;&amp; &quot;c&quot;">` + escapeText(longText) + `</failure></testcase>`,
			`a < b && "c"`, "a < b && \"c\"\n" + strings.TrimSpace(longText)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cases := parseCases(t, rewrite(t, report(tc.testcase)))
			if len(cases) != 1 {
				t.Fatalf("cases %+v", cases)
			}
			c := cases[0]
			var message, body string
			switch {
			case len(c.Failures) == 1:
				message, body = c.Failures[0].Message, c.Failures[0].Body
			case len(c.Errors) == 1:
				message, body = c.Errors[0].Message, c.Errors[0].Body
			default:
				t.Fatalf("no single failure or error: %+v", c)
			}
			if message != tc.wantSummary || len(message) >= 140 || strings.Contains(message, "\n") || !utf8.ValidString(message) {
				t.Fatalf("summary %q (%d bytes), want %q", message, len(message), tc.wantSummary)
			}
			if body != "" {
				t.Fatalf("the failure body was kept: %q", body)
			}
			if len(c.SystemErr) != 1 || c.SystemErr[0] != tc.wantSystemErr {
				t.Fatalf("system-err %q, want %q", c.SystemErr, tc.wantSystemErr)
			}
		})
	}
}

// A test case whose failure already fits in one short line, and every case
// without a failure, keeps its tokens.
func TestRewriteJUnitReportLeavesShortFailuresAndOtherCases(t *testing.T) {
	in := report(passingCase,
		`<testcase name="Short"><failure message="expected 1, got 2"></failure><system-err>own</system-err></testcase>`,
		`<testcase name="Skips"><skipped message="needs a GPU"></skipped></testcase>`,
		// A line break in an attribute is escaped, or a reader would see a space.
		`<testcase name="Wraps"><skipped message="needs&#xA;a&#x9;GPU&#xD;"></skipped></testcase>`,
		`<testcase name="Out"><system-out>line one`+"\n"+`line two</system-out></testcase>`)
	out := rewrite(t, in)
	if !bytes.Equal(out, []byte(in)) {
		t.Fatalf("rewrote a report with nothing to rewrite:\n%s", out)
	}
}

// Two failures in one case keep their order in the merged system-err.
func TestRewriteJUnitReportMergesSeveralFailures(t *testing.T) {
	out := rewrite(t, report(`<testcase name="T"><failure message="first">`+escapeText(longText)+`</failure>`+
		`<error message="second">trace</error></testcase>`))
	c := parseCases(t, out)[0]
	if c.Failures[0].Message != "first" || c.Errors[0].Message != "second" || len(c.SystemErr) != 1 ||
		c.SystemErr[0] != "first\n"+strings.TrimSpace(longText)+"\n\nsecond\ntrace" {
		t.Fatalf("case %+v", c)
	}
}

// The rewrite never changes how the junit-xml/v1 rules judge a report, it is
// deterministic, and rewriting its own output changes nothing.
func TestRewriteJUnitReportKeepsTheVerdict(t *testing.T) {
	real, err := os.ReadFile(filepath.Join("..", "validation", "testdata", "junit", "nvke-site-dry-run.xml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]string{
		"a real passing report": string(real),
		"a passing report":      report(passingCase),
		"a failing report": report(passingCase, `<testcase name="Site is ready"><failure message="Timed out">`+
			escapeText(longText)+`</failure><system-err>timeline</system-err></testcase>`),
		"an erroring report":              report(`<testcase name="T"><error message="` + escapeAttr(longText) + `"></error></testcase>`),
		"a report with a byte-order mark": "\xEF\xBB\xBF" + report(passingCase),
	} {
		t.Run(name, func(t *testing.T) {
			before, err := validation.ReadJUnitReport(t.Context(), strings.NewReader(in))
			if err != nil || before.Malformed {
				t.Fatalf("fixture %+v %v", before, err)
			}
			out := rewrite(t, in)
			after, err := validation.ReadJUnitReport(t.Context(), bytes.NewReader(out))
			if err != nil || after != before {
				t.Fatalf("verdict %+v %v, was %+v", after, err, before)
			}
			if again := rewrite(t, in); !bytes.Equal(again, out) {
				t.Fatal("the rewrite is not deterministic")
			}
			if twice := rewrite(t, string(out)); !bytes.Equal(twice, out) {
				t.Fatalf("rewriting the rewrite changed it:\n%s\n---\n%s", out, twice)
			}
		})
	}
}

func TestRewriteJUnitReportRefusesWhatTheDecoderRefuses(t *testing.T) {
	for _, in := range []string{"<testsuites><testsuite><testcase>", "<a></b>", "not xml <"} {
		if out, err := rewriteJUnitReport([]byte(in)); err == nil {
			t.Fatalf("rewrote %q into %q", in, out)
		}
	}
}

// A report with nothing to rewrite is uploaded as its own bytes, however the
// writer spelled them, a real report's included.
func TestRewriteJUnitReportKeepsAReportWithNothingToRewrite(t *testing.T) {
	real, err := os.ReadFile(filepath.Join("..", "validation", "testdata", "junit", "nvke-site-dry-run.xml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]string{
		"a real report":                         string(real),
		"self-closing and single-quoted":        "<testsuite name='s'><testcase name='T'/><!-- note --></testsuite>",
		"a byte-order mark":                     "\xEF\xBB\xBF" + report(passingCase),
		"a short failure in one line":           report(`<testcase name="T"><failure message='short'/></testcase>`),
		"a short message with a trailing space": report(`<testcase name="T"><failure message="boom "></failure></testcase>`),
		"a body that repeats a short message":   report(`<testcase name="T"><failure message="boom">boom</failure></testcase>`),
		"character references and CDATA":        report(`<testcase name="T"><system-out><![CDATA[a < b]]> &#65;</system-out></testcase>`),
	} {
		t.Run(name, func(t *testing.T) {
			if out := rewrite(t, in); string(out) != in {
				t.Fatalf("changed a report with nothing to rewrite:\n%s", out)
			}
		})
	}
}

// Attributes keep their line breaks and tabs in a report that is re-serialized,
// so a reader of the uploaded report sees the values the writer wrote.
func TestRewriteJUnitReportEscapesAttributesItSerializes(t *testing.T) {
	out := rewrite(t, report(
		`<testcase name="Fails"><failure message="boom">`+escapeText(longText)+`</failure></testcase>`,
		`<testcase name="Wraps"><skipped message="needs&#xA;a&#x9;GPU&#xD;"></skipped></testcase>`))
	var doc struct {
		Suites []struct {
			Cases []struct {
				Name    string `xml:"name,attr"`
				Skipped *struct {
					Message string `xml:"message,attr"`
				} `xml:"skipped"`
			} `xml:"testcase"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	wraps := doc.Suites[0].Cases[1]
	if wraps.Name != "Wraps" || wraps.Skipped == nil || wraps.Skipped.Message != "needs\na\tGPU\r" {
		t.Fatalf("case %+v in\n%s", wraps, out)
	}
	// Go's decoder does not normalize attribute whitespace, so the escapes are
	// checked in the bytes: a conforming reader turns a raw break into a space.
	if !bytes.Contains(out, []byte(`message="needs&#xA;a&#x9;GPU&#xD;"`)) {
		t.Fatalf("the attribute is not escaped:\n%s", out)
	}
}

// A message that is only whitespace is cleared when it is long or spans lines, and
// a short message with a line break is summarized, so no message attribute holds
// more than one short line.
func TestRewriteJUnitReportKeepsEveryMessageToOneShortLine(t *testing.T) {
	for _, tc := range []struct {
		name, failure, wantMessage, wantSystemErr string
	}{
		{"a long message of spaces", `<failure message="` + strings.Repeat(" ", 300) + `"></failure>`, "", ""},
		{"a message of line breaks", `<failure message="&#xA;&#xA;"></failure>`, "", ""},
		{"a short message ending in a line break", `<failure message="boom&#xA;"></failure>`, "boom", "boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := parseCases(t, rewrite(t, report(`<testcase name="T">`+tc.failure+`</testcase>`)))[0]
			if len(c.Failures) != 1 || c.Failures[0].Message != tc.wantMessage {
				t.Fatalf("case %+v", c)
			}
			if got := strings.Join(c.SystemErr, ""); got != tc.wantSystemErr {
				t.Fatalf("system-err %q, want %q", got, tc.wantSystemErr)
			}
		})
	}
}

// A rewrite that changed how the junit-xml/v1 rules read the report is refused
// before anything is written.
func TestProjectReportRefusesARewriteThatReadsDifferently(t *testing.T) {
	saved := rewriteReport
	t.Cleanup(func() { rewriteReport = saved })
	rewriteReport = func(raw []byte) ([]byte, error) {
		return []byte(strings.Replace(string(raw), "<failure", "<skipped", 1)), nil
	}
	in := report(passingCase, `<testcase name="T"><failure message="boom">`+escapeText(longText)+`</failure></testcase>`)
	sum := sha256.Sum256([]byte(in))
	_, err := projectReport(t.Context(), VerdictFailed, ValidationReport{Bytes: []byte(in), Digest: "sha256:" + hex.EncodeToString(sum[:]), ByteLength: int64(len(in))})
	if err == nil || !strings.Contains(err.Error(), "reads differently") {
		t.Fatalf("%v", err)
	}
}

// A literal carriage return in an attribute, alone or before a line break, is
// read as a line break, so the serialized report holds a line-break reference
// for it, while an encoded carriage return stays one.
func TestRewriteJUnitReportWritesLiteralCarriageReturnsAsLineBreaks(t *testing.T) {
	out := rewrite(t, report(
		`<testcase name="Fails"><failure message="boom">`+escapeText(longText)+`</failure></testcase>`,
		"<testcase name=\"Alone\"><skipped message=\"a\rb\"></skipped></testcase>",
		"<testcase name=\"Before\"><skipped message=\"a\r\nb\"></skipped></testcase>",
		`<testcase name="Encoded"><skipped message="a&#xD;b"></skipped></testcase>`))
	for _, want := range []string{`name="Alone"><skipped message="a&#xA;b">`, `name="Before"><skipped message="a&#xA;b">`,
		`name="Encoded"><skipped message="a&#xD;b">`} {
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("missing %s in\n%s", want, out)
		}
	}
}
