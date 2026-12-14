// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package kubeprofile

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

func openPrivate(context.Context, string, string) (*heldfile.File, error) {
	return nil, ErrUnsupportedPlatform
}
