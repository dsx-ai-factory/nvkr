// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"crypto/sha256"
	"fmt"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

func authoredIdentityFixture() []material.FileTree {
	data := []byte("key: value\n")
	return []material.FileTree{{Path: "recipes", Entries: []material.FileEntry{
		{Path: "recipes", Directory: true, Mode: 0755},
		{Path: "recipes/config", Mode: 0644, Size: int64(len(data)), Data: data, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data))},
	}}}
}

func TestAuthoredFilesBuildIdentity(t *testing.T) {
	graph := pinnedToolGraph()
	graph.Nodes[0].Files = authoredIdentityFixture()
	base, err := graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*material.FileTree)
		code   e.Code
		same   bool
	}{
		{name: "executable bit", change: func(tree *material.FileTree) { tree.Entries[1].Mode = 0755 }},
		{name: "group write", same: true, change: func(tree *material.FileTree) { tree.Entries[1].Mode = 0664 }},
		{name: "path", change: func(tree *material.FileTree) { tree.Entries[1].Path = "recipes/other" }},
		{name: "bytes", change: func(tree *material.FileTree) {
			entry := &tree.Entries[1]
			entry.Data = []byte("changed")
			entry.Size = int64(len(entry.Data))
			entry.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(entry.Data))
		}},
		{name: "added directory", change: func(tree *material.FileTree) {
			tree.Entries = append(tree.Entries, material.FileEntry{Path: "recipes/empty", Directory: true, Mode: 0755})
		}},
		{name: "removed file", change: func(tree *material.FileTree) { tree.Entries = tree.Entries[:1] }},
		{name: "substitution", change: func(tree *material.FileTree) { tree.Entries[1].Data[0] = 'x' }, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := pinnedToolGraph()
			changed.Nodes[0].Files = authoredIdentityFixture()
			tc.change(&changed.Nodes[0].Files[0])
			digest, err := changed.Digest()
			if pinnedToolCode(err) != tc.code {
				t.Fatalf("Digest: %v", err)
			}
			if err == nil && (digest == base) != tc.same {
				t.Fatal("authored input change did not change Build identity")
			}
		})
	}
	view, err := graph.DigestView()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes[0].Files[0].Entries[1].Data) != 0 {
		t.Fatal("logical manifest carries transport bytes")
	}
}
