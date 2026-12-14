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
)

var sourceFetchAttemptTimeout = 10 * time.Minute
var sourceFetchWait = waitDownloadRetry

var sourceFetchURLQuery = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s?]*\?[^\s]*`)
var sourceFetchURLUserinfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\s/]*@`)
var sourceFetchAuthorization = regexp.MustCompile(`(?i)authorization\s*:[^\n\r]*`)
var sourceFetchQuotedURL = regexp.MustCompile(`(?i)'[a-z][a-z0-9+.-]*://[^'\n]*'`)
var sourceFetchHTTPStatus = regexp.MustCompile(`(?im)(?:\bthe requested url returned error:[ \t]*|\bhttp(?:/[0-9]+(?:\.[0-9]+)?)?[ \t]+)([0-9]{3})\b`)
var sourceFetchRPCCurl = regexp.MustCompile(`(?im)^(?:fatal|error):[ \t]*rpc failed;[ \t]*(?:http[ \t]+[0-9]{3}[ \t]+)?curl ([0-9]+)\b[^\r\n]*`)
var sourceFetchTransport = regexp.MustCompile(`(?im)` +
	`^(?:(?:fatal|error):[ \t]*)?(?:could not resolve host\b|connection (?:reset|timed out)\b)|` +
	`^(?:fatal|error):[ \t]*early eof\b|` +
	`^(?:fatal|error|fetch-pack|send-pack):[ \t]*unexpected disconnect\b|` +
	`^(?:fatal|error):[ \t]*unable to access (?:'[^'\n]*'|url):[ \t]*(?:operation timed out\b|empty reply from server\b|send failure\b|failed to connect\b|could not resolve host\b|connection (?:reset|timed out)\b|recv failure:[ \t]*connection reset by peer\b)`)
var sourceFetchHTTP2Reset = regexp.MustCompile(`(?i)\bhttp/2[ \t]+stream[ \t]+[0-9]+[ \t]+was not closed cleanly:[ \t]*(?:internal_error|cancel|refused_stream|enhance_your_calm)\b`)
var sourceFetchTruncationMarker = regexp.MustCompile(`(?m)^\.\.\. omitting [1-9][0-9]* bytes \.\.\.\n`)

// sourceFetchTransient recognizes only specific transport failures. Permanent
// responses take precedence even if another line mentions a transient failure.
func sourceFetchTransient(stderr string) bool {
	lines := strings.Split(strings.ToLower(stderr), "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool {
		return strings.HasPrefix(strings.TrimSpace(line), "remote:")
	})
	s := sourceFetchQuotedURL.ReplaceAllString(strings.Join(lines, "\n"), "url")
	for _, phrase := range []string{"not our ref", "couldn't find remote ref", "unsupported protocol", "authentication failed", "permission denied", "credential", "authorization failed", "certificate", "verify", "verification"} {
		if strings.Contains(s, phrase) {
			return false
		}
	}
	transientCurl := false
	for _, match := range sourceFetchRPCCurl.FindAllStringSubmatch(s, -1) {
		switch match[1] {
		case "22":
			statuses := sourceFetchHTTPStatus.FindAllStringSubmatch(match[0], -1)
			if len(statuses) == 0 {
				return false
			}
			for _, status := range statuses {
				if status[1] != "429" && status[1][0] != '5' {
					return false
				}
			}
			transientCurl = true
		case "92":
			if !sourceFetchHTTP2Reset.MatchString(match[0]) {
				return false
			}
			transientCurl = true
		case "18", "28", "52", "55", "56":
			transientCurl = true
		default:
			return false
		}
	}
	transientStatus := false
	for _, match := range sourceFetchHTTPStatus.FindAllStringSubmatch(s, -1) {
		status := match[1]
		if status[0] == '4' && status != "429" {
			return false
		}
		if status == "429" || status[0] == '5' {
			transientStatus = true
		}
	}
	if transientStatus || transientCurl {
		return true
	}
	return sourceFetchTransport.MatchString(s)
}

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
	delays := [...]time.Duration{2 * time.Second, 6 * time.Second}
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
			var coded *e.Error
			if errors.As(err, &coded) {
				if stderr == "" {
					return err
				}
				return e.Wrap(coded.Code, err, "%s: %s", message, stderr)
			}
			if stderr != "" {
				message += ": " + stderr
			}
			return e.Wrap(e.CodeFetchFailed, err, "%s", message)
		}
		if ctx.Err() != nil {
			return e.Wrap(e.CodeTimeout, ctx.Err(), "source Git fetch canceled")
		}
		policy := ""
		if local {
			policy = ". " + sourcegit.LocalCredentialPolicy
		}
		if attemptErr == context.DeadlineExceeded {
			return e.Wrap(e.CodeFetchFailed, attemptErr, "source Git fetch of commit %s into %s attempt %d of 3 exceeded its time limit%s", commit, dir, attempt, policy)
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
		if attempt > len(delays) || !sourceFetchTransient(stderr) {
			message := sourceFetchStderr(stderr, environment)
			if message == "" {
				return e.New(e.CodeFetchFailed, "%s%s", failure, policy)
			}
			return e.New(e.CodeFetchFailed, "%s: %s%s", failure, message, policy)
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
