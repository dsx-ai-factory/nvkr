// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"io/fs"
	"os"
	"path/filepath"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	// snapshotFileLimit, snapshotTotalLimit and snapshotMaxFiles bound a planners
	// directory, so a directory pointed at the wrong place fails before anything
	// is copied rather than after.
	snapshotFileLimit  = 4 << 20
	snapshotTotalLimit = 16 << 20
	snapshotMaxFiles   = 256
)

// Snapshot is a private copy of a planners directory. Every file a plan is built
// from is read once, before a release is acquired, so a planner reads the same
// bytes the configuration was admitted from even if the directory changes while
// the release is being fetched.
type Snapshot struct {
	dir string
}

// Dir is the directory holding the copy.
func (s *Snapshot) Dir() string { return s.dir }

// Close removes the copy.
func (s *Snapshot) Close() error {
	if s == nil || s.dir == "" {
		return nil
	}
	return os.RemoveAll(s.dir)
}

// takeSnapshot copies the regular files of dir into a new private directory. The
// directory is opened as a root, so a path that leaves it is refused. A symbolic
// link, a device, a pipe or any other file that is not regular is refused, and
// so is a directory that holds more than snapshotMaxFiles files or more than
// snapshotTotalLimit bytes. It returns no snapshot with an error.
func takeSnapshot(dir string) (snap *Snapshot, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, e.Wrap(e.CodeUsage, err, "opening the planners directory")
	}
	defer func() { _ = root.Close() }()

	tmp, err := os.MkdirTemp("", "nvkr-planners-")
	if err != nil {
		return nil, e.Wrap(e.CodeUsage, err, "creating the planners snapshot")
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tmp)
		}
	}()
	// A temporary directory can lie inside the directory being copied. The walk
	// would then enter the copy it is making, so the copy is skipped.
	skip, err := snapshotPathInside(dir, tmp)
	if err != nil {
		return nil, err
	}

	entries, total := 0, int64(0)
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return e.Wrap(e.CodeUsage, walkErr, "reading the planners directory")
		}
		if name == "." {
			return nil
		}
		if skip != "" && name == skip {
			return fs.SkipDir
		}
		target := filepath.Join(tmp, filepath.FromSlash(name))
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return e.New(e.CodeUsage, "%s in the planners directory is not a regular file", name)
		}
		// Directories count with files, so a tree of empty directories is bounded too.
		entries++
		if entries > snapshotMaxFiles {
			return e.New(e.CodeUsage, "the planners directory holds more than %d files and directories", snapshotMaxFiles)
		}
		if entry.IsDir() {
			if err := os.Mkdir(target, 0o700); err != nil {
				return e.Wrap(e.CodeUsage, err, "creating %s in the planners snapshot", name)
			}
			return nil
		}
		raw, err := readRootFile(root, filepath.FromSlash(name), snapshotFileLimit)
		if err != nil {
			return err
		}
		total += int64(len(raw))
		if total > snapshotTotalLimit {
			return e.New(e.CodeUsage, "the planners directory exceeds %d bytes", snapshotTotalLimit)
		}
		if err := os.WriteFile(target, raw, 0o600); err != nil {
			return e.Wrap(e.CodeUsage, err, "writing %s to the planners snapshot", name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Snapshot{dir: tmp}, nil
}

// snapshotPathInside returns the slash-separated path of dest relative to src when
// dest lies inside src, and an empty string when it does not.
func snapshotPathInside(src, dest string) (string, error) {
	// Each path is made absolute first and its links are resolved after. Rel
	// refuses to relate a relative path to an absolute one, and links resolved
	// before the working directory is added would leave the two paths spelled
	// through different prefixes when a parent of the working directory is a link.
	absSrc, err := resolvedAbs(src)
	if err != nil {
		return "", e.Wrap(e.CodeUsage, err, "resolving the planners directory")
	}
	absDest, err := resolvedAbs(dest)
	if err != nil {
		return "", e.Wrap(e.CodeUsage, err, "resolving the planners snapshot")
	}
	rel, err := filepath.Rel(absSrc, absDest)
	if err != nil {
		// Two absolute paths with no common root, such as different volumes, are
		// never one inside the other.
		return "", nil
	}
	if !filepath.IsLocal(rel) {
		return "", nil
	}
	return filepath.ToSlash(rel), nil
}

// resolvedAbs returns the absolute form of path with its links resolved.
func resolvedAbs(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
