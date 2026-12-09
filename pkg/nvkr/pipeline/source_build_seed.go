// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// A seed owner's build receives the same objects-only carrier as its fetch
// consumers. Authenticate it using the seed owner's reconstruction boundary,
// never by treating incomplete metadata as an ordinary checkout. A successful
// admission permits hashing/copying the authenticated closure without querying
// the carrier's absent HEAD/index again; the private copy is still rehashed.
func authenticateBuildSourceSeed(ctx context.Context, build ir.Node, path string, receipt sourceReceipt) (admitted bool, returnErr error) {
	defer func() { returnErr = mapCancellation(ctx, returnErr, "source seed build admission") }()
	info, err := os.Lstat(filepath.Join(path, ".git"))
	if err != nil || !info.IsDir() {
		// Ordinary checkout and metadata-free closure admission owns these cases.
		return false, nil
	}
	directory, _, err := securepath.OpenDirectory(path)
	if err != nil {
		return false, e.Wrap(e.CodeBuildFailed, err, "holding source seed build root")
	}
	defer directory.Close()
	seedGit, _, err := securepath.OpenChild(directory, ".git", true)
	if err != nil {
		return false, e.Wrap(e.CodeBuildFailed, err, "holding source seed metadata")
	}
	defer seedGit.Close()
	names, err := sourceChildNames(seedGit)
	if err != nil {
		return false, e.Wrap(e.CodeBuildFailed, err, "reading source seed metadata")
	}
	if !slices.Contains(names, "objects") {
		return false, nil
	}
	for _, name := range names {
		if name != "objects" && name != "shallow" {
			// Any checkout metadata requires ordinary HEAD/index correspondence.
			return false, nil
		}
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return false, e.New(e.CodeEngineCapability, "source seed build admission requires native Linux")
	}
	if receipt.Schema != sourceReceiptSchema || receipt.Commit != build.SourceCommit ||
		receipt.TreeHash != build.SourceTreeHash || receipt.VendorSpecDigest != build.VendorSpecDigest ||
		receipt.SourcePreparationDigest != "" {
		return false, e.New(e.CodeBuildFailed, "source seed receipt differs from the pinned build source")
	}
	stage, err := os.MkdirTemp("", "nvkr-build-seed-")
	if err != nil {
		return false, e.Wrap(e.CodeBuildFailed, err, "creating source seed verification directory")
	}
	defer os.RemoveAll(stage)
	if err := os.Mkdir(filepath.Join(stage, ".git"), 0700); err != nil {
		return false, e.Wrap(e.CodeBuildFailed, err, "creating source seed verification metadata")
	}
	private, _, err := securepath.OpenDirectory(stage)
	if err != nil {
		return false, e.Wrap(e.CodeBuildFailed, err, "holding source seed verification directory")
	}
	defer private.Close()
	git, _, err := securepath.OpenChild(private, ".git", true)
	if err != nil {
		return false, e.Wrap(e.CodeBuildFailed, err, "holding source seed verification metadata")
	}
	defer git.Close()
	opts := RunOptions{Ctx: ctx, fetchDirectory: private, fetchGitDirectory: git}
	if err := restoreSeedGitObjects(ctx, seedGit, git, stage, build.SourceCommit, opts, e.CodeBuildFailed); err != nil {
		return false, err
	}
	for _, args := range [][]string{{"read-tree", build.SourceCommit}, {"update-ref", "--no-deref", "HEAD", build.SourceCommit}} {
		if _, err := sourceFetchGitOut(opts, stage, args...); err != nil {
			if sourceGitBoundaryError(err) {
				return false, err
			}
			return false, e.Wrap(e.CodeBuildFailed, err, "binding source seed build revision")
		}
	}
	fetch := ir.Node{Commit: build.SourceCommit, TreeHash: build.SourceTreeHash, Dest: build.SourceDest}
	if err := (Local{}).verifyTree(stage, fetch, opts); err != nil {
		if sourceGitBoundaryError(err) {
			return false, err
		}
		return false, e.Wrap(e.CodeBuildFailed, err, "authenticating source seed build revision")
	}
	metadata, err := sourceFetchDescriptorPath(3)
	if err != nil {
		return false, err
	}
	source, err := sourceFetchDescriptorPath(directory.Fd())
	if err != nil {
		return false, err
	}
	if err := verifySeedClosureWithCode(ctx, fetch, source, build.VendorSpecDigest, receipt, metadata, nil, e.CodeBuildFailed, git); err != nil {
		return false, err
	}
	return true, nil
}
