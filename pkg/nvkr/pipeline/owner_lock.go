// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"sync"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// lockDiskInspection is shared by held producer and runtime owners. Keep the
// cancellation boundary independent of any particular inspection adapter.
func lockDiskInspection(ctx context.Context, mu *sync.Mutex) error {
	for !mu.TryLock() {
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return e.Wrap(e.CodeTimeout, ctx.Err(), "waiting for inspection runtime")
		case <-timer.C:
		}
	}
	if ctx.Err() != nil {
		mu.Unlock()
		return e.Wrap(e.CodeTimeout, ctx.Err(), "inspection runtime canceled")
	}
	return nil
}
