// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationoutcome"
)

func interpretJUnit(t *testing.T, report string) verdict {
	t.Helper()
	result, err := interpretJUnitXML(t.Context(), strings.NewReader(report))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return result
}

func junitFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "junit", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// NVKE's site controller suite writing its selected-specs report under Ginkgo's
// dry run, which reports every selected spec passed without running it; see
// testdata/junit/README.md.
func TestJUnitXMLReplaysTheNVKESiteDryRun(t *testing.T) {
	got := interpretJUnit(t, junitFixture(t, "nvke-site-dry-run.xml"))
	if got.reason != "" || got.skippedCount != 0 || got.skipped != nil {
		t.Fatalf("got %+v, want a pass with no skips", got)
	}
}

// ginkgoReport is a report shaped as Ginkgo v2.35.0 writes one, excerpted from
// reports of a fixture suite and trimmed of their properties, other counts and
// captured output. The suite's own counts open it, before any case.
func ginkgoReport(counts string, cases ...string) string {
	tests := fmt.Sprintf(`tests="%d" `, len(cases))
	return `<?xml version="1.0" encoding="UTF-8"?>
  <testsuites ` + tests + counts + `>
      <testsuite name="Fixture Suite" package="/src" ` + tests + counts + ` timestamp="2026-12-11T01:23:23">
          <properties>
          </properties>
` + strings.Join(cases, "\n") + `
      </testsuite>
  </testsuites>
`
}

const (
	ginkgoBeforeSuite = `<testcase name="[BeforeSuite]" classname="Fixture Suite" status="passed" time="1.6625e-05"></testcase>`
	ginkgoPass        = `<testcase name="[It] fixture passes [pass]" classname="Fixture Suite" status="passed" time="1.3917e-05"></testcase>`
	ginkgoRuntimeSkip = `<testcase name="[It] fixture skips at run time [pass, skip]" classname="Fixture Suite" status="skipped" time="5.3875e-05">
              <skipped message="skipped - FIXTURE_INPUT is unset"></skipped>
          </testcase>`
	ginkgoPending = `<testcase name="[It] fixture is pending [pending]" classname="Fixture Suite" status="pending" time="0">
              <skipped message="pending"></skipped>
          </testcase>`
)

// Ginkgo's report shapes that the interpreter depends on.
func TestJUnitXMLReadsGinkgoReports(t *testing.T) {
	runtimeSkip := SkippedTest{Name: "[It] fixture skips at run time [pass, skip]", Reason: "skipped - FIXTURE_INPUT is unset"}
	pending := SkippedTest{Name: "[It] fixture is pending [pending]", Reason: "pending"}
	passing := `errors="0" failures="0"`
	for _, tc := range []struct {
		name    string
		report  string
		reason  string // empty for a pass
		skipped []SkippedTest
	}{
		// A skip at run time and a pending spec are recorded, not failed.
		{"pass", ginkgoReport(passing, ginkgoBeforeSuite, ginkgoPass, ginkgoRuntimeSkip, ginkgoPending),
			"", []SkippedTest{runtimeSkip, pending}},
		// The suite's own setup passing is not a passing test.
		{"all-skipped", ginkgoReport(passing, ginkgoBeforeSuite, ginkgoRuntimeSkip, ginkgoPending),
			"no passing test", []SkippedTest{runtimeSkip, pending}},
		{"fail", ginkgoReport(`errors="0" failures="1"`, ginkgoBeforeSuite, ginkgoPass,
			`<testcase name="[It] fixture fails [fail]" classname="Fixture Suite" status="failed" time="4.4209e-05">
              <failure message="Expected&#xA;    &lt;int&gt;: 1&#xA;to equal&#xA;    &lt;int&gt;: 2" type="failed">[FAILED] Expected&#xA;    &lt;int&gt;: 1&#xA;to equal&#xA;    &lt;int&gt;: 2&#xA;</failure>
          </testcase>`), "failure: [It] fixture fails [fail]", nil},
		// A panic is an error, and the suite counts it before its cases.
		{"panic", ginkgoReport(`errors="1" failures="0"`, ginkgoBeforeSuite, ginkgoPass,
			`<testcase name="[It] fixture panics [panic]" classname="Fixture Suite" status="panicked" time="1.3625e-05">
              <error message="boom" type="panicked">[PANICKED] Test Panicked&#xA;In [It] at: /src/suite_test.go:54 @ 12/11/26 01:23:23.921&#xA;&#xA;boom&#xA;</error>
          </testcase>`), "error: [It] fixture panics [panic]", nil},
		// A failed BeforeSuite is the only case Ginkgo reports.
		{"before-suite-fails", ginkgoReport(`errors="0" failures="1"`,
			`<testcase name="[BeforeSuite]" classname="Fixture Suite" status="failed" time="7.5875e-05">
              <failure message="before suite failed" type="failed">[FAILED] before suite failed&#xA;In [BeforeSuite] at: /src/suite_test.go:28 @ 12/11/26 01:23:29.419&#xA;</failure>
          </testcase>`), "failure: [BeforeSuite]", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := interpretJUnit(t, tc.report)
			if got.reason != tc.reason {
				t.Fatalf("reason %q, want %q", got.reason, tc.reason)
			}
			if !reflect.DeepEqual(got.skipped, tc.skipped) || got.skippedCount != len(tc.skipped) {
				t.Fatalf("skipped %d %+v, want %+v", got.skippedCount, got.skipped, tc.skipped)
			}
		})
	}
}

