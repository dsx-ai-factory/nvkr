// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// The files an invocation with an output directory writes (ADR-35 section 8).
const (
	outResultFile = "result.json"
	outReportsDir = "reports"
)

// managedDirectory is a directory NVKR reads or writes during an invocation, which
// the output directory must neither contain nor lie inside.
type managedDirectory struct {
	name, path string
}

// admitOut refuses an output directory that is not path text, that has a dangling
// link in its path, that overlaps a managed directory or that already exists,
// before any work, and returns its resolved path, which the invocation creates. A
// previous invocation's files are never overwritten or mixed with this one's.
func admitOut(out string, managed []managedDirectory) (resolved string, err error) {
	if !pathText(out) {
		return "", usage("validation requires a valid output directory")
	}
	// The name as given must not exist either, so a dangling link is not followed
	// to create the output somewhere else.
	switch _, err := os.Lstat(strings.TrimRight(out, string(filepath.Separator))); {
	case err == nil:
		return "", usage("the validation output directory must not exist")
	case !errors.Is(err, fs.ErrNotExist):
		return "", e.Wrap(e.CodeUsage, err, "checking the validation output directory")
	}
	// A dangling link in the output directory's path is refused, as mkdir -p would
	// refuse it, rather than followed to create the output at its target.
	physicalOut, err := physical(out)
	if err != nil {
		return "", e.Wrap(e.CodeUsage, err, "resolving the validation output directory")
	}
	for _, dir := range managed {
		if dir.path == "" {
			continue
		}
		physicalDir, err := physical(dir.path)
		if err != nil {
			return "", e.Wrap(e.CodeUsage, err, "resolving the validation %s", dir.name)
		}
		if overlaps(physicalOut, physicalDir) {
			return "", usage("the validation output directory and the " + dir.name + " must not contain one another")
		}
	}
	switch _, err := os.Lstat(physicalOut); {
	case err == nil:
		return "", usage("the validation output directory must not exist")
	case !errors.Is(err, fs.ErrNotExist):
		return "", e.Wrap(e.CodeUsage, err, "checking the validation output directory")
	}
	return physicalOut, nil
}

// physical returns the path the filesystem sees: absolute, with the symbolic
// links of its nearest existing ancestor resolved and the names that do not exist
// yet appended, so an alias of a directory compares equal to the directory. A '..'
// is applied after the link before it, as the filesystem applies it. A dangling
// link anywhere in the path is refused, since a directory below it could not be
// created or read through it, and following it would let the path reach the
// output directory unseen.
func physical(path string) (string, error) {
	current := path
	if !filepath.IsAbs(current) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		current = wd + string(filepath.Separator) + current
	}
	current = normalizedSeparators(current)
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		switch {
		case err == nil:
			return filepath.Join(append([]string{resolved}, missing...)...), nil
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		}
		if info, lerr := os.Lstat(current); lerr == nil && info.Mode()&fs.ModeSymlink != 0 {
			return "", errors.New("a symbolic link in the path points to a name that does not exist")
		}
		parent := parentOf(current)
		if parent == current {
			return "", err
		}
		// The filesystem refuses a '..' after a name that does not exist, and cleaning
		// it away would skip a link before it.
		if strings.Trim(current[len(parent):], string(filepath.Separator)) == ".." {
			return "", errors.New("'..' after a name that does not exist")
		}
		if name := current[len(parent):]; strings.Trim(name, string(filepath.Separator)) != "" {
			missing = append([]string{strings.Trim(name, string(filepath.Separator))}, missing...)
		}
		current = parent
	}
}

// normalizedSeparators collapses repeated separators and drops trailing ones,
// except from the root, without cleaning any other name. A repeated or trailing
// separator makes a lookup traverse the link before it, which would hide a
// dangling one, and makes a name's parent the name itself.
func normalizedSeparators(path string) string {
	sep := string(filepath.Separator)
	for strings.Contains(path, sep+sep) {
		path = strings.ReplaceAll(path, sep+sep, sep)
	}
	if trimmed := strings.TrimRight(path, sep); trimmed != "" {
		return trimmed
	}
	return path
}

// parentOf drops the last name of an absolute path without cleaning it, so a '..'
// before that name stays for the filesystem to apply after any link.
func parentOf(path string) string {
	trimmed := strings.TrimRight(path, string(filepath.Separator))
	i := strings.LastIndex(trimmed, string(filepath.Separator))
	if i <= 0 {
		return string(filepath.Separator)
	}
	return trimmed[:i]
}

// overlaps reports whether one of two physical paths is, or is inside, the other.
// Names that differ only by case count as one, since the filesystem may not tell
// them apart and the directories below the existing ancestor do not exist yet to
// compare by identity. On a case-sensitive filesystem this also refuses two
// distinct directories whose names differ only by case. The fold is
// strings.ToLower: names that a filesystem treats as one only through full Unicode
// case folding, such as final and medial sigma, or through normalization, such as
// composed and decomposed accents, are not compared as one.
func overlaps(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	inside := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return inside(a, b) || inside(b, a)
}

// distinctReports refuses a selection whose suites would write the same report
// path under the output directory. Names that differ only by case count as one,
// since the filesystem may not tell them apart.
func distinctReports(suites []PreparedSuite) error {
	seen := map[string]bool{}
	for _, suite := range suites {
		if suite.Results == nil {
			continue
		}
		interpreter := resultInterpreters[suite.Results.Interpreter]
		if interpreter.report == nil {
			continue
		}
		key := strings.ToLower(interpreter.report(*suite.Results))
		if seen[key] {
			return usage("two selected suites declare the same report name, so their reports would share a path in the output directory")
		}
		seen[key] = true
	}
	return nil
}

// createOut creates the output directory and its reports directory, private to
// the invoking user. When the reports directory cannot be created, the output
// directory this call created is removed, so a retry with the same name is not
// refused as existing.
func createOut(out, reports string) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return e.Wrap(e.CodeInternal, err, "creating the validation output directory")
	}
	if err := os.Mkdir(out, 0o700); err != nil {
		return e.Wrap(e.CodeInternal, err, "creating the validation output directory")
	}
	if err := os.Mkdir(reports, 0o700); err != nil {
		_ = os.Remove(out)
		return e.Wrap(e.CodeInternal, err, "creating the validation output directory")
	}
	return nil
}

// writeOutResult writes the canonical Result, with a final newline, beside the
// reports. It runs for a failed or errored invocation too, since that Result is
// what a reader needs.
func writeOutResult(out string, result *Result) error {
	raw, err := canonical.Marshal(result)
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "encoding the validation result")
	}
	path := filepath.Join(out, outResultFile)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "writing the validation result")
	}
	// A partial result.json is removed, so no reader takes it for a whole record.
	if _, err := file.Write(append(raw, '\n')); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return e.Wrap(e.CodeInternal, err, "writing the validation result")
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return e.Wrap(e.CodeInternal, err, "writing the validation result")
	}
	return nil
}
