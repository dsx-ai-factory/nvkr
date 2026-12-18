// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package independent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
)

func TestAdmission(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing-input")
	output := filepath.Join(root, "generated")
	sdk := client.New()
	if sdk == nil {
		t.Fatal("New returned nil")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		message  string
		canceled bool
	}{
		{"canceled", canceled, "definition load canceled", true},
		{"nil-context", nil, "definition load requires a non-nil context", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sdk.LoadDefinition(tc.ctx, missing)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("load error = %v, want %q", err, tc.message)
			}
			if tc.canceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("load error does not wrap context.Canceled: %v", err)
			}
			if !reflect.DeepEqual(got, client.Definition{}) {
				t.Fatalf("partial definition: %+v", got)
			}
		})
	}
	digest, err := sdk.GenerateLifecycleRun(context.Background(), missing, missing, "test", "argo", output, false)
	if err == nil || !strings.Contains(err.Error(), "factory generation for argo is unavailable") {
		t.Fatalf("generation error = %v", err)
	}
	if digest != "" {
		t.Fatalf("partial generation digest = %q", digest)
	}
	verified, err := sdk.VerifyRelease(context.Background(), "registry.example.test/release@sha256:"+strings.Repeat("0", 64), client.VerificationPolicy{})
	if err == nil || !strings.Contains(err.Error(), "release verification requires a configured consumer") {
		t.Fatalf("verify error = %v", err)
	}
	if verified != nil {
		t.Fatal("partial verified release escaped")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unexpected filesystem work: %v, %v", entries, err)
	}
}
