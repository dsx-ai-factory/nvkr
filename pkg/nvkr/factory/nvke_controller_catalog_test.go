// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

// controllerCatalogFixture keeps the authored producers, patches and chart pins,
// but rederives their pin set from a local Git tree of checked-in deploy metadata.
// The authored source pins are asserted before replacement. This compiles the
// catalog contract without private GitHub credentials; it does not exercise the
// upstream source tree or claim that the resulting Plan can build its producers.
func controllerCatalogFixture(t *testing.T, directory string) (*catalog.Catalog, string) {
	t.Helper()
	dir := copyMaintainedCatalogFixture(t, directory)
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

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate controller pin-set fixture")
	}
	repo := t.TempDir()
	if err := os.CopyFS(repo, os.DirFS(filepath.Join(filepath.Dir(filename), "../catalog/testdata/nvke-beta-pin-set"))); err != nil {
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
	// The release also installs NKTP from NGC instead of an in-tree path. The
	// shared fixture keeps the path form for the beta local-chart test.
	nktp := filepath.Join(repo, "deploy/nico/nktp/release.yaml")
	raw, err = os.ReadFile(nktp)
	if err != nil {
		t.Fatal(err)
	}
	localChart := "chart:\n  name: nktp\n  # No version: the chart at path carries its own, and a release that\n  # carries the chart decides.\n  path: ../../nktp/deploy/charts/nktp\n"
	if !strings.Contains(string(raw), localChart) {
		t.Fatal("beta NKTP fixture no longer declares the expected local chart")
	}
	nktpVersion := lock.Artifacts["nktp-chart-ngc"].Tag
	if nktpVersion == "" || lock.Artifacts["nktp-chart-ngc-native-site"].Tag != nktpVersion {
		t.Fatal("the release and native-site NKTP chart pins must select one nonempty version")
	}
	externalChart := fmt.Sprintf("chart:\n  name: nktp\n  version: %q\n  repository: https://helm.ngc.nvidia.com/nvidia\n", nktpVersion)
	if err := os.WriteFile(nktp, []byte(strings.Replace(string(raw), localChart, externalChart, 1)), 0600); err != nil {
		t.Fatal(err)
	}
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
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	return cat, commit
}

// Preserve the maintained catalog/shared layout when isolating an authored
// catalog. A registry and lock alone no longer contain its declaration closure.
func copyMaintainedCatalogFixture(t *testing.T, directory string) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate maintained catalog fixture")
	}
	catalogs := filepath.Clean(filepath.Join(filepath.Dir(filename), "../../../inputs/catalogs"))
	absolute, err := filepath.Abs(directory)
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(catalogs, absolute)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		t.Fatalf("catalog is outside maintained inputs: %s", directory)
	}
	root := filepath.Join(t.TempDir(), "catalogs")
	dir := filepath.Join(root, relative)
	if err := os.CopyFS(dir, os.DirFS(absolute)); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(root, "shared"), os.DirFS(filepath.Join(catalogs, "shared"))); err != nil {
		t.Fatal(err)
	}
	return dir
}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)
