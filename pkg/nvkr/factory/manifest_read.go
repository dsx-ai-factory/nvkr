// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Producer ownership uses paths and modes. The projection ABI remains on v1.
const pathManifestSchema = "nvkr.dev/generated-run/v2"

type pathManifestMember struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
}

type pathManifest struct {
	SchemaVersion string               `json:"schemaVersion"`
	Engine        string               `json:"engine"`
	WorkflowPath  string               `json:"workflowPath"`
	Members       []pathManifestMember `json:"members"`
}

// Decode each wire format independently: v2 must not carry legacy digests, and
// v1 must not silently acquire the weaker path-only ownership semantics.
func readGeneratedManifest(raw []byte) (GeneratedManifest, error) {
	var header struct {
		SchemaVersion string `json:"schemaVersion"`
	}
	var manifest GeneratedManifest
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return manifest, e.Wrap(e.CodePipelineDrift, err, "decoding generated manifest")
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return manifest, e.Wrap(e.CodePipelineDrift, err, "reading generated manifest schema")
	}
	switch header.SchemaVersion {
	case generatedManifestSchema:
		if err := canonical.UnmarshalExact(bytes.TrimSuffix(raw, []byte{'\n'}), &manifest); err != nil {
			return manifest, e.Wrap(e.CodePipelineDrift, err, "decoding generated manifest v1")
		}
	case pathManifestSchema:
		var wire pathManifest
		if err := decodeTreeJSON(raw, &wire); err != nil {
			return manifest, err
		}
		if len(wire.Members) > maxGeneratedDirEntries {
			return manifest, e.New(e.CodePipelineDrift, "generated manifest exceeds its member bounds")
		}
		manifest = GeneratedManifest{SchemaVersion: wire.SchemaVersion, Engine: wire.Engine, WorkflowPath: wire.WorkflowPath}
		for _, member := range wire.Members {
			manifest.Members = append(manifest.Members, GeneratedMember{Path: member.Path, Mode: member.Mode})
		}
	default:
		return manifest, e.New(e.CodePipelineDrift, "unsupported generated manifest schema")
	}
	if len(manifest.Members) == 0 || len(manifest.Members) > maxGeneratedDirEntries {
		return manifest, e.New(e.CodePipelineDrift, "generated manifest exceeds its member bounds")
	}
	if manifest.SchemaVersion == generatedManifestSchema {
		for _, member := range manifest.Members {
			if !canonical.IsDigest(member.SHA256) {
				return manifest, e.New(e.CodePipelineDrift, "generated manifest v1 member has no valid digest")
			}
		}
	}
	return manifest, nil
}
