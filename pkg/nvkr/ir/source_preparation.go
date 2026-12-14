// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

// ValidateSourcePreparation authenticates the complete fetch description before
// acquisition. A build carries only the same content identity checked by Graph.
func ValidateSourcePreparation(n Node) error {
	if n.Kind == KindBuild {
		if n.SourcePreparation != nil || n.SourcePreparationDigest != "" && !canonical.IsDigest(n.SourcePreparationDigest) {
			return e.New(e.CodeUnpinnedSource, "build %q has invalid source preparation", n.ID)
		}
		return nil
	}
	digest, err := sourceinput.Digest(n.SourcePreparation)
	if err != nil {
		return err
	}
	if n.SourcePreparationDigest != digest {
		return e.New(e.CodeUnpinnedSource, "source %q preparation differs from its content identity", n.ID)
	}
	if n.SourcePreparation != nil && (n.Kind != KindFetch || len(n.VendorCmd) != 0) {
		return e.New(e.CodeEngineCapability, "source preparation requires a fetch without vendoring")
	}
	return nil
}
