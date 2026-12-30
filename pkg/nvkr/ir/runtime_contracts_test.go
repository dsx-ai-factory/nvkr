// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestRuntimeContractsRejectMixedReceipts(t *testing.T) {
	for _, kind := range []string{KindBuild, KindFetch} {
		t.Run(kind, func(t *testing.T) {
			node := Node{ID: "consumer", Kind: kind,
				ProducedToolchain: &ProducedToolchain{BuildDigest: "sha256:" + strings.Repeat("a", 64), Component: "runtime"},
				ToolchainProducer: &RuntimeProducer{Name: "runtime", BuildDigest: "sha256:" + strings.Repeat("a", 64), Component: "runtime", Platform: "linux/amd64"}}
			assertIRCode(t, node.Validate(), e.CodeEngineCapability)
		})
	}
}
