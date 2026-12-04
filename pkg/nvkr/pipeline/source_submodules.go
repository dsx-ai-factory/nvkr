// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// sourceSubmodules uses the normal Git owner even for a descriptor-held root.
// Assembled checkouts always bind descriptors to index and HEAD gitlinks.
// Receipt paths are descriptive, never proof of omission.
func sourceSubmodules(ctx context.Context, root string, expected ...[]string) ([]string, error) {
	return sourceSubmodulesWithEnvironment(ctx, root, nil, expected...)
}

func sourceSubmodulesWithEnvironment(ctx context.Context, root string, environment []string, expected ...[]string) ([]string, error) {
	if len(expected) > 0 && !sourcegit.ValidSubmodulePaths(expected[0]) {
		return nil, e.New(e.CodeEngineCapability, "source receipt has invalid ignored submodule paths")
	}
	info, err := os.Lstat(filepath.Join(root, ".git"))
	if (err != nil && !os.IsNotExist(err)) || (err == nil && !info.IsDir()) {
		return nil, e.New(e.CodeEngineCapability, "source submodule inspection requires plain Git metadata")
	}
	if _, descriptorErr := os.Lstat(filepath.Join(root, ".gitmodules")); os.IsNotExist(descriptorErr) {
		if len(expected) > 0 && len(expected[0]) != 0 {
			return nil, e.New(e.CodeEngineCapability, "source receipt records ignored submodules without a .gitmodules descriptor")
		}
		if os.IsNotExist(err) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, e.New(e.CodeEngineCapability, "source submodule inspection requires plain Git metadata")
	}
	opts := RunOptions{Ctx: ctx}
	if environment != nil {
		searchPath, err := sourcegit.SearchPath(environment)
		if err != nil {
			return nil, err
		}
		opts.SourceGitEnvironment, err = sourcegit.Baseline(searchPath)
		if err != nil {
			return nil, err
		}
	}
	if runtime.GOOS == "linux" {
		directory, _, err := securepath.OpenDirectory(root)
		if err != nil {
			return nil, e.Wrap(e.CodeEngineCapability, err, "holding source submodule root")
		}
		defer directory.Close()
		git, _, err := securepath.OpenChild(directory, ".git", true)
		if err != nil {
			return nil, e.Wrap(e.CodeEngineCapability, err, "holding source submodule metadata")
		}
		defer git.Close()
		opts.fetchDirectory, opts.fetchGitDirectory = directory, git
	} else {
		root, err = filepath.Abs(root)
		if err != nil {
			return nil, err
		}
	}
	var paths []string
	_, err = sourceFetchGit(opts, root, &paths)
	if err != nil {
		return nil, err
	}

	if len(expected) > 0 && !slices.Equal(paths, expected[0]) {
		return nil, e.New(e.CodeEngineCapability, "source receipt ignored submodules differ from its pinned checkout")
	}
	return paths, nil
}

// Ordinary transported closures omit Git metadata. At the build boundary only,
// bind Git-parsed descriptor paths to the receipt and require absent gitlinks.
// Materialization still authenticates the complete closure against that receipt.
func sourceBuildSubmodules(ctx context.Context, root string, expected []string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		if !sourcegit.ValidSubmodulePaths(expected) {
			return nil, e.New(e.CodeEngineCapability, "source receipt has invalid ignored submodule paths")
		}
		raw, readErr := readRegularBeneathContext(ctx, root, ".gitmodules", 64<<10)
		if ctx.Err() != nil {
			return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "source submodule descriptor inspection canceled")
		}
		if errors.Is(readErr, os.ErrNotExist) && len(expected) == 0 {
			return nil, nil
		}
		if readErr == nil && len(raw) == 0 && len(expected) == 0 {
			return nil, nil
		}
		if readErr != nil {
			return nil, e.New(e.CodeEngineCapability, "source .gitmodules cannot establish recorded submodule paths %s", strings.Join(expected, ","))
		}
		if len(expected) == 0 {
			return nil, e.New(e.CodeEngineCapability, "source has a nonempty .gitmodules descriptor without Git metadata or recorded submodule paths")
		}
		paths, err := sourcegit.SubmoduleDescriptorPaths(ctx, os.Environ(), raw)
		if err != nil {
			if ctx.Err() != nil {
				return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "source submodule descriptor inspection canceled")
			}
			var coded *e.Error
			if errors.As(err, &coded) && coded.Code == e.CodeTimeout {
				return nil, err
			}
			return nil, e.Wrap(e.CodeEngineCapability, err, "source .gitmodules cannot establish recorded submodule paths %s", strings.Join(expected, ","))
		}
		if !slices.Equal(paths, expected) {
			return nil, e.New(e.CodeEngineCapability, "source .gitmodules paths %s differ from recorded submodule paths %s", strings.Join(paths, ","), strings.Join(expected, ","))
		}
		if err := checkSnapshotSubmoduleAbsence(ctx, root, paths); err != nil {
			return nil, err
		}
		return paths, nil
	}
	return sourceSubmodules(ctx, root, expected)
}

