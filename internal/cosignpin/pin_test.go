// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cosignpin_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/cosignpin"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"sigs.k8s.io/yaml"
)

func TestLinuxAMD64(t *testing.T) {
	amd64 := catalog.ToolPin{
		Format:           "raw",
		Platform:         "linux/amd64",
		URL:              "https://github.com/sigstore/cosign/releases/download/v1.2.3/cosign-linux-amd64",
		ExecutablePath:   "cosign-linux-amd64",
		ArchiveDigest:    "sha256:" + strings.Repeat("a", 64),
		ExecutableDigest: "sha256:" + strings.Repeat("a", 64),
	}
	arm64 := amd64
	arm64.Platform = "linux/arm64"
	arm64.URL = strings.ReplaceAll(amd64.URL, "amd64", "arm64")
	arm64.ExecutablePath = "cosign-linux-arm64"
	arm64.ArchiveDigest = "sha256:" + strings.Repeat("b", 64)
	arm64.ExecutableDigest = arm64.ArchiveDigest
	otherURL := amd64
	otherURL.URL = "https://example.invalid/cosign-linux-amd64"
	tar := amd64
	tar.Format = "tar-gzip"
	zip := amd64
	zip.Format = "zip"
	missingDigest := amd64
	missingDigest.ArchiveDigest = ""
	invalidDigest := amd64
	invalidDigest.ArchiveDigest = "sha256:invalid"
	mismatchedDigest := amd64
	mismatchedDigest.ExecutableDigest = arm64.ExecutableDigest
	wrongAsset := arm64
	wrongAsset.Platform = "linux/amd64"
	wrongURL := amd64
	wrongURL.URL = arm64.URL
	wrongPath := amd64
	wrongPath.ExecutablePath = "cosign-linux-arm64"
	fragmentAsset := amd64
	fragmentAsset.URL = arm64.URL + "#/cosign-linux-amd64"
	fragment := amd64
	fragment.URL += "#fragment"
	queryAsset := amd64
	queryAsset.URL = arm64.URL + "?asset=/cosign-linux-amd64"
	query := amd64
	query.URL += "?download=1"
	lock, err := yaml.Marshal(catalog.PinLock{Pins: map[string]catalog.Pin{"cosign-module-tags": {Tools: []catalog.ToolPin{amd64}}}})
	if err != nil {
		t.Fatal(err)
	}
	valid := string(lock)
	withURL := func(value string) catalog.Pin {
		tool := amd64
		tool.URL = value
		return catalog.Pin{Tool: &tool}
	}
	for _, tc := range []struct {
		name string
		pin  catalog.Pin
		raw  string
		code e.Code
	}{
		{name: "legacy single pin", pin: catalog.Pin{Tool: &amd64}},
		{name: "per-platform pins", pin: catalog.Pin{Tools: []catalog.ToolPin{amd64, arm64}}},
		{name: "arm64 only", pin: catalog.Pin{Tools: []catalog.ToolPin{arm64}}, code: e.CodeEngineCapability},
		{name: "missing pin", code: e.CodeUnpinnedSource},
		{name: "competing forms", pin: catalog.Pin{Tool: &amd64, Tools: []catalog.ToolPin{amd64}}, code: e.CodeInvalidCatalog},
		{name: "duplicate platform", pin: catalog.Pin{Tools: []catalog.ToolPin{amd64, amd64}}, code: e.CodeInvalidCatalog},
		{name: "unordered platforms", pin: catalog.Pin{Tools: []catalog.ToolPin{arm64, amd64}}, code: e.CodeInvalidCatalog},
		{name: "other release URL", pin: catalog.Pin{Tool: &otherURL}, code: e.CodeInvalidCatalog},
		{name: "legacy tar archive", pin: catalog.Pin{Tool: &tar}, code: e.CodeInvalidCatalog},
		{name: "platform tar archive", pin: catalog.Pin{Tools: []catalog.ToolPin{tar}}, code: e.CodeInvalidCatalog},
		{name: "legacy zip archive", pin: catalog.Pin{Tool: &zip}, code: e.CodeInvalidCatalog},
		{name: "platform zip archive", pin: catalog.Pin{Tools: []catalog.ToolPin{zip}}, code: e.CodeInvalidCatalog},
		{name: "legacy missing digest", pin: catalog.Pin{Tool: &missingDigest}, code: e.CodeUnpinnedSource},
		{name: "legacy invalid digest", pin: catalog.Pin{Tool: &invalidDigest}, code: e.CodeUnpinnedSource},
		{name: "legacy mismatched digest", pin: catalog.Pin{Tool: &mismatchedDigest}, code: e.CodeUnpinnedSource},
		{name: "empty platform pins", raw: "pins:\n  cosign-module-tags:\n    tools: []\n", code: e.CodeInvalidCatalog},
		{name: "invalid YAML", raw: "pins: [", code: e.CodeInvalidCatalog},
		{name: "ARM64 asset under AMD64 platform", pin: catalog.Pin{Tool: &wrongAsset}, code: e.CodeInvalidCatalog},
		{name: "ARM64 URL with AMD64 executable path", pin: catalog.Pin{Tool: &wrongURL}, code: e.CodeInvalidCatalog},
		{name: "wrong executable path", pin: catalog.Pin{Tool: &wrongPath}, code: e.CodeInvalidCatalog},
		{name: "fragment masks wrong asset", pin: catalog.Pin{Tool: &fragmentAsset}, code: e.CodeInvalidCatalog},
		{name: "fragment on expected asset", pin: catalog.Pin{Tool: &fragment}, code: e.CodeInvalidCatalog},
		{name: "query masks wrong asset", pin: catalog.Pin{Tool: &queryAsset}, code: e.CodeInvalidCatalog},
		{name: "query on expected asset", pin: catalog.Pin{Tool: &query}, code: e.CodeInvalidCatalog},
		{name: "wrong host with expected path", pin: withURL(strings.Replace(amd64.URL, "github.com", "example.invalid", 1)), code: e.CodeInvalidCatalog},
		{name: "HTTP scheme", pin: withURL(strings.Replace(amd64.URL, "https:", "http:", 1)), code: e.CodeInvalidCatalog},
		{name: "user info", pin: withURL(strings.Replace(amd64.URL, "github.com", "user@github.com", 1)), code: e.CodeInvalidCatalog},
		{name: "empty query", pin: withURL(amd64.URL + "?"), code: e.CodeInvalidCatalog},
		{name: "encoded asset separator", pin: withURL(arm64.URL + "%2Fcosign-linux-amd64"), code: e.CodeInvalidCatalog},
		{name: "encoded repository separator", pin: withURL(strings.Replace(amd64.URL, "sigstore/cosign", "sigstore%2Fcosign", 1)), code: e.CodeInvalidCatalog},
		{name: "encoded asset character", pin: withURL(strings.Replace(amd64.URL, "amd64", "amd6%34", 1)), code: e.CodeInvalidCatalog},
		{name: "duplicate tools key", raw: strings.Replace(valid, "    tools:", "    tools: []\n    tools:", 1), code: e.CodeInvalidCatalog},
		{name: "duplicate source key", raw: strings.Replace(valid, "  cosign-module-tags:", "  cosign-module-tags: {}\n  cosign-module-tags:", 1), code: e.CodeInvalidCatalog},
		{name: "unknown field", raw: valid + "unknownField: true\n", code: e.CodeInvalidCatalog},
		{name: "case-folded tools field", raw: strings.Replace(valid, "tools:", "Tools:", 1), code: e.CodeInvalidCatalog},
		{name: "case-folded pins field", raw: strings.Replace(valid, "pins:", "Pins:", 1), code: e.CodeInvalidCatalog},
		{name: "case-folded platform field", raw: strings.Replace(valid, "platform:", "Platform:", 1), code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.raw)
			if tc.raw == "" {
				var err error
				raw, err = yaml.Marshal(catalog.PinLock{Pins: map[string]catalog.Pin{"cosign-module-tags": tc.pin}})
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := cosignpin.LinuxAMD64(raw)
			if tc.code != "" {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != tc.code {
					t.Fatalf("cosignpin.LinuxAMD64 error = %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Platform != amd64.Platform || got.URL != amd64.URL || got.ArchiveDigest != amd64.ArchiveDigest {
				t.Fatalf("selected pin = %+v, want AMD64 release bytes", got)
			}
		})
	}
}

func TestLinuxAMD64FromMaintainedCatalog(t *testing.T) {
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
		t.Fatalf("maintained catalog did not select the AMD64 executable: %+v", tool)
	}
}