// junitReport wraps test cases in one suite of a testsuites document.
// bareReport is a passing report without an XML declaration.
const bareReport = `<testsuites><testsuite name="s">` + passingCase + `</testsuite></testsuites>`

func junitReport(cases ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n<testsuites>\n<testsuite name=\"s\">\n" +
		strings.Join(cases, "\n") + "\n</testsuite>\n</testsuites>\n"
}

func testcase(name, body string) string {
	return fmt.Sprintf(`<testcase name=%q classname="s">%s</testcase>`, name, body)
}

const passingCase = `<testcase name="TestPasses" classname="s"></testcase>`

func TestJUnitXMLDecidesStructure(t *testing.T) {
	for _, tc := range []struct{ name, report, reason string }{
		{"one-passing-case", junitReport(passingCase), ""},
		{"self-closing-case", junitReport(`<testcase name="TestPasses"/>`), ""},
		{"testsuite-root", `<testsuite name="s">` + passingCase + `</testsuite>`, ""},
		// Producers nest suites; every level counts.
		{"nested-suites", `<testsuites><testsuite name="a"><testsuite name="b">` + passingCase + `</testsuite></testsuite></testsuites>`, ""},
		{"several-suites", `<testsuites><testsuite name="a">` + passingCase + `</testsuite><testsuite name="b">` +
			testcase("TestOther", "<failure/>") + `</testsuite></testsuites>`, "failure: TestOther"},
		// Output, properties and comments are not results.
		{"other-elements", junitReport(`<properties><property name="p" value="v"/></properties><!-- note -->`,
			testcase("TestPasses", "<system-out>&lt;failure&gt;</system-out><system-err><![CDATA[<error/>]]></system-err>")), ""},
		{"failure", junitReport(passingCase, testcase("TestFails", `<failure message="m">trace</failure>`)), "failure: TestFails"},
		{"error", junitReport(passingCase, testcase("TestErrors", `<error message="m"/>`)), "error: TestErrors"},
		{"failure-beats-skip", junitReport(passingCase, testcase("TestBoth", `<skipped/><failure/>`)), "failure: TestBoth"},
		// The first rejected case names the reason.
		{"first-rejection-wins", junitReport(testcase("TestA", "<error/>"), testcase("TestB", "<failure/>")), "error: TestA"},
		// A suite's own counts of failures and errors stand even without the cases.
		{"suite-counts-failures", `<testsuites><testsuite name="s" failures="1">` + passingCase + `</testsuite></testsuites>`, "testsuite s reports failures"},
		{"suite-counts-errors", `<testsuites><testsuite name="s" errors="2">` + passingCase + `</testsuite></testsuites>`, "testsuite s reports errors"},
		{"suites-count-failures", `<testsuites failures="1"><testsuite name="s">` + passingCase + `</testsuite></testsuites>`, "testsuites reports failures"},
		{"zero-counts", `<testsuites failures="0" errors="0"><testsuite name="s" failures="0" errors="0">` + passingCase + `</testsuite></testsuites>`, ""},
		{"no-cases", junitReport(), "no tests"},
		{"only-skipped", junitReport(testcase("TestSkips", "<skipped/>")), "no passing test"},
		{"unnamed-pass", junitReport(`<testcase classname="s"></testcase>`), "no passing test"},
		// Ginkgo reports its suite nodes as test cases; they are not tests.
		{"ginkgo-suite-nodes", junitReport(`<testcase name="[BeforeSuite]"/>`, `<testcase name="[SynchronizedBeforeSuite]"/>`,
			`<testcase name="[AfterSuite]"/>`, `<testcase name="[SynchronizedAfterSuite]"/>`, `<testcase name="[ReportBeforeSuite]"/>`,
			`<testcase name="[ReportAfterSuite] selected specs"/>`, `<testcase name="[DeferCleanup (Suite)]"/>`,
			`<testcase name="[DeferOnFailure (Suite)]"/>`), "no passing test"},
		{"ginkgo-it", junitReport(`<testcase name="[BeforeSuite]"/>`, `<testcase name="[It] works"/>`), ""},
		{"suite-node-lookalike", junitReport(`<testcase name="[BeforeSuiteCheck]"/>`), ""},
		{"empty", "", "malformed JUnit report"},
		{"whitespace", " \n", "malformed JUnit report"},
		{"not-xml", "PASS\nok example.com/x 0.1s\n", "malformed JUnit report"},
		{"go-test-json", passingGoTests(cliPackage), "malformed JUnit report"},
		{"truncated", strings.TrimSuffix(junitReport(passingCase), "</testsuites>\n"), "malformed JUnit report"},
		{"mismatched-close", `<testsuites><testsuite name="s">` + passingCase + `</testsuites></testsuite>`, "malformed JUnit report"},
		{"other-root", `<html>` + passingCase + `</html>`, "not a JUnit report"},
		{"second-root", junitReport(passingCase) + junitReport(passingCase), "malformed JUnit report"},
		{"trailing-text", junitReport(passingCase) + "PASS\n", "malformed JUnit report"},
		// A declaration is allowed once, first, after an optional byte-order mark; other instructions are not results.
		{"no-declaration", bareReport, ""},
		{"declaration-after-bom", "\xEF\xBB\xBF" + `<?xml version="1.0"?>` + bareReport, ""},
		{"instructions", `<?xml-stylesheet href="s.xsl"?>` + strings.Replace(bareReport, "<testsuite ", `<?producer note?><testsuite `, 1), ""},
		{"declaration-twice", `<?xml version="1.0"?>` + junitReport(passingCase), "malformed JUnit report"},
		{"declaration-after-root", junitReport(passingCase) + `<?xml version="1.0"?>`, "malformed JUnit report"},
		{"declaration-in-suite", junitReport(`<?xml version="1.0"?>`, passingCase), "malformed JUnit report"},
		{"declaration-after-space", " " + `<?xml version="1.0"?>` + bareReport, "malformed JUnit report"},
		{"declaration-after-comment", `<!-- c --><?xml version="1.0"?>` + bareReport, "malformed JUnit report"},
		{"reserved-target-case", bareReport + `<?XML version="1.0"?>`, "malformed JUnit report"},
		{"reserved-target-case-first", `<?XML version="1.0"?>` + bareReport, "malformed JUnit report"},
		{"reserved-target-mixed-case-first", `<?Xml version="1.0"?>` + bareReport, "malformed JUnit report"},
		{"doctype", `<!DOCTYPE testsuites [<!ENTITY x "y">]>` + junitReport(passingCase), "malformed JUnit report"},
		{"unknown-entity", junitReport(testcase("TestPasses", "<system-out>&x;</system-out>")), "malformed JUnit report"},
		{"testsuites-in-suite", `<testsuites><testsuite name="s"><testsuites><testsuite name="t">` + passingCase + `</testsuite></testsuites></testsuite></testsuites>`, "malformed JUnit report"},
		{"case-outside-suite", `<testsuites>` + passingCase + `</testsuites>`, "malformed JUnit report"},
		{"case-in-case", junitReport(testcase("TestOuter", passingCase)), "malformed JUnit report"},
		{"count-not-a-number", `<testsuites><testsuite name="s" failures="none">` + passingCase + `</testsuite></testsuites>`, "malformed JUnit report"},
		{"count-negative", `<testsuites><testsuite name="s" errors="-1">` + passingCase + `</testsuite></testsuites>`, "malformed JUnit report"},
		// XML forbids a repeated attribute; reading only one of them could hide a count.
		{"repeated-count", `<testsuites><testsuite name="s" failures="0" failures="1">` + passingCase + `</testsuite></testsuites>`, "malformed JUnit report"},
		{"repeated-case-attribute", junitReport(`<testcase name="TestA" name="TestB"/>`), "malformed JUnit report"},
		// A result element counts only directly in its test case; anywhere else it is malformed, not ignored.
		{"failure-nested-in-case", junitReport(testcase("TestPasses", "<details><failure/></details>")), "malformed JUnit report"},
		{"error-in-output", junitReport(testcase("TestPasses", "<system-out><error/></system-out>")), "malformed JUnit report"},
		{"failure-in-skip", junitReport(passingCase, testcase("TestSkips", "<skipped><failure/></skipped>")), "malformed JUnit report"},
		{"failure-in-suite", junitReport(passingCase, "<failure/>"), "malformed JUnit report"},
		{"error-in-suites", `<testsuites><error/><testsuite name="s">` + passingCase + `</testsuite></testsuites>`, "malformed JUnit report"},
		{"skipped-in-properties", junitReport(`<properties><skipped/></properties>`, passingCase), "malformed JUnit report"},
		// XML allows a UTF-8 byte-order mark before the document, and only its own
		// whitespace between markup outside the root.
		{"byte-order-mark", "\xef\xbb\xbf" + junitReport(passingCase), ""},
		{"byte-order-mark-after-root", junitReport(passingCase) + "\xef\xbb\xbf", "malformed JUnit report"},
		{"two-byte-order-marks", "\xef\xbb\xbf\xef\xbb\xbf" + junitReport(passingCase), "malformed JUnit report"},
		{"xml-whitespace-outside-root", " \t\r\n" + strings.TrimPrefix(junitReport(passingCase), `<?xml version="1.0" encoding="UTF-8"?>`) + " \t\r\n", ""},
		{"non-xml-space-after-root", junitReport(passingCase) + "\u00a0", "malformed JUnit report"},
		// A name of only spaces, or a suite node's name with spaces around it, is not a test.
		{"blank-name", junitReport(`<testcase name="   "/>`), "no passing test"},
		{"spaced-suite-node", junitReport(`<testcase name=" [BeforeSuite]"/>`), "no passing test"},
		// JUnit has no namespaces: a namespaced root is not a JUnit report, and a
		// namespaced element below it, declared or not, is malformed.
		{"namespaced-root", `<x:testsuites xmlns:x="urn:x"><testsuite name="s">` + passingCase + `</testsuite></x:testsuites>`, "not a JUnit report"},
		{"default-namespace", `<testsuites xmlns="urn:x"><testsuite name="s">` + passingCase + `</testsuite></testsuites>`, "not a JUnit report"},
		{"namespaced-case", junitReport(passingCase, `<x:testcase xmlns:x="urn:x" name="TestOther"/>`), "malformed JUnit report"},
		{"namespaced-result", junitReport(testcase("TestPasses", `<x:error xmlns:x="urn:x"/>`)), "malformed JUnit report"},
		{"undeclared-prefix", junitReport(testcase("TestPasses", `<x:failure/>`)), "malformed JUnit report"},
		{"undeclared-prefix-output", junitReport(testcase("TestPasses", `<x:detail/>`)), "malformed JUnit report"},
		// XML forbids binding a prefix to no namespace; the decoder would read
		// x:testcase as an unqualified test case. Resetting the default is allowed.
		{"empty-prefix-binding", `<testsuites><testsuite name="s" xmlns:x="">` + passingCase + `<x:testcase name="TestOther"/></testsuite></testsuites>`, "malformed JUnit report"},
		{"empty-prefix-binding-unused", `<testsuites xmlns:x=""><testsuite name="s">` + passingCase + `</testsuite></testsuites>`, "malformed JUnit report"},
		{"default-namespace-reset", `<testsuites xmlns=""><testsuite name="s">` + passingCase + `</testsuite></testsuites>`, ""},
		{"prefix-bound-to-namespace", `<testsuites xmlns:x="urn:x"><testsuite name="s">` + passingCase + `</testsuite></testsuites>`, ""},
		// Namespaced attributes, such as a schema location, are not read, even
		// those whose local name the interpreter reads unqualified.
		{"namespaced-attribute", `<testsuites><testsuite name="s" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" ` +
			`xsi:noNamespaceSchemaLocation="report.xsd">` + passingCase + `</testsuite></testsuites>`, ""},
		{"namespaced-count", `<testsuites xmlns:x="urn:x"><testsuite name="s" x:failures="1" x:errors="1">` + passingCase + `</testsuite></testsuites>`, ""},
		{"namespaced-case-name", junitReport(`<testcase xmlns:x="urn:x" x:name="TestNamed"/>`), "no passing test"},
		// Unqualified elements other than results are output, even inside a case.
		{"other-element-in-case", junitReport(testcase("TestPasses", `<detail><system-out>x</system-out></detail>`)), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := interpretJUnit(t, tc.report); got.reason != tc.reason {
				t.Fatalf("reason %q, want %q", got.reason, tc.reason)
			}
		})
	}
}

