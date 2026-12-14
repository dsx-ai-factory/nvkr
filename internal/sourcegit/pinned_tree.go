// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

// ExportPinnedTree authenticates one Git tree and exports its tracked bytes to
// an empty caller-owned staging directory. Gitlinks are directories only; this
// function never enters or acquires a child repository. Symlinks remain exact
// link text; the caller authenticates the resulting complete source closure.
// scratch and destination are held private directories, distinct from root.
func ExportPinnedTree(ctx context.Context, environment []string, root, scratch, destination *os.File, commit, tree string, pins []SubmodulePin) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "pinned tree export requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "pinned tree export canceled")
	}
	if !sourceinput.ExactObjectID(commit) || !sourceinput.ExactObjectID(tree) {
		return e.New(e.CodeUnpinnedSource, "pinned tree export requires exact commit/tree pins")
	}
	if len(pins) > 0 {
		if err := validateSubmodulePins(pins); err != nil {
			return err
		}
	}
	if root == nil || scratch == nil || destination == nil {
		return e.New(e.CodeUsage, "pinned tree export requires held directories")
	}
	metadata, _, err := securepath.OpenChild(root, ".git", true)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "opening pinned tree metadata")
	}
	defer metadata.Close()
	if err := rejectExportMetadata(metadata); err != nil {
		return err
	}
	configuration, _, err := securepath.OpenChild(metadata, "config", false)
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "opening pinned tree Git configuration")
	}
	if err := configuration.Close(); err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "closing pinned tree Git configuration")
	}
	var identities []os.FileInfo
	for _, directory := range []*os.File{root, scratch, destination} {
		info, err := directory.Stat()
		if err != nil || !info.IsDir() {
			return e.Wrap(e.CodeFetchFailed, err, "pinned tree export requires directories")
		}
		for _, previous := range identities {
			if os.SameFile(info, previous) {
				return e.New(e.CodeFetchFailed, "pinned tree export requires distinct private directories")
			}
		}
		identities = append(identities, info)
	}
	path, err := SearchPath(environment)
	if err != nil {
		return err
	}
	baseline, err := Baseline(path)
	if err != nil {
		return err
	}
	git, err := executable(path)
	if err != nil {
		return err
	}
	localPaths := []string{root.Name(), filepath.Join(root.Name(), ".git"), scratch.Name(), destination.Name()}
	if runtime.GOOS != "linux" {
		for i := range localPaths {
			localPaths[i], err = filepath.Abs(localPaths[i])
			if err != nil {
				return e.Wrap(e.CodeFetchFailed, err, "resolving local pinned tree directory")
			}
		}
	}
	fdPath := func(fd int) string {
		if runtime.GOOS == "linux" {
			return fmt.Sprintf("/proc/self/fd/%d/.", fd)
		}
		// macOS diagnostic execution follows the existing local source contract:
		// the caller owns these private paths; hostile concurrent host writers
		// are unsupported. Darwin's /dev/fd cannot traverse directory handles.
		return localPaths[fd-3] + "/."
	}
	files := []*os.File{root, metadata, scratch, destination}
	prefix := []string{"--no-replace-objects", "--literal-pathspecs", "--no-pager", "--git-dir=" + fdPath(4), "--work-tree=" + fdPath(3),
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.autocrlf=false", "-c", "core.eol=lf",
		"-c", "core.symlinks=true", "-c", "core.filemode=true", "-c", "core.sparseCheckout=false", "-c", "index.sparse=false",
		"-c", "core.attributesFile=/dev/null", "-c", "diff.ignoreSubmodules=all", "-c", "submodule.recurse=false"}
	query := func(environment []string, limit int, allowNoMatch bool, args ...string) ([]byte, error) {
		timeout := 30 * time.Second
		if args[0] == "fsck" || args[0] == "checkout-index" {
			// Whole-tree work shares the inspection boundary's five-minute ceiling;
			// the caller's earlier deadline still wins. Metadata queries stay short.
			timeout = 5 * time.Minute
		}
		call, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// Normalize only this child's mask, as the ordinary patch path does.
		// Reconstruction must not depend on the inspecting process's umask.
		arguments := append([]string{"-c", `umask 022 || exit 125; exec "$@"`, "nvkr-source-export", git}, prefix...)
		cmd := exec.CommandContext(call, "/bin/sh", append(arguments, args...)...)
		cmd.Env, cmd.ExtraFiles = environment, files
		stdout, stderr := localQueryBuffer{limit: limit}, localQueryBuffer{limit: 64 << 10}
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if args[0] == "fsck" {
			// Diagnostics are never returned. Drain them without buffering so a
			// warning-heavy valid tree can finish within the command deadline.
			cmd.Stderr = io.Discard
		}
		err := ownedcmd.Run(call, cmd)
		if call.Err() != nil {
			return nil, e.Wrap(e.CodeTimeout, call.Err(), "pinned tree export canceled")
		}
		if stdout.exceeded {
			return nil, e.New(e.CodeFetchFailed, "%s", stdout.exceededMessage("pinned tree Git "+args[0]))
		}
		var exit *exec.ExitError
		if allowNoMatch && errors.As(err, &exit) && exit.ExitCode() == 1 && stdout.Len() == 0 && stderr.Len() == 0 {
			return nil, nil
		}
		// fsck distinguishes malformed object errors from warning-only findings
		// by exit status. Warnings do not invalidate authenticated object bytes.
		if err != nil || stderr.Len() != 0 {
			return nil, e.Wrap(e.CodeFetchFailed, err, "pinned tree Git %s failed", args[0])
		}
		return stdout.Bytes(), nil
	}
	config, err := query(baseline, 64<<10, true, "config", "--local", "--no-includes", "--name-only", "--null", "--get-regexp", UnsupportedConfiguration+`|^fsck\.`)
	if err != nil {
		return err
	}
	if len(config) != 0 {
		return e.New(e.CodeEngineCapability, "pinned tree contains unsupported Git configuration")
	}
	read := func(limit int, args ...string) ([]byte, error) { return query(baseline, limit, false, args...) }
	// Restored object databases are descriptions, not proof. Git checkout does
	// not re-hash objects; fsck must authenticate every object before export.
	if _, err := read(64<<10, "fsck", "--full", "--no-reflogs", "--no-dangling", commit); err != nil {
		return err
	}
	if len(pins) > 0 {
		if runtime.GOOS == "linux" {
			if err := inspectSubmoduleParentHeld(root, commit, tree, pins, read); err != nil {
				return err
			}
		} else {
			if err := InspectPinnedSubmodules(ctx, baseline, localPaths[0], commit, tree, pins); err != nil {
				return err
			}
		}
	} else {
		for _, pin := range []struct{ revision, want string }{{"HEAD", commit}, {commit + "^{tree}", tree}} {
			value, err := read(128, "rev-parse", "--verify", pin.revision)
			if err != nil {
				return err
			}
			if string(value) != pin.want+"\n" {
				return e.New(e.CodeUnpinnedSource, "exported source differs from its exact Git pin")
			}
		}
		data, err := read(maxGitPathListBytes, "ls-tree", "-r", "-z", tree)
		if err != nil {
			return err
		}
		for _, record := range bytes.Split(data, []byte{0}) {
			if bytes.HasPrefix(record, []byte("160000 ")) {
				return e.New(e.CodeUnpinnedSource, "undeclared child gitlink in pinned tree")
			}
			_, name, hasPath := bytes.Cut(record, []byte{'\t'})
			if hasPath && bytes.Equal(name, []byte(".gitmodules")) {
				descriptor, err := read(maxSubmoduleDescriptor, "cat-file", "blob", commit+":.gitmodules")
				if err != nil {
					return err
				}
				if len(descriptor) != 0 {
					return e.New(e.CodeUnpinnedSource, "undeclared submodules in pinned descriptor")
				}
			}
		}
	}
	// The alternate index is private and initially absent. Never modify or trust
	// flags in the restored source's index to choose the bytes exported here.
	if _, err := scratch.Readdirnames(1); err != io.EOF {
		return e.New(e.CodeFetchFailed, "source export scratch must be empty")
	}
	if _, err := destination.Readdirnames(1); err != io.EOF {
		return e.New(e.CodeFetchFailed, "source export destination must be empty")
	}
	// Read attributes from the pinned private index, never the live worktree.
	// The scratch worktree contains only this export's index, not source files.
	prefix = append(prefix, "--work-tree="+fdPath(5))
	exportEnv := append(slices.Clone(baseline), "GIT_INDEX_FILE="+fdPath(5)+"/index")
	if _, err := query(exportEnv, 64<<10, false, "read-tree", commit); err != nil {
		return err
	}
	_, err = query(exportEnv, 64<<10, false, "checkout-index", "--all", "--prefix="+strings.TrimSuffix(fdPath(6), "."))
	return err
}

// These untracked metadata files can change checkout bytes or redirect object
// reads without changing the selected commit. A fresh independent fetch needs
// none of them, and restore must never treat them as authenticated source input.
func rejectExportMetadata(metadata *os.File) error {
	for _, relative := range []string{"commondir", "info/attributes", "info/grafts", "objects/info/alternates", "objects/info/http-alternates"} {
		current, owned := metadata, false
		parts := strings.Split(relative, "/")
		for i, part := range parts {
			next, _, err := securepath.OpenChild(current, part, i < len(parts)-1)
			if owned {
				_ = current.Close()
			}
			if os.IsNotExist(err) {
				break
			}
			if err != nil {
				return e.Wrap(e.CodeEngineCapability, err, "unsafe pinned tree metadata %q", relative)
			}
			if i == len(parts)-1 {
				_ = next.Close()
				return e.New(e.CodeEngineCapability, "unsupported pinned tree metadata %q", relative)
			}
			current, owned = next, true
		}
	}
	return nil
}
