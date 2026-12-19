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
			// Simulate a release bump without changing the shared beta tree.
			for _, key := range []string{"temporal-chart", "temporal-chart-native-site"} {
				pin := lock.Artifacts[key]
				pin.Tag = "99.98.97"
				lock.Artifacts[key] = pin
			}
			repo := strings.TrimSuffix(strings.TrimPrefix(os.Getenv("GIT_CONFIG_KEY_0"), "url."), ".insteadOf")
			writeChartPins(t, repo, lock)
			raw, err := os.ReadFile(filepath.Join(repo, "deploy/nico/temporal/release.yaml"))
			if err != nil || !strings.Contains(string(raw), `version: "99.98.97"`) {
				t.Fatalf("chart version did not follow the lock: %v", err)
			}
		})
		if os.Getenv("GIT_ALLOW_PROTOCOL") != "https" {
			t.Fatal("fixture leaked its Git configuration")
		}
	}
}
