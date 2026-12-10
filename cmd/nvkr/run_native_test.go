// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func TestLocalNativeOnlyRefusesBeforeInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flags  []string
		reason string
	}{
		{"execution", []string{"--native-only"}, "requires --dry-run"},
		{"publication", []string{"--native-only", "--dry-run", "--publish"}, "--publish"},
		{"non-Linux", []string{"--native-only", "--dry-run"}, "requires a Linux host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "non-Linux" && runtime.GOOS == "linux" {
				t.Skip("non-Linux host contract")
			}
			var out bytes.Buffer
			execute := func(context.Context, *lifecycle.PreparedRun, lifecycle.LocalOptions) (*lifecycle.Run, error) {
				t.Fatal("refused mode reached executor")
				return nil, nil
			}
			app := localPresentationTestApp(execute, &out, defaultRunPresentationServices())
			args := []string{"nvkr", "run", "local", "--definition", "missing", "--environment", "missing", "--attempt", "native-test"}
			err := app.RunContext(t.Context(), append(args, tc.flags...))
			assertLifecycleCommandCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), tc.reason) || out.Len() != 0 {
				t.Fatalf("wrong refusal: %v, output %q", err, out.String())
			}
		})
	}
}

func TestLocalNativeOnlyDryRun(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native-only dry-run requires Linux")
	}
	lifecycleCommandRepo(t)
	root := ".nvkr/native-only-dry-run"
	var out bytes.Buffer
	app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, defaultRunPresentationServices())
	err := app.RunContext(t.Context(), localPresentationArgs("--native-only", "--dry-run", "--ui=plain", "--attempts-root", root))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[run]", ": native — ", "lane: static-unqualified", "status: pending", "observed outputs: 0"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("dry-run missing %q: %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "status: complete") {
		t.Fatal("dry-run claims completion")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("dry-run created attempt storage: %v", err)
	}
}
