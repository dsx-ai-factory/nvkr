// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestSourceSeedFailureCode(t *testing.T) {
	for _, failureCode := range []e.Code{"", e.CodeVerifyFailed} {
		t.Run(string(failureCode), func(t *testing.T) {
			for _, scenario := range []string{"missing receipt", "commit mismatch", "missing directory", "unsupported platform", "canceled"} {
				t.Run(scenario, func(t *testing.T) {
					root := t.TempDir()
					seed := ir.Node{ID: "fetch", Kind: ir.KindFetch, Repo: "https://example.invalid/source", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), Dest: "source"}
					consumer := seed
					consumer.ID = "consumer"
					seedRoot := "seed"
					platform := "linux/" + runtime.GOARCH
					receipt, err := sourceReceiptPath(seedRoot, seed.Dest)
					if err != nil {
						t.Fatal(err)
					}
					for _, path := range []string{filepath.Join(seedRoot, seed.Dest), filepath.Dir(receipt)} {
						if err := os.MkdirAll(filepath.Join(root, path), 0700); err != nil {
							t.Fatal(err)
						}
					}
					directory, err := os.Open(root)
					if err != nil {
						t.Fatal(err)
					}
					defer directory.Close()
					ctx := t.Context()
					want := failureCode
					if want == "" {
						want = e.CodeFetchFailed
					}
					switch scenario {
					case "missing receipt":
						// Reading a held receipt requires Linux inherited
						// descriptors; macOS must retain that capability error.
						if runtime.GOOS != "linux" {
							want = e.CodeEngineCapability
						}
					case "commit mismatch":
						consumer.Commit = strings.Repeat("c", 40)
					case "missing directory":
						seedRoot = "absent"
					case "unsupported platform":
						platform = "linux/unknown"
						want = e.CodeEngineCapability
					case "canceled":
						var cancel context.CancelFunc
						ctx, cancel = context.WithCancel(ctx)
						cancel()
						want = e.CodeTimeout
					}
					description := SourceSeed{Instruction: seed, Root: seedRoot, Platform: platform, FailureCode: failureCode}
					err = seedSourceWorkspace(ctx, directory, description.Instruction, description.Root, consumer, "consumer", description.Platform, nil, description.FailureCode)
					if code(err) != want {
						t.Fatalf("restoration = %v, code %s, want %s", err, code(err), want)
					}
				})
			}
		})
	}
}
