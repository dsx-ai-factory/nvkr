// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseview

import (
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestExecutableIndexDescriptionKeepsNativeMembership(t *testing.T) {
	binding := &delivery.ExecutableIndexBinding{Description: delivery.ExecutableIndexDescription{RequiredPlatforms: []string{"linux/amd64", "linux/arm64"}}}
	for i, platform := range binding.Description.RequiredPlatforms {
		binding.Description.Children = append(binding.Description.Children, delivery.ExecutableIndexChildRecord{Platform: platform, ManifestDigest: "sha256:" + strings.Repeat(string(rune('e'+i)), 64), Executables: []string{"cli"}})
		binding.Builds = append(binding.Builds, delivery.ExecutableIndexBuildBinding{Platform: platform, BuildDigest: "sha256:" + strings.Repeat(string(rune('b'+i)), 64), BuildSubjects: []delivery.BuildSubject{{Component: "cli", Digest: "sha256:" + strings.Repeat("d", 64)}}})
	}
	description := delivery.PublicationDescription{Outputs: []delivery.PublicationOutput{{Output: delivery.Output{Name: "cli", Kind: "executable", ExecutableIndex: binding}}}}
	for _, format := range []string{"json", "text", "mermaid"} {
		t.Run(format, func(t *testing.T) {
			raw, err := Render(description, Options{Format: format, Platform: "linux/arm64"})
			if err != nil || !strings.Contains(string(raw), "linux/amd64") || !strings.Contains(string(raw), "linux/arm64") {
				t.Fatalf("native membership lost: %s, %v", raw, err)
			}
			for i, build := range binding.Builds {
				child := binding.Description.Children[i]
				want := build.BuildDigest
				switch format {
				case "text":
					want = "Platform: " + child.Platform + "\n    Manifest: " + child.ManifestDigest + "\n    Build: " + build.BuildDigest
				case "mermaid":
					want = mermaid(child.Platform + " | cli | " + shortDigest(child.ManifestDigest) + " | Build: " + shortDigest(build.BuildDigest))
				}
				if !strings.Contains(string(raw), want) {
					t.Fatalf("%s lost native Build Digest %s: %s", format, want, raw)
				}
			}
			if format == "json" {
				got := decodeDescription(t, raw)
				if len(got.Outputs) != 1 || got.Outputs[0].ExecutableIndex == nil || len(got.Outputs[0].ExecutableIndex.Children) != 2 || got.Outputs[0].OS != "" {
					t.Fatalf("wrong aggregate projection: %+v", got.Outputs)
				}
				for i, child := range got.Outputs[0].ExecutableIndex.Children {
					build := binding.Builds[i]
					wantManifest := binding.Description.Children[i].ManifestDigest
					if child.Platform != build.Platform || child.BuildDigest != build.BuildDigest || child.ManifestDigest != wantManifest {
						t.Fatalf("JSON native identities for %s: %+v; want manifest %s and Build Digest %s", build.Platform, child, wantManifest, build.BuildDigest)
					}
				}
			}
		})
	}
	if (Options{Platform: "darwin/arm64"}).matches(description.Outputs[0]) {
		t.Fatal("inferred unknown platform")
	}
}

func TestExecutableIndexDescriptionRejectsIncompleteBuilds(t *testing.T) {
	for _, builds := range [][]delivery.ExecutableIndexBuildBinding{nil, {{Platform: "linux/arm64"}}} {
		description := delivery.PublicationDescription{Outputs: []delivery.PublicationOutput{{Output: delivery.Output{
			Name: "cli", Kind: "executable", ExecutableIndex: &delivery.ExecutableIndexBinding{
				Description: delivery.ExecutableIndexDescription{Children: []delivery.ExecutableIndexChildRecord{{Platform: "linux/amd64"}}},
				Builds:      builds,
			},
		}}}}
		var coded *e.Error
		if _, err := Describe(description, Options{}); !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
			t.Fatalf("description accepted incomplete membership: %v", err)
		}
		for _, format := range []string{"json", "text", "mermaid"} {
			if raw, err := Render(description, Options{Format: format}); !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed || raw != nil {
				t.Fatalf("render accepted incomplete membership: %s, %v", raw, err)
			}
		}
	}
}
