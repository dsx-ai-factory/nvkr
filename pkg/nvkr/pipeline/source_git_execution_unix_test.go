// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package pipeline

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

func TestPreparedSourceFinalCommandCancellation(t *testing.T) {
	directory := t.TempDir()
	preparationGit(t, directory, "init", "-q")
	descriptor := "[submodule \"child\"]\npath=child\nurl=https://example.test/child.git\n"
	if err := os.WriteFile(filepath.Join(directory, ".gitmodules"), []byte(descriptor), 0o644); err != nil {
		t.Fatal(err)
	}
	preparationGit(t, directory, "add", ".")
	child := strings.Repeat("a", 40)
	preparationGit(t, directory, "update-index", "--add", "--cacheinfo", "160000,"+child+",child")
	commit, tree := preparationCommit(t, directory)
	node := ir.Node{Commit: commit, TreeHash: tree, SourcePreparation: &sourceinput.Preparation{Submodules: []sourceinput.Material{{Path: "child", Repo: "https://example.test/child.git", Commit: child, TreeHash: child}}}}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := t.TempDir()
	pidPath := filepath.Join(wrapper, "descendant.pid")
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	// Admission executes real Git. Only the final requested query starts a
	// descendant. The wrapper reaps it after group cancellation, so this check
	// does not depend on a container's PID 1 reaping orphaned zombies.
	script := "#!/bin/sh\nfor arg do\nif [ \"$arg\" = NVKR_DELAYED ]; then\n" +
		"trap 'wait; exit 0' TERM\n/bin/sh -c 'trap \"exit 0\" TERM; echo $$ > \"$1\"; while :; do sleep 1; done' child " + quote(pidPath) + " &\nwait\nexit\nfi\ndone\nexec " + quote(git) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(wrapper, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", wrapper+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := sourceFetchGitOut(RunOptions{Ctx: ctx, fetchInstruction: &node}, directory, "rev-parse", "NVKR_DELAYED")
		result <- err
	}()
	joined := false
	defer func() {
		cancel()
		if !joined {
			<-result
		}
	}()
	deadline := time.Now().Add(30 * time.Second)
	var pid int
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(pidPath); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			if pid > 0 {
				break
			}
		}
		select {
		case err := <-result:
			joined = true
			t.Fatalf("command failed before final query: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("final command never started")
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	cancel()
	select {
	case err := <-result:
		joined = true
		if code(err) != e.CodeTimeout {
			t.Fatalf("final query cancellation code: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("final query exceeded cancellation grace")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("final query descendant %d survived cancellation", pid)
}

func TestSourceCheckoutMaskScope(t *testing.T) {
	if os.Getenv("NVKR_TEST_CHECKOUT_MASK") != "1" {
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `umask 077; exec "$1" -test.run '^TestSourceCheckoutMaskScope$'`, "checkout-mask", binary)
		cmd.Env = append(os.Environ(), "NVKR_TEST_CHECKOUT_MASK=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("checkout mask: %v\n%s", err, out)
		}
		return
	}
	for _, scenario := range []string{"ordinary gitOut", "ordinary fetch", "prepared parent", "prepared child"} {
		t.Run(scenario, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.Chmod(directory, 0o755); err != nil {
				t.Fatal(err)
			}
			preparationGit(t, directory, "init", "-q")
			file := filepath.Join(directory, "input")
			if err := os.WriteFile(file, []byte("source\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			preparationGit(t, directory, "add", ".")
			preparationCommit(t, directory)
			if err := os.Rename(file, filepath.Join(t.TempDir(), "saved")); err != nil {
				t.Fatal(err)
			}
			opts := RunOptions{Ctx: t.Context()}
			want := os.FileMode(0o600)
			switch scenario {
			case "prepared parent":
				opts.fetchInstruction = &ir.Node{SourcePreparation: &sourceinput.Preparation{}}
				want = 0o644
			case "prepared child":
				opts.preparedSourceChild = true
				want = 0o644
			}
			var err error
			if scenario == "ordinary gitOut" {
				_, err = gitOut(t.Context(), directory, "checkout", "HEAD", "--", "input")
			} else {
				_, err = sourceFetchGitOut(opts, directory, "checkout", "HEAD", "--", "input")
			}
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != want {
				t.Fatalf("checkout mode=%o want=%o", info.Mode().Perm(), want)
			}
		})
	}
}
