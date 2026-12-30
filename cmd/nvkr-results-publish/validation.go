// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/resultspublish"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

// validationNote ends every publish-validation error: publishing a validation
// result never changes its verdict (ADR-35 section 8).
const validationNote = "Validation verdict unaffected."

// runPublishValidation publishes the TestGrid build of one validation plan target
// from the files its executor's job wrote (ADR-35 section 8). It reads the plan
// and the result, checks them against each other, reads the report the result
// names from the reports directory, and only then opens the store. The run
// identity comes from the job's environment in both modes, so a dry run computes
// the same paths as a real publish.
func runPublishValidation(ctx context.Context, args []string, stderr io.Writer, lookup func(string) (string, bool), open storeOpener) error {
	flags := newFlags("publish-validation")
	planPath := flags.String("plan", "", "the validation plan file")
	target := flags.String("target", "", "the id of the plan's target that ran")
	resultPath := flags.String("result", "", "the ValidationResult file")
	reports := flags.String("reports", "", "the directory holding the report the result names; required only when it names one")
	dashboard := flags.String("dashboard", "", "the dashboard segment, instead of the slug of the target's id")
	localDir := flags.String("local-dir", "", "publish into this directory instead of the results bucket, as a dry run")
	if err := parse(flags, args, "plan", "target", "result"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "publish-validation canceled")
	}
	plan, err := readInput(flags, "plan", *planPath, validationplan.MaxPlanBytes)
	if err != nil {
		return err
	}
	result, err := readInput(flags, "result", *resultPath, validation.MaxResultBytes)
	if err != nil {
		return err
	}
	checked, err := resultspublish.CheckValidation(plan, *target, result)
	if err != nil {
		return err
	}
	build := checked.Build
	build.Dashboard = *dashboard
	build.Run = runIdentity(lookup)
	if checked.Report != nil {
		if *reports == "" {
			return e.New(e.CodeUsage, "publish-validation requires --reports, because the result names a report")
		}
		raw, err := readReport(*reports, checked.Report.Path)
		if err != nil {
			return err
		}
		build.Report = &resultspublish.ValidationReport{Bytes: raw, Digest: checked.Report.Digest, ByteLength: checked.Report.ByteLength}
	}
	var store resultspublish.ObjectStore
	if *localDir != "" {
		store = localStore{root: *localDir}
	} else {
		bucket, ok := lookup(bucketEnv)
		if !ok || bucket == "" {
			return e.New(e.CodeUsage, "publish-validation requires %s or --local-dir", bucketEnv)
		}
		opened, release, err := open(ctx, bucket)
		if err != nil {
			return err
		}
		defer func() { _ = release() }()
		store = opened
	}
	if err := resultspublish.PublishValidation(ctx, store, build); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "nvkr-results-publish: published the validation build of target %q\n", *target)
	return nil
}

// runIdentity reads the workflow run attempt from the job's environment. A missing
// value is left empty, and PublishValidation refuses it as missing provenance.
func runIdentity(lookup func(string) (string, bool)) resultspublish.RunIdentity {
	value := func(name string) string {
		v, _ := lookup(name)
		return v
	}
	return resultspublish.RunIdentity{Repository: value("GITHUB_REPOSITORY"), RunID: value("GITHUB_RUN_ID"),
		Attempt: value("GITHUB_RUN_ATTEMPT"), Commit: value("GITHUB_SHA")}
}

// readInput reads a plan or result file the job wrote: a regular file, not a
// link, read up to one byte past its decoder's bound so the decoder refuses an
// oversized one for its size.
func readInput(flags *flag.FlagSet, name, path string, limit int) ([]byte, error) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, e.New(e.CodeUsage, "%s --%s names no file", flags.Name(), name)
	case err != nil:
		return nil, e.Wrap(e.CodeUsage, err, "%s --%s", flags.Name(), name)
	case !info.Mode().IsRegular():
		return nil, e.New(e.CodeUsage, "%s --%s is not a regular file", flags.Name(), name)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, e.Wrap(e.CodeUsage, err, "%s --%s", flags.Name(), name)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, e.Wrap(e.CodeUsage, err, "reading %s --%s", flags.Name(), name)
	}
	return raw, nil
}

// readReport reads the report the result names under the reports directory. The
// path is relative and refused when it would leave the directory; the report
// must be a regular file and not a link, and no larger than the read-back bound,
// which is checked before it is read (ADR-35 section 3). Its digest and length are
// checked against the result when the build is projected.
func readReport(reports, path string) ([]byte, error) {
	root, err := os.OpenRoot(reports)
	if err != nil {
		return nil, e.Wrap(e.CodeUsage, err, "publish-validation --reports")
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, e.New(e.CodeVerifyFailed, "the report the result names is not in the reports directory")
	case err != nil:
		return nil, e.New(e.CodeVerifyFailed, "the report the result names cannot be reached in the reports directory")
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, e.New(e.CodeVerifyFailed, "the report the result names is a symbolic link")
	case !info.Mode().IsRegular():
		return nil, e.New(e.CodeVerifyFailed, "the report the result names is not a regular file")
	case info.Size() > resultspublish.MaxReadBytes:
		return nil, e.New(e.CodeVerifyFailed, "the report the result names is larger than %d bytes", resultspublish.MaxReadBytes)
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, e.New(e.CodeVerifyFailed, "the report the result names cannot be opened")
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, resultspublish.MaxReadBytes+1))
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "reading the report the result names")
	}
	return raw, nil
}
