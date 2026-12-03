// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const maxSubmoduleDescriptor = 64 << 10

var gitObjectID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// SubmodulePin describes an independently selected source material. Commit must
// equal its parent's gitlink; Repository must equal the pinned descriptor URL.
// TreeHash remains a declaration until the child is independently fetched and
// authenticated. Nested children require inspection of their own parent tree.
type SubmodulePin struct {
	Path       string
	Repository string
	Commit     string
	TreeHash   string
}

// SubmoduleSelection authenticates only a parent's exact submodule declarations.
// It grants no child checkout, filesystem-closure or build authority. In
// particular, a child tree hash is not authenticated by its parent's gitlink.
type SubmoduleSelection struct {
	commit string
	tree   string
	pins   []SubmodulePin
}

// Parent returns the exact parent commit/tree pair checked by this inspection.
// A zero or nil selection has no parent binding.
func (selection *SubmoduleSelection) Parent() (commit, tree string) {
	if selection == nil {
		return "", ""
	}
	return selection.commit, selection.tree
}

// Materials returns independent descriptions for the next acquisition phase.
// Mutating them cannot alter the inspected selection.
func (selection *SubmoduleSelection) Materials() []SubmodulePin {
	if selection == nil {
		return nil
	}
	return slices.Clone(selection.pins)
}

// InspectPinnedSubmodules checks the complete parent gitlink/descriptor set and
// its current index/worktree correspondence without entering a child repository.
// It never fetches, updates submodules, changes source bytes or permits ordinary
// LocalCommand callers to bypass their existing submodule rejection.
func InspectPinnedSubmodules(ctx context.Context, environment []string, directory, commit, tree string, pins []SubmodulePin) (*SubmoduleSelection, error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "submodule inspection requires a context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "submodule inspection canceled")
	}
	pins = slices.Clone(pins)
	if !gitObjectID.MatchString(commit) || !gitObjectID.MatchString(tree) {
		return nil, e.New(e.CodeUnpinnedSource, "submodule inspection requires exact parent commit and tree pins")
	}
	if err := validateSubmodulePins(pins); err != nil {
		return nil, err
	}
	// Never let Git discover metadata outside the selected checkout. Holding
	// these handles establishes the initial directory identity; as with ordinary
	// local source inspection, a hostile concurrent host writer is not admitted.
	root, _, err := securepath.OpenDirectory(directory)
	if err != nil {
		return nil, e.Wrap(e.CodeFetchFailed, err, "opening submodule parent checkout")
	}
	defer root.Close()
	metadata, _, err := securepath.OpenChild(root, ".git", true)
	if err != nil {
		return nil, e.Wrap(e.CodeFetchFailed, err, "opening submodule parent Git metadata")
	}
	defer metadata.Close()
	checked := false
	check := func(executable string, baseline, prefix []string) error {
		query := func(limit int, args ...string) ([]byte, error) {
			return localGitQuery(ctx, executable, baseline, append(slices.Clone(prefix), args...), "pinned submodules", limit, false)
		}
		if err := inspectSubmoduleParent(directory, commit, tree, pins, query); err != nil {
			return err
		}
		checked = true
		return nil
	}
	// Command construction performs the existing callback/configuration
	// admission and the private check. The returned command is never executed.
	if _, err := localCommand(ctx, environment, directory, check, "rev-parse", "HEAD"); err != nil {
		return nil, err
	}
	if !checked {
		return nil, e.New(e.CodeFetchFailed, "submodule parent metadata disappeared during inspection")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "submodule inspection canceled")
	}
	return &SubmoduleSelection{commit: commit, tree: tree, pins: pins}, nil
}

func validateSubmodulePins(pins []SubmodulePin) error {
	if len(pins) == 0 || len(pins) > 256 {
		return e.New(e.CodeInvalidCatalog, "submodule inspection requires between 1 and 256 explicit materials")
	}
	for i, pin := range pins {
		if !safeSubmodulePath(pin.Path) || i > 0 && pins[i-1].Path >= pin.Path {
			return e.New(e.CodeInvalidCatalog, "submodule paths must be safe, unique and sorted")
		}
		for _, previous := range pins[:i] {
			if strings.HasPrefix(pin.Path, previous.Path+"/") {
				return e.New(e.CodeInvalidCatalog, "nested submodule declarations belong to their immediate parent")
			}
		}
		if !gitObjectID.MatchString(pin.Commit) || !gitObjectID.MatchString(pin.TreeHash) {
			return e.New(e.CodeUnpinnedSource, "submodule %q requires exact commit and tree pins", pin.Path)
		}
		u, err := url.Parse(pin.Repository)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Path == "" || u.Path == "/" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" ||
			strings.ContainsAny(pin.Repository, "\x00\r\n\t ") {
			return e.New(e.CodeEngineCapability, "submodule %q requires an explicit credential-free HTTPS repository", pin.Path)
		}
	}
	return nil
}

