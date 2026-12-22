// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"golang.org/x/sys/unix"
)

type localSourceSeeds struct {
	mu      sync.Mutex
	root    string
	entries map[SourceSeedKey]*localSourceSeed
}

type localSourceSeed struct {
	ready       chan struct{}
	root        string
	instruction ir.Node
	err         error
	parent      *os.Root
	directory   *os.Root
	name        string
}

// prepare single-flights acquisition, including failures. A failed or tampered
// seed is never replaced by another network fetch. Each consumer independently
// authenticates the pristine closure before its ordinary vendor operation.
func (seeds *localSourceSeeds) prepare(n ir.Node, opts RunOptions) error {
	key := SourceSeedKeyFor(n)
	seeds.mu.Lock()
	seed, exists := seeds.entries[key]
	if !exists {
		seed = &localSourceSeed{ready: make(chan struct{})}
		seeds.entries[key] = seed
	}
	seeds.mu.Unlock()
	if !exists {
		seed.err = seeds.acquire(seed, n, opts)
		close(seed.ready)
	} else {
		select {
		case <-opts.ctx().Done():
			return e.Wrap(e.CodeTimeout, opts.ctx().Err(), "waiting for local source seed")
		case <-seed.ready:
		}
	}
	if seed.err != nil {
		return seed.err
	}
	return seed.restore(n, opts)
}

func (seeds *localSourceSeeds) acquire(seed *localSourceSeed, n ir.Node, opts RunOptions) error {
	// Walk every Run-relative parent without following symlinks. The Run creates
	// its workspace first; no seed can escape through an authored source path.
	parent, _, err := securepath.CreateParentBeneath(".", filepath.Join(seeds.root, ".source-seed"))
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "holding local source seed state")
	}
	defer parent.Close()
	seed.parent, err = os.OpenRoot(seeds.root)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "holding local seed cleanup root")
	}
	heldInfo, err := parent.Stat()
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "checking local seed state")
	}
	currentInfo, err := seed.parent.Stat(".")
	if err != nil || !os.SameFile(heldInfo, currentInfo) {
		return e.New(e.CodeVerifyFailed, "local seed state directory changed")
	}
	seed.name = ".source-seed-" + rand.Text()
	if err := seed.parent.Mkdir(seed.name, 0700); err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "creating private local source seed")
	}
	seed.root = filepath.Join(seeds.root, seed.name)
	seed.directory, err = seed.parent.OpenRoot(seed.name)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "holding private local source seed")
	}
	seed.instruction = n
	seed.instruction.ID, seed.instruction.Dest = "fetch-seed", "source"
	seed.instruction.VendorCmd, seed.instruction.VendorImage = nil, ""
	seed.instruction.VendorSpecDigest, seed.instruction.ProducedToolchain = "", nil
	child := opts
	child.SourceRoot = filepath.Join(seed.root, "src")
	// Keep the acquiring consumer's credential and workspace admission. In
	// particular a Run-built vendor's held source route must not gain the
	// ordinary developer route's ambient credential projection.
	child.localSeeds, child.SourceSeed = nil, nil
	child.fetchWorkspace, child.fetchDirectory, child.fetchGitDirectory, child.fetchReceiptDirectory = nil, nil, nil, nil
	return (Local{}).fetch(seed.instruction, child)
}

