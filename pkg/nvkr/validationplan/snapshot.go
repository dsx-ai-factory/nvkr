// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	// snapshotFileLimit, snapshotTotalLimit and snapshotMaxFiles bound a planners
	// directory, so a directory pointed at the wrong place fails before anything
	// is copied rather than after.
	snapshotFileLimit  = 4 << 20
	snapshotTotalLimit = 16 << 20
	snapshotMaxFiles   = 256

	// snapshotReadBatch is how many directory entries are read at once.
	snapshotReadBatch = 64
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
	// walk copies one directory. It reads the directory in batches and refuses it
	// as soon as it holds more entries than the limit allows, so a directory with
	// a very large number of entries is never listed in full.
	var walk func(name string) error
	walk = func(name string) error {
		dirFile, err := openRootDir(root, filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer func() { _ = dirFile.Close() }()
		var listed []fs.DirEntry
		for {
			batch, readErr := dirFile.ReadDir(snapshotReadBatch)
			for _, entry := range batch {
				if skip != "" && path.Join(name, entry.Name()) == skip {
					continue
				}
				listed = append(listed, entry)
			}
			if entries+len(listed) > snapshotMaxFiles {
				return e.New(e.CodeUsage, "the planners directory holds more than %d files and directories", snapshotMaxFiles)
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return e.Wrap(e.CodeUsage, readErr, "reading the planners directory")
			}
		}
		// Every entry of this directory is counted before any child is entered, so
		// the limit holds across directories as well as within one.
		entries += len(listed)
		sort.Slice(listed, func(i, j int) bool { return listed[i].Name() < listed[j].Name() })
		for _, entry := range listed {
			child := path.Join(name, entry.Name())
			if name == "." {
				child = entry.Name()
			}
			if !entry.IsDir() && !entry.Type().IsRegular() {
				return e.New(e.CodeUsage, "%s in the planners directory is not a regular file", child)
			}
			target := filepath.Join(tmp, filepath.FromSlash(child))
			if entry.IsDir() {
				if err := os.Mkdir(target, 0o700); err != nil {
					return e.Wrap(e.CodeUsage, err, "creating %s in the planners snapshot", child)
				}
				if err := walk(child); err != nil {
					return err
				}
				continue
			}
			raw, err := readRootFile(root, filepath.FromSlash(child), snapshotFileLimit)
			if err != nil {
				return err
			}
			total += int64(len(raw))
			if total > snapshotTotalLimit {
				return e.New(e.CodeUsage, "the planners directory exceeds %d bytes", snapshotTotalLimit)
			}
			if err := os.WriteFile(target, raw, 0o600); err != nil {
				return e.Wrap(e.CodeUsage, err, "writing %s to the planners snapshot", child)
			}
		}
		return nil
	}
	if err := walk("."); err != nil {
		return nil, err
	}
	return &Snapshot{dir: tmp}, nil
}

// openRootDir opens a directory inside root. The open asks for a directory and
// does not wait, and the descriptor is checked afterwards, so a directory that
// was replaced by a pipe or a file between listing and opening is refused and
// never waited on.
func openRootDir(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|openDirectory, 0)
	if err != nil {
		return nil, e.Wrap(e.CodeUsage, err, "opening %s in the planners directory", name)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, e.Wrap(e.CodeUsage, err, "reading %s in the planners directory", name)
	}
	if !info.IsDir() {
		_ = f.Close()
		return nil, e.New(e.CodeUsage, "%s in the planners directory is not a directory", name)
	}
	return f, nil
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
