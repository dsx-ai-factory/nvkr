// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package cosignpin selects the native AMD64 signer used by acceptance harnesses.
package cosignpin

import (
	"net/url"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// LinuxAMD64 selects a raw Cosign release asset from either supported lock form.
// Selection grants no authority; callers must verify the downloaded bytes.
func LinuxAMD64(raw []byte) (catalog.ToolPin, error) {
	lock, err := catalog.DecodePinLockDocument(raw)
	if err != nil {
		return catalog.ToolPin{}, e.Wrap(e.CodeInvalidCatalog, err, "reading signer pin")
	}
	const name = "cosign-module-tags"
	pin := lock.Pins[name]
	selected := &catalog.Catalog{}
	if pin.Tool != nil {
		selected.Tools = map[string]catalog.ToolPin{name: *pin.Tool}
	}
	if pin.Tools != nil {
		selected.ToolPlatforms = map[string][]catalog.ToolPin{name: pin.Tools}
	}
	tool, err := selected.SelectTool(name, "linux/amd64")
	if err != nil {
		return catalog.ToolPin{}, err
	}
	asset, err := url.Parse(tool.URL)
	if err != nil || asset.Scheme != "https" || asset.Host != "github.com" || asset.User != nil ||
		asset.RawPath != "" || asset.RawQuery != "" || asset.ForceQuery || strings.Contains(tool.URL, "#") ||
		!strings.HasPrefix(asset.Path, "/sigstore/cosign/releases/download/") ||
		!strings.HasSuffix(asset.Path, "/cosign-linux-amd64") || tool.Format != "raw" || tool.ExecutablePath != "cosign-linux-amd64" {
		return catalog.ToolPin{}, e.New(e.CodeInvalidCatalog, "pinned cosign is not the expected raw linux/amd64 release asset")
	}
	if !canonical.IsDigest(tool.ArchiveDigest) || tool.ExecutableDigest != tool.ArchiveDigest {
		return catalog.ToolPin{}, e.New(e.CodeUnpinnedSource, "raw cosign requires matching archive and executable digests")
	}
	return tool, nil
}
