// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cosignrun

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// MaxOutputBytes bounds each cosign stdout and stderr report.
const MaxOutputBytes int64 = 8 << 20

// OutputBuffer bounds memory even when an injected runner ignores write errors.
type OutputBuffer struct {
	buffer   bytes.Buffer
	exceeded bool
}

// Bytes returns the captured output bytes.
func (b *OutputBuffer) Bytes() []byte { return b.buffer.Bytes() }

// String returns the captured output as a string.
func (b *OutputBuffer) String() string { return b.buffer.String() }

// Write captures at most MaxOutputBytes and returns io.ErrShortWrite on overflow.
func (b *OutputBuffer) Write(p []byte) (int, error) {
	remaining := int(MaxOutputBytes) - b.buffer.Len()
	if len(p) > remaining {
		b.exceeded = true
		n, _ := b.buffer.Write(p[:remaining])
		return n, io.ErrShortWrite
	}
	return b.buffer.Write(p)
}

// Exceeded reports whether a write exceeded the output limit.
func (b *OutputBuffer) Exceeded() bool { return b.exceeded }

// BundleOptions supplies the invocation and exact-input recheck for bundle
// creation. Run, Arguments and Unchanged must be non-nil. Arguments is called
// once per attempt to rebuild keyed arguments and the fresh output pathname.
type BundleOptions struct {
	// Run executes one invocation with bounded stdout and stderr writers.
	Run func(ctx context.Context, args, environment []string, stdout, stderr io.Writer) error
	// Environment is passed unchanged to every invocation.
	Environment []string
	// Arguments rebuilds the argv and fresh bundle path for the one-based attempt.
	Arguments func(attempt int) (args []string, bundlePath string, err error)
	// Unchanged rechecks the private input immediately after each invocation.
	Unchanged func(context.Context) error
	// Keyed disables retries and suppresses subprocess diagnostics in the message.
	Keyed bool
	// KeyedFailure is the failure message used for an explicit-key invocation.
	KeyedFailure string
	// PreserveToolCodes returns a coded tool failure from Run (for example an
	// unpinned or unsupported executable) unchanged instead of classifying it as
	// a signature rejection.
	PreserveToolCodes bool
}

// CreateBundle retries only the known Rekor entry-creation conflict, at most
// three times. Every attempt rechecks the exact input before accepting output.
func CreateBundle(ctx context.Context, options BundleOptions) (string, error) {
	for attempt := 1; attempt <= 3; attempt++ {
		if err := contextError(ctx); err != nil {
			return "", err
		}
		args, output, err := options.Arguments(attempt)
		if err != nil {
			return "", err
		}
		var stdout, stderr OutputBuffer
		runErr := options.Run(ctx, args, options.Environment, &stdout, &stderr)
		if err := contextError(ctx); err != nil {
			return "", err
		}
		predicateErr := options.Unchanged(ctx)
		if err := contextError(ctx); err != nil {
			return "", err
		}
		if predicateErr != nil {
			return "", predicateErr
		}
		if stdout.Exceeded() || stderr.Exceeded() {
			return "", e.New(e.CodeSignatureInvalid, "cosign attest-blob produced an oversized report")
		}
		if runErr == nil {
			return output, nil
		}
		if options.PreserveToolCodes {
			var coded *e.Error
			if errors.As(runErr, &coded) && coded.Code != e.CodeSignatureInvalid {
				return "", runErr
			}
		}
		if options.Keyed {
			return "", e.Wrap(e.CodeSignatureInvalid, runErr, "%s", options.KeyedFailure)
		}
		if attempt == 3 || !RekorEntryConflict(stderr.String()) {
			return "", e.Wrap(e.CodeSignatureInvalid, runErr,
				"cosign attest-blob failed after %d attempt(s): %s", attempt, strings.TrimSpace(stderr.String()))
		}
		timer := time.NewTimer(time.Duration(attempt) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", contextError(ctx)
		case <-timer.C:
		}
	}
	return "", e.New(e.CodeInternal, "attestation exhausted its attempt bound")
}

// RekorEntryConflict recognizes only the pinned cosign Rekor entry-creation
// conflict diagnostic, with either of its optional command error prefixes.
func RekorEntryConflict(stderr string) bool {
	const prefix = "creating bundle: signing bundle: error signing bundle: [POST /api/v1/log/entries][409] createLogEntryConflict "
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "Error: ")
		line = strings.TrimPrefix(line, "error during command execution: ")
		if strings.HasPrefix(line, prefix) || strings.HasPrefix(line, "creating bundle: signing bundle: error signing bundle: failed to fetch conflicting entry: ") {
			return true
		}
	}
	return false
}
