// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"sync"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// lockProducerOwner waits for a held producer or runtime owner without hiding
// whether the caller canceled or exhausted its deadline.
func lockProducerOwner(ctx context.Context, mu *sync.Mutex) error {
	for !mu.TryLock() {
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return producerOwnerContextError(ctx.Err())
		case <-timer.C:
		}
	}
	if ctx.Err() != nil {
		mu.Unlock()
		return producerOwnerContextError(ctx.Err())
	}
	return nil
}

func producerOwnerContextError(err error) error {
	// ADR-03 assigns both causes exit code 31; preserve the cause and distinguish
	// their diagnostics rather than inventing a second public error code.
	if err == context.Canceled {
		return e.Wrap(e.CodeTimeout, err, "producer owner wait canceled")
	}
	return e.Wrap(e.CodeTimeout, err, "producer owner wait deadline exceeded")
}
