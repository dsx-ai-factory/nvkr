// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkequalify

import (
	"os"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan/internal/nvkefixture"
)

// TestMain clears the caller's GIT_CONFIG_* entries, which source import
// refuses unless they are insteadOf redirects.
func TestMain(m *testing.M) {
	nvkefixture.ClearGitConfigEnv()
	os.Exit(m.Run())
}
