// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package releaseexport fills a consumer-owned export template from the facts of
// a Release description, refuses stray locations and digests, validates the result
// offline against one pinned JSON Schema, and returns deterministic file bytes
// (ADR-33 sections 1 and 3).
//
// The package grants no Release authority. Facts built from a description are
// descriptions of a Release, not proof of one; the caller that obtained the
// description owns its authentication. Fill is the only exported operation that
// returns file bytes, and it validates the file against the schema first.
package releaseexport

// FileMediaType identifies an unchanged rendered YAML export in OCI transport.
const FileMediaType = "application/vnd.nvkr.release-export.v1+yaml"

// JSONFileMediaType identifies an unchanged rendered JSON export in OCI transport.
const JSONFileMediaType = "application/vnd.nvkr.release-export.v1+json"
