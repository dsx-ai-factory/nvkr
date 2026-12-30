// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

// A reader that wants the source an output was built from has only the SBOM
// to go on, so the SBOM has to record the exact tag next to the commit and the
// tree. The tag keeps its module prefix, because the version a build stamps is
// derived from it and the version differs by rendering.
func TestFromSourceComponentRecordsItsExactSource(t *testing.T) {
	nc := catalog.NamedComponent{Name: "cli", Component: catalog.Component{
		FromSource: true, Repo: "https://example.test/nvke.git", Tag: "cli/v0.1.0-rc.2",
		Commit: strings.Repeat("1", 40), TreeHash: strings.Repeat("2", 40), OutputType: "host-package",
	}}
	got := map[string]string{}
	for _, p := range componentForArch(nc, "sha256:"+strings.Repeat("a", 64), "amd64").Properties {
		got[p.Name] = p.Value
	}
	for name, want := range map[string]string{
		"nvkr:repo": nc.Repo, "nvkr:tag": "cli/v0.1.0-rc.2", "nvkr:commit": nc.Commit, "nvkr:treeHash": nc.TreeHash,
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
}
