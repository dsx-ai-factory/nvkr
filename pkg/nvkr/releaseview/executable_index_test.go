// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseview

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
)

func TestExecutableIndexDescriptionKeepsNativeMembership(t *testing.T) {
	binding := &delivery.ExecutableIndexBinding{Description: delivery.ExecutableIndexDescription{RequiredPlatforms: []string{"linux/amd64", "linux/arm64"}}}
	for _, platform := range binding.Description.RequiredPlatforms {
		binding.Description.Children = append(binding.Description.Children, delivery.ExecutableIndexChildRecord{Platform: platform, ManifestDigest: "sha256:" + strings.Repeat("a", 64), Executables: []string{"cli"}})
		binding.Builds = append(binding.Builds, delivery.ExecutableIndexBuildBinding{Platform: platform, BuildDigest: "sha256:" + strings.Repeat("b", 64), BuildSubjects: []delivery.BuildSubject{{Component: "cli", Digest: "sha256:" + strings.Repeat("c", 64)}}})
	}
	description := delivery.PublicationDescription{Outputs: []delivery.PublicationOutput{{Output: delivery.Output{Name: "cli", Kind: "executable", ExecutableIndex: binding}}}}
	for _, format := range []string{"json", "text", "mermaid"} {
		raw, err := Render(description, Options{Format: format, Platform: "linux/arm64"})
		if err != nil || !strings.Contains(string(raw), "linux/amd64") || !strings.Contains(string(raw), "linux/arm64") {
			t.Fatalf("native membership lost: %s, %v", raw, err)
		}
		if format == "json" {
			got := decodeDescription(t, raw)
			if len(got.Outputs) != 1 || got.Outputs[0].ExecutableIndex == nil || len(got.Outputs[0].ExecutableIndex.Children) != 2 || got.Outputs[0].OS != "" {
				t.Fatalf("wrong aggregate projection: %+v", got.Outputs)
			}
		}
	}
	if (Options{Platform: "darwin/arm64"}).matches(description.Outputs[0]) {
		t.Fatal("inferred unknown platform")
	}
}
