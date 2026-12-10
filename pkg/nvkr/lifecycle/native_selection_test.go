// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestNativeOnlyPreservesPreparedRun(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	prepared, err := PrepareFiles(t.Context(), "docs/examples/nvke-module-tags/definition.yaml", "docs/examples/nvke-module-tags/environment-local.yaml", "test", "native-test")
	if err != nil {
		t.Fatal(err)
	}
	before := prepared.Description()
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		name         string
		dry, publish bool
	}{
		{"dry-run", true, false}, {"execution", false, false}, {"publication", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := ExecuteLocal(t.Context(), prepared, LocalOptions{NativeOnly: true, DryRun: tc.dry, Publish: tc.publish})
			if runtime.GOOS == "linux" && tc.dry && !tc.publish {
				if err != nil {
					t.Fatal(err)
				}
				if result == nil || !reflect.DeepEqual(*result, before) {
					t.Fatal("native dry-run changed frozen Run")
				}
			} else {
				assertCode(t, err, e.CodeEngineCapability)
				if result != nil {
					t.Fatal("refusal returned a Run")
				}
			}
			if !reflect.DeepEqual(prepared.Description(), before) {
				t.Fatal("native selection mutated prepared Run")
			}
			entries, err := os.ReadDir(".")
			if err != nil || len(entries) != 0 {
				t.Fatalf("selection created attempt storage: %v, %v", entries, err)
			}
		})
	}
}
