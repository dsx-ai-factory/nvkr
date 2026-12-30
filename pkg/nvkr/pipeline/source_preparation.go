// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

func sourceSubmodulePins(node ir.Node) []sourcegit.SubmodulePin {
	var pins []sourcegit.SubmodulePin
	if node.SourcePreparation != nil {
		for _, child := range node.SourcePreparation.Submodules {
			pins = append(pins, sourcegit.SubmodulePin{Path: child.Path, Repository: child.Repo, Commit: child.Commit, TreeHash: child.TreeHash})
		}
	}
	return pins
}

func childSourceNode(child sourceinput.Material) (ir.Node, error) {
	preparation, err := sourceinput.Digest(child.Preparation)
	if err != nil {
		return ir.Node{}, err
	}
	identity, err := canonical.Digest(canonical.KindSourceInput, struct {
		Path        string `json:"path"`
		Commit      string `json:"commit"`
		Tree        string `json:"tree"`
		Preparation string `json:"preparation,omitempty"`
	}{child.Path, child.Commit, child.TreeHash, preparation})
	if err != nil {
		return ir.Node{}, err
	}
	vendor, err := ir.VendorSpecIdentity(nil, "")
	if err != nil {
		return ir.Node{}, err
	}
	dest := "source-" + strings.TrimPrefix(identity, "sha256:")
	return ir.Node{ID: "fetch-" + dest, Kind: ir.KindFetch, Network: ir.NetworkDefault, Repo: child.Repo,
		Commit: child.Commit, TreeHash: child.TreeHash, Dest: dest, VendorSpecDigest: vendor,
		SourcePreparation: child.Preparation, SourcePreparationDigest: preparation}, nil
}

func sourcePatchNode(node ir.Node) ir.Node {
	patches := ir.Node{Component: node.ID}
	if node.SourcePreparation != nil {
		for _, patch := range node.SourcePreparation.Patches {
			patches.Patches = append(patches.Patches, ir.PatchRef(patch))
		}
	}
	return patches
}

// Each child's Git database and receipt remain beneath the parent's excluded
// metadata directory. Only its authenticated closure is copied to the gitlink;
// no nested Git configuration is exposed to a build or traversed by parent Git.
func prepareFetchedSource(node ir.Node, dir string, opts RunOptions) (string, error) {
	if err := populatePreparedSource(node, dir, opts); err != nil {
		return "", err
	}
	return verifyPreparedSource(node, dir, opts)
}

func populatePreparedSource(node ir.Node, dir string, opts RunOptions) error {
	defer sourcePreparationTiming(opts, node.ID, "prepare")()
	if err := ir.ValidateSourcePreparation(node); err != nil {
		return err
	}
	// Export/inspect the pinned parent before acquiring any child. This also
	// catches undeclared gitlinks and descriptor/index drift on the held route.
	stage, cleanup, err := exportPreparedParent(node, dir, opts)
	if err != nil {
		return err
	}
	defer cleanup()
	childRoot := filepath.Join(opts.SourceRoot, node.Dest, ".git", "nvkr-materials")
	for _, child := range node.SourcePreparation.Submodules {
		instruction, err := childSourceNode(child)
		if err != nil {
			return err
		}
		if err := acquirePreparedChild(instruction, childRoot, opts); err != nil {
			return err
		}
		childDirectory := filepath.Join(dir, ".git", "nvkr-materials", instruction.Dest)
		if err := copyPreparedChild(opts.ctx(), childDirectory, stage, child.Path); err != nil {
			return err
		}
	}
	// Apply the same authenticated patch bytes to both the independently
	// reconstructed tree and checkout. Patches cannot alter gitlinks/descriptor:
	// the post-copy verification authenticates those against the parent pin.
	if err := applyPatches(sourcePatchNode(node), dir, opts); err != nil {
		return err
	}
	for _, child := range node.SourcePreparation.Submodules {
		instruction, err := childSourceNode(child)
		if err != nil {
			return err
		}
		if err := copyPreparedChild(opts.ctx(), filepath.Join(dir, ".git", "nvkr-materials", instruction.Dest), dir, child.Path); err != nil {
			return err
		}
	}
	return comparePreparedTrees(opts.ctx(), dir, stage)
}