func safeSubmodulePath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00\r\n\t") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, ".gitmodules") {
			return false
		}
	}
	return true
}

type submoduleQuery func(limit int, args ...string) ([]byte, error)

func inspectSubmoduleParent(directory, commit, tree string, pins []SubmodulePin, query submoduleQuery) error {
	root, _, err := securepath.OpenDirectory(directory)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "opening submodule parent")
	}
	defer root.Close()
	return inspectSubmoduleParentHeld(root, commit, tree, pins, query)
}

func inspectSubmoduleParentHeld(root *os.File, commit, tree string, pins []SubmodulePin, query submoduleQuery) error {
	// HEAD identifies the selected checkout. Derive its expected tree from the
	// exact commit pin, not a second read of the mutable HEAD reference.
	for _, item := range []struct{ revision, want string }{{"HEAD", commit}, {commit + "^{tree}", tree}} {
		got, err := query(128, "rev-parse", "--verify", item.revision)
		if err != nil {
			return err
		}
		if string(got) != item.want+"\n" {
			return e.New(e.CodeUnpinnedSource, "submodule parent %s differs from its exact pin", item.revision)
		}
	}
	data, err := query(16<<20, "ls-tree", "-r", "-z", tree)
	if err != nil {
		return err
	}
	links, descriptorMode, err := submoduleTree(data)
	if err != nil {
		return err
	}
	if len(links) != len(pins) {
		return e.New(e.CodeUnpinnedSource, "submodule %q is unmatched between declared materials and parent gitlinks", unmatchedSubmodulePath(links, pins))
	}
	for _, pin := range pins {
		if links[pin.Path] != pin.Commit {
			return e.New(e.CodeUnpinnedSource, "submodule %q commit differs from its parent gitlink", pin.Path)
		}
	}
	// Byte comparison cannot be suppressed by assume-unchanged/skip-worktree.
	expected, err := query(maxSubmoduleDescriptor, "cat-file", "blob", commit+":.gitmodules")
	if err != nil {
		return err
	}
	file, before, err := securepath.OpenChild(root, ".gitmodules", false)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "opening pinned submodule descriptor")
	}
	actual, readErr := io.ReadAll(io.LimitReader(file, maxSubmoduleDescriptor+1))
	after, statErr := file.Stat()
	closeErr := file.Close()
	if readErr != nil || statErr != nil || closeErr != nil || !securepath.SameMetadata(before, after) ||
		!bytes.Equal(actual, expected) || (before.Mode().Perm()&0o111 != 0) != (descriptorMode == "100755") {
		return e.New(e.CodeFetchFailed, "submodule descriptor differs from its pinned bytes or mode")
	}
	if _, err := query(64<<10, "diff", "--quiet", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--cached", commit, "--"); err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "submodule parent index differs from its pinned tree")
	}
	data, err = query(maxSubmoduleDescriptor, "config", "--no-includes", "--blob", commit+":.gitmodules", "--null", "--list")
	if err != nil {
		return err
	}
	return matchSubmoduleDescriptor(data, pins)
}

// PinnedCommand retains ordinary local Git isolation while admitting precisely
// the independently pinned parent descriptor. It never enables recursive Git.
// The caller owns command execution and must authenticate each child separately.
func PinnedCommand(ctx context.Context, environment []string, directory, commit, tree string, pins []SubmodulePin, args ...string) (*exec.Cmd, error) {
	if !gitObjectID.MatchString(commit) || !gitObjectID.MatchString(tree) {
		return nil, e.New(e.CodeUnpinnedSource, "invalid submodule parent pins")
	}
	if err := validateSubmodulePins(pins); err != nil {
		return nil, err
	}
	pins = slices.Clone(pins)
	return localCommand(ctx, environment, directory, func(executable string, baseline, prefix []string) error {
		return inspectSubmoduleParent(directory, commit, tree, pins, func(limit int, query ...string) ([]byte, error) {
			return localGitQuery(ctx, executable, baseline, append(slices.Clone(prefix), query...), "pinned submodules", limit, false)
		})
	}, args...)
}

