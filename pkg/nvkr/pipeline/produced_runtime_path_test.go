// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestProducedRuntimeRejectsRedirectedPathBeforeHashing(t *testing.T) {
	for _, scenario := range []string{"root symlink", "nested symlink", "caller path"} {
		t.Run(scenario, func(t *testing.T) {
			opts := RunOptions{SourceRoot: filepath.Join(t.TempDir(), "src")}
			graph := sampleGraph()
			node := graph.Nodes[0]
			node.OutputType = "oci-image"
			node.ArtifactPath = "nested/runtime.tar"
			payload := artifactHostPath(opts, node)
			if err := os.MkdirAll(filepath.Dir(payload), 0700); err != nil {
				t.Fatal(err)
			}
			raw := []byte("synthetic redirected content")
			if err := os.WriteFile(payload, raw, 0600); err != nil {
				t.Fatal(err)
			}
			result := ArtifactResult{Component: node.Component, OutputType: node.OutputType, Qualification: ArtifactUnqualified,
				Toolchain: node.Toolchain, BuilderType: node.BuilderType, EngineClass: node.BuilderType, Path: node.ArtifactPath,
				AbsPath: payload, SHA256: FileDigest([]byte("wrong digest")), Size: int64(len(raw)), InputDigest: FileDigest([]byte("source"))}
			want := "opening produced runtime"
			if scenario == "caller path" {
				result.AbsPath = filepath.Join(t.TempDir(), "foreign")
				if err := os.WriteFile(result.AbsPath, raw, 0600); err != nil {
					t.Fatal(err)
				}
				want = "live path differs from its graph-derived path"
			} else {
				directory := privOutDir(opts, node)
				if scenario == "nested symlink" {
					directory = filepath.Dir(payload)
				}
				if err := os.Rename(directory, directory+"-original"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(directory+"-original", directory); err != nil {
					t.Fatal(err)
				}
			}
			receipt, err := captureProducedRuntime(t.Context(), mustGraphDigest(t, graph), node, result, opts)
			if receipt != nil || code(err) != e.CodeVerifyFailed || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), FileDigest(raw)) {
				t.Fatalf("redirected output was read before path admission: receipt=%v error=%v", receipt, err)
			}
		})
	}
}
