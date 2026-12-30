// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package boundedzip

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestCanceledDirectoryReadPreservesBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := readerAt{ctx: ctx, src: bytes.NewReader([]byte("a")), remaining: 1}
	n, err := r.ReadAt(make([]byte, 1), 0)
	if n != 0 || !errors.Is(err, context.Canceled) || r.remaining != 1 {
		t.Fatalf("canceled read: n=%d, err=%v, remaining=%d", n, err, r.remaining)
	}
}

func TestRepeatedDirectoryReadsConsumeBudget(t *testing.T) {
	r := readerAt{ctx: t.Context(), src: bytes.NewReader([]byte("ab")), remaining: 4}
	var buf [2]byte
	for range 2 {
		if _, err := r.ReadAt(buf[:], 0); err != nil {
			t.Fatal(err)
		}
	}
	n, err := r.ReadAt(buf[:1], 0)
	var coded *e.Error
	if n != 0 || !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
		t.Fatalf("overlapping read beyond budget: n=%d, err=%v", n, err)
	}
}

func TestPayloadReadPolicyStartsAfterDirectory(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	if _, err := w.Create("control"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		limit int64
	}{
		{"member limits", MemberLimitsOnly},
		{"archive limit", int64(buf.Len())},
		{"no payload reads", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive, err := NewReader(t.Context(), bytes.NewReader(buf.Bytes()), int64(buf.Len()), tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			file, err := archive.File[0].Open()
			if file != nil {
				_ = file.Close()
			}
			if tc.limit == 0 {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
					t.Fatalf("expected payload read refusal, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
