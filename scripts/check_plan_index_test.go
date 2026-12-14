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
	commands := map[string]string{"gtimeout": timer}
	for _, name := range []string{"mv", "mktemp", "unlink"} {
		command, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		commands[name] = command
	}
	for _, tc := range []struct {
		name, exit string
		output     bool
		code       int
		mutation   string
	}{
		{"local check", "0", false, 0, ""},
		{"retained index", "0", true, 0, ""},
		{"relative output", "0", true, 0, "relative"},
		{"partial refusal", "51", true, 51, ""},
		{"pre-existing pending symlink", "0", true, 0, "symlink"},
		{"failed replacement", "51", true, 51, "existing"},
		{"directory destination", "0", true, 1, "directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "tools")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, target := range commands {
				if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
					t.Fatal(err)
				}
			}
			swapWrite(t, filepath.Join(root, "check.sh"), source)
			swapWrite(t, filepath.Join(root, "bin/nvkr-exec"), "#!/bin/sh\n[ \"$*\" = 'run index --root .' ] || exit 99\nprintf called > called\nprintf '%s' '{\"jobs\":{},\"objects\":{}}'\nexit "+tc.exit+"\n")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, filepath.Join(root, "check.sh"))
			cmd.Dir = root
			cmd.WaitDelay = time.Second
			cmd.Env = []string{"PATH=" + bin}
			destination := filepath.Join(root, "index.json")
			switch tc.mutation {
			case "symlink":
				swapWrite(t, filepath.Join(root, "untouched"), "sentinel")
				if err := os.Symlink(filepath.Join(root, "untouched"), destination+".pending"); err != nil {
					t.Fatal(err)
				}
			case "existing":
				swapWrite(t, destination, "previous complete index")
			case "directory":
				if err := os.Mkdir(destination, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.output {
				output := destination
				if tc.mutation == "relative" {
					output = "index.json"
				}
				cmd.Env = append(cmd.Env, "PLAN_INDEX_OUTPUT="+output)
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
			switch {
			case tc.mutation == "directory":
				entries, err := os.ReadDir(destination)
				if err != nil || len(entries) != 0 {
					t.Fatal("directory destination changed", err)
				}
				if _, err := os.Stat(filepath.Join(root, "called")); !os.IsNotExist(err) {
					t.Fatal("directory destination must be refused before reconstruction")
				}
			case tc.mutation == "existing":
				if err != nil || string(raw) != "previous complete index" {
					t.Fatal("failed reconstruction changed the previous complete index", err)
				}
			case tc.output && tc.code == 0:
				if err != nil || string(raw) != `{"jobs":{},"objects":{}}` {
					t.Fatalf("wrong retained bytes %q: %v", raw, err)
				}
			default:
				if !os.IsNotExist(err) {
					t.Fatal("local check or failed reconstruction exposed an artifact")
				}
			}
			if tc.mutation == "symlink" {
				raw, err := os.ReadFile(filepath.Join(root, "untouched"))
				if err != nil || string(raw) != "sentinel" {
					t.Fatal("pre-existing staging symlink target changed", err)
				}
				info, err := os.Lstat(destination + ".pending")
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatal("pre-existing staging symlink was replaced", err)
				}
			}
			staging, err := filepath.Glob(destination + ".pending.*")
			if err != nil || len(staging) != 0 {
				t.Fatal("owned staging file remained after exit", err)
			}
		})
	}
}
