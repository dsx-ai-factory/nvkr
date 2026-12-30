// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package validationplan describes what to validate for one authenticated
// release. A plan is a list of targets, each naming the executor that runs it
// and the inputs that executor takes, so independent workflow jobs can run the
// targets in parallel. Planners produce the targets and executors run them.
//
// A plan is a description in lane none. It issues no receipt, authenticates
// nothing about the release beyond what the caller already did, and gates no
// release.
package validationplan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// SchemaVersion is the wire schema of a validation plan.
const SchemaVersion = "nvkr.dev/validation-plan/v1"

// AuthorityNone is the only value QualificationAuthority takes. A plan never
// carries qualification, manifest or release authority.
const AuthorityNone = "none"

// Plan is the validation plan document.
type Plan struct {
	SchemaVersion          string     `json:"schemaVersion"`
	QualificationAuthority string     `json:"qualificationAuthority"`
	Release                ReleaseRef `json:"release"`
	Targets                []Target   `json:"targets"`

	// PlannerPlans holds each planner's own plan. They are written beside the
	// plan and are no part of its encoding. A target's source names the digest
	// of the one it came from.
	PlannerPlans []PlannerPlan `json:"-"`
}

// ReleaseRef names the authenticated release the plan describes.
type ReleaseRef struct {
	Reference string `json:"reference"`
}

// Target is one unit of work that runs as its own workflow job.
type Target struct {
	// ID is unique in the plan and sorts the targets.
	ID string `json:"id"`

	// Executor names who runs the target. The builder copies it from the
	// planner's entry, so a planner never knows who executes its targets.
	Executor string `json:"executor"`

	Inputs Inputs `json:"inputs"`

	// Source says which planner produced the target and where to look in the
	// plan it made. Only that planner reads it.
	Source Source `json:"source"`
}

// Inputs are the values an executor consumes. They describe the work in terms
// any executor can take, and never in terms of the planner that produced it.
type Inputs struct {
	// Suite names the suite to run.
	Suite string `json:"suite,omitempty"`

	// TestEnv names the environment the suite runs in.
	TestEnv string `json:"testEnv,omitempty"`

	// Capabilities describe the environment, such as its provider, GPU model,
	// architecture, operating system and Kubernetes minor. The planner copies
	// them from its own plan, so a job needs no other document to know them.
	Capabilities map[string]string `json:"capabilities,omitempty"`

	// TestParams are the settings the environment gives the run, as strings
	// in the planner's own vocabulary. An unset setting is absent.
	TestParams map[string]string `json:"testParams,omitempty"`

	// TestOrigin is the source the suite's tests are checked out from. It is the
	// source of the producer of one of the target's components, as the SBOMs the
	// release's signed root binds to the component's output record it, and never a
	// branch or a path a person typed.
	TestOrigin *TestOrigin `json:"testOrigin,omitempty"`

	// Components maps each name the suite knows a component by to what the
	// executor needs to fetch and configure it. Everything is resolved here, so
	// an executor never reads the release again.
	Components map[string]Component `json:"components,omitempty"`
}

// TestOrigin names a source repository at an exact commit and the tree it holds.
type TestOrigin struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`

	// TreeHash is the tree the commit holds, so a checkout can be confirmed to
	// be what the release was built from. It is required, because a commit alone
	// does not say what a checkout must contain.
	TreeHash string `json:"treeHash"`

	// Component names the component of the target whose producer's source this
	// is, a key of the target's components. When it is set the plan holds the
	// source to that component, which cannot be a value supplied for the run
	// because the release's SBOMs say nothing about bytes a person
	// supplied.
	Component string `json:"component,omitempty"`

	// Tag is the tag the build resolved. It informs and does not pin, because a
	// tag can move.
	Tag string `json:"tag,omitempty"`
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// remoteHelperPattern matches a Git remote-helper address, "<transport>::<address>",
// whose address is read by the helper and not by this package. Git takes the
// transport as it takes a URL scheme, with an alphanumeric first character,
// so a helper named with a leading digit is one too.
var remoteHelperPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.-]*::`)

// plannerNamePattern is a name safe to use as a single path segment on any
// filesystem, because a planner's plan is written to a file named after it.
var plannerNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// validPlannerName reports whether name can name a planner and its plan file.
func validPlannerName(name string) bool { return plannerNamePattern.MatchString(name) }

