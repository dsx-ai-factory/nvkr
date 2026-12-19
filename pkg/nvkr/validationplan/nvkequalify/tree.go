// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkequalify

import (
	"bytes"
	"context"
	stderrors "errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

// treeTimeout bounds the fetch of one commit.
const treeTimeout = 5 * time.Minute

// gitStderrLimit bounds what is kept of Git's standard error for a failed import.
const gitStderrLimit = 2 << 10

// boundedWriter keeps the first limit bytes written to it and discards the rest.
type boundedWriter struct {
	buf     bytes.Buffer
	limit   int
	dropped bool
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	room := w.limit - w.buf.Len()
	if room > 0 {
		w.buf.Write(p[:min(room, len(p))])
	}
	if len(p) > max(room, 0) {
		w.dropped = true
	}
	return len(p), nil
}

// unterminatedURL matches a URL that runs to the end of the text.
var unterminatedURL = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://\S*$`)

// String is what was kept. When output was discarded, a URL the cut ended inside
// is dropped, because redaction needs the @ that closes its userinfo and the cut
// may have removed it.
func (w *boundedWriter) String() string {
	kept := strings.TrimSpace(w.buf.String())
	if w.dropped {
		kept = strings.TrimSpace(unterminatedURL.ReplaceAllString(kept, ""))
	}
	return kept
}

// credentialInURL matches the userinfo of a URL in text, up to the last @ of
// the word, so a password that holds a slash is removed with the rest.
var credentialInURL = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)\S*@`)

// withGitOutput adds what Git reported to a failed import, with the credentials
// of any URL in it removed, and keeps the code the import failed with. The text
// tells an unreachable host, a refused credential and a missing commit apart.
func withGitOutput(err error, output string) error {
	if output == "" {
		return err
	}
	code, message := e.CodeFetchFailed, err.Error()
	var coded *e.Error
	if stderrors.As(err, &coded) {
		code = coded.Code
		message = strings.TrimSpace(strings.TrimPrefix(message, "["+string(code)+"]"))
	}
	return e.New(code, "%s: git reported: %s", message, credentialInURL.ReplaceAllString(output, "${1}"))
}

// acquireTree imports the source at the exact commit the release's SBOMs record,
// into a private directory, and verifies its tree hash. NVKE's strategies that
// read files and git history resolve against it, so the plan's tool and package
// versions are those of the source the release was built from. The caller calls
// the returned function to delete the directory.
//
// extra are further commits of the same repository the lock strategies read
// package locks at. Each is fetched into the directory beside the checked-out
// commit and verified against its tree hash, so reading a lock at it needs no
// second directory and the checked-out files stay those of source.
//
// It uses the ordinary developer source policy: each commit is fetched alone,
// and Git is given the caller's PATH and the credential configuration that
// policy projects into the fetch alone.
func acquireTree(ctx context.Context, environment []string, source validationplan.BuiltSource, extra ...validationplan.BuiltSource) (string, func(), error) {
	if source.Repo == "" || source.Commit == "" || source.TreeHash == "" {
		return "", nil, e.New(e.CodeProvenanceMissing, "the release's SBOMs record no repository, commit and tree hash to resolve against")
	}
	for _, more := range extra {
		if more.Commit == "" || more.TreeHash == "" {
			return "", nil, e.New(e.CodeProvenanceMissing, "the release's SBOMs record no commit and tree hash for a commit the lock files are read at")
		}
	}
	parent, err := os.MkdirTemp("", "nvkr-plan-tree-")
	if err != nil {
		return "", nil, e.Wrap(e.CodeFetchFailed, err, "creating the directory for the source tree")
	}
	cleanup := func() { _ = os.RemoveAll(parent) }
	dir := filepath.Join(parent, "tree")
	// Each commit gets the whole timeout, because it is one fetch.
	fetch := func(do func(context.Context, io.Writer) error) error {
		ctx, cancel := context.WithTimeout(ctx, treeTimeout)
		defer cancel()
		var gitErr boundedWriter
		gitErr.limit = gitStderrLimit
		if err := do(ctx, &gitErr); err != nil {
			return withGitOutput(err, gitErr.String())
		}
		return nil
	}
	if err := fetch(func(ctx context.Context, stderr io.Writer) error {
		return sourcegit.ImportLocal(ctx, environment, dir, source.Repo, source.Commit, source.TreeHash, stderr)
	}); err != nil {
		cleanup()
		return "", nil, err
	}
	for _, more := range extra {
		if err := fetch(func(ctx context.Context, stderr io.Writer) error {
			return sourcegit.ImportLocalCommit(ctx, environment, dir, more.Commit, more.TreeHash, stderr)
		}); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return dir, cleanup, nil
}
