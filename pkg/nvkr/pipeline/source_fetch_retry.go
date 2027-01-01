// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/gitread"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/registryread"
)

var sourceFetchAttemptTimeout = 10 * time.Minute
var sourceFetchWait = waitDownloadRetry

var sourceFetchURLQuery = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s?]*\?[^\s]*`)
var sourceFetchURLUserinfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\s/]*@`)
var sourceFetchAuthorization = regexp.MustCompile(`(?i)authorization\s*:[^\n\r]*`)
var sourceFetchTruncationMarker = regexp.MustCompile(`(?m)^\.\.\. omitting [1-9][0-9]* bytes \.\.\.\n`)

func sourceFetchTransient(stderr string) bool { return gitread.Transient(stderr) }

// sourceFetchStderr sanitizes before taking the tail, so a cut cannot expose a
// partial credential. If os/exec truncated a long stream, discard its partial
// suffix line before processing it.
func sourceFetchStderr(stderr string, environment []string) string {
	markers := sourceFetchTruncationMarker.FindAllStringIndex(stderr, 2)
	if len(markers) > 1 {
		return "" // A retained line can impersonate the os/exec marker.
	}
	// Cmd.Output retains 32 KiB at each end. At that size, require the
	// exact prefix/marker/suffix layout; otherwise truncation is ambiguous.
	const retained = 32 << 10
	if len(stderr) >= 2*retained && (len(markers) != 1 || markers[0][0] != retained+1 || len(stderr)-markers[0][1] != retained) {
		return ""
	}
	if len(markers) == 1 {
		if markers[0][0] == 0 {
			return "" // The full marker must start with a preceding newline.
		}
		stderr = stderr[markers[0][1]:]
		if j := strings.IndexByte(stderr, '\n'); j >= 0 {
			stderr = stderr[j+1:]
		} else {
			return ""
		}
	}
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && r != '\n' {
				return -1
			}
			return r
		}, s)
	}
	stderr = clean(stderr)
	tokens := []string{os.Getenv(sourcegit.Token)}
	for _, field := range environment {
		if value, ok := strings.CutPrefix(field, sourcegit.Token+"="); ok {
			tokens = append(tokens, value)
		}
	}
	cleanTokens := tokens[:0]
	for _, token := range tokens {
		if token = clean(token); token != "" {
			cleanTokens = append(cleanTokens, token)
		}
	}
	slices.SortFunc(cleanTokens, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	tokens = slices.Compact(cleanTokens)
	var redacted strings.Builder
	redactedUntil := 0
	// Scan every original position, including inside a match, so overlapping
	// tokens extend the redacted range without exposing either token's suffix.
	for i := 0; i < len(stderr); i++ {
		for _, token := range tokens {
			if strings.HasPrefix(stderr[i:], token) {
				if i >= redactedUntil {
					redacted.WriteString("[redacted]")
				}
				redactedUntil = max(redactedUntil, i+len(token))
				break // The longest match at this position covers shorter ones.
			}
		}
		if i >= redactedUntil {
			redacted.WriteByte(stderr[i])
		}
	}
	stderr = redacted.String()
	stderr = sourceFetchAuthorization.ReplaceAllString(stderr, "Authorization: [redacted]")
	stderr = sourceFetchURLUserinfo.ReplaceAllString(stderr, "${1}[redacted]@")
	// Redact through whitespace because quotes can be part of a URL.
	// Preserve only Git's trailing quote and optional colon.
	stderr = sourceFetchURLQuery.ReplaceAllStringFunc(stderr, func(match string) string {
		suffix := ""
		if strings.HasSuffix(match, "':") {
			suffix = "':"
		} else if strings.HasSuffix(match, "'") {
			suffix = "'"
		}
		path, _, _ := strings.Cut(match, "?")
		return path + "?[redacted]" + suffix
	})
	stderr = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, stderr)
	if len(stderr) > 2048 {
		stderr = stderr[len(stderr)-2048:]
		for len(stderr) > 0 && !utf8.RuneStart(stderr[0]) {
			stderr = stderr[1:]
		}
	}
	return strings.TrimSpace(stderr)
}

func fetchSourceWithRetry(ctx context.Context, commit, dir string, run func(context.Context) error, wait func(context.Context, time.Duration) error, environment []string, local bool) error {
	// Keep the final attempt outside a short outage even when failures return
	// immediately: 35s total backoff, at most 3 x 10m + 35s under the default
	// attempt limit. An attempt deadline is terminal; caller deadlines stop
	// both attempts and waits sooner.
	delays := [...]time.Duration{5 * time.Second, 30 * time.Second}
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return e.Wrap(e.CodeTimeout, err, "source Git fetch canceled")
		}
		attemptCtx, cancel := context.WithTimeout(ctx, sourceFetchAttemptTimeout)
		err := run(attemptCtx)
		attemptErr := attemptCtx.Err()
		cancel()
		if sourceFetchMultipleErrors(err) {
			message := fmt.Sprintf("source Git fetch of commit %s into %s failed after attempt %d of 3 and its cleanup failed", commit, dir, attempt)
			var exit *exec.ExitError
			stderr := ""
			if errors.As(err, &exit) {
				stderr = sourceFetchStderr(string(exit.Stderr), environment)
			}
			// Cleanup is a permanent local failure even if the fetch timed out.
			failureCode := registryread.AcquisitionCode(context.WithoutCancel(ctx), err)
			var coded *e.Error
			if errors.As(err, &coded) {
				if stderr == "" && coded.Code == failureCode {
					return err
				}
				return e.Wrap(failureCode, err, "%s: %s", message, stderr)
			}
			if stderr != "" {
				message += ": " + stderr
			}
			return e.Wrap(failureCode, err, "%s", message)
		}
		if ctx.Err() != nil {
			return e.Wrap(e.CodeTimeout, ctx.Err(), "source Git fetch canceled")
		}
		policy := ""
		if local {
			policy = ". " + sourcegit.LocalCredentialPolicy
		}
		if attemptErr == context.DeadlineExceeded {
			return e.Wrap(e.CodeTimeout, attemptErr, "source Git fetch of commit %s into %s attempt %d of 3 exceeded its time limit%s", commit, dir, attempt, policy)
		}
		if err == nil {
			return nil
		}
		if sourceGitBoundaryError(err) {
			return err
		}
		failure := fmt.Sprintf("source Git fetch of commit %s into %s failed after attempt %d of 3", commit, dir, attempt)
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			var coded *e.Error
			if errors.As(err, &coded) {
				return err // Admission and cleanup failures retain their own code.
			}
			return e.Wrap(e.CodeFetchFailed, err, "%s%s", failure, policy)
		}
		stderr := string(exit.Stderr)
		transient := sourceFetchTransient(stderr)
		if attempt > len(delays) || !transient {
			failureCode := e.CodeFetchFailed
			if transient {
				failureCode = gitread.FailureCode(ctx, err, stderr)
			}
			message := sourceFetchStderr(stderr, environment)
			if message == "" {
				return e.New(failureCode, "%s%s", failure, policy)
			}
			return e.New(failureCode, "%s: %s%s", failure, message, policy)
		}
		if err := wait(ctx, delays[attempt-1]); err != nil {
			return e.Wrap(e.CodeTimeout, err, "source Git fetch retry canceled")
		}
	}
}

func sourceFetchMultipleErrors(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		children := joined.Unwrap()
		if len(children) > 1 {
			return true
		}
		return len(children) == 1 && sourceFetchMultipleErrors(children[0])
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok && wrapped.Unwrap() != nil {
		return sourceFetchMultipleErrors(wrapped.Unwrap())
	}
	return false
}