// repoCredentialProblem reports why a test origin repository can carry a
// credential, and is empty when it cannot. The reason is a requirement the
// value fails. A Git remote-helper address, "<transport>::<address>", is
// refused whatever its address holds, because the helper and not this package
// reads the address. A URL, or a network-path reference that starts with two
// slashes, must parse and be hierarchical, because a value that does not parse,
// or whose remainder is opaque, cannot be shown to hold no credential. It must
// have no userinfo, query or fragment, which are where a token travels, and
// name a host, where a port alone is not one, unless it is a file URL, because
// Git reads the path of an empty-host URL such as "http:///user:secret@host/x" as
// userinfo. A value that starts with three slashes is a local path and is not
// read as a URL, so a "?" or "#" in it is part of the path, as in "/tmp/repo?v".
// A scheme-less value is a local path unless a colon appears in its first
// slash-delimited segment, which makes it an scp-style address, "[user@]host:path".
// The text before the first colon is the authority and the rest is the
// pathname, so an "@" in the pathname is not a user. A user, when the authority
// names one, may only be the conventional "git", and the address has no query or
// fragment. The reason never repeats the value.
func repoCredentialProblem(repo string) string {
	if remoteHelperPattern.MatchString(repo) {
		return "must not be a Git remote-helper address, because the helper reads the address and it can carry a credential in a form this check cannot read"
	}
	if strings.HasPrefix(repo, "///") {
		return ""
	}
	if strings.Contains(repo, "://") || strings.HasPrefix(repo, "//") {
		u, err := url.Parse(repo)
		switch {
		case err != nil:
			return "must be a URL that parses, so that it can be shown to carry no credentials"
		case u.Opaque != "":
			return "must be a hierarchical URL, because an opaque one such as a Git remote-helper address cannot be shown to carry no credentials"
		case u.User != nil:
			return "must not carry userinfo"
		case u.Hostname() == "" && (strings.HasPrefix(repo, "//") || (u.Scheme != "" && !strings.EqualFold(u.Scheme, "file"))):
			return "must name a host unless it is a file URL, because Git can read the path of an empty-host URL as userinfo"
		case u.RawQuery != "" || u.ForceQuery:
			return "must not carry a query, because a token can travel in one"
		case u.Fragment != "" || strings.Contains(repo, "#"):
			return "must not carry a fragment, because a token can travel in one"
		}
		return ""
	}
	segment, _, _ := strings.Cut(repo, "/")
	authority, pathname, scpStyle := strings.Cut(segment, ":")
	if !scpStyle {
		return ""
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		if authority[:at] != "git" {
			return "must not carry credentials in the user of an scp-style address, and only the user git is accepted"
		}
	} else if strings.Contains(pathname, "@") && strings.Contains(pathname, ":") {
		// "user:secret@host:path" reads as a host and a pathname, and it is shaped
		// like userinfo with a password, so it is refused as one.
		return "must not carry credentials in the user of an scp-style address, and only the user git is accepted"
	}
	if strings.ContainsAny(repo, "?#") {
		return "must not carry a query or fragment in an scp-style address, because a token can travel in one"
	}
	return ""
}

func (o TestOrigin) validate() error {
	if o.Repo == "" || o.Commit == "" {
		return fmt.Errorf("a test origin needs a repository and a commit")
	}
	if reason := repoCredentialProblem(o.Repo); reason != "" {
		return fmt.Errorf("a test origin repository %s", reason)
	}
	if !commitPattern.MatchString(o.Commit) {
		return fmt.Errorf("test origin commit %q is not a full lowercase 40-hex commit, and a branch or tag does not pin", o.Commit)
	}
	if !commitPattern.MatchString(o.TreeHash) {
		return fmt.Errorf("test origin tree hash %q is not a full lowercase 40-hex tree hash", o.TreeHash)
	}
	return nil
}

// checkTestOrigin holds a target's test origin to its contract, the same at every
// boundary. A target with no test origin has none to check. A target that names
// the component its origin belongs to must list it, and its value cannot have
// been supplied for the run.
func checkTestOrigin(t Target) error {
	o := t.Inputs.TestOrigin
	if o == nil {
		return nil
	}
	if err := o.validate(); err != nil {
		return e.Wrap(e.CodeUsage, err, "validation target %q", t.ID)
	}
	if o.Component == "" {
		return nil
	}
	c, ok := t.Inputs.Components[o.Component]
	if !ok {
		return e.New(e.CodeUsage, "validation target %q takes its tests from component %q, which the target does not list", t.ID, o.Component)
	}
	if c.Origin == OriginOverride {
		return e.New(e.CodeUsage, "validation target %q takes its tests from component %q, whose value was supplied for this run and is not the release's build", t.ID, o.Component)
	}
	return nil
}

// Origin says who vouches for a component's values.
const (
	// OriginRelease marks values read from the authenticated release. A
	// reference carries the digest the pull authenticates.
	OriginRelease = "release"

	// OriginDeclared marks a version a reviewer wrote down in authored input.
	// Nothing checks it against the bytes under test.
	OriginDeclared = "declared"

	// OriginResolved marks a value the planner's own strategies resolved, from
	// pins in a source tree for example. The release does not vouch for it.
	OriginResolved = "resolved"

	// OriginOverride marks a version a person supplied for this run, over what
	// the strategy would have resolved. Nothing vouches for it beyond the
	// strategy's own checks.
	OriginOverride = "override"
)

