// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"reflect"
	"strings"
	"testing"
)

func TestManagementSourceRevisionPreservesNativeExecutables(t *testing.T) {
	base, err := LoadContext(t.Context(), Dir("../../../inputs/catalogs/management-clusters"))
	if err != nil {
		t.Fatal(err)
	}
	stack, err := ApplyStack(base)
	if err != nil {
		t.Fatal(err)
	}
	const name, runtime = "management-aicr", "management-aicr-runtime"
	producers := []string{"seed-provisioned", "seed-provisioned-recipe", "site-capnico", "site-capnico-recipe"}
	for _, tc := range []struct {
		name, repository string
		applied          int
		runtimeChanged   bool
	}{
		// The AICR executable is acquired, not built from source, so its repository selects nothing.
		{"aicr control", "https://github.com/NVIDIA/aicr", 0, false},
		// The runtime image is the only from-source management component.
		{"nvkr runtime", "https://github.com/dsx-ai-factory/nvkr", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commit := strings.Repeat("a", 40)
			revision := &SourceRevision{repository: tc.repository, issued: true, pin: Pin{Tag: commit, Commit: commit, TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 2000}}
			after, err := ApplySourceRevision(stack, revision)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(after.Applied) - len(stack.Applied); got != tc.applied {
				t.Fatalf("applied %d source overlays, want %d", got, tc.applied)
			}
			if changed := !reflect.DeepEqual(stack.Catalog.Components[runtime], after.Catalog.Components[runtime]); changed != tc.runtimeChanged {
				t.Fatalf("%s changed = %t, want %t", runtime, changed, tc.runtimeChanged)
			}
			original, exists := stack.Catalog.Components[name]
			if !exists {
				t.Fatalf("missing %s", name)
			}
			for _, arch := range []string{"amd64", "arm64"} {
				before, err := original.ForPlatform("linux/" + arch)
				if err != nil {
					t.Fatal(err)
				}
				if before.FromSource || before.Prebuilt == nil || before.Prebuilt.Executable == nil || before.Prebuilt.Executable.Platform != "linux/"+arch {
					t.Fatalf("expected acquired native %s executable", arch)
				}
			}
			if !reflect.DeepEqual(original, after.Catalog.Components[name]) {
				t.Fatal("source replacement changed native executable pin")
			}
			for _, producer := range producers {
				before, exists := stack.Catalog.Components[producer]
				if !exists || before.Tool != name {
					t.Fatalf("%s must exist and use %s", producer, name)
				}
				if !reflect.DeepEqual(before, after.Catalog.Components[producer]) {
					t.Fatalf("source replacement changed %s", producer)
				}
			}
		})
	}
}
