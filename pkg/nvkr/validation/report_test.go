// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func digestOf(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// junitCatalog returns a catalog whose contract suite declares junit-xml/v1 with
// the report site.junit.xml, plus one more suite for each name in others, which
// declares the same interpreter with that report name.
func junitCatalog(t *testing.T, others ...string) string {
	t.Helper()
	raw := shippedContract(t)
	root := t.TempDir()
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(goTestJSONResults), []byte(junitXMLResults("site.junit.xml")), 1))
	for i, report := range others {
		id := "nvke/nvkectl/other" + string(rune('a'+i))
		doc := bytes.Replace(raw, []byte("id: nvke/nvkectl/contract"), []byte("id: "+id), 1)
		doc = bytes.Replace(doc, []byte(goTestJSONResults), []byte(junitXMLResults(report)), 1)
		writeCatalogFile(t, filepath.Join(root, id+".yaml"), doc)
	}
	return root
}

// The execution records the exact bytes of the report it read, whatever the
// verdict, and copies them to the reports directory only when one is given.
func TestExecuteRecordsReport(t *testing.T) {
	passing, failing := junitReport(passingCase), junitReport(testcase("TestFails", "<failure/>"))
	for _, tc := range []struct {
		name     string
		report   string
		retain   func(t *testing.T) string
		status   SuiteStatus
		wantCopy bool
		reason   string
	}{
		{"passed and retained", passing, func(t *testing.T) string { return t.TempDir() }, StatusPassed, true, ""},
		{"failed and retained", failing, func(t *testing.T) string { return t.TempDir() }, StatusFailed, true, ""},
		{"recorded without a copy", passing, func(*testing.T) string { return "" }, StatusPassed, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound := junitFixtureBound(t)
			fake, retain := &fakeExecutor{t: t, during: writesReport(t, tc.report)}, tc.retain(t)
			result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), ReportsOut: retain}, fake.executor())
			if tc.status == StatusPassed && err != nil {
				t.Fatal(err)
			}
			if result.Status != tc.status || result.Report == nil ||
				*result.Report != (SuiteReport{Name: "site.junit.xml", Digest: digestOf(tc.report), ByteLength: int64(len(tc.report))}) {
				t.Fatalf("execution %+v report %+v", result, result.Report)
			}
			if !tc.wantCopy {
				return
			}
			got, err := os.ReadFile(filepath.Join(retain, "site.junit.xml"))
			if err != nil || string(got) != tc.report {
				t.Fatalf("retained %q %v", got, err)
			}
			if info, err := os.Stat(filepath.Join(retain, "site.junit.xml")); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("retained mode %v %v", info, err)
			}
		})
	}
}

// A suite that wrote no report, or whose interpreter reads output, records none.
func TestExecuteRecordsNoReport(t *testing.T) {
	retain := t.TempDir()
	bound := junitFixtureBound(t)
	result, _ := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), ReportsOut: retain}, (&fakeExecutor{t: t}).executor())
	if result.Status != StatusFailed || result.Report != nil {
		t.Fatalf("a suite that wrote no report: %+v", result)
	}
	goTest, _ := boundFixture(t, preparedFixture(t))
	result, err := goTest.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), ReportsOut: retain}, (&fakeExecutor{t: t}).executor())
	if err != nil || result.Report != nil {
		t.Fatalf("a go-test-json suite: %+v %v", result, err)
	}
	if entries, err := os.ReadDir(retain); err != nil || len(entries) != 0 {
		t.Fatalf("nothing is retained: %v %v", entries, err)
	}
}

// A report that cannot be copied makes the suite an execution error and records
// no report, so the result never names bytes nobody can fetch. An existing copy is
// never overwritten.
func TestExecuteRefusesUnretainableReport(t *testing.T) {
	report := junitReport(passingCase)
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) string
		check func(t *testing.T, dir string)
	}{
		{"reports directory missing", func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") }, func(*testing.T, string) {}},
		{"a copy already exists", func(t *testing.T) string {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "site.junit.xml"), []byte("earlier"), 0o600); err != nil {
				t.Fatal(err)
			}
			return dir
		}, func(t *testing.T, dir string) {
			if got, _ := os.ReadFile(filepath.Join(dir, "site.junit.xml")); string(got) != "earlier" {
				t.Fatalf("the existing copy was overwritten: %q", got)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, dir := junitFixtureBound(t), tc.setup(t)
			fake := &fakeExecutor{t: t, during: writesReport(t, report)}
			result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), ReportsOut: dir}, fake.executor())
			catalogCode(t, err, e.CodeBuildFailed)
			if result.Status != StatusExecutionError || result.Report != nil || !strings.Contains(result.Reason, "could not be retained") {
				t.Fatalf("execution %+v", result)
			}
			tc.check(t, dir)
		})
	}
}

