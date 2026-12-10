// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const gitlinkFormat = "--format=%(objectmode)%x09%(path)"

// IndexGitlinks reads Git's documented NUL-framed mode/path projection, not its
// index format. Git owns configuration syntax and index decoding.
func IndexGitlinks(raw []byte) ([]string, error) {
	var paths []string
	for len(raw) > 0 {
		record, rest, ok := bytes.Cut(raw, []byte{0})
		mode, path, separated := strings.Cut(string(record), "\t")
		if !ok || !separated {
			return nil, e.New(e.CodeEngineCapability, "source Git returned invalid index path framing")
		}
		if mode == "160000" {
			if !submodulePath(path) {
				return nil, e.New(e.CodeEngineCapability, "source Git has an unsupported submodule path")
			}
			paths = append(paths, path)
		}
		raw = rest
	}
	slices.Sort(paths)
	if !ValidSubmodulePaths(paths) {
		return nil, e.New(e.CodeEngineCapability, "source Git has ambiguous submodule paths")
	}
	return paths, nil
}

func hasGitlinkMode(raw []byte) (bool, error) {
	found := false
	for len(raw) > 0 {
		mode, rest, ok := bytes.Cut(raw, []byte{'\n'})
		if _, err := strconv.ParseUint(string(mode), 8, 32); !ok || len(mode) != 6 || err != nil {
			return false, e.New(e.CodeEngineCapability, "source Git returned invalid mode framing")
		}
		found = found || string(mode) == "160000"
		raw = rest
	}
	return found, nil
}

func treeGitlinks(raw []byte) ([]string, error) {
	var projection bytes.Buffer
	for len(raw) > 0 {
		record, rest, ok := bytes.Cut(raw, []byte{0})
		header, path, separated := bytes.Cut(record, []byte{'\t'})
		fields := strings.Fields(string(header))
		if !ok || !separated || len(fields) != 3 || fields[0] == "160000" && fields[1] != "commit" {
			return nil, e.New(e.CodeEngineCapability, "source Git returned invalid tree path framing")
		}
		projection.WriteString(fields[0])
		projection.WriteByte('\t')
		projection.Write(path)
		projection.WriteByte(0)
		raw = rest
	}
	return IndexGitlinks(projection.Bytes())
}

func submodulePath(path string) bool {
	if !utf8.ValidString(path) || !securepath.WorkspaceRelative(path) || filepath.ToSlash(filepath.Clean(path)) != path || strings.ContainsAny(path, "\\,") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// CheckSubmodules admits inert descriptors and uninitialized gitlinks only.
// prefix and files belong to the calling Git owner, including held-directory
// selectors when present. This grants inspection, never build-input admission.
func CheckSubmodules(ctx context.Context, dir, executable string, environment, prefix []string, files ...*os.File) ([]string, error) {
	query := func(noMatch bool, args ...string) ([]byte, error) {
		description := "submodule descriptor correspondence"
		if args[0] == "ls-files" {
			description = "index modes"
		}
		return localGitQuery(ctx, executable, environment, append(slices.Clone(prefix), args...), description, maxGitPathListBytes, noMatch, files...)
	}
	worktree, before, descriptorErr := readSubmoduleDescriptor(ctx, filepath.Join(dir, ".gitmodules"))
	if ctx.Err() != nil {
		return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "source submodule inspection canceled")
	}
	head, err := query(true, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return nil, err
	}
	if os.IsNotExist(descriptorErr) {
		projections := [][]string{{"ls-files", "--cached", "--format=%(objectmode)"}}
		if len(head) != 0 {
			projections = append(projections, []string{"ls-tree", "-r", "--full-tree", "--format=%(objectmode)", "HEAD"})
		}
		for _, args := range projections {
			raw, err := query(false, args...)
			if err != nil {
				return nil, err
			}
			found, err := hasGitlinkMode(raw)
			if err != nil {
				return nil, err
			}
			if found {
				return nil, e.New(e.CodeEngineCapability, "selected source repository gitlinks are unsupported without a matching .gitmodules entry")
			}
		}
		modes, err := query(false, "ls-files", "--cached", "--format=%(objectmode)", "--", ".gitmodules")
		if err != nil {
			return nil, err
		}
		if len(modes) != 0 {
			return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules is missing from its worktree")
		}
		if len(head) != 0 {
			tracked, err := query(false, "ls-tree", "--format=%(objectmode)", "HEAD", "--", ".gitmodules")
			if err != nil {
				return nil, err
			}
			if len(tracked) != 0 {
				return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules is missing from its index and worktree")
			}
		}
		return nil, nil
	}
	if descriptorErr != nil {
		return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules is unsupported")
	}
	config, err := query(true, "config", "--local", "--no-includes", "--name-only", "--null", "--get-regexp", `^submodule\.`)
	if err != nil {
		return nil, err
	}
	if len(config) != 0 {
		return nil, e.New(e.CodeEngineCapability, "selected source repository contains unsupported Git configuration families: submodule.*")
	}
	if err := checkUninitialized(ctx, dir, nil); err != nil {
		return nil, err
	}
	raw, err := query(false, "ls-files", "--cached", gitlinkFormat, "-z")
	if err != nil {
		return nil, err
	}
	links, err := IndexGitlinks(raw)
	if err != nil {
		return nil, err
	}
	if len(head) != 0 {
		raw, err := query(false, "ls-tree", "-r", "--full-tree", "-z", "HEAD")
		if err != nil {
			return nil, err
		}
		headLinks, err := treeGitlinks(raw)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(headLinks, links) {
			return nil, e.New(e.CodeEngineCapability, "selected source repository HEAD and indexed gitlinks differ")
		}
	}

	modes, err := query(false, "ls-files", "--cached", "--format=%(objectmode)", "--", ".gitmodules")
	if err != nil {
		return nil, err
	}
	wantMode := "100644\n"
	if before.Mode().Perm()&0111 != 0 {
		wantMode = "100755\n"
	}
	if string(modes) != wantMode {
		return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules is unsupported")
	}
	for _, object := range []string{"HEAD:.gitmodules", ":.gitmodules"} {
		blob, err := query(false, "cat-file", "blob", object)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(blob, worktree) {
			return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules is unsupported because its bytes differ")
		}
	}
	if _, err := query(false, "diff", "--quiet", "--no-ext-diff", "--no-textconv", "--cached", "HEAD", "--", ".gitmodules"); err != nil {
		return nil, err
	}
	declared, err := submoduleDescriptorPaths(ctx, executable, environment, prefix, worktree, files...)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(declared, links) {
		return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules entries and indexed gitlinks differ")
	}
	for _, path := range links {
		if _, err := query(false, "diff", "--quiet", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--cached", "HEAD", "--", path); err != nil {
			return nil, err
		}
	}
	if err := checkUninitialized(ctx, dir, links); err != nil {
		return nil, err
	}
	return links, nil
}

