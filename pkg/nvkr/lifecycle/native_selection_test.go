// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestNativeOnlyPreservesPreparedRun(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("native selection fixture requires amd64 or arm64")
	}
	definition, environment := testDefinition(t), testEnvironment()
	definition.Outputs[0].Platform = "linux/" + runtime.GOARCH
	definition.Outputs[0].Components = []string{"containerd"}
	environment.UtilityPlatform = definition.Outputs[0].Platform
	plan, err := Compile(t.Context(), "definition.yaml", definition, "environment.yaml", environment, "test")
	if err != nil {
		t.Fatal(err)
	}
	run, err := PrepareRun(definition, environment, plan, "native-test")
	if err != nil {
		t.Fatal(err)
	}
	prepared := &PreparedRun{plan: plan, run: run}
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
			if runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") && tc.dry && !tc.publish {
				if err != nil {
					t.Fatal(err)
				}
				if result == nil || !reflect.DeepEqual(*result, before) {
					t.Fatal("native dry-run changed frozen Run")
				}
			} else {
				assertCode(t, err, e.CodeEngineCapability)
				if !tc.dry && !strings.Contains(err.Error(), "--native-only currently requires --dry-run") {
					t.Fatalf("execution reached a later capability refusal: %v", err)
				}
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
