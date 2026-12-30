// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/resultspublish"
)

const (
	validationTarget = "e2e/forge-gb200-amd64-ubuntu-24.04-kube-1.36"
	// validationTargetHash is the SHA-256 of validationTarget, computed apart from
	// the code under test.
	validationTargetHash = "35c6f4662f7e4bc45d2509bea6b1b58cde1434dafcac668c8638a3add99507cf"
	// validationBuild is the build name of validationOf: its finish time in
	// nanoseconds, the run id, the attempt and the target's hash.
	validationBuild     = "1797332400000000000-48803238609-1-" + validationTargetHash
	validationDashboard = "e2e-forge-gb200-amd64-ubuntu-24.04-kube-1.36"
	validationTab       = "nvke-e2e"
)

var validationRelease = "releases@sha256:" + strings.Repeat("6", 64)

// validationOf is a valid passed build of target validationTarget, finished at
// 2026-12-15T11:00:00Z by attempt 1 of run 48803238609.
func validationOf() resultspublish.ValidationBuild {
	return resultspublish.ValidationBuild{
		TargetID: validationTarget, Suite: "nvke/e2e", Release: validationRelease, Verdict: resultspublish.VerdictPassed,
		Started:  time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
		Finished: time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC),
		Run: resultspublish.RunIdentity{Repository: "dsx-ai-factory/nvkr", RunID: "48803238609", Attempt: "1",
			Commit: strings.Repeat("a", 40)},
	}
}

func validationPaths(dashboard, tab, build string) (started, finished string) {
	base := "groups/nvkr/" + dashboard + "/" + tab + "/" + build + "/"
	return base + "started.json", base + "finished.json"
}

type buildDocument struct {
	Timestamp int64             `json:"timestamp"`
	Passed    *bool             `json:"passed"`
	Result    string            `json:"result"`
	Metadata  map[string]string `json:"metadata"`
}

func decodeBuildDocument(t *testing.T, raw []byte) buildDocument {
	t.Helper()
	var doc buildDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return doc
}

func TestPublishValidationLayout(t *testing.T) {
	startedPath, finishedPath := validationPaths(validationDashboard, validationTab, validationBuild)
	t.Run("the dashboard defaults to the target's slug and the tab is the suite's", func(t *testing.T) {
		store := newMemStore()
		if err := resultspublish.PublishValidation(t.Context(), store, validationOf()); err != nil {
			t.Fatal(err)
		}
		if got, want := store.createdPaths(), []string{startedPath, finishedPath}; !slices.Equal(got, want) {
			t.Fatalf("created %q, want %q", got, want)
		}
	})
	t.Run("a supplied dashboard replaces the slug", func(t *testing.T) {
		build := validationOf()
		build.Dashboard = "forge-gb200-amd64-ubuntu-24.04-kube-1.36"
		store := newMemStore()
		if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
			t.Fatal(err)
		}
		started, finished := validationPaths(build.Dashboard, validationTab, validationBuild)
		if got, want := store.createdPaths(), []string{started, finished}; !slices.Equal(got, want) {
			t.Fatalf("created %q, want %q", got, want)
		}
	})
}

func TestPublishValidationMetadata(t *testing.T) {
	for _, tc := range []struct {
		verdict resultspublish.Verdict
		passed  bool
		result  string
	}{
		{resultspublish.VerdictPassed, true, "SUCCESS"},
		{resultspublish.VerdictFailed, false, "FAILURE"},
		{resultspublish.VerdictExecutionError, false, "FAILURE"},
	} {
		t.Run(string(tc.verdict), func(t *testing.T) {
			build := validationOf()
			build.Verdict = tc.verdict
			store := newMemStore()
			if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
				t.Fatal(err)
			}
			startedPath, finishedPath := validationPaths(validationDashboard, validationTab, validationBuild)
			want := map[string]string{
				"sha": strings.Repeat("a", 40), "source_run": "48803238609-1", "qualifier_run": "48803238609-1", "lane": "none",
				"run_url": "https://github.com/dsx-ai-factory/nvkr/actions/runs/48803238609/attempts/1",
				"status":  string(tc.verdict), "release": validationRelease,
			}
			started, finished := decodeBuildDocument(t, store.objects[startedPath]), decodeBuildDocument(t, store.objects[finishedPath])
			if !maps.Equal(finished.Metadata, want) || !maps.Equal(started.Metadata, want) {
				t.Fatalf("metadata started %v finished %v, want %v", started.Metadata, finished.Metadata, want)
			}
			if started.Timestamp != 1797328800 || started.Passed != nil || started.Result != "" {
				t.Fatalf("started.json %+v, want only the start in seconds and the metadata", started)
			}
			if finished.Timestamp != 1797332400 || finished.Passed == nil || *finished.Passed != tc.passed || finished.Result != tc.result {
				t.Fatalf("finished.json %+v, want %d %v %s", finished, 1797332400, tc.passed, tc.result)
			}
		})
	}
}

