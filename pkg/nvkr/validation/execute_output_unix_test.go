// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const closedReaderHelper = "NVKR_VALIDATION_CLOSED_READER_ROOT"

// The CLI passes its standard error for both suite streams. With an
// interpreter, this process copies the suite's output there itself, so a log
// reader that goes away must not kill it before cleanup.
func TestExecuteSurvivesClosedOutputReader(t *testing.T) {
	if root := os.Getenv(closedReaderHelper); root != "" {
		runClosedReaderHelper(t, root)
		return
	}
	root := t.TempDir()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestExecuteSurvivesClosedOutputReader$", "-test.count=1")
	var stdout bytes.Buffer
	cmd.Env = append(os.Environ(), closedReaderHelper+"="+root)
	cmd.Stdout, cmd.Stderr = &stdout, writer
	err = cmd.Run()
	_ = writer.Close()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("helper ended with %v; output: %s", exitErr.ProcessState, stdout.String())
		}
		t.Fatal(err)
	}
	recorded, err := os.ReadFile(filepath.Join(root, "recorded"))
	if err != nil {
		t.Fatalf("helper recorded no execution: %v; output: %s", err, stdout.String())
	}
	if !strings.Contains(string(recorded), "cleanup=complete") {
		t.Fatalf("execution %s", recorded)
	}
	requireEmptyRoot(t, filepath.Join(root, "workspaces"))
}

// runClosedReaderHelper runs one interpreted suite whose output goes to this
// process's standard error, which the parent made a pipe without a reader.
func runClosedReaderHelper(t *testing.T, root string) {
	bound, _ := boundFixture(t, preparedFixture(t))
	fake := &fakeExecutor{t: t}
	fake.output = func(command pipeline.IsolatedCommand) string {
		if command.Offline {
			return strings.Repeat("x", 1<<16) + fixtureTestOutput
		}
		return ""
	}
	workspaces := filepath.Join(root, "workspaces")
	result, _ := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: workspaces, Stdout: os.Stderr, Stderr: os.Stderr}, fake.executor())
	record := "status=" + string(result.Status) + " cleanup=" + string(result.Cleanup)
	if err := os.WriteFile(filepath.Join(root, "recorded"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(os.Stdout, record+"\n")
}