// LocalSubmodules authenticates an assembled local checkout with the ordinary
// Git owner and returns its bounded, Git-decoded omission paths for transport.
// It grants no receipt or source identity authority.
func LocalSubmodules(ctx context.Context, environment []string, dir string) ([]string, error) {
	return LocalSubmodulesHeld(ctx, environment, dir, nil)
}

// LocalSubmodulesHeld binds inspection to directory on Linux. Other platforms
// recheck the pathname against the held directory before and after inspection.
func LocalSubmodulesHeld(ctx context.Context, environment []string, dir string, directory *os.File) (paths []string, returnErr error) {
	if directory != nil && runtime.GOOS != "linux" {
		recheck := func() error {
			held, heldErr := directory.Stat()
			current, pathErr := os.Stat(dir)
			if heldErr != nil || pathErr != nil || !os.SameFile(held, current) {
				return e.New(e.CodeEngineCapability, "source submodule directory no longer matches its held checkout")
			}
			return nil
		}
		if err := recheck(); err != nil {
			return nil, err
		}
		defer func() {
			if err := recheck(); err != nil {
				paths, returnErr = nil, err
			}
		}()
	}
	command, err := localCommand(ctx, environment, dir, directory, nil, "ls-files")
	if err != nil {
		return nil, err
	}
	// Keep the ordinary owner's repository selection, callback admission and
	// isolated environment. Remove only our fixed trailing operation so the
	// existing submodule owner can issue its complete correspondence queries.
	return CheckSubmodules(ctx, localSubmoduleDirectory(dir, directory), command.Path, command.Env, command.Args[1:len(command.Args)-1])
}

func localSubmoduleDirectory(dir string, directory *os.File) string {
	if directory != nil && runtime.GOOS == "linux" {
		// Children address the parent's held descriptor while the query runs.
		return fmt.Sprintf("/proc/%d/fd/%d/.", os.Getpid(), directory.Fd())
	}
	return dir
}

// SubmoduleDescriptorPaths lets Git parse descriptor bytes without repository
// discovery or includes. The result describes paths; it grants no source authority.
func SubmoduleDescriptorPaths(ctx context.Context, environment []string, raw []byte) ([]string, error) {
	searchPath, err := SearchPath(environment)
	if err != nil {
		return nil, err
	}
	baseline, err := Baseline(searchPath)
	if err != nil {
		return nil, err
	}
	executable, err := executable(searchPath)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "source submodule descriptor inspection canceled")
	}
	dir, err := os.MkdirTemp("", "nvkr-gitmodules-*")
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "creating submodule descriptor directory")
	}
	defer os.RemoveAll(dir)
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "resolving submodule descriptor directory")
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "resolving submodule descriptor directory")
	}
	if strings.ContainsRune(dir, os.PathListSeparator) {
		return nil, e.New(e.CodeEngineCapability, "submodule descriptor directory contains a search-path separator")
	}
	baseline = append(baseline, "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	return submoduleDescriptorPaths(ctx, executable, baseline, []string{"-C", dir}, raw)
}