func (seed *localSourceSeed) restore(n ir.Node, opts RunOptions) (returnErr error) {
	if SourceSeedKeyFor(seed.instruction) != SourceSeedKeyFor(n) {
		return e.New(e.CodeVerifyFailed, "local seed does not match the consumer's repository, commit and tree")
	}
	// The local route retains the ordinary developer Git credential policy and
	// Darwin support. Object copying and authentication are exactly the hosted
	// seed owner's operations; only Git's directory addressing differs.
	defer func() {
		var coded *e.Error
		if errors.As(returnErr, &coded) && coded.Code == e.CodeFetchFailed {
			returnErr = e.Wrap(e.CodeVerifyFailed, returnErr, "restoring local source seed")
		}
	}()
	root, _, err := securepath.OpenDirectory(".")
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "opening local source workspace")
	}
	defer root.Close()
	private, err := openSourceSeedDirectory(opts.ctx(), root, seed.root, e.CodeVerifyFailed)
	if err != nil {
		return err
	}
	privateInfo, err := private.Stat()
	_ = private.Close()
	if err != nil || privateInfo.Mode().Perm()&0077 != 0 {
		return e.New(e.CodeVerifyFailed, "local source seed state is not private")
	}
	seedRoot := filepath.Join(seed.root, "src")
	source, err := openSourceSeedDirectory(opts.ctx(), root, filepath.Join(seedRoot, seed.instruction.Dest), e.CodeVerifyFailed)
	if err != nil {
		return err
	}
	defer source.Close()
	git, _, err := securepath.OpenChild(source, ".git", true)
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "opening local seed Git metadata")
	}
	defer git.Close()
	receiptPath, err := sourceReceiptPath(seedRoot, seed.instruction.Dest)
	if err != nil {
		return err
	}
	receipt, exists, err := readSourceReceiptContext(opts.ctx(), receiptPath)
	if err != nil {
		return err
	}
	if !exists {
		return e.New(e.CodeVerifyFailed, "local seed has no source receipt")
	}
	stageName := ".consumer-" + rand.Text()
	if err := seed.directory.Mkdir(stageName, 0700); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "creating private seed authentication directory")
	}
	defer func() {
		if err := seed.directory.RemoveAll(stageName); err != nil {
			returnErr = errors.Join(returnErr, e.Wrap(e.CodeVerifyFailed, err, "cleaning local source staging"))
		}
	}()
	stage, err := filepath.Abs(filepath.Join(seed.root, stageName))
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "resolving local seed authentication directory")
	}
	// Ordinary Local Git admission requires a complete repository before it
	// queries local configuration. Initialize with no templates, then let the
	// shared restorer exclusively populate its fresh object store.
	if _, err := gitOut(opts.ctx(), stage, "init", "-q", "--template="); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "initializing local seed consumer")
	}
	stageRoot, err := os.OpenRoot(stage)
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "holding local seed consumer")
	}
	defer func() { _ = stageRoot.Close() }()
	if err := stageRoot.RemoveAll(".git/objects"); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "preparing fresh local Git object store")
	}
	metadata, _, err := securepath.CreateParentBeneath(stage, ".git/.held")
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "creating fresh seed Git metadata")
	}
	defer metadata.Close()
	child := RunOptions{Ctx: opts.ctx(), SourceGitEnvironment: opts.SourceGitEnvironment, fetchGitDirectory: metadata}
	sourcePath, err := filepath.Abs(filepath.Join(seedRoot, seed.instruction.Dest))
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "resolving local source seed")
	}
	vendor, err := fetchVendorSpecDigest(seed.instruction)
	if err != nil {
		return err
	}
	if err := authenticateSourceSeed(opts.ctx(), git, sourcePath, seed.instruction, vendor, receipt, stage, child, e.CodeVerifyFailed); err != nil {
		return err
	}
	if _, err := sourceFetchGitOut(child, stage, "checkout", "--force", "--detach", n.Commit); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "reconstructing local source consumer")
	}
	if err := (Local{}).verifyTree(stage, n, child); err != nil {
		return err
	}
	destination, err := pathWithin(opts.SourceRoot, n.Dest)
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "resolving local source consumer")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "resolving local source workspace")
	}
	relative, err := filepath.Rel(cwd, destination)
	if err != nil || !securepath.WorkspaceRelative(relative) {
		return e.New(e.CodeEngineCapability, "local source consumer must remain beneath the Run workspace")
	}
	parent, base, err := securepath.CreateParent(root, relative)
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "holding local source consumer parent")
	}
	defer parent.Close()
	// Reusable prior-attempt closures still pass their normal receipt checks.
	// A changed revision must fail here rather than entering fetch's miss path.
	if existing, _, err := securepath.OpenChild(parent, base, true); err == nil {
		_ = existing.Close()
		return (Local{}).verifyTree(destination, n, child)
	} else if !os.IsNotExist(err) {
		return e.Wrap(e.CodeVerifyFailed, err, "inspecting local source consumer")
	}
	stageParent, _, err := securepath.OpenDirectory(filepath.Dir(stage))
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "holding local seed staging parent")
	}
	defer stageParent.Close()
	if err := unix.Renameat(int(stageParent.Fd()), filepath.Base(stage), int(parent.Fd()), base); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "installing verified local source consumer")
	}
	return nil
}

// NodeSession calls close only after canceling and joining all consumers.
func (seeds *localSourceSeeds) close() (returnErr error) {
	for _, seed := range seeds.entries {
		if seed.directory != nil {
			returnErr = errors.Join(returnErr, seed.directory.Close())
		}
		if seed.parent != nil {
			if seed.name != "" {
				returnErr = errors.Join(returnErr, seed.parent.RemoveAll(seed.name))
			}
			returnErr = errors.Join(returnErr, seed.parent.Close())
		}
	}
	if returnErr != nil {
		return e.Wrap(e.CodeVerifyFailed, returnErr, "cleaning local Run source seeds")
	}
	return nil
}
