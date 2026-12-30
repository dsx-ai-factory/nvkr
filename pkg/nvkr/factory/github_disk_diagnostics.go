// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Only reporting is detached; completion retains its original deadline and result.
func reportGitHubDiskCompletion(ctx context.Context, options GitHubStepOptions, operation string, complete func(context.Context) error) error {
	if ctx == nil || complete == nil {
		return e.New(e.CodeUsage, "disk completion reporting requires context and operation")
	}
	return githubProgress(context.WithoutCancel(ctx), options, operation, nil, func(progress *githubStepProgress) error {
		progress.phase(operation)
		return complete(ctx)
	})
}
