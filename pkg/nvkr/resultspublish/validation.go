// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
)

// Verdict is a validation's overall status as the board shows it. The three
// values stay apart in the build's metadata, and only a passed validation passes.
type Verdict string

// Verdicts.
const (
	VerdictPassed         Verdict = "passed"
	VerdictFailed         Verdict = "failed"
	VerdictExecutionError Verdict = "execution-error"
)

const (
	// keyRelease is not one of the keys TestGrid's nvkr configuration reads. It is
	// written so the board can show the release once that configuration lists it.
	keyRelease = "release"
	// laneNone is the lane of a validation result: a description with no authority.
	laneNone = "none"
	// maxReleaseBytes bounds a release reference, which becomes one header value.
	maxReleaseBytes = 512
)

var (
	// The run patterns copy qualificationoutcome, which names the same GitHub values.
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	numberPattern     = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	commitPattern     = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// RunIdentity names the workflow run attempt that ran a validation. The caller
// reads it from the job's environment, so a retry computes the same build name.
type RunIdentity struct {
	Repository string
	RunID      string
	Attempt    string
	Commit     string
}

// ValidationReport is the JUnit report a suite's result names: the report's bytes,
// and the digest and length the result recorded for them. The publisher checks
// the bytes against both, so the caller's reading of the file is not trusted.
type ValidationReport struct {
	Bytes []byte
	// Digest is sha256:<64 lowercase hex> of the report's exact bytes.
	Digest     string
	ByteLength int64
}

// ValidationBuild is one suite's checked validation result as one TestGrid build.
// It carries no credential of its own, but a report it holds is published as
// written, and the publisher does not detect secrets in it. A build without a
// report publishes started.json and finished.json only, and one with a report
// publishes it between them.
type ValidationBuild struct {
	// Dashboard names the TestGrid dashboard. Empty means the slug of TargetID.
	Dashboard string
	// TargetID is the validation plan target that ran. Its slug is the default
	// dashboard, and its SHA-256 ends the build name.
	TargetID string
	// Suite is the suite's id. Its slug is the tab.
	Suite string
	// Release is the plan's release reference.
	Release string
	Verdict Verdict
	// Started and Finished come from the result, never from a clock.
	Started, Finished time.Time
	Run               RunIdentity
	// Report is the report the result names, or nil when it names none. The
	// headers do not record whether a build has a report, so a caller passes the
	// report its result names on every call, a retry included: a retry without it
	// completes the build with the report an earlier call wrote, or without one
	// when none was written.
	Report *ValidationReport
}

// Slug turns an id that holds slashes or capitals into one path segment
// candidate: ASCII letters are lowercased, a literal '-' is kept, each run of
// other characters outside digits, '.' and '_' becomes one '-', and a leading or
// trailing '-' is removed, so "a/-/b" is "a---b" and "suite--gpu" is unchanged.
// The result can still be empty or not alphanumeric at both ends, which
// PublishValidation refuses.
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
			fallthrough
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			b.WriteByte(c)
			dash = false
		default: // everything else, including each byte of a multibyte character
			if !dash {
				b.WriteByte('-')
			}
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// PublishValidation writes one validation build under
// groups/nvkr/<dashboard>/<tab>/<build>/, started.json first and finished.json
// last, so a build is complete only when finished.json exists. Writes are
// create-only, and an existing object must equal what the build projects, so a
// second or resumed pass writes only what is missing. Every check runs and every
// object is projected before the first write.
func PublishValidation(ctx context.Context, store ObjectStore, build ValidationBuild) error {
	if ctx == nil || store == nil {
		return e.New(e.CodeUsage, "publishing requires context and a store")
	}
	objects, err := projectValidation(ctx, build)
	if err != nil {
		return err
	}
	for _, item := range objects {
		if err := put(ctx, store, item); err != nil {
			return err
		}
	}
	return nil
}

// CheckValidationBuild makes every check PublishValidation makes before its first
// write, with no store: the build's own fields, the dashboard and tab, the run
// identity and, for a report, its digest, length, reading and rewrite. A caller
// that opens a store only for a build that can be published calls it first, so a
// refusal keeps its own code whatever opening the store would return.
func CheckValidationBuild(ctx context.Context, build ValidationBuild) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "checking a validation build requires context")
	}
	_, err := projectValidation(ctx, build)
	return err
}

