// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckPlanIndexGtimeout(t *testing.T) {
	source := swapRead(t, "check-plan-index.sh")
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	timer, err := exec.LookPath("gtimeout")
	if err != nil {
		timer, err = exec.LookPath("timeout")
		if err != nil {
			t.Fatal(err)
		}
	}
	move, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, exit string
		output     bool
		code       int
	}{
		{"local check", "0", false, 0},
		{"retained index", "0", true, 0},
		{"partial refusal", "51", true, 51},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "tools")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, target := range map[string]string{"gtimeout": timer, "mv": move} {
				if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
					t.Fatal(err)
				}
			}
			swapWrite(t, filepath.Join(root, "check.sh"), source)
			swapWrite(t, filepath.Join(root, "bin/nvkr-exec"), "#!/bin/sh\n[ \"$*\" = 'run index --root .' ] || exit 99\nprintf '%s' '{\"jobs\":{},\"objects\":{}}'\nexit "+tc.exit+"\n")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, filepath.Join(root, "check.sh"))
			cmd.Dir = root
			cmd.WaitDelay = time.Second
			cmd.Env = []string{"PATH=" + bin}
			destination := filepath.Join(root, "index.json")
			if tc.output {
				cmd.Env = append(cmd.Env, "PLAN_INDEX_OUTPUT="+destination)
			}
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				if status, ok := err.(*exec.ExitError); ok {
					code = status.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, out)
			}
			raw, err := os.ReadFile(destination)
			if tc.output && tc.code == 0 {
				if err != nil || string(raw) != `{"jobs":{},"objects":{}}` {
					t.Fatalf("wrong retained bytes %q: %v", raw, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("local check or failed reconstruction exposed an artifact")
			}
		})
	}
}
