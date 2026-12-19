// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkefixture

import (
	"os"
	"path/filepath"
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
