// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

func TestPinnedToolAuthoredExecution(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		cancel      bool
		code        e.Code
	}{
		{name: "captured input reaches native executor"},
		{name: "canceled process", extra: "\nsleep 30\n", cancel: true, code: e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tool := filepath.Join(root, "tool")
			executable := []byte("#!/bin/sh\nexit 0\n")
			if err := os.WriteFile(tool, executable, 0755); err != nil {
				t.Fatal(err)
			}
			node := pinnedToolNode(executable)
			node.Platform = "linux/" + runtime.GOARCH
			data := []byte("captured config")
			node.Files = []material.FileTree{{Path: "config", Entries: []material.FileEntry{{Path: "config", Mode: 0644, Size: int64(len(data)), Digest: FileDigest(data), Data: data}}}}
			node.Command = []string{"--config", "/nvkr/inputs/files/config", "--output", "/nvkr/output/recipe.yaml"}
			ctx := t.Context()
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Second)
				defer cancel()
			}
			body := `files=
for a in "$@"; do case "$a" in *:/nvkr/inputs/files:ro) files=${a%:/nvkr/inputs/files:ro};; esac; done
[ -n "$files" ] || exit 92
[ "$(stat -c %a "$files/config")" = 444 ] || exit 93
cat "$files/config" > "$out/recipe.yaml"
` + tc.extra
			result, err := (Local{}).ExecNode(node, RunOptions{Ctx: ctx, Launch: true, Runtime: fakePinnedToolRuntime(t, body), SourceRoot: filepath.Join(root, "src"), ToolExecutable: tool, Stdout: &strings.Builder{}, Stderr: &strings.Builder{}})
			if pinnedToolCode(err) != tc.code {
				t.Fatalf("native %s execution: %v", runtime.GOARCH, err)
			}
			if err == nil {
				if result == nil || result.SHA256 != FileDigest(data) {
					t.Fatalf("wrong result: %+v", result)
				}
			} else {
				if result != nil {
					t.Fatal("cancellation returned result")
				}
				if _, err := os.Stat(filepath.Join(root, "out/recipe")); !os.IsNotExist(err) {
					t.Fatal("cancellation left output")
				}
			}
			remaining, err := filepath.Glob(filepath.Join(root, "out/.nvkr-*"))
			if err != nil || len(remaining) != 0 {
				t.Fatalf("private inputs remain: %v %v", remaining, err)
			}
		})
	}
}