// The command that wrote the report is the only writer of its reports directory,
// so the digest names the bytes the interpreter then reads.
func TestExecuteReportDigestNamesInterpretedBytes(t *testing.T) {
	report := junitReport(passingCase, testcase("TestSkips", `<skipped message="needs a GPU"/>`))
	bound := junitFixtureBound(t)
	fake := &fakeExecutor{t: t, during: func(command pipeline.IsolatedCommand) { writesReport(t, report)(command) }}
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
	if err != nil || result.SkippedCount != 1 || result.Report == nil || result.Report.Digest != digestOf(report) {
		t.Fatalf("execution %+v %v", result, err)
	}
}

// An invocation with an output directory writes result.json and each suite's
// report there, and the result names the report by its path, digest and length.
func TestRunWritesOutDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, report string
		status       ResultStatus
	}{
		{"passed", junitReport(passingCase), ResultPassed},
		{"failed", junitReport(testcase("TestFails", "<failure/>")), ResultFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			f.executor.during = writesReport(t, tc.report)
			request := f.request("nvke/nvkectl/contract")
			request.Catalog, request.Out = junitCatalog(t), filepath.Join(t.TempDir(), "nested", "out")
			// A declared parameter and metadata make every field of the record count.
			contract := filepath.Join(request.Catalog, "nvke/nvkectl/contract.yaml")
			raw, err := os.ReadFile(contract)
			if err != nil || !bytes.Contains(raw, []byte("timeout: 30m")) {
				t.Fatalf("contract %v", err)
			}
			writeCatalogFile(t, contract, bytes.Replace(raw, []byte("timeout: 30m"), []byte("timeout: 30m\nparameters:\n  dryRun: {default: a}"), 1))
			request.Metadata = map[string]string{"target": "e2e/forge-gb200"}
			result, err := run(t.Context(), request, f.invocation())
			if tc.status == ResultPassed && err != nil {
				t.Fatal(err)
			}
			if result.Metadata["target"] != "e2e/forge-gb200" || result.Suites[0].Parameters["dryRun"] != "a" {
				t.Fatalf("record %+v", result)
			}
			printed, marshalErr := canonical.Marshal(result)
			if written, _ := os.ReadFile(filepath.Join(request.Out, "result.json")); marshalErr != nil || string(written) != string(printed)+"\n" {
				t.Fatalf("result.json is not the printed record plus a newline: %v\n%s", marshalErr, written)
			}
			if tc.status == ResultFailed {
				catalogCode(t, err, e.CodeBuildFailed)
			}
			raw, readErr := os.ReadFile(filepath.Join(request.Out, "result.json"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			decoded, decodeErr := DecodeResult(raw)
			if decodeErr != nil || decoded.Result.Status != tc.status || result.Status != tc.status {
				t.Fatalf("result.json %v status %s %s", decodeErr, decoded.Result.Status, result.Status)
			}
			report := decoded.Result.Suites[0].Results.TestReport
			if report == nil || *report != (ResultReport{Format: ReportFormatJUnitXML, Path: "site.junit.xml", Digest: digestOf(tc.report), ByteLength: int64(len(tc.report))}) {
				t.Fatalf("test report %+v", report)
			}
			if decoded.Presence("suites.0.results.testReport") != Value {
				t.Fatal("the report reference is not on the wire")
			}
			kept, readErr := os.ReadFile(filepath.Join(request.Out, "reports", report.Path))
			if readErr != nil || string(kept) != tc.report {
				t.Fatalf("retained report %q %v", kept, readErr)
			}
			if !strings.HasSuffix(string(raw), "\n") {
				t.Fatal("result.json has no final newline")
			}
			if info, err := os.Stat(filepath.Join(request.Out, "result.json")); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("result.json mode %v %v", info, err)
			}
			for _, dir := range []string{filepath.Dir(request.Out), request.Out, filepath.Join(request.Out, "reports")} {
				if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
					t.Fatalf("%s mode %v %v", dir, info, err)
				}
			}
		})
	}
}

