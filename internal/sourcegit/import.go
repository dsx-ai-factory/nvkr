// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ImportLocal imports an exact commit into a fresh private directory using the
// ordinary developer source policy. It issues no authenticated source receipt.
// Only fetch receives the existing LocalCommand credential projection.
func ImportLocal(ctx context.Context, environment []string, directory, repository, commit, tree string, stderr io.Writer) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "source import requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "source import canceled")
	}
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
	}
	// LocalCommand deliberately rejects Git search-path separators in its
	// explicit directory. Prefer private scratch on the workspace filesystem,
	// using its closest ancestor without a separator when the path has colons.
	// Publish only the verified checkout by rename; an unusual mount boundary
	// between that ancestor and the workspace still fails without partial output.
	scratchRoot := filepath.Dir(directory)
	for strings.ContainsRune(scratchRoot, os.PathListSeparator) {
		scratchRoot = filepath.Dir(scratchRoot)
	}
	scratch, err := os.MkdirTemp(scratchRoot, ".nvkr-test-source-")
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "creating diagnostic source scratch")
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	checkout := filepath.Join(scratch, "checkout")
	if err := os.Mkdir(checkout, 0o700); err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "creating diagnostic source checkout")
	}
	query := func(args ...string) (string, error) {
		cmd, err := LocalCommand(ctx, environment, checkout, args...)
		if err != nil {
			return "", err // Preserve the source owner's capability/admission code.
		}
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, stderr
		if err := ownedcmd.Run(ctx, cmd); err != nil {
			if ctx.Err() != nil {
				return "", e.Wrap(e.CodeTimeout, ctx.Err(), "diagnostic source command canceled")
			}
			return "", e.Wrap(e.CodeFetchFailed, err, "importing diagnostic source")
		}
		return strings.TrimSpace(output.String()), nil
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"remote", "add", "--", "origin", repository},
		{"fetch", "--depth=1", "--no-tags", "origin", commit}, {"checkout", "--detach", commit}} {
		if _, err := query(args...); err != nil {
			return err
		}
	}
	if err := VerifyRevision(query, checkout, commit, tree); err != nil {
		return err
	}
	status, err := query("status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return err
	}
	if status != "" {
		return e.New(e.CodeFetchFailed, "imported diagnostic source is modified")
	}
	if err := os.Rename(checkout, directory); err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "moving verified diagnostic source")
	}
	return nil
}

var gitObjectID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ImportLocalCommit fetches one more exact commit of the same repository into a directory ImportLocal made, so Git
// commands in it can read that commit's files and history. The checked-out commit and the working tree stay as they
// were. It fetches from the directory's own origin with the same credential projection as the import, and checks that
// the commit and its tree are the ones named, so an origin that answers with other bytes is refused. It issues no
// authenticated source receipt.
func ImportLocalCommit(ctx context.Context, environment []string, directory, commit, tree string, stderr io.Writer) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "source import requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "source import canceled")
	}
	if !gitObjectID.MatchString(commit) || !gitObjectID.MatchString(tree) {
		return e.New(e.CodeUsage, "an additional source commit and its tree hash must each be 40 lower-case hex digits")
	}
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
	}
	query := func(args ...string) (string, error) {
		cmd, err := LocalCommand(ctx, environment, directory, args...)
		if err != nil {
			return "", err // Preserve the source owner's capability/admission code.
		}
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, stderr
		if err := ownedcmd.Run(ctx, cmd); err != nil {
			if ctx.Err() != nil {
				return "", e.Wrap(e.CodeTimeout, ctx.Err(), "diagnostic source command canceled")
			}
			return "", e.Wrap(e.CodeFetchFailed, err, "importing diagnostic source")
		}
		return strings.TrimSpace(output.String()), nil
	}
	if _, err := query("fetch", "--depth=1", "--no-tags", "origin", commit); err != nil {
		return err
	}
	for _, check := range []struct{ revision, expected, description string }{
		{commit + "^{commit}", commit, "commit"}, {commit + "^{tree}", tree, "tree-hash"},
	} {
		actual, err := query("rev-parse", "--verify", check.revision)
		if err != nil {
			return err
		}
		if actual != check.expected {
			return e.New(e.CodeFetchFailed, "%s mismatch in %s: got %s want %s", check.description, directory, actual, check.expected)
		}
	}
	return nil
}

// VerifyRevision shares exact commit/tree checks between ordinary imports and
// the pipeline's existing source-fetch owner. The query retains its caller's
// admitted transport, bounded I/O and context.
func VerifyRevision(query func(...string) (string, error), directory, commit, tree string) error {
	for _, check := range []struct{ revision, expected, description string }{
		{"HEAD", commit, "commit"}, {"HEAD^{tree}", tree, "tree-hash"},
	} {
		actual, err := query("rev-parse", check.revision)
		if err != nil {
			return err
		}
		if actual != check.expected {
			return e.New(e.CodeFetchFailed, "%s mismatch in %s: got %s want %s", check.description, directory, actual, check.expected)
		}
	}
	return nil
}
