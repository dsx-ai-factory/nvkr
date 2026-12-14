// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package kubeprofile

import (
	"context"
	"os"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"golang.org/x/sys/unix"
)

func openPrivate(ctx context.Context, path, digest string) (*heldfile.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "private-kubeconfig")
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, ErrNotPrivate
	}
	if info.Size() < 0 || info.Size() > MaxBytes {
		return nil, ErrByteBudget
	}
	return heldfile.FromReaderContext(ctx, file, heldfile.Options{Label: "private kubeconfig", MaxBytes: MaxBytes, ExpectedDigest: digest})
}
