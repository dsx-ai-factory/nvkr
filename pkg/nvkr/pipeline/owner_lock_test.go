// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestProducerOwnerWaitCancellation(t *testing.T) {
	for _, busy := range []bool{false, true} {
		for _, deadline := range []bool{false, true} {
			name := "canceled"
			cause := context.Canceled
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if deadline {
				name, cause = "deadline exceeded", context.DeadlineExceeded
				ctx, cancel = context.WithDeadline(t.Context(), time.Unix(0, 0))
			}
			t.Run(name, func(t *testing.T) {
				defer cancel()
				var mu sync.Mutex
				if busy {
					mu.Lock()
				}
				err := lockProducerOwner(ctx, &mu)
				if busy {
					mu.Unlock()
				}
				if code(err) != e.CodeTimeout || !errors.Is(err, cause) || !strings.Contains(err.Error(), "producer owner wait "+name) {
					t.Fatalf("busy=%t error=%v", busy, err)
				}
				if !mu.TryLock() {
					t.Fatal("canceled caller retained the owner lock")
				}
				mu.Unlock()
			})
		}
	}
}