func TestSlug(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"e2e/forge-GB200", "e2e-forge-gb200"},
		{"nvke/nvkectl/contract", "nvke-nvkectl-contract"},
		{validationTarget, validationDashboard},
		{"Hello World!", "hello-world"},
		{"a  b", "a-b"},
		{"a/-/b", "a---b"},
		{"suite--gpu", "suite--gpu"},
		{"a---b", "a---b"},
		{"-a-", "a"},
		{"a__b..c", "a__b..c"},
		{"///", ""},
		{"aéb", "a-b"},
		{"é", ""},
		// U+212A folds to a lowercase k under Unicode case mapping, and a slug is ASCII only.
		{"K", ""},
	} {
		if got := resultspublish.Slug(tc.in); got != tc.want {
			t.Errorf("Slug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPublishValidationBuildNames(t *testing.T) {
	name := regexp.MustCompile(`^[0-9]{19}-[1-9][0-9]*-[1-9][0-9]*-[0-9a-f]{64}$`)
	buildOf := func(path string) string { return strings.Split(path, "/")[4] }
	t.Run("two targets that share a tab and finish together get different builds", func(t *testing.T) {
		first, second := validationOf(), validationOf()
		first.TargetID, second.TargetID = "target-2649", "target-19938"
		first.Dashboard, second.Dashboard = "shared", "shared"
		sums := func(id string) string { sum := sha256.Sum256([]byte(id)); return hex.EncodeToString(sum[:]) }
		if sums(first.TargetID)[:8] != sums(second.TargetID)[:8] {
			t.Fatal("fixture: the two ids must share the first 8 hex characters of their SHA-256")
		}
		store := newMemStore()
		for _, build := range []resultspublish.ValidationBuild{first, second} {
			if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
				t.Fatal(err)
			}
		}
		paths := store.createdPaths()
		if len(paths) != 4 || len(store.objects) != 4 {
			t.Fatalf("created %q, want four distinct objects", paths)
		}
		for i, id := range []string{first.TargetID, second.TargetID} {
			build := buildOf(paths[i*2])
			if !name.MatchString(build) || !strings.HasSuffix(build, "-"+sums(id)) {
				t.Fatalf("build %q, want its own full SHA-256 in lowercase hex", build)
			}
		}
		if buildOf(paths[0]) == buildOf(paths[2]) {
			t.Fatalf("both targets published to build %q", buildOf(paths[0]))
		}
	})
	t.Run("the name keeps the finish's nanoseconds", func(t *testing.T) {
		build := validationOf()
		build.Finished = build.Finished.Add(123456789 * time.Nanosecond)
		store := newMemStore()
		if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
			t.Fatal(err)
		}
		want := "1797332400123456789-48803238609-1-" + validationTargetHash
		if got := buildOf(store.createdPaths()[0]); got != want {
			t.Fatalf("build %q, want %q", got, want)
		}
	})
	t.Run("the name is the finish time, the run, the attempt and the full hash", func(t *testing.T) {
		store := newMemStore()
		if err := resultspublish.PublishValidation(t.Context(), store, validationOf()); err != nil {
			t.Fatal(err)
		}
		if got := buildOf(store.createdPaths()[0]); got != validationBuild || !name.MatchString(got) {
			t.Fatalf("build %q, want %q", got, validationBuild)
		}
	})
}

func TestPublishValidationIsDeterministic(t *testing.T) {
	publish := func(build resultspublish.ValidationBuild) *memStore {
		store := newMemStore()
		if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
			t.Fatal(err)
		}
		return store
	}
	first, second := publish(validationOf()), publish(validationOf())
	if !maps.EqualFunc(first.objects, second.objects, func(a, b []byte) bool { return string(a) == string(b) }) {
		t.Fatal("the same build projected different bytes")
	}
	retried := validationOf()
	retried.Run.Attempt = "2"
	third := publish(retried)
	for path := range third.objects {
		if _, ok := first.objects[path]; ok {
			t.Fatalf("attempt 2 reused %s", path)
		}
	}
	startedPath := third.createdPaths()[0]
	if doc := decodeBuildDocument(t, third.objects[startedPath]); doc.Metadata["source_run"] != "48803238609-2" {
		t.Fatalf("source_run %q, want the new attempt", doc.Metadata["source_run"])
	}
}