// Without an output directory nothing is written, and the result still names the
// report the suite wrote.
func TestRunRecordsReportWithoutOut(t *testing.T) {
	f := newRunFixture(t)
	report := junitReport(passingCase)
	f.executor.during = writesReport(t, report)
	request := f.request("nvke/nvkectl/contract")
	request.Catalog = junitCatalog(t)
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	got := result.Suites[0].Results.TestReport
	if got == nil || got.Digest != digestOf(report) || got.Path != "site.junit.xml" || got.ByteLength != int64(len(report)) {
		t.Fatalf("test report %+v", got)
	}
}

// A suite that declares no report has no reference, and its output directory
// holds an empty reports directory and the result.
func TestRunWithoutReportHasNoReference(t *testing.T) {
	f := newRunFixture(t)
	request := f.request("nvke/nvkectl/contract")
	request.Out = filepath.Join(t.TempDir(), "out")
	result, err := run(t.Context(), request, f.invocation())
	if err != nil || result.Suites[0].Results.TestReport != nil {
		t.Fatalf("%+v %v", result.Suites[0].Results, err)
	}
	if entries, err := os.ReadDir(filepath.Join(request.Out, "reports")); err != nil || len(entries) != 0 {
		t.Fatalf("reports %v %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(request.Out, "result.json")); err != nil {
		t.Fatal(err)
	}
}

// The output directory and the selection are admitted before any Run access or
// suite work, and a refusal creates nothing.
func TestRunRefusesOutBeforeWork(t *testing.T) {
	existing := t.TempDir()
	workspace := t.TempDir()
	for _, tc := range []struct {
		name    string
		catalog func(t *testing.T) string
		out     func(t *testing.T) string
		root    func(t *testing.T) string
	}{
		{"output directory exists", nil, func(*testing.T) string { return existing }, nil},
		{"output directory with a control character", nil, func(t *testing.T) string { return filepath.Join(t.TempDir(), "a\nb") }, nil},
		{"output directory inside the workspace root", nil, func(*testing.T) string { return filepath.Join(workspace, "out") }, func(*testing.T) string { return workspace }},
		{"workspace root inside the output directory", nil, func(t *testing.T) string { return filepath.Join(t.TempDir(), "out") },
			func(t *testing.T) string { return "" }},
		{"two suites with one report name", func(t *testing.T) string { return junitCatalog(t, "site.junit.xml") }, nil, nil},
		{"two suites whose report names differ only by case", func(t *testing.T) string { return junitCatalog(t, "SITE.junit.xml") }, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			request := f.request("nvke/nvkectl/contract", "nvke/nvkectl/othera")
			if tc.catalog == nil {
				request.Selections = []string{"nvke/nvkectl/contract"}
			} else {
				request.Catalog = tc.catalog(t)
			}
			request.Out = filepath.Join(t.TempDir(), "out")
			if tc.out != nil {
				request.Out = tc.out(t)
			}
			if tc.root != nil {
				request.WorkspaceRoot = tc.root(t)
			}
			if tc.name == "workspace root inside the output directory" {
				request.WorkspaceRoot = filepath.Join(request.Out, "work")
			}
			result, err := run(t.Context(), request, f.invocation())
			catalogCode(t, err, e.CodeUsage)
			if result != nil || len(f.opened) != 0 || len(f.builds) != 0 || len(f.executed) != 0 || f.run.closes != 0 {
				t.Fatalf("work happened: %v %v %v", result, f.opened, f.executed)
			}
			if tc.name != "output directory exists" {
				if _, statErr := os.Stat(request.Out); !os.IsNotExist(statErr) {
					t.Fatalf("a refusal created the output directory: %v", statErr)
				}
			}
		})
	}
}

// A suite with no results block declares no report, so it has no report name to
// share and no reference to record.
func TestRunOutAcceptsSuiteWithoutResults(t *testing.T) {
	root := t.TempDir()
	raw := shippedContract(t)
	if !bytes.Contains(raw, []byte(goTestJSONResults)) {
		t.Fatal("shipped contract no longer declares its interpreter")
	}
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(goTestJSONResults), nil, 1))
	f := newRunFixture(t)
	request := f.request("nvke/nvkectl/contract")
	request.Catalog, request.Out = root, filepath.Join(t.TempDir(), "out")
	result, err := run(t.Context(), request, f.invocation())
	if err != nil || result.Suites[0].Results.TestReport != nil || result.Suites[0].Results.Interpreter != nil {
		t.Fatalf("%+v %v", result.Suites[0].Results, err)
	}
}

