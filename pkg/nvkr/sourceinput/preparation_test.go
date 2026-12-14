// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourceinput

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func preparationFixture() *Preparation {
	content := "exact patch bytes\n"
	return &Preparation{Patches: []Patch{{Name: "source.patch", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(content))), Content: content}},
		Submodules: []Material{{Path: "deps/child", Repo: "https://example.test/child.git", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}}}
}

func TestPreparationIdentity(t *testing.T) {
	original := preparationFixture()
	want, err := Digest(original)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*Preparation)
		same   bool
	}{
		{"transport", func(p *Preparation) { p.Submodules[0].Repo = "https://mirror.test/child.git" }, true},
		{"path", func(p *Preparation) { p.Submodules[0].Path = "deps/other" }, false},
		{"commit", func(p *Preparation) { p.Submodules[0].Commit = strings.Repeat("c", 40) }, false},
		{"tree", func(p *Preparation) { p.Submodules[0].TreeHash = strings.Repeat("c", 40) }, false},
		{"patch", func(p *Preparation) {
			p.Patches[0].Content += "changed\n"
			p.Patches[0].SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(p.Patches[0].Content)))
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			copy := Clone(original)
			test.change(copy)
			got, err := Digest(copy)
			if err != nil || (got == want) != test.same {
				t.Fatalf("identity equality=%t, err=%v", got == want, err)
			}
			unchanged, err := Digest(original)
			if err != nil || unchanged != want {
				t.Fatal("clone aliased original")
			}
		})
	}
}

func TestPreparationAdmission(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Preparation)
		code   e.Code
	}{
		{"path escape", func(p *Preparation) { p.Submodules[0].Path = "../outside" }, e.CodeInvalidCatalog},
		{"git metadata", func(p *Preparation) { p.Submodules[0].Path = "deps/.Git/child" }, e.CodeInvalidCatalog},
		{"duplicate", func(p *Preparation) { p.Submodules = append(p.Submodules, p.Submodules[0]) }, e.CodeInvalidCatalog},
		{"missing pin", func(p *Preparation) { p.Submodules[0].TreeHash = "" }, e.CodeUnpinnedSource},
		{"relative URL", func(p *Preparation) { p.Submodules[0].Repo = "../child.git" }, e.CodeEngineCapability},
		{"credential URL", func(p *Preparation) { p.Submodules[0].Repo = "https://user:secret@example.test/repo" }, e.CodeEngineCapability},
		{"empty query", func(p *Preparation) { p.Submodules[0].Repo += "?" }, e.CodeEngineCapability},
		{"empty fragment", func(p *Preparation) { p.Submodules[0].Repo += "#" }, e.CodeEngineCapability},
		{"patch drift", func(p *Preparation) { p.Patches[0].Content += "drift" }, e.CodeUnpinnedSource},
		{"cycle", func(p *Preparation) { p.Submodules[0].Preparation = p }, e.CodeInvalidCatalog},
	} {
		t.Run(test.name, func(t *testing.T) {
			preparation := preparationFixture()
			test.change(preparation)
			err := Validate(Clone(preparation))
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != test.code {
				t.Fatalf("error=%v, want code %s", err, test.code)
			}
		})
	}
}

func TestPreparationLeafDepth(t *testing.T) {
	for _, depth := range []int{8, 9} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			var preparation *Preparation
			for range depth {
				material := preparationFixture().Submodules[0]
				material.Preparation = preparation
				preparation = &Preparation{Submodules: []Material{material}}
			}
			err := Validate(preparation)
			if depth == 8 {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog {
					t.Fatalf("ninth leaf edge admitted: %v", err)
				}
			}
		})
	}
}
