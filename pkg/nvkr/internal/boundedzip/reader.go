// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package boundedzip limits directory parsing of already size-bounded CI archives.
package boundedzip

import (
	"archive/zip"
	"context"
	"io"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// MaxDirectoryReadBytes counts requested bytes, including repeated footer reads.
const MaxDirectoryReadBytes = 1 << 20

// MemberLimitsOnly leaves payload sizes to the caller's per-member limits.
const MemberLimitsOnly = -1

// NewReader budgets directory reads independently of subsequent reads of local
// headers and compressed data. One synchronous extractor owns the returned ZIP.
// Callers must still check membership and bound uncompressed bytes.
func NewReader(ctx context.Context, src io.ReaderAt, size, payloadReadLimit int64) (*zip.Reader, error) {
	r := &readerAt{ctx: ctx, src: src, remaining: MaxDirectoryReadBytes}
	archive, err := zip.NewReader(r, size)
	if err != nil {
		return nil, err
	}
	r.remaining = payloadReadLimit
	r.payload = true
	return archive, nil
}

type readerAt struct {
	ctx       context.Context
	src       io.ReaderAt
	remaining int64
	payload   bool
}

func (r *readerAt) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.remaining != MemberLimitsOnly {
		if int64(len(p)) > r.remaining {
			if r.payload {
				return 0, e.New(e.CodeVerifyFailed, "ZIP payload exceeds its read bound")
			}
			return 0, e.New(e.CodeVerifyFailed, "ZIP metadata exceeds its read bound")
		}
		r.remaining -= int64(len(p))
	}
	n, err := r.src.ReadAt(p, off)
	if cause := r.ctx.Err(); cause != nil {
		return n, cause
	}
	return n, err
}