// sourceClosureSubmodules permits metadata-free private closures only at hash
// and copy boundaries. Checkout callers must first authenticate via sourceSubmodules.
func sourceClosureSubmodules(ctx context.Context, root string, verified ...[]string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		if len(verified) == 0 {
			return nil, nil
		}
		if !sourcegit.ValidSubmodulePaths(verified[0]) {
			return nil, e.New(e.CodeEngineCapability, "source snapshot has invalid ignored submodule paths")
		}
		return verified[0], nil
	}
	return sourceSubmodules(ctx, root, verified...)
}

func warnIgnoredSubmodules(output io.Writer, n ir.Node, paths []string) {
	if output != nil && len(paths) != 0 {
		_, _ = fmt.Fprintf(output, "source %s@%s has submodules %s that are not fetched; their paths are omitted from the build\n", n.SourceDest, n.SourceCommit, strings.Join(paths, ","))
	}
}

// sourceVisibleNames omits gitlink directories and ancestors containing only
// omitted directories. Absent and empty gitlink paths therefore produce identical
// snapshots. It never enumerates the contents of a gitlink.
func sourceVisibleNames(ctx context.Context, directory *os.File, prefix string, paths []string) ([]string, error) {
	names, err := sourceChildNames(directory)
	if err != nil || len(paths) == 0 {
		return names, err
	}
	visible := make([]string, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		relative := filepath.ToSlash(filepath.Join(prefix, name))
		if slices.Contains(paths, relative) {
			continue
		}
		ancestor := false
		for _, path := range paths {
			ancestor = ancestor || strings.HasPrefix(path, relative+"/")
		}
		if ancestor {
			child, _, err := securepath.OpenChild(directory, name, true)
			if err != nil {
				return nil, e.New(e.CodeEngineCapability, "source submodule ancestor has an unsupported type")
			}
			children, readErr := sourceVisibleNames(ctx, child, relative, paths)
			closeErr := child.Close()
			if readErr != nil {
				return nil, readErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if len(children) == 0 {
				continue
			}
		}
		visible = append(visible, name)
	}
	return visible, nil
}

// A metadata-free snapshot may contain no gitlink member, including an empty
// directory. Checkout emptiness is checked separately by the Git owner.
func checkSnapshotSubmoduleAbsence(ctx context.Context, root string, paths []string) error {
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "source submodule absence inspection canceled")
	}
	if len(paths) == 0 {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "source submodule absence inspection canceled")
	}
	directory, _, err := securepath.OpenDirectory(root)
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "holding source closure for submodule absence inspection")
	}
	defer directory.Close()
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return e.Wrap(e.CodeTimeout, err, "source submodule absence inspection canceled")
		}
		current, owned := directory, false
		parts := strings.Split(path, "/")
		for i, part := range parts {
			if err := ctx.Err(); err != nil {
				if owned {
					current.Close()
				}
				return e.Wrap(e.CodeTimeout, err, "source submodule absence inspection canceled")
			}
			next, _, openErr := securepath.OpenChild(current, part, true)
			if owned {
				current.Close()
			}
			current, owned = next, next != nil
			if os.IsNotExist(openErr) {
				break
			}
			if openErr != nil || i == len(parts)-1 {
				if owned {
					current.Close()
				}
				return e.New(e.CodeEngineCapability, "source closure member needs submodule %s, which is not fetched, or has an unsupported ancestor", path)
			}
		}
	}
	return nil
}
