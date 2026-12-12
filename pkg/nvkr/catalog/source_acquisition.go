// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

type noSourceAcquisition struct{}

// WithoutSourceAcquisition restricts preparation to local reads. Source owners
// refuse before creating stores or invoking Git; pinned metadata is still
// authenticated, never accepted as a substitute for the source tree.
func WithoutSourceAcquisition(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, noSourceAcquisition{}, true)
}

func admitSourceAcquisition(ctx context.Context) error {
	if err := pinContextError(ctx); err != nil {
		return err
	}
	if ctx.Value(noSourceAcquisition{}) == true {
		return e.New(e.CodeEngineCapability, "dry-run preparation requires source authentication that cannot be performed without acquisition; temporary Git stores and source fetching are disabled")
	}
	return nil
}
