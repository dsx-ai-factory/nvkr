// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestLoadSourcePreparation(t *testing.T) {
	patch := "diff --git a/link b/link\n"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch)))
	registry := `apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
sources:
  parent:
    repo: https://example.test/parent
    toolchainImage: ` + goodImage + `
    submodules: {deps/child: child}
    patches: [{name: patches/source.patch, sha256: ` + digest + `}]
  child: {repo: https://example.test/child}
components:
  app:
    fromSource: true
    source: parent
    platforms: [linux/amd64, linux/arm64]
    outputType: host-package
    buildCommand: [make]
    artifactPath: bin/app
`
	lock := `apiVersion: nvkr.dev/lock/v1
kind: PinLock
pins:
  parent: {tag: v1.0.0, commit: ` + goodCommit + `, treeHash: ` + goodTree + `, sourceDateEpoch: 123}
  child: {tag: v1.0.0, commit: ` + strings.Repeat("a", 40) + `, treeHash: ` + strings.Repeat("b", 40) + `, sourceDateEpoch: 123}
`
	for _, scenario := range []string{"valid", "missing child pin", "patch tamper", "cycle", "unknown child", "escaping path", "inline content"} {
		t.Run(scenario, func(t *testing.T) {
			raw, pins, content := registry, lock, patch
			want := e.Code("")
			switch scenario {
			case "missing child pin":
				pins = strings.Split(pins, "  child:")[0]
				want = e.CodeUnpinnedSource
			case "patch tamper":
				content += "tampered"
				want = e.CodeUnpinnedSource
			case "cycle":
				raw = strings.Replace(raw, "deps/child: child", "deps/child: parent", 1)
				want = e.CodeInvalidCatalog
			case "unknown child":
				raw = strings.Replace(raw, "deps/child: child", "deps/child: missing", 1)
				want = e.CodeInvalidCatalog
			case "escaping path":
				raw = strings.Replace(raw, "deps/child: child", "../child: child", 1)
				want = e.CodeInvalidCatalog
			case "inline content":
				raw = strings.Replace(raw, "name: patches/source.patch,", "name: patches/source.patch, content: forged,", 1)
				want = e.CodeInvalidCatalog
			}
			cat, err := LoadContext(t.Context(), bytesProvider{RegistryFile: []byte(raw), LockFile: []byte(pins), "patches/source.patch": []byte(content)})
			if want != "" {
				if codeOf(err) != want {
					t.Fatalf("load error=%v, want %s", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			preparation := cat.Components["app"].SourcePreparation
			if preparation == nil || len(preparation.Submodules) != 1 || len(preparation.Patches) != 1 || preparation.Patches[0].Content != patch || preparation.Submodules[0].Commit != strings.Repeat("a", 40) {
				t.Fatalf("incomplete preparation: %+v", preparation)
			}
		})
	}
}
