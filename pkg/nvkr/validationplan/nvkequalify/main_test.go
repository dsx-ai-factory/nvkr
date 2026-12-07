// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkequalify

import (
	"os"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan/internal/nvkefixture"
)

// TestMain clears the caller's GIT_CONFIG_* entries, which source import
// refuses unless they are insteadOf redirects. It builds the NVKE fixture
// repository once for the whole package, because most tests plan against it and
// each of them would otherwise run the Git commands that build it.
func TestMain(m *testing.M) {
	nvkefixture.ClearGitConfigEnv()
	cleanup := nvkefixture.Share()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
