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
// policy. The byte cap counts retained reference bytes only; the source owns
// transport and decoding bounds. Count and duration caps also apply locally.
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

var errDiscoveryRefused = errors.New("discovery refused")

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
	err := source(boundedCtx, func(ref string) error {
		if err := boundedCtx.Err(); err != nil {
			return err
		}
		if rejected != nil {
			return errDiscoveryRefused
		}
		if len(refs) >= limits.count || len(ref) > limits.bytes-used {
			rejected = &refusal{refusalBounded, "discovery", "count or bytes"}
			return errDiscoveryRefused
		}
		if strings.Contains(ref, "://") {
			rejected = &refusal{refusalCorrupt, "discovery", "locator"}
			return errDiscoveryRefused
		}
		if err := delivery.ValidatePublicationReference(ref); err != nil {
			rejected = &refusal{refusalCorrupt, "discovery", "locator"}
			return errDiscoveryRefused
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
		if err := ctx.Err(); err != nil {
			return nil, nil, e.Wrap(e.CodeTimeout, err, "discovery canceled")
		}
		return nil, &refusal{refusalBounded, "discovery", "time"}, nil
	}
	if rejected != nil {
		return nil, rejected, nil
	}
	if err != nil {
		// The transport refusal reason is still undecided. Until then, the
		// source cannot choose this boundary's code or impersonate the caller.
		return nil, nil, e.Wrap(e.CodeUnavailable, err, "discovery source failed")
	}
	if len(refs) == 0 {
		return nil, &refusal{refusalNotFound, "discovery", "empty"}, nil
	}
	sort.Strings(refs)
	return refs, nil, nil
}