func TestJUnitXMLRecordsSkips(t *testing.T) {
	t.Run("message-or-text", func(t *testing.T) {
		got := interpretJUnit(t, junitReport(passingCase,
			testcase("TestMessage", `<skipped message="needs a GPU">ignored text</skipped>`),
			testcase("TestText", `<skipped>  no message  </skipped>`),
			testcase("TestBare", `<skipped/>`),
			// A namespaced message is not the message.
			testcase("TestQualified", `<skipped xmlns:x="urn:x" x:message="other">its text</skipped>`)))
		want := []SkippedTest{{Name: "TestMessage", Reason: "needs a GPU"}, {Name: "TestText", Reason: "no message"}, {Name: "TestBare"}, {Name: "TestQualified", Reason: "its text"}}
		if got.reason != "" || !reflect.DeepEqual(got.skipped, want) || got.skippedCount != 4 {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("bounded", func(t *testing.T) {
		cases := []string{passingCase}
		for i := range maxRecordedSkips + 6 {
			cases = append(cases, testcase(fmt.Sprintf("TestSkip%03d", i), "<skipped/>"))
		}
		got := interpretJUnit(t, junitReport(cases...))
		if got.reason != "" || len(got.skipped) != maxRecordedSkips || got.skippedCount != maxRecordedSkips+6 ||
			got.skipped[0].Name != "TestSkip000" || got.skipped[maxRecordedSkips-1].Name != fmt.Sprintf("TestSkip%03d", maxRecordedSkips-1) {
			t.Fatalf("recorded %d of %d: %+v", len(got.skipped), got.skippedCount, got.skipped)
		}
	})
	// Names and reasons are the suite's text: scrubbed and bounded before they
	// reach the result.
	t.Run("scrubbed", func(t *testing.T) {
		token := "ghp_" + strings.Repeat("a", 36)
		// &#10; is a newline in the name, which a record must not carry.
		long := strings.Repeat("n", 300)
		name, reason := "TestSkip\nsecond line "+long, "token "+token+" in a skip"
		got := interpretJUnit(t, junitReport(passingCase,
			`<testcase name="TestSkip&#10;second line `+long+`"><skipped message="`+reason+`"/></testcase>`))
		if len(got.skipped) != 1 {
			t.Fatalf("got %+v", got)
		}
		skip := got.skipped[0]
		if skip.Name != qualificationoutcome.Scrub(name, nil) || skip.Reason != qualificationoutcome.Scrub(reason, nil) ||
			strings.Contains(skip.Reason, token) || len(skip.Name) > qualificationoutcome.MaxMessageBytes || strings.Contains(skip.Name, "\n") {
			t.Fatalf("skip not scrubbed: %+v", skip)
		}
	})
	// Ginkgo's suite nodes and unnamed cases are not tests, so a skip of one is
	// neither counted nor recorded.
	t.Run("not-tests", func(t *testing.T) {
		got := interpretJUnit(t, junitReport(passingCase, `<testcase name="[AfterSuite]"><skipped message="skipped"/></testcase>`,
			`<testcase name="[ReportAfterSuite] selected specs"><skipped/></testcase>`, `<testcase classname="s"><skipped/></testcase>`,
			testcase("TestSkips", "<skipped/>")))
		if got.reason != "" || got.skippedCount != 1 || !reflect.DeepEqual(got.skipped, []SkippedTest{{Name: "TestSkips"}}) {
			t.Fatalf("got %+v", got)
		}
	})
	// A suite node that failed still fails the report.
	t.Run("failed-suite-node", func(t *testing.T) {
		got := interpretJUnit(t, junitReport(passingCase, `<testcase name="[AfterSuite]"><failure/></testcase>`))
		if got.reason != "failure: [AfterSuite]" {
			t.Fatalf("got %+v", got)
		}
	})
	// Text split by comments and CDATA is one reason.
	t.Run("fragmented-text", func(t *testing.T) {
		got := interpretJUnit(t, junitReport(passingCase, testcase("TestText", `<skipped> needs<!-- c --> a <![CDATA[GPU]]> </skipped>`),
			testcase("TestNested", `<skipped>needs <b>a GPU</b></skipped>`)))
		want := []SkippedTest{{Name: "TestText", Reason: "needs a GPU"}, {Name: "TestNested", Reason: "needs a GPU"}}
		if !reflect.DeepEqual(got.skipped, want) {
			t.Fatalf("got %+v", got)
		}
	})
	// A failed report still records what it skipped.
	t.Run("with-failure", func(t *testing.T) {
		got := interpretJUnit(t, junitReport(testcase("TestSkips", "<skipped/>"), testcase("TestFails", "<failure/>")))
		if got.reason != "failure: TestFails" || got.skippedCount != 1 || len(got.skipped) != 1 {
			t.Fatalf("got %+v", got)
		}
	})
}

// Names in a reason are scrubbed too, since the reason reaches the result.
func TestJUnitXMLScrubsReasons(t *testing.T) {
	name := "TestFails " + strings.Repeat("x", 300)
	got := interpretJUnit(t, junitReport(testcase(name, "<failure/>")))
	if got.reason != "failure: "+qualificationoutcome.Scrub(name, nil) {
		t.Fatalf("reason %q", got.reason)
	}
}

// Duplicate detection is linear, so an element with very many distinct
// attributes is decided as fast as it is decoded; a quadratic scan of this one
// would run for minutes.
func TestJUnitXMLDecidesManyAttributes(t *testing.T) {
	var attributes strings.Builder
	for i := range 200_000 {
		fmt.Fprintf(&attributes, ` a%d=""`, i)
	}
	report := junitReport(`<testcase name="TestPasses"` + attributes.String() + ` a0=""/>`)
	if got := interpretJUnit(t, report); got.reason != "malformed JUnit report" {
		t.Fatalf("reason %q", got.reason)
	}
}

func TestJUnitXMLReadErrorsAreNotVerdicts(t *testing.T) {
	readErr := errors.New("disk gone")
	if _, err := interpretJUnitXML(t.Context(), &failingReader{data: []byte("<testsuites><testsuite>"), err: readErr}); !errors.Is(err, readErr) {
		t.Fatalf("read error %v, want %v", err, readErr)
	}
	// A read error wins over a rejection already found.
	report := junitReport(testcase("TestFails", "<failure/>"))
	if _, err := interpretJUnitXML(t.Context(), &failingReader{data: []byte(report[:len(report)-20]), err: readErr}); !errors.Is(err, readErr) {
		t.Fatalf("read error %v, want %v", err, readErr)
	}
	// A canceled interpretation reads nothing, not even the byte-order mark.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	reader := &countingReader{r: strings.NewReader(junitReport(passingCase))}
	if _, err := interpretJUnitXML(canceled, reader); !errors.Is(err, context.Canceled) || reader.reads != 0 {
		t.Fatalf("canceled %v after %d reads", err, reader.reads)
	}
}

type countingReader struct {
	r     io.Reader
	reads int
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}
