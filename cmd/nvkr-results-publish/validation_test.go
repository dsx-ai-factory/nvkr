// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/resultspublish"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

const (
	validationTargetID = "e2e/forge-gb200"
	validationSuiteID  = "nvke/e2e"
	validationReport   = `<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<testsuites><testsuite name="s"><testcase name="TestPasses"></testcase></testsuite></testsuites>` + "\n"
)

// validationFiles writes what an nvke-e2e-gotest job leaves for the helper: the
// plan, the result and, when the result names one, the report in its own
// directory. mutate edits the result before it is written.
type validationFiles struct{ plan, result, reports string }

func writeValidationFiles(t *testing.T, withReport bool, mutate func(map[string]any)) validationFiles {
	t.Helper()
	dir := t.TempDir()
	plan, err := validationplan.Plan{SchemaVersion: validationplan.SchemaVersion, QualificationAuthority: validationplan.AuthorityNone,
		Release: validationplan.ReleaseRef{Reference: "registry.example.test/nvkr/releases@sha256:" + strings.Repeat("1", 64)},
		Targets: []validationplan.Target{{ID: validationTargetID, Executor: validationplan.ExecutorNVKEE2EGoTest,
			Inputs: validationplan.Inputs{Suite: validationSuiteID, TestEnv: "forge", Components: map[string]validationplan.Component{
				"cli": {Reference: "registry.example.test/nvkectl@sha256:" + strings.Repeat("a", 64), Origin: validationplan.OriginRelease}}},
			Source: validationplan.Source{Planner: "nvke-qualify"}}}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	files := validationFiles{plan: filepath.Join(dir, "plan.json"), result: filepath.Join(dir, "result.json"), reports: filepath.Join(dir, "reports")}
	if err := os.WriteFile(files.plan, plan, 0o600); err != nil {
		t.Fatal(err)
	}
	results := map[string]any{"status": "passed"}
	if withReport {
		sum := sha256.Sum256([]byte(validationReport))
		results["testReport"] = map[string]any{"format": "junit-xml", "path": "junit.xml",
			"digest": "sha256:" + hex.EncodeToString(sum[:]), "byteLength": len(validationReport)}
		if err := os.Mkdir(files.reports, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(files.reports, "junit.xml"), []byte(validationReport), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	doc := map[string]any{
		"schemaVersion": validation.ResultSchemaVersion, "id": "0123456789abcdef0123456789abcdef",
		"build": map[string]any{"run": nil}, "status": "passed", "metadata": map[string]any{"target": validationTargetID},
		"suites": []any{map[string]any{"id": validationSuiteID,
			"execution": map[string]any{"state": "completed", "exitCode": 0, "startedAt": "2026-12-15T10:00:00Z", "finishedAt": "2026-12-15T11:00:00Z"},
			"results":   results}},
	}
	if mutate != nil {
		mutate(doc)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.result, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return files
}

func (f validationFiles) args(extra ...string) []string {
	return append([]string{"publish-validation", "--plan", f.plan, "--target", validationTargetID, "--result", f.result}, extra...)
}

// buildDir is the build directory a publish of validationTargetID writes under
// the default dashboard, the slug of the target's id.
func buildDir(t *testing.T, root string) string {
	t.Helper()
	builds, err := filepath.Glob(filepath.Join(root, "groups", "nvkr", "e2e-forge-gb200", "nvke-e2e", "*"))
	if err != nil || len(builds) != 1 {
		t.Fatalf("builds %v %v", builds, err)
	}
	return builds[0]
}

// recordingStore keeps what is written and the order it was written in.
type recordingStore struct {
	objects map[string][]byte
	order   []string
}

func (s *recordingStore) Create(_ context.Context, path string, data []byte) error {
	if _, ok := s.objects[path]; ok {
		return resultspublish.ErrExists
	}
	s.objects[path] = data
	s.order = append(s.order, path)
	return nil
}

func (s *recordingStore) Read(_ context.Context, path string, _ int64) ([]byte, error) {
	data, ok := s.objects[path]
	if !ok {
		return nil, e.New(e.CodeVerifyFailed, "no object")
	}
	return data, nil
}

// buildPrefix is the build directory of started.json, the first object written.
func buildPrefix(started string) string { return strings.TrimSuffix(started, "started.json") }

func statusOf(code e.Code) int { return e.ExitCode(e.New(code, "")) }

// A dry run writes the build a real publish would, the report between its
// headers, with the run identity from the job's environment.
func TestPublishValidationDryRun(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withReport bool
		want       []string
	}{
		{"with a report", true, []string{"artifacts/junit.xml", "finished.json", "started.json"}},
		{"without a report", false, []string{"finished.json", "started.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := writeValidationFiles(t, tc.withReport, nil)
			out := t.TempDir()
			extra := []string{"--local-dir", out}
			if tc.withReport {
				extra = append(extra, "--reports", files.reports)
			}
			got := runCLI(t, jobEnvironment(nil), nil, files.args(extra...)...)
			if got.status != 0 {
				t.Fatalf("status %d: %s", got.status, got.stderr)
			}
			build := buildDir(t, out)
			finished, _ := time.Parse(time.RFC3339, "2026-12-15T11:00:00Z")
			sum := sha256.Sum256([]byte(validationTargetID))
			if want := fmt.Sprintf("%019d-202-1-%s", finished.UnixNano(), hex.EncodeToString(sum[:])); filepath.Base(build) != want {
				t.Fatalf("build %s, want %s from the job's run and attempt", filepath.Base(build), want)
			}
			var objects []string
			_ = filepath.WalkDir(build, func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					rel, _ := filepath.Rel(build, path)
					objects = append(objects, filepath.ToSlash(rel))
				}
				return nil
			})
			if strings.Join(objects, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("objects %v, want %v", objects, tc.want)
			}
		})
	}
}

// With no --local-dir the bucket from the job's environment is opened, once the
// inputs are checked, and the build is written there.
func TestPublishValidationWritesToTheBucket(t *testing.T) {
	files := writeValidationFiles(t, true, nil)
	store, opened := &recordingStore{objects: map[string][]byte{}}, ""
	open := func(_ context.Context, bucket string) (resultspublish.ObjectStore, func() error, error) {
		opened = bucket
		return store, func() error { return nil }, nil
	}
	got := runCLI(t, jobEnvironment(nil), open, files.args("--reports", files.reports, "--dashboard", "forge")...)
	if got.status != 0 || opened != sentinelBucket {
		t.Fatalf("status %d, bucket %q: %s", got.status, opened, got.stderr)
	}
	// started.json first and finished.json last, so a build is complete only when
	// finished.json exists.
	want := []string{"started.json", "artifacts/junit.xml", "finished.json"}
	if len(store.order) != len(want) {
		t.Fatalf("written %v, want %v", store.order, want)
	}
	prefix := buildPrefix(store.order[0])
	for i, path := range store.order {
		if !strings.HasPrefix(path, "groups/nvkr/forge/nvke-e2e/") || path != prefix+want[i] {
			t.Fatalf("written %v, want %v under the supplied dashboard", store.order, want)
		}
	}
}

// Every refusal happens before the store is opened, with its code, and its
// message ends with the validation note and names no bucket. Each row that
// publishes to a directory runs again against the bucket, whose opener fails the
// test, so the checks PublishValidation repeats are made before the store opens.
func TestPublishValidationRefuses(t *testing.T) {
	link := func(t *testing.T, files validationFiles) {
		outside := filepath.Join(t.TempDir(), "junit.xml")
		if err := os.Rename(filepath.Join(files.reports, "junit.xml"), outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(files.reports, "junit.xml")); err != nil {
			t.Fatal(err)
		}
	}
	// says is the part of each refusal's message that names its cause, so a row
	// cannot pass on another check that returns the same code.
	says := map[string]string{
		"no plan flag":                            "requires --plan",
		"no target flag":                          "requires --target",
		"a positional argument":                   "no positional arguments",
		"a plan file that does not exist":         "--plan names no file",
		"a plan that is a link":                   "--plan is a link or not a regular file",
		"a result that is a directory":            "--result is a link or not a regular file",
		"a plan over its bound":                   "plan does not decode",
		"an unknown target":                       "lists no such target",
		"a result for another target":             "names another target",
		"a reports directory that does not exist": "--reports cannot be opened",
		"a report without --reports":              "requires --reports",
		"a report the directory lacks":            "is not in the reports directory",
		"a report that is a link":                 "is a symbolic link",
		"a report that is a directory":            "names is not a regular file",
		"a report over the read-back bound":       "the report the result names is larger than",
		"a report whose bytes changed":            "digest differs",
		"a report path that leaves the directory": "not relative to the reports directory",
		"no result flag":                          "requires --result",
		"an empty dashboard":                      "--dashboard is empty",
		"an empty local directory":                "--local-dir is empty",
		"an empty reports directory":              "--reports is empty",
		"a dashboard that is not a segment":       "lowercase path segments",
		"a report behind a linked directory":      "cannot be reached in the reports directory",
		"a refused result with the bucket set":    "names another target",
		"no bucket and no local directory":        "requires NVKR_RESULTS_BUCKET or --local-dir",
		"no run id in the job's environment":      "no complete workflow run attempt",
	}
	for _, tc := range []struct {
		name    string
		report  bool
		mutate  func(map[string]any)
		prepare func(t *testing.T, files validationFiles)
		args    func(files validationFiles) []string
		env     map[string]string
		code    e.Code
	}{
		{"no plan flag", false, nil, nil, func(f validationFiles) []string {
			return []string{"publish-validation", "--target", validationTargetID, "--result", f.result, "--local-dir", "x"}
		}, nil, e.CodeUsage},
		{"no target flag", false, nil, nil, func(f validationFiles) []string {
			return []string{"publish-validation", "--plan", f.plan, "--result", f.result, "--local-dir", "x"}
		}, nil, e.CodeUsage},
		{"a positional argument", false, nil, nil, func(f validationFiles) []string { return f.args("--local-dir", "x", "extra") }, nil, e.CodeUsage},
		{"a plan file that does not exist", false, nil, func(t *testing.T, f validationFiles) { _ = os.Remove(f.plan) },
			func(f validationFiles) []string { return f.args("--local-dir", "x") }, nil, e.CodeUsage},
		{"a plan that is a link", false, nil, func(t *testing.T, f validationFiles) {
			moved := f.plan + ".real"
			if err := os.Rename(f.plan, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, f.plan); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x") }, nil, e.CodeUsage},
		{"a result that is a directory", false, nil, func(t *testing.T, f validationFiles) {
			_ = os.Remove(f.result)
			if err := os.Mkdir(f.result, 0o700); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x") }, nil, e.CodeUsage},
		{"a plan over its bound", false, nil, func(t *testing.T, f validationFiles) {
			if err := os.WriteFile(f.plan, []byte(strings.Repeat(" ", validationplan.MaxPlanBytes+1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x") }, nil, e.CodeVerifyFailed},
		{"an unknown target", false, nil, nil, func(f validationFiles) []string {
			return []string{"publish-validation", "--plan", f.plan, "--target", "e2e/other", "--result", f.result, "--local-dir", "x"}
		}, nil, e.CodeUsage},
		{"a result for another target", false, func(d map[string]any) { d["metadata"] = map[string]any{"target": "e2e/other"} }, nil,
			func(f validationFiles) []string { return f.args("--local-dir", "x") }, nil, e.CodeVerifyFailed},
		{"a report without --reports", true, nil, nil, func(f validationFiles) []string { return f.args("--local-dir", "x") }, nil, e.CodeUsage},
		{"a reports directory that does not exist", true, nil, func(t *testing.T, f validationFiles) {
			if err := os.RemoveAll(f.reports); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeUsage},
		{"a report the directory lacks", true, nil, func(t *testing.T, f validationFiles) { _ = os.Remove(filepath.Join(f.reports, "junit.xml")) },
			func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeVerifyFailed},
		{"a report that is a link", true, nil, link,
			func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeVerifyFailed},
		{"a report that is a directory", true, nil, func(t *testing.T, f validationFiles) {
			_ = os.Remove(filepath.Join(f.reports, "junit.xml"))
			if err := os.Mkdir(filepath.Join(f.reports, "junit.xml"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeVerifyFailed},
		{"a report over the read-back bound", true, nil, func(t *testing.T, f validationFiles) {
			if err := os.WriteFile(filepath.Join(f.reports, "junit.xml"), make([]byte, resultspublish.MaxReadBytes+1), 0o600); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeVerifyFailed},
		{"a report whose bytes changed", true, nil, func(t *testing.T, f validationFiles) {
			changed := strings.Replace(validationReport, "TestPasses", "TestPassed", 1)
			if err := os.WriteFile(filepath.Join(f.reports, "junit.xml"), []byte(changed), 0o600); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeVerifyFailed},
		{"a report path that leaves the directory", true, func(d map[string]any) {
			d["suites"].([]any)[0].(map[string]any)["results"].(map[string]any)["testReport"].(map[string]any)["path"] = "../junit.xml"
		}, nil, func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeVerifyFailed},
		{"no result flag", false, nil, nil, func(f validationFiles) []string {
			return []string{"publish-validation", "--plan", f.plan, "--target", validationTargetID, "--local-dir", "x"}
		}, nil, e.CodeUsage},
		{"an empty dashboard", false, nil, nil, func(f validationFiles) []string { return f.args("--local-dir", "x", "--dashboard", "") }, nil, e.CodeUsage},
		{"an empty local directory", false, nil, nil, func(f validationFiles) []string { return f.args("--local-dir", "") }, nil, e.CodeUsage},
		{"an empty reports directory", true, nil, nil, func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", "") }, nil, e.CodeUsage},
		{"a dashboard that is not a segment", false, nil, nil, func(f validationFiles) []string { return f.args("--local-dir", "x", "--dashboard", "Bad/Dash") },
			nil, e.CodeUsage},
		// The decoder admits sub/junit.xml, so only the reports directory's root
		// refuses a directory component that links outside it.
		{"a report behind a linked directory", true, func(d map[string]any) {
			d["suites"].([]any)[0].(map[string]any)["results"].(map[string]any)["testReport"].(map[string]any)["path"] = "sub/junit.xml"
		}, func(t *testing.T, f validationFiles) {
			outside := t.TempDir()
			if err := os.Rename(filepath.Join(f.reports, "junit.xml"), filepath.Join(outside, "junit.xml")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(f.reports, "sub")); err != nil {
				t.Fatal(err)
			}
		}, func(f validationFiles) []string { return f.args("--local-dir", "x", "--reports", f.reports) }, nil, e.CodeVerifyFailed},
		{"a refused result with the bucket set", false, func(d map[string]any) { d["metadata"] = map[string]any{"target": "e2e/other"} }, nil,
			func(f validationFiles) []string { return f.args() }, nil, e.CodeVerifyFailed},
		{"no bucket and no local directory", false, nil, nil, func(f validationFiles) []string { return f.args() },
			map[string]string{bucketEnv: ""}, e.CodeUsage},
		{"no run id in the job's environment", false, nil, nil, func(f validationFiles) []string { return f.args("--local-dir", "x") },
			map[string]string{"GITHUB_RUN_ID": ""}, e.CodeProvenanceMissing},
	} {
		for _, bucket := range []bool{false, true} {
			name := tc.name
			if bucket {
				name += " against the bucket"
			}
			t.Run(name, func(t *testing.T) {
				files := writeValidationFiles(t, tc.report, tc.mutate)
				if tc.prepare != nil {
					tc.prepare(t, files)
				}
				args := tc.args(files)
				// A --local-dir of x is made private to this test, and must stay
				// empty. Against the bucket the flag is dropped instead.
				out := filepath.Join(t.TempDir(), "out")
				local := slices.Index(args, "--local-dir")
				switch {
				case local < 0 || args[local+1] != "x":
					if bucket {
						t.Skip("the row does not publish to a directory")
					}
				case bucket:
					args = slices.Delete(args, local, local+2)
				default:
					args[local+1] = out
				}
				got := runCLI(t, jobEnvironment(tc.env), nil, args...)
				if got.status != statusOf(tc.code) {
					t.Fatalf("status %d, want %d: %s", got.status, statusOf(tc.code), got.stderr)
				}
				if want := says[tc.name]; want == "" || !strings.Contains(got.stderr, want) {
					t.Fatalf("stderr %q does not say %q", got.stderr, want)
				}
				// A refusal names a flag and never the path it was given.
				if strings.Contains(got.stderr, filepath.Dir(files.plan)) {
					t.Fatalf("stderr %q names an input path", got.stderr)
				}
				if !strings.HasSuffix(strings.TrimSpace(got.stderr), validationNote) || strings.Contains(got.stderr, verdictNote) ||
					strings.Contains(got.stderr, sentinelBucket) {
					t.Fatalf("stderr %q", got.stderr)
				}
				if entries, err := os.ReadDir(out); err == nil && len(entries) != 0 {
					t.Fatalf("a refusal wrote %v", entries)
				}
			})
		}
	}
}

// readInput reads one byte past the bound it is given and no more, so the
// decoder refuses an oversized plan or result for its size and the read stays
// bounded.
func TestReadInputReadsOneBytePastItsBound(t *testing.T) {
	const limit = 64
	for _, tc := range []struct {
		size, want int
	}{{limit, limit}, {limit + 1, limit + 1}, {limit + 10, limit + 1}} {
		path := filepath.Join(t.TempDir(), "input.json")
		if err := os.WriteFile(path, make([]byte, tc.size), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := readInput(newFlags("publish-validation"), "plan", path, limit)
		if err != nil || len(raw) != tc.want {
			t.Fatalf("a %d-byte file read %d bytes, want %d: %v", tc.size, len(raw), tc.want, err)
		}
	}
}