func acquirePreparedChild(node ir.Node, sourceRoot string, parent RunOptions) error {
	defer sourcePreparationTiming(parent, node.ID, "acquire child")()
	child := parent
	child.SourceRoot, child.SourceSeed, child.SourceWorkspace = sourceRoot, nil, nil
	// Parent credentials are scoped to its exact repository. Hosted children use
	// a fresh public baseline; local diagnostic fetch retains its existing explicit
	// local-repository redirect policy, never a SourceGitEnvironment token.
	var err error
	child.SourceGitEnvironment, err = publicSourceGitEnvironment(parent)
	if err != nil {
		return err
	}
	child.preparedSourceChild = true
	child.fetchDirectory, child.fetchGitDirectory, child.fetchReceiptDirectory, child.fetchWorkspace = nil, nil, nil, nil
	child.fetchRepository, child.fetchInstruction = "", nil
	if parent.fetchGitDirectory != nil {
		// Anchor children to the held parent metadata, not a new lookup through
		// the workspace pathname which may have been renamed after admission.
		child.SourceRoot, child.fetchWorkspace = "nvkr-materials", parent.fetchGitDirectory
		child.fetchRepository = node.Repo
		checkout, err := holdSourceFetchWorkspaceDirectory(child.ctx(), child.fetchWorkspace, filepath.Join(child.SourceRoot, node.Dest))
		if err != nil {
			return err
		}
		defer checkout.Close()
		child.fetchDirectory = checkout
		receipt, err := sourceReceiptPath(child.SourceRoot, node.Dest)
		if err != nil {
			return err
		}
		receipts, err := holdSourceFetchWorkspaceDirectory(child.ctx(), child.fetchWorkspace, filepath.Dir(receipt))
		if err != nil {
			return err
		}
		defer receipts.Close()
		child.fetchReceiptDirectory = receipts
	}
	return (Local{}).fetch(node, child)
}

func copyPreparedChild(ctx context.Context, source, parent, relative string) error {
	if !sourceinput.SafePath(relative) {
		return e.New(e.CodeInvalidCatalog, "unsafe prepared child destination")
	}
	root, _, err := securepath.OpenDirectory(parent)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "opening prepared parent")
	}
	defer root.Close()
	child := root
	defer func() {
		if child != root {
			_ = child.Close()
		}
	}()
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		next, _, err := securepath.CreateParent(child, filepath.Join(part, ".nvkr-child"))
		if err != nil {
			return e.Wrap(e.CodeFetchFailed, err, "opening prepared child destination")
		}
		if child != root {
			_ = child.Close()
		}
		child = next
		// Git trees carry no directory mode. Match checkout's normalized 0755
		// even when this process has a restrictive mask and created the path.
		if err := next.Chmod(0o755); err != nil {
			return e.Wrap(e.CodeFetchFailed, err, "normalizing prepared child directory")
		}
	}
	names, err := child.Readdirnames(1)
	if len(names) != 0 || err != io.EOF {
		return e.New(e.CodeFetchFailed, "prepared child destination %q must be empty", relative)
	}
	sourceDirectory, _, err := securepath.OpenDirectory(source)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "opening authenticated child")
	}
	defer sourceDirectory.Close()
	entries := 0
	if err := copySourceDirectoryContext(ctx, sourceDirectory, child, "", time.Unix(0, 0).UTC(), &entries); err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "copying authenticated child %q", relative)
	}
	return nil
}

func exportPreparedParent(node ir.Node, dir string, opts RunOptions) (string, func(), error) {
	defer sourcePreparationTiming(opts, node.ID, "export and patch")()
	root, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		return "", nil, e.Wrap(e.CodeFetchFailed, err, "opening prepared source")
	}
	defer root.Close()
	stage, err := os.MkdirTemp("", "nvkr-source-prepare-")
	if err != nil {
		return "", nil, e.Wrap(e.CodeFetchFailed, err, "creating source verification staging")
	}
	cleanup := func() { _ = os.RemoveAll(stage) }
	for _, name := range []string{"index", "tree"} {
		if err := os.Mkdir(filepath.Join(stage, name), 0o755); err != nil {
			cleanup()
			return "", nil, e.Wrap(e.CodeFetchFailed, err, "creating source verification directory")
		}
	}
	index, _, err := securepath.OpenDirectory(filepath.Join(stage, "index"))
	if err != nil {
		cleanup()
		return "", nil, e.Wrap(e.CodeFetchFailed, err, "opening source verification index")
	}
	defer index.Close()
	destination, _, err := securepath.OpenDirectory(filepath.Join(stage, "tree"))
	if err != nil {
		cleanup()
		return "", nil, e.Wrap(e.CodeFetchFailed, err, "opening source verification tree")
	}
	defer destination.Close()
	baseline, err := publicSourceGitEnvironment(opts)
	if err == nil {
		err = sourcegit.ExportPinnedTree(opts.ctx(), baseline, root, index, destination, node.Commit, node.TreeHash, sourceSubmodulePins(node))
	}
	if err != nil {
		cleanup()
		return "", nil, err
	}
	tree := filepath.Join(stage, "tree")
	if err := applyPatches(sourcePatchNode(node), tree, opts); err != nil {
		cleanup()
		return "", nil, err
	}
	return tree, cleanup, nil
}

// Keep the admitted executable selector while dropping repository credentials
// and mirror rewrites before child acquisition, export or patch application.
func publicSourceGitEnvironment(opts RunOptions) ([]string, error) {
	path, err := sourcegit.SearchPath(opts.SourceGitEnvironment)
	if err != nil {
		return nil, err
	}
	return sourcegit.Baseline(path)
}

func verifyPreparedSource(node ir.Node, dir string, opts RunOptions) (string, error) {
	defer sourcePreparationTiming(opts, node.ID, "reconstruct and compare")()
	stage, cleanup, err := reconstructPreparedSource(node, dir, opts)
	if err != nil {
		return "", err
	}
	defer cleanup()
	return preparedTreeDigest(opts.ctx(), dir, stage)
}

