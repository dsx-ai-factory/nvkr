// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestProducedRuntimeResultBinding(t *testing.T) {
	for _, change := range []string{"exact", "undeclared", "missing", "build", "component", "platform", "archive", "config", "manifest", "terminal"} {
		t.Run(change, func(t *testing.T) {
			digest := FileDigest([]byte("fixture"))
			node := pinnedToolNode([]byte("fixture"))
			node.Platform, node.Toolchain = "linux/amd64", ""
			node.ToolchainProducer = &ir.RuntimeProducer{Name: "runtime", BuildDigest: digest, Component: "runtime", Platform: node.Platform}
			if err := node.Validate(); err != nil {
				t.Fatal(err)
			}
			binding := ProducedRuntimeBinding{BuildDigest: digest, Component: "runtime", Platform: "linux/amd64", ArchiveDigest: digest, ConfigDigest: digest, ManifestDigest: digest, TerminalDigest: digest}
			result := ArtifactResult{Runtime: &binding, Component: node.Component, OutputType: node.OutputType,
				SHA256: digest, Size: 7, Toolchain: node.Toolchain, BuilderType: node.BuilderType, Path: node.ArtifactPath}
			switch change {
			case "undeclared":
				node.ToolchainProducer = nil
			case "missing":
				result.Runtime = nil
			case "build":
				binding.BuildDigest = FileDigest([]byte("foreign"))
			case "component":
				binding.Component = "foreign"
			case "platform":
				binding.Platform = "linux/arm64"
			case "archive":
				binding.ArchiveDigest = ""
			case "config":
				binding.ConfigDigest = ""
			case "manifest":
				binding.ManifestDigest = ""
			case "terminal":
				binding.TerminalDigest = ""
			}
			want := e.CodeVerifyFailed
			if change == "exact" {
				want = ""
			}
			root := t.TempDir()
			payload, record := filepath.Join(root, "payload"), filepath.Join(root, "result.json")
			if err := os.WriteFile(payload, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			raw, err := canonical.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(record, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := ObserveResult(t.Context(), node, payload, record); code(err) != want {
				t.Fatalf("error=%v, want %s", err, want)
			}
		})
	}
}

func TestProducedRuntimePinnedToolArguments(t *testing.T) {
	node := pinnedToolNode([]byte("tool"))
	node.ToolchainProducer = &ir.RuntimeProducer{Name: "runtime"}
	node.Toolchain = FileDigest([]byte("authenticated image"))
	want := []string{"run", "--rm", "--name", "owned", "--platform", "linux/arm64", "--network=none", "--read-only",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--tmpfs", "/nvkr/home:mode=1777", "--tmpfs", "/nvkr/tmp:mode=1777", "--tmpfs", "/nvkr/work:mode=1777",
		"-v", "/tool:/nvkr/tool:ro", "-v", "/out:/nvkr/output", "-v", "/inputs:/nvkr/inputs:ro",
		"-w", "/nvkr/work", "--entrypoint", "/nvkr-runtime", node.Toolchain,
		"HOME=/nvkr/home", "LC_ALL=C", "TMPDIR=/nvkr/tmp", "TZ=UTC", "AICR_LOG_FORMAT=text",
		"/nvkr/tool/aicr", "recipe", "--output", "/nvkr/output/recipe.yaml"}
	for _, filesRoot := range []string{"", "/captured"} {
		t.Run("files="+filesRoot, func(t *testing.T) {
			expected := slices.Clone(want)
			if filesRoot != "" {
				i := slices.Index(expected, "-w")
				expected = slices.Insert(expected, i, "-v", filesRoot+":"+ir.PinnedToolInputsRoot+"/files:ro")
			}
			if got := pinnedToolRunArgs(node, "docker", "owned", "/tool", "aicr", "/inputs", "/out", filesRoot); !slices.Equal(got, expected) {
				t.Fatalf("got %q; want %q", got, expected)
			}
		})
	}
}

func TestProducedRuntimeFixedVerificationRequiresReceipt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native Linux boundary")
	}
	node := pinnedToolNode([]byte("tool"))
	node.Platform = "linux/" + runtime.GOARCH
	node.OutputType, node.ArtifactPath = ir.OutputOCILayout, ""
	node.Toolchain = ""
	node.ToolchainProducer = &ir.RuntimeProducer{Name: "runtime", Component: "runtime", Platform: node.Platform, BuildDigest: FileDigest([]byte("build"))}
	if err := node.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, receipt := range []*ProducedRuntime{nil, {}} {
		want := e.CodeEngineCapability
		if receipt != nil {
			want = e.CodeVerifyFailed
		}
		err := ValidateAICRBundle(t.Context(), node, nil, RunOptions{ToolExecutable: "/absent/aicr", RuntimeTool: receipt})
		if code(err) != want {
			t.Fatalf("error=%v, want %s", err, want)
		}
	}
}

func TestProducedRuntimeRefusesInlinePackaging(t *testing.T) {
	node := sampleGraph().Nodes[0]
	node.Toolchain, node.ToolchainPlatform = "", ""
	node.ToolchainProducer = &ir.RuntimeProducer{Name: "runtime", Component: "runtime", Platform: node.Platform, BuildDigest: FileDigest([]byte("build"))}
	root := filepath.Join(t.TempDir(), "absent")
	result, err := (Local{}).ExecNode(node, RunOptions{Ctx: t.Context(), Launch: true, Package: true, RuntimeTool: &ProducedRuntime{}, PackageDir: root, SourceRoot: root})
	if result != nil || code(err) != e.CodeEngineCapability {
		t.Fatalf("inline package admitted: %v, %v", result, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("refused packaging created outputs")
	}
}
