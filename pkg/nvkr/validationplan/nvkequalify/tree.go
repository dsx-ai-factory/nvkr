// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkequalify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

// treeTimeout bounds the fetch of one commit.
const treeTimeout = 5 * time.Minute

// acquireTree imports the source at the exact commit the release's SBOMs record,
// into a private directory, and verifies its tree hash. NVKE's strategies that
// read files and git history resolve against it, so the plan's tool and package
// versions are those of the source the release was built from. The caller calls
// the returned function to delete the directory.
//
// It uses the ordinary developer source policy: one commit is fetched, and Git
// is given the caller's PATH and the credential configuration that policy
// projects into the fetch alone.
func acquireTree(ctx context.Context, environment []string, source validationplan.BuiltSource) (string, func(), error) {
	if source.Repo == "" || source.Commit == "" || source.TreeHash == "" {
		return "", nil, e.New(e.CodeProvenanceMissing, "the release's SBOMs record no repository, commit and tree hash to resolve against")
	}
	parent, err := os.MkdirTemp("", "nvkr-plan-tree-")
	if err != nil {
		return "", nil, e.Wrap(e.CodeFetchFailed, err, "creating the directory for the source tree")
	}
	cleanup := func() { _ = os.RemoveAll(parent) }
	ctx, cancel := context.WithTimeout(ctx, treeTimeout)
	defer cancel()
	dir := filepath.Join(parent, "tree")
	if err := sourcegit.ImportLocal(ctx, environment, dir, source.Repo, source.Commit, source.TreeHash, io.Discard); err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}
