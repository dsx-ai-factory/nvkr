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

// admitOut refuses an output directory that is not path text or that already
// exists, before any work. A previous invocation's files are never overwritten
// or mixed with this one's.
func admitOut(out, workspaceRoot string) error {
	if !pathText(out) {
		return usage("validation requires a valid output directory")
	}
	if overlaps(out, workspaceRoot) {
		return usage("the validation output directory and the workspace root must not contain one another")
	}
	switch _, err := os.Lstat(out); {
	case err == nil:
		return usage("the validation output directory must not exist")
	case !errors.Is(err, fs.ErrNotExist):
		return e.Wrap(e.CodeUsage, err, "checking the validation output directory")
	}
	return nil
}

// overlaps reports whether one directory is, or is inside, the other, by their
// absolute cleaned paths. A path that cannot be made absolute overlaps nothing
// here, and the creation that follows reports it.
func overlaps(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	inside := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return inside(absA, absB) || inside(absB, absA)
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
// the invoking user.
func createOut(out, reports string) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return e.Wrap(e.CodeInternal, err, "creating the validation output directory")
	}
	for _, dir := range []string{out, reports} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return e.Wrap(e.CodeInternal, err, "creating the validation output directory")
		}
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
	file, err := os.OpenFile(filepath.Join(out, outResultFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "writing the validation result")
	}
	if _, err := file.Write(append(raw, '\n')); err != nil {
		_ = file.Close()
		return e.Wrap(e.CodeInternal, err, "writing the validation result")
	}
	if err := file.Close(); err != nil {
		return e.Wrap(e.CodeInternal, err, "writing the validation result")
	}
	return nil
}