func submoduleTree(data []byte) (map[string]string, string, error) {
	links := make(map[string]string)
	descriptorMode := ""
	for len(data) > 0 {
		record, rest, terminated := bytes.Cut(data, []byte{0})
		header, path, separated := bytes.Cut(record, []byte{'\t'})
		fields := strings.Split(string(header), " ")
		if !terminated || !separated || len(fields) != 3 || !gitObjectID.MatchString(fields[2]) {
			return nil, "", e.New(e.CodeFetchFailed, "invalid pinned Git tree record")
		}
		name := string(path)
		if name == ".gitmodules" {
			if descriptorMode != "" || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
				return nil, "", e.New(e.CodeFetchFailed, "pinned submodule descriptor must be one regular blob")
			}
			descriptorMode = fields[0]
		}
		if fields[0] == "160000" {
			if fields[1] != "commit" || !safeSubmodulePath(name) || links[name] != "" || len(links) == 256 {
				return nil, "", e.New(e.CodeFetchFailed, "unsafe, duplicate or excessive pinned gitlinks")
			}
			links[name] = fields[2]
		}
		data = rest
	}
	if descriptorMode == "" {
		return nil, "", e.New(e.CodeFetchFailed, "pinned submodules require a tracked descriptor")
	}
	return links, descriptorMode, nil
}

func matchSubmoduleDescriptor(data []byte, pins []SubmodulePin) error {
	type declaration struct{ path, repository string }
	declarations := make(map[string]declaration)
	seen := make(map[string]bool)
	for len(data) > 0 {
		record, rest, terminated := bytes.Cut(data, []byte{0})
		key, value, separated := strings.Cut(string(record), "\n")
		prefix := strings.LastIndex(key, ".")
		if !terminated || !separated || !strings.HasPrefix(key, "submodule.") || prefix <= len("submodule.") || seen[key] {
			return e.New(e.CodeFetchFailed, "invalid or duplicate pinned submodule descriptor field")
		}
		seen[key] = true
		name := key[len("submodule."):prefix]
		entry := declarations[name]
		switch key[prefix+1:] {
		case "path":
			entry.path = value
		case "url":
			entry.repository = value
		case "branch":
			// Upstream may record a branch for its own recursive-update workflow.
			// NVKR never runs that workflow or uses this value as a selector: the
			// explicit child commit must still equal the authenticated gitlink.
			if value == "" || strings.ContainsAny(value, "\x00\r\n") {
				return e.New(e.CodeEngineCapability, "invalid descriptive submodule branch")
			}
		case "ignore":
			if !slices.Contains([]string{"all", "dirty", "untracked", "none"}, value) {
				return e.New(e.CodeEngineCapability, "unsupported pinned submodule ignore setting")
			}
		default:
			return e.New(e.CodeEngineCapability, "unsupported pinned submodule descriptor field")
		}
		declarations[name] = entry
		data = rest
	}
	byPath := make(map[string]string, len(declarations))
	for _, entry := range declarations {
		if !safeSubmodulePath(entry.path) || entry.repository == "" || byPath[entry.path] != "" {
			return e.New(e.CodeFetchFailed, "pinned submodule descriptor has missing or ambiguous paths or repositories")
		}
		byPath[entry.path] = entry.repository
	}
	if len(byPath) != len(pins) {
		return e.New(e.CodeUnpinnedSource, "submodule %q is unmatched between the pinned descriptor and declared materials", unmatchedSubmodulePath(byPath, pins))
	}
	for _, pin := range pins {
		if byPath[pin.Path] != pin.Repository {
			return e.New(e.CodeUnpinnedSource, "submodule %q repository differs from its pinned descriptor", pin.Path)
		}
	}
	return nil
}

// Both callers have already validated paths and uniqueness. A size mismatch
// guarantees a nonempty symmetric difference; report its first path in lexical
// order so map iteration cannot change the operator's diagnostic.
func unmatchedSubmodulePath(entries map[string]string, pins []SubmodulePin) string {
	declared := make(map[string]bool, len(pins))
	var unmatched []string
	for _, pin := range pins {
		declared[pin.Path] = true
		if _, found := entries[pin.Path]; !found {
			unmatched = append(unmatched, pin.Path)
		}
	}
	for path := range entries {
		if !declared[path] {
			unmatched = append(unmatched, path)
		}
	}
	slices.Sort(unmatched)
	return unmatched[0]
}
