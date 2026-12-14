// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tektonkind

import (
	"os"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/cosignpin"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
)

// Keep the catalog pin selection covered without starting the integration lab.
func TestCosignPinFromMaintainedCatalog(t *testing.T) {
	raw, err := os.ReadFile("../../inputs/catalogs/nvke/pins.lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tool, err := cosignpin.LinuxAMD64(raw)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Platform != "linux/amd64" || !strings.HasSuffix(tool.URL, "/cosign-linux-amd64") ||
		!canonical.IsDigest(tool.ArchiveDigest) || tool.ExecutableDigest != tool.ArchiveDigest {
		t.Fatalf("maintained catalog did not select the native raw Cosign asset: %+v", tool)
	}
}
