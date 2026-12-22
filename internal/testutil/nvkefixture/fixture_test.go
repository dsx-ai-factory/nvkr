// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkefixture

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func TestLocalChartPins(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "https")
	var firstRoot, firstCommit string
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			root := Root(t)
			if root == firstRoot || os.Getenv("GIT_ALLOW_PROTOCOL") != "file" {
				t.Fatal("expected an isolated root with only file transport allowed")
			}
			dir := filepath.Join(root, "inputs/catalogs/nvke")
			lock, err := catalog.LoadLockContext(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			commit := lock.Pins["nvke"].Commit
			if firstCommit != "" && firstCommit != commit {
				t.Fatal("identical fixture inputs produced different commits")
			}
			firstRoot, firstCommit = root, commit
			if _, err := catalog.LoadContext(t.Context(), catalog.Dir(dir)); err != nil {
				t.Fatal(err)
			}
			// Distinct bumps catch both stale versions and reads from the wrong pin.
			charts := []struct{ name, key, version string }{
				{"nktp", "nktp-chart-ngc", "99.98.1"},
				{"postgresql", "postgresql-chart", "99.98.2"},
				{"spire", "spire-chart", "99.98.3"},
				{"spire-crds", "spire-crds-chart", "99.98.4"},
				{"temporal", "temporal-chart", "99.98.5"},
			}
			for _, chart := range charts {
				for _, key := range []string{chart.key, chart.key + "-native-site"} {
					pin := lock.Artifacts[key]
					pin.Tag = chart.version
					lock.Artifacts[key] = pin
				}
			}
			repo := strings.TrimSuffix(strings.TrimPrefix(os.Getenv("GIT_CONFIG_KEY_0"), "url."), ".insteadOf")
			writeChartPins(t, repo, lock)
			for _, chart := range charts {
				raw, err := os.ReadFile(filepath.Join(repo, "deploy/nico", chart.name, "release.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(raw), `version: "`+chart.version+`"`) {
					t.Errorf("%s chart did not follow lock version %s", chart.name, chart.version)
				}
			}
		})
		if os.Getenv("GIT_ALLOW_PROTOCOL") != "https" {
			t.Fatal("fixture leaked its Git configuration")
		}
	}
}

// A hook or rebase --exec exports the caller's repository and index. The
// fixture must build its own repository and leave the caller's untouched.
func TestRootIgnoresInheritedRepository(t *testing.T) {
	foreign := t.TempDir()
	init := exec.CommandContext(t.Context(), "git", "init", "--template=", "-q", foreign)
	init.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(inheritedRepository, name)
	}), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if raw, err := init.CombinedOutput(); err != nil {
		t.Fatalf("init foreign repository: %v: %s", err, raw)
	}
	config := filepath.Join(foreign, ".git", "config")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(foreign, ".git"))
	t.Setenv("GIT_WORK_TREE", foreign)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(foreign, ".git", "index"))
	Root(t)
	after, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("fixture changed the inherited repository configuration:\n%s", after)
	}
	for _, name := range []string{"index", "refs/heads/master", "refs/heads/main"} {
		if _, err := os.Stat(filepath.Join(foreign, ".git", name)); !os.IsNotExist(err) {
			t.Fatalf("fixture wrote %s in the inherited repository: %v", name, err)
		}
	}
}
