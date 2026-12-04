// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGatePlanIdentities(t *testing.T) {
	source := swapRead(t, "gate-plan-identities.sh")
	old := "sha256:" + strings.Repeat("1", 64)
	changed := "sha256:" + strings.Repeat("2", 64)
	added := "sha256:" + strings.Repeat("3", 64)
	for _, tc := range []struct {
		name, mutation, want string
		code                 int
	}{
		{"changed added and removed", "", "| `nvkr-a` | `" + old + "` | `" + changed + "` |", 0},
		{"unchanged", "unchanged", "| `nvkr-a` | `" + old + "` | `" + old + "` |", 0},
		{"dispatch without baseline", "empty base", "unavailable (no baseline)", 0},
		{"initial push", "zero base", "unavailable (no baseline)", 0},
		{"invalid baseline", "bad base", "invalid event base SHA", 1},
		{"unavailable baseline", "unknown base", "cannot fetch event base", 1},
		{"unreadable baseline plan", "bad baseline plan", "| `nvkr-a` | `unavailable (read failed)` | `" + changed + "` |", 0},
		{"baseline predates inventory", "old baseline", "| `nvkr-a` | `unavailable (baseline predates inventory)` | `" + changed + "` |", 0},
		{"shallow checkout fetches baseline", "shallow baseline", "| `nvkr-a` | `" + old + "` | `" + changed + "` |", 0},
		{"invalid digest", "bad digest", "unavailable (read failed)", 1},
		{"missing plan", "missing plan", "unavailable (read failed)", 1},
		{"unsorted inventory", "unsorted", "invalid current inventory", 1},
		{"duplicate inventory", "duplicate", "invalid current inventory", 1},
		{"unsafe bundle", "unsafe", "invalid current inventory", 1},
		{"multiple inventories", "multiple", "invalid current inventory", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			git := func(args ...string) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
				cmd.WaitDelay = time.Second
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			inventory := filepath.Join(root, "inputs/policies/maintained-generation.json")
			plan := func(bundle, digest string) {
				swapWrite(t, filepath.Join(root, ".github", bundle, "plan.json"), `{"planDigest":"`+digest+`"}`)
			}
			plan("nvkr-a", old)
			plan("nvkr-z", old)
			if tc.mutation == "bad baseline plan" {
				plan("nvkr-a", "not-readable-by-current-reader")
			}
			if tc.mutation == "old baseline" {
				swapWrite(t, filepath.Join(root, "inputs/old.txt"), "before maintained inventory\n")
			} else {
				swapWrite(t, inventory, `[{"bundle":"nvkr-a"},{"bundle":"nvkr-z"}]`)
			}
			git("init", "-q")
			git("add", ".github", "inputs")
			git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "baseline fixture")
			base := git("rev-parse", "HEAD")
			plan("nvkr-a", changed)
			plan("nvkr-b", added)
			swapWrite(t, inventory, `[{"bundle":"nvkr-a"},{"bundle":"nvkr-b"}]`)
			switch tc.mutation {
			case "unchanged":
				plan("nvkr-a", old)
			case "empty base":
				base = ""
			case "zero base":
				base = strings.Repeat("0", 40)
			case "bad base":
				base = "--upload-pack=untrusted"
			case "unknown base":
				base = strings.Repeat("a", 40) // This fixture has no remote; no network is contacted.
			case "bad digest":
				plan("nvkr-a", "not-a-digest")
			case "missing plan":
				if err := os.Rename(filepath.Join(root, ".github/nvkr-a/plan.json"), filepath.Join(root, "saved-plan.json")); err != nil {
					t.Fatal(err)
				}
			case "unsorted":
				swapWrite(t, inventory, `[{"bundle":"nvkr-b"},{"bundle":"nvkr-a"}]`)
			case "duplicate":
				swapWrite(t, inventory, `[{"bundle":"nvkr-a"},{"bundle":"nvkr-a"}]`)
			case "unsafe":
				swapWrite(t, inventory, `[{"bundle":"nvkr-a\n|injected"}]`)
			case "multiple":
				swapWrite(t, inventory, `[{"bundle":"nvkr-a"}] []`)
			}
			git("add", ".github", "inputs")
			git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "current fixture")
			head := git("rev-parse", "HEAD")
			if tc.mutation == "shallow baseline" {
				shallow := t.TempDir()
				git("clone", "--depth=1", "file://"+root, shallow)
				root = shallow
				probeCtx, stopProbe := context.WithTimeout(t.Context(), 30*time.Second)
				probe := exec.CommandContext(probeCtx, "git", "-C", root, "cat-file", "-e", base+"^{commit}")
				probe.WaitDelay = time.Second
				probeErr := probe.Run()
				probeContextErr := probeCtx.Err()
				stopProbe()
				if probeContextErr != nil {
					t.Fatal("shallow baseline probe exceeded its deadline", probeContextErr)
				}
				if probeErr == nil {
					t.Fatal("shallow fixture already contains the baseline")
				}
			}
			// Only the reader is stubbed. Git supplies the real baseline snapshot;
			// the fixture isolates event/report behavior from factory admission.
			swapWrite(t, filepath.Join(root, "bin/nvkr-exec"), `#!/usr/bin/env bash
set -euo pipefail
[[ "$#" == 8 && "$1 $2 $3 $5 $6 $7 $8" == 'run graph --plan --view artifacts --format json' ]] || exit 99
jq -c '{authority:"description-only",planDigest:.planDigest}' "$4"
`)
			script := filepath.Join(root, "scripts/gate-plan-identities.sh")
			swapWrite(t, script, source)
			t.Setenv("RUNNER_TEMP", t.TempDir())
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", script, base)
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				if exit, ok := err.(*exec.ExitError); ok {
					code = exit.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if code != tc.code || !strings.Contains(string(out), tc.want) {
				t.Fatalf("exit %d, want %d and %q: %s", code, tc.code, tc.want, out)
			}
			if tc.mutation == "shallow baseline" {
				git("cat-file", "-e", base+"^{commit}")
			}
			if tc.mutation == "" {
				for _, row := range []string{
					"| `nvkr-b` | `not maintained` | `" + added + "` |",
					"| `nvkr-z` | `" + old + "` | `not maintained` |",
					"Before commit: `" + base + "`",
					"Checked-out commit: `" + head + "`",
				} {
					if !strings.Contains(string(out), row) {
						t.Fatalf("missing %q: %s", row, out)
					}
				}
			}
		})
	}
}
