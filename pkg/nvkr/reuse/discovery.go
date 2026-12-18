// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reuse

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// discoverySource yields one untrusted reference at a time. It must honor ctx,
// stop when emit returns an error, and join its own work before returning.
// It must bound its own transport and decoding before passing a reference to emit.
// Calls to emit must be synchronous on the source's calling goroutine; the
// callback must not be retained or used after the source returns.
type discoverySource func(ctx context.Context, emit func(string) error) error

// discoveryLimits bound this in-process description operation, not a production
// policy. Caps prevent unreasonable allocations and durations pending that policy.
type discoveryLimits struct {
	count    int
	bytes    int
	duration time.Duration
}

const (
	maxDiscoveryCount    = 4096
	maxDiscoveryBytes    = 8 << 20
	maxDiscoveryDuration = 5 * time.Minute
)

var errBudget = errors.New("discovery budget exhausted")

// discover returns only detached reference strings. Duplicate descriptions are
// retained and count against both budgets; this makes no claim about origins.
func discover(ctx context.Context, enabled bool, limits discoveryLimits, source discoverySource) ([]string, *refusal, error) {
	if ctx == nil {
		return nil, nil, e.New(e.CodeUsage, "discovery requires a context")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, e.Wrap(e.CodeTimeout, err, "discovery canceled")
	}
	if !enabled {
		return nil, &refusal{refusalDisabled, "discovery", "disabled"}, nil
	}
	if source == nil || limits.count <= 0 || limits.count > maxDiscoveryCount || limits.bytes <= 0 || limits.bytes > maxDiscoveryBytes || limits.duration <= 0 || limits.duration > maxDiscoveryDuration {
		return nil, nil, e.New(e.CodeUsage, "invalid discovery source or limits")
	}
	deadline := time.Now().Add(limits.duration)
	var boundedCtx context.Context
	var cancel context.CancelFunc
	if callerDeadline, ok := ctx.Deadline(); ok && !callerDeadline.After(deadline) {
		// Use only the caller's timer when it is at least as restrictive.
		// Equal independent timers could otherwise report an owner refusal
		// before the caller's cancellation becomes observable.
		boundedCtx, cancel = context.WithCancel(ctx)
	} else {
		boundedCtx, cancel = context.WithDeadline(ctx, deadline)
	}
	defer cancel()
	var refs []string
	var used int
	var rejected *refusal
	var invalid error
	err := source(boundedCtx, func(ref string) error {
		if err := boundedCtx.Err(); err != nil {
			return err
		}
		if rejected != nil {
			return errBudget
		}
		if invalid != nil {
			return invalid
		}
		if len(refs) >= limits.count || len(ref) > limits.bytes-used {
			rejected = &refusal{refusalBounded, "discovery", "count or bytes"}
			return errBudget
		}
		if strings.Contains(ref, "://") {
			invalid = e.New(e.CodeUnverifiedRef, "publication reference must not contain a URL scheme")
			return invalid
		}
		if err := delivery.ValidatePublicationReference(ref); err != nil {
			invalid = err
			return err
		}
		used += len(ref)
		// Own only the charged bytes, not a substring's larger transport buffer.
		refs = append(refs, strings.Clone(ref))
		return nil
	})
	if err := ctx.Err(); err != nil {
		return nil, nil, e.Wrap(e.CodeTimeout, err, "discovery canceled")
	}
	if boundedCtx.Err() != nil {
		return nil, &refusal{refusalBounded, "discovery", "time"}, nil
	}
	if rejected != nil {
		return nil, rejected, nil
	}
	if invalid != nil {
		return nil, nil, invalid
	}
	if err != nil {
		return nil, nil, err
	}
	if len(refs) == 0 {
		return nil, &refusal{refusalNotFound, "discovery", "empty"}, nil
	}
	sort.Strings(refs)
	return refs, nil, nil
}