func submoduleDescriptorPaths(ctx context.Context, executable string, environment, prefix []string, descriptor []byte, files ...*os.File) ([]string, error) {
	raw, err := localGitInputQuery(ctx, executable, environment,
		append(slices.Clone(prefix), "config", "--file", "-", "--no-includes", "--null", "--get-regexp", `^submodule\..*\.path$`),
		"submodule descriptor correspondence", maxGitPathListBytes, true, bytes.NewReader(descriptor), files...)
	if err != nil {
		return nil, err
	}
	var declared []string
	for len(raw) > 0 {
		record, rest, ok := bytes.Cut(raw, []byte{0})
		_, path, separated := strings.Cut(string(record), "\n")
		if !ok || !separated || !submodulePath(path) {
			return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules has an unsupported path entry")
		}
		declared = append(declared, path)
		raw = rest
	}
	slices.Sort(declared)
	if !ValidSubmodulePaths(declared) {
		return nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules has ambiguous path entries")
	}
	return declared, nil
}

// checkUninitialized never enters a nested repository or follows a path symlink.
// Missing paths and empty directories are the only admitted worktree forms.
func checkUninitialized(ctx context.Context, dir string, paths []string) error {
	root, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		return e.New(e.CodeEngineCapability, "cannot inspect source submodule worktree")
	}
	defer root.Close()
	git, _, err := securepath.OpenChild(root, ".git", true)
	if err != nil {
		return e.New(e.CodeEngineCapability, "cannot inspect source submodule metadata")
	}
	// Lstat detects even a dangling symlink without following it.
	_, modulesErr := os.Lstat(filepath.Join(dir, ".git", "modules"))
	git.Close()
	if !os.IsNotExist(modulesErr) {
		return e.New(e.CodeEngineCapability, "source .git/modules is unsupported")
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return e.Wrap(e.CodeTimeout, err, "source submodule inspection canceled")
		}
		current, owned := root, false
		for _, part := range strings.Split(path, "/") {
			next, _, openErr := securepath.OpenChild(current, part, true)
			if owned {
				current.Close()
			}
			current, owned = next, next != nil
			if os.IsNotExist(openErr) {
				break
			}
			if openErr != nil {
				return e.New(e.CodeEngineCapability, "source submodule %s is initialized or has an unsupported worktree", path)
			}
		}
		if !owned {
			continue
		}
		entries, readErr := current.ReadDir(1)
		closeErr := current.Close()
		if (readErr != nil && readErr != io.EOF) || closeErr != nil || len(entries) != 0 {
			return e.New(e.CodeEngineCapability, "source submodule %s is populated", path)
		}
	}
	return nil
}

// RefuseGitlinkMembers rejects gitlink members in a selected checkout closure.
// It does not inspect build declarations or commands.
func RefuseGitlinkMembers(submodules, inputs []string) error {
	for _, input := range inputs {
		input = filepath.ToSlash(filepath.Clean(input))
		for _, path := range submodules {
			if input == path || strings.HasPrefix(input, path+"/") {
				return e.New(e.CodeEngineCapability, "selected input needs submodule %s, which is not fetched", path)
			}
		}
	}
	return nil
}

// ValidSubmodulePaths checks a descriptive record without granting authority.
func ValidSubmodulePaths(paths []string) bool {
	for i, path := range paths {
		if !submodulePath(path) || (i > 0 && paths[i-1] >= path) {
			return false
		}
		for ancestor := filepath.ToSlash(filepath.Dir(path)); ancestor != "."; ancestor = filepath.ToSlash(filepath.Dir(ancestor)) {
			if _, found := slices.BinarySearch(paths, ancestor); found {
				return false
			}
		}
	}
	return true
}

func readSubmoduleDescriptor(ctx context.Context, path string) ([]byte, os.FileInfo, error) {
	file, before, err := securepath.OpenRegular(path)
	if err != nil {
		return nil, nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	after, statErr := file.Stat()
	closeErr := file.Close()
	if err := ctx.Err(); err != nil {
		return nil, nil, e.Wrap(e.CodeTimeout, err, "submodule descriptor read canceled")
	}
	if readErr != nil || statErr != nil || closeErr != nil || len(raw) > 64<<10 || !securepath.SameMetadata(before, after) {
		return nil, nil, e.New(e.CodeEngineCapability, "selected source repository .gitmodules is unsupported")
	}
	return raw, before, nil
}
