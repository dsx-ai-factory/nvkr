// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestCompileRuntimeSelectionRequiresProducerDeclaration(t *testing.T) {
	for _, tc := range []struct {
		name               string
		declared, selected bool
		code               e.Code
	}{
		{"static", false, false, ""},
		{"undeclared override", false, true, e.CodeEngineCapability},
		{"missing runtime", true, false, e.CodeEngineCapability},
		{"declared runtime", true, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			component := catalog.Component{Platforms: []string{"linux/amd64"}, FromSource: true,
				Repo: "https://example.test/source", Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40),
				BuilderType: catalog.BuilderOCIHermetic, OutputType: "host-package", ToolchainFromRun: tc.declared,
				BuildCommand: []string{"go", "build", "-o", "bin/tool", "./cmd/tool"}, VendorCommand: []string{"go", "mod", "vendor"},
				WriteDir: "bin", ArtifactPath: "bin/tool", SourceDate: 1}
			if !tc.declared {
				component.ToolchainImage = "example.test/go@sha256:" + strings.Repeat("c", 64)
			}
			resolved, err := Resolve(&catalog.Catalog{Components: map[string]catalog.Component{"tool": component}}, Selection{Components: []string{"tool"}, Platform: "linux/amd64", OutputFormat: definition.OutputExecutable})
			if err != nil {
				t.Fatal(err)
			}
			var tools map[string]ir.ProducedToolchain
			if tc.selected {
				tools = map[string]ir.ProducedToolchain{"tool": {BuildDigest: "sha256:" + strings.Repeat("d", 64), Component: "runtime"}}
			}
			graph, err := CompileWithRuntimeTools(resolved, nil, tools)
			if tc.code != "" {
				if graph != nil || code(err) != tc.code {
					t.Fatalf("graph/error = %v/%v, want nil/%s", graph, err, tc.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, node := range graph.Nodes {
				if node.Kind != ir.KindBuild && node.Kind != ir.KindFetch {
					continue
				}
				if (node.ToolchainProducer != nil) != tc.selected {
					t.Fatalf("lost toolchain selection: %+v", node)
				}
			}
		})
	}
}