// When the output directory cannot be created after the Run is bound, the Run is
// released and no suite runs.
func TestRunReleasesRunWhenOutCannotBeCreated(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a directory mode does not stop root")
	}
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	f := newRunFixture(t)
	request := f.request("nvke/nvkectl/contract")
	request.Out = filepath.Join(parent, "out")
	result, err := run(t.Context(), request, f.invocation())
	catalogCode(t, err, e.CodeInternal)
	if result != nil || len(f.executed) != 0 || f.run.closes != 1 {
		t.Fatalf("result %v executed %v closes %d", result, f.executed, f.run.closes)
	}
}

// A command that exits with a failing status fails by that status. Its report is
// recorded and retained but not interpreted, so a run whose tests failed names the
// report that lists them.
func TestExecuteRecordsReportAfterAFailingExitStatus(t *testing.T) {
	failing := junitReport(testcase("TestFails", "<failure/>"))
	for _, tc := range []struct {
		name   string
		report bool
		retain func(t *testing.T) string
		status SuiteStatus
		reason string
		record bool
	}{
		{"recorded and retained", true, func(t *testing.T) string { return t.TempDir() }, StatusFailed, "suite command exited with status 1", true},
		{"recorded without a copy", true, func(*testing.T) string { return "" }, StatusFailed, "suite command exited with status 1", true},
		{"no report written", false, func(t *testing.T) string { return t.TempDir() }, StatusFailed, "suite command exited with status 1", false},
		{"a copy that already exists", true, func(t *testing.T) string {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "site.junit.xml"), []byte("earlier"), 0o600); err != nil {
				t.Fatal(err)
			}
			return dir
		}, StatusFailed, "suite command exited with status 1, and its report could not be retained", false},
		{"a report that is a symbolic link", true, func(t *testing.T) string { return t.TempDir() }, StatusFailed,
			"suite command exited with status 1, and its report could not be read", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, retain := junitFixtureBound(t), tc.retain(t)
			fake := &fakeExecutor{t: t, results: []error{nil, exitStatus(t, 1)}}
			if tc.report {
				fake.during = writesReport(t, failing)
			}
			if tc.name == "a report that is a symbolic link" {
				outside := filepath.Join(t.TempDir(), "outside.xml")
				if err := os.WriteFile(outside, []byte(failing), 0o600); err != nil {
					t.Fatal(err)
				}
				fake.during = func(command pipeline.IsolatedCommand) {
					if command.Offline {
						_ = os.Symlink(outside, filepath.Join(command.Reports, "site.junit.xml"))
					}
				}
			}
			result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), ReportsOut: retain}, fake.executor())
			catalogCode(t, err, e.CodeBuildFailed)
			if result.Status != tc.status || result.Reason != tc.reason || result.Interpreter != "" || result.ExitCode == nil || *result.ExitCode != 1 {
				t.Fatalf("execution %+v", result)
			}
			if !tc.record {
				if result.Report != nil {
					t.Fatalf("recorded %+v", result.Report)
				}
				if retain != "" && tc.name != "a copy that already exists" {
					if entries, _ := os.ReadDir(retain); len(entries) != 0 {
						t.Fatalf("retained %v", entries)
					}
				}
				return
			}
			if result.Report == nil || *result.Report != (SuiteReport{Name: "site.junit.xml", Digest: digestOf(failing), ByteLength: int64(len(failing))}) {
				t.Fatalf("report %+v", result.Report)
			}
			if retain == "" {
				return
			}
			if got, err := os.ReadFile(filepath.Join(retain, "site.junit.xml")); err != nil || string(got) != failing {
				t.Fatalf("retained %q %v", got, err)
			}
		})
	}
}