func TestPublishValidationRefusesBeforeAnyWrite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*resultspublish.ValidationBuild)
		code   e.Code
	}{
		{"no target id", func(b *resultspublish.ValidationBuild) { b.TargetID = "" }, e.CodeUsage},
		{"no target id, with a dashboard supplied", func(b *resultspublish.ValidationBuild) { b.TargetID, b.Dashboard = "", "forge" }, e.CodeUsage},
		{"no suite", func(b *resultspublish.ValidationBuild) { b.Suite = "" }, e.CodeUsage},
		{"an unknown verdict", func(b *resultspublish.ValidationBuild) { b.Verdict = "canceled" }, e.CodeUsage},
		{"no verdict", func(b *resultspublish.ValidationBuild) { b.Verdict = "" }, e.CodeUsage},
		{"no release", func(b *resultspublish.ValidationBuild) { b.Release = "" }, e.CodeUsage},
		{"a release with a control character", func(b *resultspublish.ValidationBuild) { b.Release = "releases@sha256:a\tb" }, e.CodeUsage},
		{"a release of invalid UTF-8", func(b *resultspublish.ValidationBuild) { b.Release = "releases\xff" }, e.CodeUsage},
		{"a release over its bound", func(b *resultspublish.ValidationBuild) { b.Release = strings.Repeat("r", 513) }, e.CodeUsage},
		{"no repository", func(b *resultspublish.ValidationBuild) { b.Run.Repository = "" }, e.CodeProvenanceMissing},
		{"no run id", func(b *resultspublish.ValidationBuild) { b.Run.RunID = "" }, e.CodeProvenanceMissing},
		{"no attempt", func(b *resultspublish.ValidationBuild) { b.Run.Attempt = "" }, e.CodeProvenanceMissing},
		{"no commit", func(b *resultspublish.ValidationBuild) { b.Run.Commit = "" }, e.CodeProvenanceMissing},
		{"a repository that is not owner and name", func(b *resultspublish.ValidationBuild) { b.Run.Repository = "nvkr" }, e.CodeVerifyFailed},
		{"a repository with a query", func(b *resultspublish.ValidationBuild) { b.Run.Repository = "dsx-ai-factory/nvkr?x=1" }, e.CodeVerifyFailed},
		{"a repository with a third segment", func(b *resultspublish.ValidationBuild) { b.Run.Repository = "dsx-ai-factory/nvkr/extra" }, e.CodeVerifyFailed},
		{"a run id of 21 digits", func(b *resultspublish.ValidationBuild) { b.Run.RunID = "123456789012345678901" }, e.CodeVerifyFailed},
		{"an attempt of 21 digits", func(b *resultspublish.ValidationBuild) { b.Run.Attempt = "123456789012345678901" }, e.CodeVerifyFailed},
		{"a repository that pushes started.json past the read-back bound", func(b *resultspublish.ValidationBuild) {
			b.Run.Repository = "dsx-ai-factory/" + strings.Repeat("n", resultspublish.MaxReadBytes)
		}, e.CodeVerifyFailed},
		{"a run id of zero", func(b *resultspublish.ValidationBuild) { b.Run.RunID = "0" }, e.CodeVerifyFailed},
		{"an attempt that is not a number", func(b *resultspublish.ValidationBuild) { b.Run.Attempt = "one" }, e.CodeVerifyFailed},
		{"a short commit", func(b *resultspublish.ValidationBuild) { b.Run.Commit = "abc123" }, e.CodeVerifyFailed},
		{"an uppercase commit", func(b *resultspublish.ValidationBuild) { b.Run.Commit = strings.Repeat("A", 40) }, e.CodeVerifyFailed},
		{"no start", func(b *resultspublish.ValidationBuild) { b.Started = time.Time{} }, e.CodeVerifyFailed},
		{"no finish", func(b *resultspublish.ValidationBuild) { b.Finished = time.Time{} }, e.CodeVerifyFailed},
		{"a finish before the start", func(b *resultspublish.ValidationBuild) { b.Finished = b.Started.Add(-time.Second) }, e.CodeVerifyFailed},
		{"a start at the epoch", func(b *resultspublish.ValidationBuild) { b.Started = time.Unix(0, 0) }, e.CodeVerifyFailed},
		{"a finish past what a name carries", func(b *resultspublish.ValidationBuild) { b.Finished = time.Date(2263, 1, 1, 0, 0, 0, 0, time.UTC) }, e.CodeVerifyFailed},
		{"a finish whose nanoseconds wrap back to a positive number", func(b *resultspublish.ValidationBuild) { b.Finished = time.Date(2600, 1, 1, 0, 0, 0, 0, time.UTC) }, e.CodeVerifyFailed},
		{"a finish that would name a build above every real one", func(b *resultspublish.ValidationBuild) { b.Finished = time.Date(2800, 6, 1, 0, 0, 0, 0, time.UTC) }, e.CodeVerifyFailed},
		{"a supplied dashboard that is not a segment", func(b *resultspublish.ValidationBuild) { b.Dashboard = "Bad Name" }, e.CodeUsage},
		{"a supplied dashboard that ends in a dash", func(b *resultspublish.ValidationBuild) { b.Dashboard = "forge-" }, e.CodeUsage},
		{"a target whose slug is empty", func(b *resultspublish.ValidationBuild) { b.TargetID = "///" }, e.CodeUsage},
		{"a target whose slug does not start alphanumeric", func(b *resultspublish.ValidationBuild) { b.TargetID = ".forge" }, e.CodeUsage},
		{"a target whose slug is over 128 characters", func(b *resultspublish.ValidationBuild) { b.TargetID = strings.Repeat("a", 129) }, e.CodeUsage},
		{"a suite whose slug is empty", func(b *resultspublish.ValidationBuild) { b.Suite = "///" }, e.CodeUsage},
		{"a suite whose slug does not end alphanumeric", func(b *resultspublish.ValidationBuild) { b.Suite = "nvke/e2e." }, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := validationOf()
			tc.mutate(&build)
			requireCode(t, resultspublish.CheckValidationBuild(t.Context(), build), tc.code)
			store := newMemStore()
			requireCode(t, resultspublish.PublishValidation(t.Context(), store, build), tc.code)
			if len(store.calls) != 0 {
				t.Fatalf("wrote %q before refusing", store.calls)
			}
		})
	}
	t.Run("a build with the limits it allows is published", func(t *testing.T) {
		build := validationOf()
		build.TargetID, build.Suite = strings.Repeat("a", 128), strings.Repeat("b", 128)
		build.Release = strings.Repeat("r", 512)
		if err := resultspublish.CheckValidationBuild(t.Context(), build); err != nil {
			t.Fatal(err)
		}
		if err := resultspublish.PublishValidation(t.Context(), newMemStore(), build); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPublishValidationProtocol(t *testing.T) {
	startedPath, finishedPath := validationPaths(validationDashboard, validationTab, validationBuild)
	t.Run("a second pass reads back and writes nothing new", func(t *testing.T) {
		store := newMemStore()
		for range 2 {
			if err := resultspublish.PublishValidation(t.Context(), store, validationOf()); err != nil {
				t.Fatal(err)
			}
		}
		want := []string{"create " + startedPath, "create " + finishedPath, "create " + startedPath, "read " + startedPath,
			"create " + finishedPath, "read " + finishedPath}
		if !slices.Equal(store.calls, want) || len(store.objects) != 2 {
			t.Fatalf("calls %q, want %q", store.calls, want)
		}
	})
	t.Run("a partial attempt is completed, finished last", func(t *testing.T) {
		store := newMemStore()
		store.failCreateAt = 2
		requireCode(t, resultspublish.PublishValidation(t.Context(), store, validationOf()), e.CodeUnavailable)
		if _, ok := store.objects[finishedPath]; ok || len(store.objects) != 1 {
			t.Fatalf("after the failed write the store holds %d objects, want only started.json", len(store.objects))
		}
		store.failCreateAt, store.calls = 0, nil
		if err := resultspublish.PublishValidation(t.Context(), store, validationOf()); err != nil {
			t.Fatal(err)
		}
		if _, ok := store.objects[finishedPath]; !ok || len(store.objects) != 2 {
			t.Fatalf("store holds %d objects, want both", len(store.objects))
		}
	})
	t.Run("different existing bytes stop the run", func(t *testing.T) {
		store := newMemStore()
		store.objects[startedPath] = []byte("{}")
		requireCode(t, resultspublish.PublishValidation(t.Context(), store, validationOf()), e.CodeImmutableViolation)
		if len(store.calls) != 2 {
			t.Fatalf("calls %q, want a create and a read, then a stop", store.calls)
		}
	})
	t.Run("another release at the same build is refused, not replaced", func(t *testing.T) {
		store := newMemStore()
		if err := resultspublish.PublishValidation(t.Context(), store, validationOf()); err != nil {
			t.Fatal(err)
		}
		other := validationOf()
		other.Release = "releases@sha256:" + strings.Repeat("7", 64)
		requireCode(t, resultspublish.PublishValidation(t.Context(), store, other), e.CodeImmutableViolation)
	})
	t.Run("usage", func(t *testing.T) {
		requireCode(t, resultspublish.PublishValidation(t.Context(), nil, validationOf()), e.CodeUsage)
	})
}
