// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish

import (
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

// ValidationBuild is one suite's checked validation result as one TestGrid build.
// It carries no secret and no report: a build without a report publishes
// started.json and finished.json only.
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
	objects, err := projectValidation(build)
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

func projectValidation(b ValidationBuild) ([]object, error) {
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
	objects := []object{{build + "started.json", started}, {build + "finished.json", finished}}
	for _, item := range objects {
		if len(item.data) > MaxReadBytes {
			return nil, e.New(e.CodeVerifyFailed, "%s would exceed %d bytes", item.path, MaxReadBytes)
		}
	}
	return objects, nil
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