// The overlap of the output directory and the workspace root is decided on the
// paths the filesystem sees, so a symbolic link to either is refused too, and a
// directory beside the workspace root reached through the same link is accepted.
func TestRunComparesOutAndWorkspaceRootThroughLinks(t *testing.T) {
	real := t.TempDir()
	workspace := filepath.Join(real, "ws")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(real, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	aliasA := filepath.Join(t.TempDir(), "alias-a")
	if err := os.Symlink(filepath.Join(real, "a"), aliasA); err != nil {
		t.Fatal(err)
	}
	pendingLink := filepath.Join(t.TempDir(), "pending-link")
	if err := os.Symlink(filepath.Join(real, "pending-out"), pendingLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(workspace, filepath.Join(real, "alias-ws")); err != nil {
		t.Fatal(err)
	}
	// root-a points at "root-b/", whose trailing separator would hide that root-b is
	// a dangling link to the output directory.
	chain := t.TempDir()
	if err := os.Symlink("root-b"+string(filepath.Separator), filepath.Join(chain, "root-a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("out", filepath.Join(chain, "root-b")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, out, root string
	}{
		{"an output directory inside the workspace root, canonically", filepath.Join(workspace, "out"), workspace},
		{"an output directory inside the workspace root, through a link", filepath.Join(alias, "ws", "out"), workspace},
		{"a workspace root, through a link, that holds the output directory", filepath.Join(workspace, "out"), filepath.Join(alias, "ws")},
		{"a workspace root inside the output directory, through a link", filepath.Join(alias, "ws"), filepath.Join(workspace, "inner")},
		{"an output directory inside the workspace root, by case", filepath.Join(real, "WS", "out"), workspace},
		{"a workspace root inside the output directory, by case, neither existing", filepath.Join(real, "fresh-out"), filepath.Join(real, "FRESH-OUT", "inner")},
		// The filesystem applies '..' after the link, to real/a's parent, so this is real/ws/out.
		{"an output directory inside the workspace root, by '..' after a link", aliasA + string(filepath.Separator) + ".." +
			string(filepath.Separator) + "ws" + string(filepath.Separator) + "out", workspace},
		{"a workspace root that is a dangling link to the output directory", filepath.Join(real, "pending-out"), pendingLink},
		{"a workspace root that is a dangling link to the output directory, with a trailing separator",
			filepath.Join(real, "pending-out"), pendingLink + string(filepath.Separator)},
		{"a workspace root whose link target ends in a separator before a dangling link to the output directory",
			filepath.Join(chain, "out"), filepath.Join(chain, "root-a")},
		// The filesystem refuses '..' after a name that does not exist, and cleaning it
		// away would skip the link to the workspace root after it.
		{"an output directory inside the workspace root, by '..' after a missing name", real + string(filepath.Separator) +
			strings.Join([]string{"missing", "..", "alias-ws", "out"}, string(filepath.Separator)), workspace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			request := f.request("nvke/nvkectl/contract")
			request.Out, request.WorkspaceRoot = tc.out, tc.root
			if tc.name == "a workspace root inside the output directory, through a link" {
				request.Out = filepath.Join(alias, "fresh")
				request.WorkspaceRoot = filepath.Join(real, "fresh", "inner")
			}
			result, err := run(t.Context(), request, f.invocation())
			catalogCode(t, err, e.CodeUsage)
			if result != nil || len(f.opened) != 0 || len(f.executed) != 0 {
				t.Fatalf("work happened: %v %v", f.opened, f.executed)
			}
		})
	}
	t.Run("a directory beside the workspace root, through a link", func(t *testing.T) {
		f := newRunFixture(t)
		request := f.request("nvke/nvkectl/contract")
		request.Out, request.WorkspaceRoot = filepath.Join(alias, "beside"), workspace
		if _, err := run(t.Context(), request, f.invocation()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(real, "beside", "result.json")); err != nil {
			t.Fatal(err)
		}
	})
	// The path admitted is the path created, where the filesystem resolves it.
	t.Run("a directory beside the workspace root, by '..' after a link", func(t *testing.T) {
		f := newRunFixture(t)
		request := f.request("nvke/nvkectl/contract")
		request.Out = aliasA + string(filepath.Separator) + ".." + string(filepath.Separator) + "beside-dots"
		request.WorkspaceRoot = workspace
		if _, err := run(t.Context(), request, f.invocation()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(real, "beside-dots", "result.json")); err != nil {
			t.Fatal(err)
		}
	})
}

// A result.json that cannot be written is an error the run returns with its
// Result, and a file already there is left as it was.
func TestRunReturnsTheErrorOfWritingTheResult(t *testing.T) {
	f := newRunFixture(t)
	request := f.request("nvke/nvkectl/contract")
	request.Out = filepath.Join(t.TempDir(), "out")
	f.executor.during = func(command pipeline.IsolatedCommand) {
		if command.Offline {
			if err := os.WriteFile(filepath.Join(request.Out, "result.json"), []byte("planted"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	result, err := run(t.Context(), request, f.invocation())
	catalogCode(t, err, e.CodeInternal)
	if result == nil || result.Status != ResultPassed {
		t.Fatalf("result %+v", result)
	}
	if got, _ := os.ReadFile(filepath.Join(request.Out, "result.json")); string(got) != "planted" {
		t.Fatalf("result.json %q", got)
	}
}

// A suite stopped by a launch error, a timeout or a cancellation records no report
// and retains none, even when it wrote one.
func TestExecuteRecordsNoReportWhenTheCommandDidNotExit(t *testing.T) {
	report := junitReport(passingCase)
	timedOut := e.Wrap(e.CodeTimeout, pipeline.ErrCommandTimedOut, "container execution canceled")
	for _, tc := range []struct {
		name        string
		result      func(t *testing.T) error
		cancel      bool
		termination Termination
		code        e.Code
	}{
		{"the runtime refused to launch it", func(t *testing.T) error { return exitStatus(t, 125) }, false, TerminationLaunchError, e.CodeBuildFailed},
		{"its command was not found", func(t *testing.T) error { return exitStatus(t, 127) }, false, TerminationLaunchError, e.CodeBuildFailed},
		{"its timeout fired", func(*testing.T) error { return timedOut }, false, TerminationTimeout, e.CodeTimeout},
		{"it was canceled", func(*testing.T) error { return e.Wrap(e.CodeTimeout, context.Canceled, "container execution canceled") }, true,
			TerminationCanceled, e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, retain := junitFixtureBound(t), t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			write := writesReport(t, report)
			fake := &fakeExecutor{t: t, results: []error{nil, tc.result(t)}, during: func(command pipeline.IsolatedCommand) {
				write(command)
				if tc.cancel && command.Offline {
					cancel()
				}
			}}
			result, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), ReportsOut: retain}, fake.executor())
			catalogCode(t, err, tc.code)
			if result.Termination != tc.termination || result.Status != StatusExecutionError || result.Report != nil {
				t.Fatalf("execution %+v", result)
			}
			if entries, err := os.ReadDir(retain); err != nil || len(entries) != 0 {
				t.Fatalf("retained %v %v", entries, err)
			}
		})
	}
}

// An output directory whose name exists as a dangling link is refused, so the
// output is never created at the link's target.
func TestRunRefusesAnOutputDirectoryThatIsADanglingLink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "elsewhere")
	link := filepath.Join(t.TempDir(), "out")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	dot := string(filepath.Separator) + "."
	for _, out := range []string{link, link + string(filepath.Separator), link + dot, link + dot + string(filepath.Separator), link + dot + dot} {
		f := newRunFixture(t)
		request := f.request("nvke/nvkectl/contract")
		request.Out = out
		result, err := run(t.Context(), request, f.invocation())
		catalogCode(t, err, e.CodeUsage)
		if result != nil || len(f.opened) != 0 {
			t.Fatalf("work happened for %q", out)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("the link target was created for %q: %v", out, err)
		}
	}
}