func projectValidation(ctx context.Context, b ValidationBuild) ([]object, error) {
	if err := checkValidation(b); err != nil {
		return nil, err
	}
	dashboard := b.Dashboard
	if dashboard == "" {
		dashboard = Slug(b.TargetID)
	}
	tab := Slug(b.Suite)
	if !segmentPattern.MatchString(dashboard) || !segmentPattern.MatchString(tab) {
		return nil, e.New(e.CodeUsage, "the dashboard and tab must be lowercase path segments")
	}
	build := path.Join("groups", "nvkr", dashboard, tab, validationBuildName(b)) + "/"
	metadata := validationMetadata(b)
	started, err := canonical.Marshal(startedDocument{Timestamp: b.Started.Unix(), Metadata: metadata})
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "encoding started.json")
	}
	result := "FAILURE"
	if b.Verdict == VerdictPassed {
		result = "SUCCESS"
	}
	finished, err := canonical.Marshal(finishedDocument{Timestamp: b.Finished.Unix(), Passed: b.Verdict == VerdictPassed, Result: result, Metadata: metadata})
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "encoding finished.json")
	}
	objects := []object{{build + "started.json", started}}
	if b.Report != nil {
		report, err := projectReport(ctx, b.Verdict, *b.Report)
		if err != nil {
			return nil, err
		}
		objects = append(objects, object{build + "artifacts/junit.xml", report})
	}
	objects = append(objects, object{build + "finished.json", finished})
	for _, item := range objects {
		if len(item.data) > MaxReadBytes {
			return nil, e.New(e.CodeVerifyFailed, "%s would exceed %d bytes", item.path, MaxReadBytes)
		}
	}
	return objects, nil
}

// rewriteReport is the rewrite projectReport applies. A test replaces it to show
// that a rewrite which changes the reading is refused.
var rewriteReport = rewriteJUnitReport

// projectReport checks a report against the digest and length its result
// recorded, reads it with the junit-xml/v1 rules a suite's verdict follows, and
// returns its rewrite for TestGrid (ADR-35 sections 3, 4 and 6). It refuses a
// report or a rewrite over the read-back bound, a report that is not well-formed
// JUnit XML, and a passed verdict over a report those rules would fail. Its
// messages name no value from the report.
func projectReport(ctx context.Context, verdict Verdict, r ValidationReport) ([]byte, error) {
	if len(r.Bytes) > MaxReadBytes {
		return nil, e.New(e.CodeVerifyFailed, "the validation report is larger than %d bytes", MaxReadBytes)
	}
	if int64(len(r.Bytes)) != r.ByteLength {
		return nil, e.New(e.CodeVerifyFailed, "the validation report's length differs from the length its result recorded")
	}
	sum := sha256.Sum256(r.Bytes)
	if r.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return nil, e.New(e.CodeVerifyFailed, "the validation report's digest differs from the digest its result recorded")
	}
	read, err := validation.ReadJUnitReport(ctx, bytes.NewReader(r.Bytes))
	switch {
	case err != nil:
		return nil, err
	case read.Malformed:
		return nil, e.New(e.CodeVerifyFailed, "the validation report is not well-formed JUnit XML")
	case verdict == VerdictPassed && read.Failure != "":
		return nil, e.New(e.CodeVerifyFailed, "a passed validation's report fails the junit-xml/v1 rules")
	}
	rewritten, err := rewriteReport(r.Bytes)
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "rewriting the validation report")
	}
	// The rewrite must not change how the rules judge the report, so the uploaded
	// bytes are read again before they are written.
	reread, err := validation.ReadJUnitReport(ctx, bytes.NewReader(rewritten))
	switch {
	case err != nil:
		return nil, err
	case reread != read:
		return nil, e.New(e.CodeVerifyFailed, "the rewritten validation report reads differently from the report")
	}
	if len(rewritten) > MaxReadBytes {
		return nil, e.New(e.CodeVerifyFailed, "the rewritten validation report is larger than %d bytes", MaxReadBytes)
	}
	return rewritten, nil
}

