// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestNativeOnlyPreservesPreparedRun(t *testing.T) {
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
			result, err := ExecuteLocal(t.Context(), prepared, LocalOptions{NativeOnly: true, DryRun: tc.dry, Publish: tc.publish, Runtime: "/missing/docker"})
			if runtime.GOOS == "linux" && tc.dry && !tc.publish {
				if err != nil {
					t.Fatal(err)
				}
				if result == nil || result.NativeSelection == nil {
					t.Fatal("native dry-run omitted selection")
				}
				result.NativeSelection = nil
				if !reflect.DeepEqual(*result, before) {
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

func TestNativeOnlyNoProducerDoesNotReserveAttempt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native execution admission requires Linux")
	}
	definition, environment := testDefinition(t), testEnvironment()
	foreign := "linux/amd64"
	if runtime.GOARCH == "amd64" {
		foreign = "linux/arm64"
	}
	definition.Outputs[0].Platform = foreign
	definition.Outputs[0].Components = []string{"containerd"}
	environment.UtilityPlatform = foreign
	plan, err := Compile(t.Context(), "definition.yaml", definition, "environment.yaml", environment, "test")
	if err != nil {
		t.Fatal(err)
	}
	run, err := PrepareRun(definition, environment, plan, "no-native-producer")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "attempts")
	result, err := ExecuteLocal(t.Context(), &PreparedRun{plan: plan, run: run}, LocalOptions{NativeOnly: true, AttemptsRoot: root, Runtime: "/missing/docker"})
	assertCode(t, err, e.CodeEngineCapability)
	if result != nil || !strings.Contains(err.Error(), "no native producer") {
		t.Fatalf("wrong refusal: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("refused selection reserved attempt storage: %v", err)
	}
}