// When the reports directory cannot be created, createOut removes the output
// directory it made, so a retry with the same name is not refused as existing.
func TestCreateOutRemovesTheOutputDirectoryWhenReportsFail(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	err := createOut(out, filepath.Join(out, "missing", "reports"))
	catalogCode(t, err, e.CodeInternal)
	if _, statErr := os.Lstat(out); !os.IsNotExist(statErr) {
		t.Fatalf("the output directory was left behind: %v", statErr)
	}
}

// A dangling link above the output directory is refused, as mkdir -p would refuse
// it, and the output is not created at the link's target.
func TestRunRefusesADanglingLinkAboveTheOutputDirectory(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone", "elsewhere")
	latest := filepath.Join(t.TempDir(), "latest")
	if err := os.Symlink(gone, latest); err != nil {
		t.Fatal(err)
	}
	// A repeated separator after the link must not hide it from the refusal.
	for _, sep := range []string{"/", "//", "///"} {
		f := newRunFixture(t)
		request := f.request("nvke/nvkectl/contract")
		request.Out = latest + strings.ReplaceAll(sep, "/", string(filepath.Separator)) + "run1"
		result, err := run(t.Context(), request, f.invocation())
		catalogCode(t, err, e.CodeUsage)
		if result != nil || len(f.opened) != 0 {
			t.Fatalf("work happened for %q", request.Out)
		}
		if _, err := os.Lstat(filepath.Dir(gone)); !os.IsNotExist(err) {
			t.Fatalf("the link target was created: %v", err)
		}
	}
}

