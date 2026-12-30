// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package nvkefixture supplies local Git-backed NVKE inputs for compiler tests.
// Root and Catalog change Git configuration with t.Setenv. Neither callers
// nor their ancestors may use t.Parallel.
package nvkefixture

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

// Root copies the authored inputs into a private repository layout. Only the
// copied lock follows the local deploy tree; catalog loading still authenticates
// the tree and rederives both sets of chart pins.
func Root(t testing.TB) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate NVKE inputs")
	}
	repo := filepath.Join(filepath.Dir(filename), "../../..")
	root := t.TempDir()
	for _, name := range []string{"inputs", "docs/examples", "testdata"} {
		if err := os.CopyFS(filepath.Join(root, name), os.DirFS(filepath.Join(repo, name))); err != nil {
			t.Fatal(err)
		}
	}
	pin(t, filepath.Join(root, "inputs/catalogs/nvke"), repo)
	return root
}

// Catalog loads the copied catalog through the ordinary Git pin checks.
func Catalog(t testing.TB) *catalog.Catalog {
	t.Helper()
	dir := filepath.Join(Root(t), "inputs/catalogs/nvke")
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// RebindNightly updates the overlay after Root (or a caller) repins the copied catalog.
func RebindNightly(t testing.TB, root string) {
	t.Helper()
	directory := filepath.Join(root, "inputs/catalogs/nvke")
	// The fixture changed the site source pins. Rebind its copied producers and
	// predecessor while retaining the authored nightly compiler and stamp templates.
	site, err := catalog.LoadContext(t.Context(), catalog.Dir(directory))
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(directory, "variants/nightly-go.json")
	overlay, err := catalog.LoadOverlayContext(t.Context(), overlayPath)
	if err != nil {
		t.Fatal(err)
	}
	overlay.RequiresCatalogDigest, err = site.SnapshotDigest()
	if err != nil {
		t.Fatal(err)
	}
	for name, replacement := range overlay.Components {
		component := replacement.Component
		fixture := site.Components[name]
		component.Commit, component.Tag, component.TreeHash = fixture.Commit, fixture.Tag, fixture.TreeHash
		component.SourceDate = fixture.SourceDate
	}
	rawOverlay, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlayPath, rawOverlay, 0600); err != nil {
		t.Fatal(err)
	}
}

// The local tree contains deploy metadata, not the source needed for a build.
// These variables select a repository, index or object store over the -C path.
var inheritedRepository = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
	"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX"}

func pin(t testing.TB, dir, root string) {
	t.Helper()
	lock, err := catalog.LoadLockContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	// The release is whatever the authored lock records, so a reviewed catalog
	// maintenance bump does not break this fixture. The chart-owning nvke source
	// and its chart source are one maintained release cohort and must agree; the
	// independent nvke-cli role only has to be a complete commit.
	sourceCommit := lock.Pins["nvke"].Commit
	for _, name := range []string{"nvke", "nvke-cli", "nvke-helm", "nvke-deploy"} {
		if !fullCommit.MatchString(lock.Pins[name].Commit) {
			t.Fatalf("authored %s source=%q is not a full commit", name, lock.Pins[name].Commit)
		}
	}
	if lock.Pins["nvke-helm"].Commit != sourceCommit {
		t.Fatalf("authored nvke-helm source=%s, want the nvke source %s", lock.Pins["nvke-helm"].Commit, sourceCommit)
	}

	repo := t.TempDir()
	if err := os.CopyFS(repo, os.DirFS(filepath.Join(root, "pkg/nvkr/catalog/testdata/nvke-beta-pin-set"))); err != nil {
		t.Fatal(err)
	}
	// The release changes the chart name; the beta fixture already owns its layout.
	chart := filepath.Join(repo, "controller/deploy/charts/controller/Chart.yaml")
	raw, err := os.ReadFile(chart)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chart, []byte(strings.ReplaceAll(string(raw), "name: nke-controller", "name: nvke-controller")), 0600); err != nil {
		t.Fatal(err)
	}
	writeChartPins(t, repo, lock)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_AUTHOR_DATE", "1733939955 +0000")
	t.Setenv("GIT_COMMITTER_DATE", "1733939955 +0000")
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		// -C does not override a caller's repository, as in a hook or rebase --exec.
		cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			return slices.Contains(inheritedRepository, name)
		})
		cmd.WaitDelay = time.Second
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture git %v: %v: %s", args, err, raw)
		}
		return strings.TrimSpace(string(raw))
	}
	run("init", "--template=", "-q")
	run("config", "user.name", "Controller Catalog Test")
	run("config", "user.email", "controller-catalog@example.invalid")
	run("add", ".")
	run("-c", "commit.gpgsign=false", "commit", "-q", "-m", "controller deploy metadata fixture")
	commit, tree := run("rev-parse", "HEAD"), run("rev-parse", "HEAD^{tree}")
	for _, name := range []string{"nvke", "nvke-cli", "nvke-helm", "nvke-deploy"} {
		pin := lock.Pins[name]
		pin.Commit, pin.TreeHash, pin.SourceDateEpoch = commit, tree, 1733939955
		lock.Pins[name] = pin
	}
	for name, pin := range lock.Artifacts {
		if pin.DerivedFrom == "" {
			continue
		}
		owner, original, ok := strings.Cut(pin.DerivedFrom, "@")
		if !ok || (owner != "nvke" && owner != "nvke-deploy") || original != sourceCommit {
			t.Fatalf("authored chart %s has unexpected pin-set owner %q", name, pin.DerivedFrom)
		}
		pin.DerivedFrom = owner + "@" + commit
		lock.Artifacts[name] = pin
	}
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/dsx-ai-factory/nvke")
	t.Setenv("GIT_CONFIG_KEY_1", "url."+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_1", "https://github.com/dsx-ai-factory/nvke.git")
	if err := catalog.WriteLockContext(t.Context(), dir, lock); err != nil {
		t.Fatal(err)
	}
}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// The beta tree supplies the layout, not the release versions. In particular,
// the release consumes NKTP from a chart repository, not an in-tree path.
func writeChartPins(t testing.TB, repo string, lock *catalog.PinLock) {
	t.Helper()
	for _, name := range []string{"nktp", "postgresql", "spire", "spire-crds", "temporal"} {
		key := name + "-chart"
		if name == "nktp" {
			key += "-ngc"
		}
		pin := lock.Artifacts[key]
		if pin.Chart == nil || pin.Chart.Name != name || pin.Tag == "" || lock.Artifacts[key+"-native-site"].Tag != pin.Tag {
			t.Fatalf("expected matching release and native-site pins for %s", name)
		}
		path := filepath.Join(repo, "deploy/nico", name, "release.yaml")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before, rest, chart := strings.Cut(string(raw), "\nchart:\n")
		_, after, release := strings.Cut(rest, "\nrelease:\n")
		if !chart || !release {
			t.Fatalf("missing chart or release in %s", path)
		}
		data := fmt.Sprintf("%s\nchart:\n  name: %s\n  version: %q\n  repository: %q\nrelease:\n%s", before, name, pin.Tag, pin.Chart.Repository, after)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