func verifyPreparedReceipt(node ir.Node, dir string, opts RunOptions, receipt sourceReceipt) (string, error) {
	closure, err := verifyPreparedSource(node, dir, opts)
	if err != nil {
		return "", err
	}
	if closure != receipt.ClosureDigest {
		return "", e.New(e.CodeFetchFailed, "source %q closure changed during reconstruction", node.Dest)
	}
	return closure, nil
}

func reconstructPreparedSource(node ir.Node, dir string, opts RunOptions) (stage string, cleanup func(), err error) {
	if err := ir.ValidateSourcePreparation(node); err != nil {
		return "", nil, err
	}
	stage, cleanup, err = exportPreparedParent(node, dir, opts)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	if node.SourcePreparation != nil {
		for _, child := range node.SourcePreparation.Submodules {
			instruction, err := childSourceNode(child)
			if err != nil {
				return "", cleanup, err
			}
			childDirectory := filepath.Join(dir, ".git", "nvkr-materials", instruction.Dest)
			// Reconstruct the child recursively, including ordinary children with
			// no preparation. An unsigned child receipt cannot bless altered bytes.
			childStage, childCleanup, err := reconstructPreparedSource(instruction, childDirectory, opts)
			if err != nil {
				return "", cleanup, err
			}
			// Compare the restored child but copy only the private reconstruction.
			// A later edit to that child must not enter the parent's expected tree.
			_, err = preparedTreeDigest(opts.ctx(), childDirectory, childStage)
			if err == nil {
				err = copyPreparedChild(opts.ctx(), childStage, stage, child.Path)
			}
			childCleanup()
			if err != nil {
				return "", cleanup, err
			}
		}
	}
	return stage, cleanup, nil
}

func sourcePreparationTiming(opts RunOptions, source, phase string) func() {
	started := time.Now()
	opts.progress.printf("[source] %s — %s started\n", source, phase)
	return func() {
		opts.progress.printf("[source] %s — %s elapsed %s\n", source, phase, time.Since(started).Round(time.Millisecond))
	}
}

func comparePreparedTrees(ctx context.Context, actual, expected string) error {
	_, err := preparedTreeDigest(ctx, actual, expected)
	return err
}

// preparedTreeDigest returns only the digest that matched the pinned reconstruction.
func preparedTreeDigest(ctx context.Context, actual, expected string) (string, error) {
	want, err := sourceTreeDigestAdmittedContext(ctx, expected, nil)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return "", e.Wrap(e.CodeTimeout, ctx.Err(), "reconstructed source inspection canceled")
		}
		return "", e.Wrap(e.CodeFetchFailed, err, "hashing reconstructed source")
	}
	got, err := sourceTreeDigestAdmittedContext(ctx, actual, nil)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return "", e.Wrap(e.CodeTimeout, ctx.Err(), "prepared source inspection canceled")
		}
		return "", e.Wrap(e.CodeFetchFailed, err, "hashing prepared source")
	}
	if got != want {
		return "", e.New(e.CodeFetchFailed, "prepared source differs from its pinned trees and patches")
	}
	return want, nil
}

// A prepared closure includes every declared child. Its preparation identity is
// bound to the fetch and each build by Graph validation; omission records belong
// exclusively to the ordinary source lane. A receipt is still descriptive until
// the boundary owner authenticates the complete closure bytes.
func validateReceiptPreparation(receipt sourceReceipt) error {
	if receipt.SourcePreparationDigest != "" && (!canonical.IsDigest(receipt.SourcePreparationDigest) || len(receipt.IgnoredSubmodules) != 0) {
		return e.New(e.CodeFetchFailed, "prepared source receipt has invalid identity or ignored submodules")
	}
	return nil
}

type buildSourceAdmission struct {
	paths                 []string
	metadataReconstructed bool
}

func admitBuildSource(ctx context.Context, node ir.Node, root string, receipt sourceReceipt) (buildSourceAdmission, error) {
	if receipt.SourcePreparationDigest != node.SourcePreparationDigest {
		return buildSourceAdmission{}, e.New(e.CodeBuildFailed, "build source receipt differs from its bound preparation")
	}
	if err := validateReceiptPreparation(receipt); err != nil {
		return buildSourceAdmission{}, e.Wrap(e.CodeBuildFailed, err, "invalid build source preparation receipt")
	}
	if node.SourcePreparationDigest != "" {
		// Fetch/recovery authenticate pinned children by reconstruction. The
		// build receives that exact preparation identity from the complete graph,
		// then re-hashes the whole closure and its private copy against the bound
		// receipt. Never infer inclusion from .gitmodules or populated paths.
		return buildSourceAdmission{}, nil
	}
	if seed, err := authenticateBuildSourceSeed(ctx, node, root, receipt); err != nil || seed {
		return buildSourceAdmission{paths: receipt.IgnoredSubmodules, metadataReconstructed: seed}, err
	}
	paths, err := sourceBuildSubmodules(ctx, root, receipt.IgnoredSubmodules)
	return buildSourceAdmission{paths: paths}, err
}