// The output directory must not contain or lie inside a directory the invocation
// reads or writes: the attempts root, whose listing reads every entry, a build's
// new attempt, or the validator catalog, whose loading reads every file.
func TestRunRefusesOutInsideAManagedDirectory(t *testing.T) {
	attempts := t.TempDir()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, request *Request)
	}{
		{"a direct child of an existing Run's attempts root", func(t *testing.T, request *Request) {
			request.Run = filepath.Join(attempts, "build-001")
			request.Out = filepath.Join(attempts, "validation-1")
		}},
		// Shell completion ends a directory with a separator, which must not make the
		// Run stand in for the directory that holds it.
		{"a direct child of the attempts root of a Run named with a trailing separator", func(t *testing.T, request *Request) {
			request.Run = filepath.Join(attempts, "build-001") + string(filepath.Separator)
			request.Out = filepath.Join(attempts, "validation-1")
		}},
		{"a direct child of the attempts root of a Run named with a repeated separator", func(t *testing.T, request *Request) {
			request.Run = filepath.Join(attempts, "build-001") + strings.Repeat(string(filepath.Separator), 2)
			request.Out = filepath.Join(attempts, "validation-1")
		}},
		{"a directory beside an existing Run named relative to the working directory", func(t *testing.T, request *Request) {
			t.Chdir(t.TempDir())
			request.Run, request.Out = "build-001", "validation-1"
		}},
		{"a directory beside a build's attempt when the attempts root is the working directory", func(t *testing.T, request *Request) {
			t.Chdir(t.TempDir())
			request.Run, request.Build = "", &BuildRequest{Definition: "d.yaml", Environment: "e.yaml", Attempt: "a1", AttemptsRoot: ".", GeneratorVersion: "test"}
			request.Out = "validation-1"
		}},
		{"the attempt a build is about to create", func(t *testing.T, request *Request) {
			request.Run, request.Build = "", &BuildRequest{Definition: "d.yaml", Environment: "e.yaml", Attempt: "a1", AttemptsRoot: attempts, GeneratorVersion: "test"}
			request.Out = filepath.Join(attempts, "a1")
		}},
		{"a directory inside the validator catalog", func(t *testing.T, request *Request) {
			request.Out = filepath.Join(request.Catalog, "out")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			request := f.request("nvke/nvkectl/contract")
			tc.setup(t, &request)
			result, err := run(t.Context(), request, f.invocation())
			catalogCode(t, err, e.CodeUsage)
			if result != nil || len(f.opened) != 0 || len(f.builds) != 0 || len(f.executed) != 0 {
				t.Fatalf("work happened: %v %v %v", f.opened, f.builds, f.executed)
			}
			if _, statErr := os.Lstat(request.Out); !os.IsNotExist(statErr) {
				t.Fatalf("a refusal created the output directory: %v", statErr)
			}
		})
	}
}

// Two suites may declare the same report name when nothing is retained, since
// only the output directory would give their reports one path.
func TestRunAllowsASharedReportNameWithoutOut(t *testing.T) {
	f := newRunFixture(t)
	f.executor.during = writesReport(t, junitReport(passingCase))
	request := f.request("nvke/nvkectl/contract", "nvke/nvkectl/othera")
	request.Catalog = junitCatalog(t, "site.junit.xml")
	if _, err := run(t.Context(), request, f.invocation()); err != nil {
		t.Fatal(err)
	}
	if len(f.executed) != 2 {
		t.Fatalf("executed %v", f.executed)
	}
}

// An output directory outside the working directory is admitted when an existing
// Run is named relative to it, so the working directory as attempts root refuses
// only what lies inside it.
func TestRunAdmitsOutOutsideARunInTheWorkingDirectory(t *testing.T) {
	f := newRunFixture(t)
	request := f.request("nvke/nvkectl/contract")
	t.Chdir(t.TempDir())
	request.Run, request.Out = "build-001", filepath.Join(t.TempDir(), "out")
	if _, err := run(t.Context(), request, f.invocation()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(request.Out, "result.json")); err != nil {
		t.Fatal(err)
	}
}
