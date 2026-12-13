// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestPerArtifactRuntimeToolchain(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, mutation := range []string{"exact", "missing", "manifest", "config", "producer digest", "producer component", "consumer", "duplicate", "prebuilt pin", "undeclared"} {
			t.Run(platform+"/"+mutation, func(t *testing.T) {
				resolved, digest := resolveCP(t)
				source := resolved.Components[0]
				source.ToolchainImage, source.ToolchainImages, source.ToolchainFromRun = "", nil, true
				res := &buildgraph.Resolved{Platform: platform, Components: resolved.Components[:1]}
				res.Components[0] = source
				runtime := RuntimeToolchain{Consumer: source.Name, Producer: ir.ProducedToolchain{BuildDigest: digest, Component: "packer-runtime"},
					ManifestDigest: "sha256:" + strings.Repeat("b", 64), ConfigDigest: "sha256:" + strings.Repeat("c", 64)}
				runtimes := []RuntimeToolchain{runtime}
				want := e.CodeVerifyFailed
				switch mutation {
				case "exact":
					want = ""
				case "missing":
					runtimes, want = nil, e.CodeProvenanceMissing
				case "manifest":
					runtimes[0].ManifestDigest = ""
				case "config":
					runtimes[0].ConfigDigest = "sha256:wrong"
				case "producer digest":
					runtimes[0].Producer.BuildDigest = ""
				case "producer component":
					runtimes[0].Producer.Component = ""
				case "consumer":
					runtimes[0].Consumer = "sibling"
				case "duplicate":
					runtimes = append(runtimes, runtime)
				case "prebuilt pin":
					res.Components[0].ToolchainImage = "example.invalid/runtime@" + runtime.ManifestDigest
				case "undeclared":
					res.Components[0].ToolchainFromRun = false
				}
				hashes := map[string]string{source.Name: "sha256:" + strings.Repeat("a", 64)}
				boms, index, err := PerArtifact(res, digest, hashes, runtimes...)
				if want != "" {
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != want {
						t.Fatalf("got %v, want %s", err, want)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				properties := map[string]string{}
				for _, prop := range boms[source.Name].Metadata.Component.Properties {
					if prop.Value == "" || prop.Name == "nvkr:toolchain" {
						t.Fatalf("runtime became an empty or prebuilt pin: %+v", prop)
					}
					properties[prop.Name] = prop.Value
				}
				for name, value := range map[string]string{"nvkr:toolchainBuildDigest": digest, "nvkr:toolchainComponent": runtime.Producer.Component,
					"nvkr:toolchainConfigDigest": runtime.ConfigDigest, "nvkr:toolchainManifestDigest": runtime.ManifestDigest} {
					if properties[name] != value {
						t.Fatalf("lost %s: %q", name, properties[name])
					}
				}
				if _, err := index.Digest(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