// Component is one thing a suite is given, whether it is built bytes, a served
// file or a bare version. Each field is optional because a component carries
// only the ones that apply to it.
type Component struct {
	// Version is the value the suite takes for the component.
	Version string `json:"version,omitempty"`

	// Reference is a registry reference with no scheme. For a release component it
	// names the output by digest, and that is checked. Another origin may carry a
	// reference a reviewer or a planner chose, which is not required to be
	// digest-pinned and is not vouched for, so an executor pulls it only as far as
	// that origin allows. A URL belongs in URL and a bare version in Version.
	Reference string `json:"reference,omitempty"`

	// URL is an https location, such as where a node image is served. It says
	// where to fetch the bytes and does not authenticate them. PayloadDigest does.
	URL string `json:"url,omitempty"`

	// PayloadDigest is the digest of the component's raw bytes, from the
	// release's signed metadata. A job that fetches the URL checks the bytes
	// against it. It is not the digest in Reference, which identifies the
	// published manifest.
	PayloadDigest string `json:"payloadDigest,omitempty"`

	// Origin says who vouches for the values above.
	Origin string `json:"origin"`
}

// Source is the planner's provenance for one target.
type Source struct {
	Planner           string `json:"planner"`
	PlannerPlanDigest string `json:"plannerPlanDigest,omitempty"`
	Combination       string `json:"combination,omitempty"`
}

// PlannerPlan is a plan a planner made, kept so the tools that read that
// planner's own format can use it. Plan is the planner's value in canonical
// encoding and Digest is its typed digest, which is not a hash of the file.
// Recompute it by decoding the file and canonicalizing the value.
type PlannerPlan struct {
	Planner string          `json:"planner"`
	Digest  string          `json:"digest"`
	Plan    json.RawMessage `json:"plan"`
}

// NewPlannerPlan records value as the named planner's plan.
func NewPlannerPlan(planner string, value any) (PlannerPlan, error) {
	raw, err := canonical.Marshal(value)
	if err != nil {
		return PlannerPlan{}, err
	}
	// The digest describes the stored body, so it is computed from the bytes just
	// made and not from a second serialization of value.
	digest, err := canonical.Digest(canonical.KindPlannerPlan, json.RawMessage(raw))
	if err != nil {
		return PlannerPlan{}, err
	}
	return PlannerPlan{Planner: planner, Digest: digest, Plan: raw}, nil
}

func (c Component) validate() error {
	if strings.Contains(c.Reference, "://") {
		return fmt.Errorf("reference %q is a URL, and a URL belongs in url", c.Reference)
	}
	if c.URL != "" {
		parsed, err := url.Parse(c.URL)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return fmt.Errorf("url must be an https URL with a host, no credentials, no query and no fragment")
		}
	}
	if c.PayloadDigest != "" && !canonical.IsDigest(c.PayloadDigest) {
		return fmt.Errorf("payloadDigest %q is not a sha256 digest", c.PayloadDigest)
	}
	if c.Origin == OriginRelease {
		// A release component names its output by digest, because a tag does not
		// pin it, and a file served at a URL is checked against the raw digest.
		if c.Reference != "" {
			if err := delivery.ValidatePublicationReference(c.Reference); err != nil {
				return fmt.Errorf("reference %q is not a canonical repository@sha256:digest reference", c.Reference)
			}
		}
		if c.URL != "" && c.PayloadDigest == "" {
			return fmt.Errorf("a release component served at a url carries a payloadDigest to check the download against")
		}
	}
	switch c.Origin {
	case OriginRelease, OriginDeclared, OriginResolved, OriginOverride:
	default:
		return fmt.Errorf("origin %q is not one of %s, %s, %s or %s", c.Origin, OriginRelease, OriginDeclared, OriginResolved, OriginOverride)
	}
	if c.Version == "" && c.Reference == "" && c.URL == "" {
		return fmt.Errorf("carries no version, reference or url")
	}
	return nil
}

// FileName is the name the planner's plan is written under.
func (pp PlannerPlan) FileName() string { return pp.Planner + ".json" }

// Encode renders the planner's plan as it is written to its file.
func (pp PlannerPlan) Encode() []byte { return append(append([]byte{}, pp.Plan...), '\n') }

