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
	commit := strings.Repeat("a", 40)
	revision := &SourceRevision{repository: "https://github.com/NVIDIA/aicr", issued: true, pin: Pin{Tag: commit, Commit: commit, TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 2000}}
	after, err := ApplySourceRevision(stack, revision)
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			name := "management-aicr"
			original, exists := stack.Catalog.Components[name]
			if !exists {
				t.Fatalf("missing %s", name)
			}
			before, err := original.ForPlatform("linux/" + arch)
			if err != nil {
				t.Fatal(err)
			}
			if before.FromSource || before.Prebuilt == nil || before.Prebuilt.Executable == nil || before.Prebuilt.Executable.Platform != "linux/"+arch {
				t.Fatal("expected acquired native executable")
			}
			if !reflect.DeepEqual(original, after.Catalog.Components[name]) {
				t.Fatal("nightly source replacement changed native executable pin")
			}
			for _, producer := range []string{"seed-provisioned", "seed-provisioned-recipe", "site-capnico", "site-capnico-recipe"} {
				before, exists := stack.Catalog.Components[producer]
				if !exists || before.Tool != name {
					t.Fatalf("%s must exist and use %s", producer, name)
				}
				if !reflect.DeepEqual(before, after.Catalog.Components[producer]) {
					t.Fatalf("nightly source replacement changed %s", producer)
				}
			}
		})
	}
}