// validationBuildName starts with the finish time in zero-padded nanoseconds,
// because TestGrid reads builds in lexical order and skips names below one it has
// already read. The run attempt and the target's SHA-256 in lowercase hex follow,
// so a retry of the same target computes the same name, and two targets that
// share a tab and finish together do not.
func validationBuildName(b ValidationBuild) string {
	sum := sha256.Sum256([]byte(b.TargetID))
	return fmt.Sprintf("%019d-%s-%s-%s", b.Finished.UnixNano(), b.Run.RunID, b.Run.Attempt, hex.EncodeToString(sum[:]))
}

// validationMetadata holds the keys TestGrid's nvkr configuration reads, and the
// release. One run executed the suite, so the source and qualifier run are one.
func validationMetadata(b ValidationBuild) map[string]string {
	run := b.Run.RunID + "-" + b.Run.Attempt
	return map[string]string{
		keySHA:          b.Run.Commit,
		keySourceRun:    run,
		keyQualifierRun: run,
		keyLane:         laneNone,
		keyRunURL:       "https://github.com/" + b.Run.Repository + "/actions/runs/" + b.Run.RunID + "/attempts/" + b.Run.Attempt,
		keyStatus:       string(b.Verdict),
		keyRelease:      b.Release,
	}
}

// checkValidation refuses a build the board could not show truthfully. Its
// messages are fixed text: they name no target, release or run.
func checkValidation(b ValidationBuild) error {
	if b.TargetID == "" || b.Suite == "" {
		return e.New(e.CodeUsage, "a validation build needs its target id and suite")
	}
	switch b.Verdict {
	case VerdictPassed, VerdictFailed, VerdictExecutionError:
	default:
		return e.New(e.CodeUsage, "a validation build needs a verdict of passed, failed or execution-error")
	}
	if !validText(b.Release, maxReleaseBytes) {
		return e.New(e.CodeUsage, "a validation build needs a release reference of valid text")
	}
	run := b.Run
	if run.Repository == "" || run.RunID == "" || run.Attempt == "" || run.Commit == "" {
		return e.New(e.CodeProvenanceMissing, "the job environment names no complete workflow run attempt")
	}
	if !repositoryPattern.MatchString(run.Repository) || !numberPattern.MatchString(run.RunID) || !numberPattern.MatchString(run.Attempt) ||
		!commitPattern.MatchString(run.Commit) {
		return e.New(e.CodeVerifyFailed, "the workflow run attempt is not an exact repository, run, attempt and commit")
	}
	if b.Started.IsZero() || b.Finished.IsZero() {
		return e.New(e.CodeVerifyFailed, "a validation build needs the start and finish times of its suite")
	}
	if b.Finished.Before(b.Started) {
		return e.New(e.CodeVerifyFailed, "a validation build finishes before it starts")
	}
	// TestGrid treats a zero timestamp as absent, and an overflowing one breaks the
	// build name's order. A finish is not before its start, so a start after the
	// epoch and a finish no later than latestFinish bound both ends.
	if b.Started.Unix() <= 0 || b.Finished.After(latestFinish) {
		return e.New(e.CodeVerifyFailed, "a validation time is outside what a build name can carry")
	}
	return nil
}

// validText admits 1 to max bytes of valid UTF-8 without control characters.
func validText(s string, limit int) bool {
	if s == "" || len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	return !strings.ContainsFunc(s, unicode.IsControl)
}