// Validate checks the plan's shape. It performs no I/O.
func (p Plan) Validate() error {
	if p.SchemaVersion != SchemaVersion {
		return e.New(e.CodeUnsupported, "validation plan schema %q is unsupported", p.SchemaVersion)
	}
	if p.QualificationAuthority != AuthorityNone {
		return e.New(e.CodeUsage, "a validation plan carries no qualification authority")
	}
	if strings.TrimSpace(p.Release.Reference) == "" {
		return e.New(e.CodeUsage, "a validation plan names its release")
	}
	if err := delivery.ValidatePublicationReference(p.Release.Reference); err != nil {
		return err
	}
	seen := make(map[string]bool, len(p.Targets))
	for i, t := range p.Targets {
		if t.ID == "" || strings.TrimSpace(t.ID) != t.ID {
			return e.New(e.CodeUsage, "a validation target requires an id")
		}
		// A plan is sorted by id, so a hand-built plan that is not is refused and
		// never reordered silently.
		if i > 0 && p.Targets[i-1].ID > t.ID {
			return e.New(e.CodeUsage, "validation target %q is not in id order after %q", t.ID, p.Targets[i-1].ID)
		}
		if seen[t.ID] {
			return e.New(e.CodeUsage, "validation target %q appears more than once", t.ID)
		}
		seen[t.ID] = true
		if t.Executor == "" {
			return e.New(e.CodeUsage, "validation target %q names no executor", t.ID)
		}
		if t.Source.Planner == "" {
			return e.New(e.CodeUsage, "validation target %q names no planner", t.ID)
		}
		// The inputs an executor requires are the same at every boundary, so a
		// plan built by hand is held to what Build holds a planner's targets to.
		if err := checkInputs(t); err != nil {
			return err
		}
		if t.Source.PlannerPlanDigest != "" && !canonical.IsDigest(t.Source.PlannerPlanDigest) {
			return e.New(e.CodeUsage, "validation target %q has plannerPlanDigest %q, which is not a digest", t.ID, t.Source.PlannerPlanDigest)
		}
		if err := checkTestOrigin(t); err != nil {
			return err
		}
		for name, c := range t.Inputs.Components {
			if err := c.validate(); err != nil {
				return e.Wrap(e.CodeUsage, err, "validation target %q component %q", t.ID, name)
			}
		}
	}
	kept := make(map[string]string, len(p.PlannerPlans))
	files := make(map[string]string, len(p.PlannerPlans))
	for _, pp := range p.PlannerPlans {
		if pp.Planner == "" || !canonical.IsDigest(pp.Digest) || len(pp.Plan) == 0 {
			return e.New(e.CodeUsage, "a planner plan requires a planner, a digest and a plan")
		}
		if !validPlannerName(pp.Planner) {
			return e.New(e.CodeUsage, "planner %q cannot name a plan file, which takes one name of letters, digits, underscores and hyphens", pp.Planner)
		}
		recomputed, err := canonical.Digest(canonical.KindPlannerPlan, pp.Plan)
		if err != nil {
			return e.Wrap(e.CodeUsage, err, "recomputing the digest of planner %q's plan", pp.Planner)
		}
		if recomputed != pp.Digest {
			return e.New(e.CodeVerifyFailed, "planner %q's plan has digest %s, not the %s it states", pp.Planner, recomputed, pp.Digest)
		}
		// The file is written as stored, so the stored body is the canonical one.
		body, err := canonical.Marshal(pp.Plan)
		if err != nil || !bytes.Equal(body, pp.Plan) {
			return e.New(e.CodeVerifyFailed, "planner %q's plan is not in canonical encoding", pp.Planner)
		}
		if _, again := kept[pp.Planner]; again {
			return e.New(e.CodeUsage, "planner %q made more than one plan", pp.Planner)
		}
		// Two names that differ only by case are one file on a case-insensitive
		// filesystem.
		folded := strings.ToLower(pp.Planner)
		if other, clash := files[folded]; clash {
			return e.New(e.CodeUsage, "the plan files of planners %q and %q differ only by case", other, pp.Planner)
		}
		files[folded] = pp.Planner
		kept[pp.Planner] = pp.Digest
	}
	// With the planner plans in hand, a target's link must name the plan of the
	// planner it says made it. A plan read back from a file holds no planner
	// plans, so its links cannot be checked here.
	if len(kept) > 0 {
		for _, t := range p.Targets {
			if t.Source.PlannerPlanDigest != "" && kept[t.Source.Planner] != t.Source.PlannerPlanDigest {
				return e.New(e.CodeVerifyFailed, "validation target %q names planner %q plan %s, which that planner did not make", t.ID, t.Source.Planner, t.Source.PlannerPlanDigest)
			}
		}
	}
	return nil
}

// Encode renders the plan in canonical encoding with a trailing newline.
func (p Plan) Encode() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	// The wire field is always a list.
	if p.Targets == nil {
		p.Targets = []Target{}
	}
	raw, err := canonical.Marshal(p)
	if err != nil {
		return nil, err
	}
	// A plan a reader would refuse for its size is not written.
	if len(raw)+1 > MaxPlanBytes {
		return nil, e.New(e.CodeUsage, "a validation plan would be larger than %d bytes", MaxPlanBytes)
	}
	return append(raw, '\n'), nil
}
