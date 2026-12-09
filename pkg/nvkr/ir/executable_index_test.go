// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func executableBuildFixture() ([]string, []ExecutableIndexBuildChild) {
	return []string{"linux/amd64", "linux/arm64"}, []ExecutableIndexBuildChild{
		{Platform: "linux/amd64", BuildDigest: "sha256:" + strings.Repeat("a", 64), Components: []string{"helm", "kubectl"}},
		{Platform: "linux/arm64", BuildDigest: "sha256:" + strings.Repeat("b", 64), Components: []string{"helm", "kubectl"}},
	}
}

func TestExecutableIndexBuildIdentity(t *testing.T) {
	platforms, children := executableBuildFixture()
	got, err := ExecutableIndexBuildDigest(platforms, children)
	if err != nil {
		t.Fatal(err)
	}
	// Independently computed with Ruby JSON over lexicographically ordered keys
	// and Digest::SHA256("nvkr.build\0" + bytes), not this implementation's codec.
	const golden = "sha256:f88d045a4e56f6b76bc3028c5009c64b9dd17411d6a8a803d20cd060d3ce5fc9"
	if got != golden {
		t.Fatalf("digest = %s, want %s", got, golden)
	}
	for _, test := range []struct {
		name   string
		change func(*[]string, *[]ExecutableIndexBuildChild)
	}{
		{"native pin", func(_ *[]string, c *[]ExecutableIndexBuildChild) {
			(*c)[0].BuildDigest = "sha256:" + strings.Repeat("c", 64)
		}},
		{"component set", func(_ *[]string, c *[]ExecutableIndexBuildChild) {
			for i := range *c {
				(*c)[i].Components = []string{"helm"}
			}
		}},
		{"singleton", func(p *[]string, c *[]ExecutableIndexBuildChild) { *p = (*p)[:1]; *c = (*c)[:1] }},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, c := executableBuildFixture()
			test.change(&p, &c)
			changed, err := ExecutableIndexBuildDigest(p, c)
			if err != nil {
				t.Fatal(err)
			}
			if changed == got {
				t.Fatal("logical change preserved identity")
			}
		})
	}
	for i := range children {
		children[i].Components = []string{"helm"}
	}
	executable, err := ExecutableIndexBuildDigest(platforms, children)
	if err != nil {
		t.Fatal(err)
	}
	image, err := ImageIndexBuildDigest(platforms, []ImageIndexBuildChild{
		{Platform: children[0].Platform, BuildDigest: children[0].BuildDigest, Component: "helm"},
		{Platform: children[1].Platform, BuildDigest: children[1].BuildDigest, Component: "helm"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if executable == image {
		t.Fatal("executable and image projections collide")
	}
}

func TestExecutableIndexBuildRejectsInvalidMembership(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*[]string, *[]ExecutableIndexBuildChild)
	}{
		{"empty", func(p *[]string, c *[]ExecutableIndexBuildChild) { *p = nil; *c = nil }},
		{"missing", func(_ *[]string, c *[]ExecutableIndexBuildChild) { *c = (*c)[:1] }},
		{"extra", func(_ *[]string, c *[]ExecutableIndexBuildChild) { *c = append(*c, (*c)[0]) }},
		{"duplicate platform", func(p *[]string, _ *[]ExecutableIndexBuildChild) { (*p)[1] = (*p)[0] }},
		{"unsorted platform", func(p *[]string, _ *[]ExecutableIndexBuildChild) { (*p)[0], (*p)[1] = (*p)[1], (*p)[0] }},
		{"darwin", func(p *[]string, _ *[]ExecutableIndexBuildChild) { (*p)[0] = "darwin/arm64" }},
		{"unknown platform", func(p *[]string, _ *[]ExecutableIndexBuildChild) { (*p)[1] = "linux/riscv64" }},
		{"wrong platform", func(_ *[]string, c *[]ExecutableIndexBuildChild) { (*c)[1].Platform = "linux/amd64" }},
		{"tag", func(_ *[]string, c *[]ExecutableIndexBuildChild) { (*c)[0].BuildDigest = "latest" }},
		{"uppercase digest", func(_ *[]string, c *[]ExecutableIndexBuildChild) {
			(*c)[0].BuildDigest = "sha256:" + strings.Repeat("A", 64)
		}},
		{"different components", func(_ *[]string, c *[]ExecutableIndexBuildChild) { (*c)[1].Components = []string{"helm"} }},
		{"empty components", func(_ *[]string, c *[]ExecutableIndexBuildChild) {
			for i := range *c {
				(*c)[i].Components = nil
			}
		}},
		{"duplicate component", func(_ *[]string, c *[]ExecutableIndexBuildChild) {
			for i := range *c {
				(*c)[i].Components = []string{"helm", "helm"}
			}
		}},
		{"unsorted components", func(_ *[]string, c *[]ExecutableIndexBuildChild) {
			for i := range *c {
				(*c)[i].Components = []string{"kubectl", "helm"}
			}
		}},
		{"invalid component", func(_ *[]string, c *[]ExecutableIndexBuildChild) {
			for i := range *c {
				(*c)[i].Components = []string{"../helm"}
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, c := executableBuildFixture()
			test.change(&p, &c)
			_, err := ExecutableIndexBuildDigest(p, c)
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog {
				t.Fatalf("error = %v, want invalid-catalog", err)
			}
		})
	}
}
