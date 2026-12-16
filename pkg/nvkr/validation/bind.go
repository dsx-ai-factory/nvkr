// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
	"github.com/google/go-containerregistry/pkg/name"
)

// openLocalRun opens a captured, completed local Run's test inputs. Lifecycle
// checks every output's bytes and the stored record before issuing them, and
// binding reads only that record, never the Run's Plan.
func openLocalRun(ctx context.Context, attempt string) (testinput.Inputs, error) {
	return lifecycle.LocalTestInputProvider{}.Open(ctx, attempt)
}

// BoundValidation holds the completed Run open and records each suite's exact
// input bindings, test origin and image. Close releases the Run.
type BoundValidation struct {
	run      testinput.Inputs
	identity RunIdentity
	suites   []BoundSuite
	once     sync.Once
	closeErr error
}

// RunIdentity names the completed Run that was bound and the content it committed.
type RunIdentity struct {
	Attempt        string
	PlanDigest     string
	ContentSubject string
}

// BoundSuite is a prepared suite resolved against the completed Run. Every
// input is built for Platform, so one execution container can run the suite.
type BoundSuite struct {
	PreparedSuite
	Inputs     map[string]BoundInput
	Platform   string
	TestOrigin TestOrigin
	Image      string
}

// BoundInput is one input role bound to an exact named Run output. Digest is
// the declared component's build subject, the bytes under test; OutputDigest
// identifies the output the Run committed.
type BoundInput struct {
	Output       string
	Component    string
	Format       string
	Platform     string
	Digest       string
	OutputDigest string
	BuildDigest  string
	Version      string
}

// TestOrigin is the exact source the suite's tests come from.
type TestOrigin struct {
	Repository string
	Commit     string
	Tree       string
}

// Bind opens the completed Run at attempt and binds every prepared suite to it.
func (p *PreparedValidation) Bind(ctx context.Context, attempt string) (*BoundValidation, error) {
	return p.bind(ctx, attempt, openLocalRun)
}

func (p *PreparedValidation) bind(ctx context.Context, attempt string, open func(context.Context, string) (testinput.Inputs, error)) (*BoundValidation, error) {
	if p == nil || len(p.suites) == 0 {
		return nil, usage("binding requires a prepared validation")
	}
	if ctx == nil {
		return nil, usage("binding requires context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "validation canceled before binding")
	}
	if !pathText(attempt) {
		return nil, usage("binding requires a Run attempt directory")
	}
	run, err := open(ctx, attempt)
	if err != nil {
		return nil, err
	}
	bound, err := bindRun(p, run)
	if err != nil {
		return nil, errors.Join(err, run.Close())
	}
	return bound, nil
}

func bindRun(p *PreparedValidation, run testinput.Inputs) (*BoundValidation, error) {
	record, err := run.Record()
	if err != nil {
		return nil, err
	}
	// Only a completed Run's record names the checked bytes.
	if record.Source.ContentSubject == "" {
		return nil, e.New(e.CodeVerifyFailed, "test inputs do not describe a completed Run")
	}
	bound := &BoundValidation{run: run, identity: RunIdentity{Attempt: record.Source.Attempt, PlanDigest: record.Source.PlanDigest,
		ContentSubject: record.Source.ContentSubject}}
	for _, suite := range p.suites {
		result := BoundSuite{PreparedSuite: suite, Inputs: map[string]BoundInput{}}
		for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
			input, producer, err := bindInput(record, suite.Requires.Platforms, suite.Inputs[role])
			if err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			if input.Version, err = admitProducer(suite.Registration, role, input.Format, producer); err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			if result.Platform != "" && result.Platform != input.Platform {
				return nil, e.New(e.CodeEngineCapability, "suite %q inputs are built for different platforms %q and %q", suite.ID, result.Platform, input.Platform)
			}
			result.Platform = input.Platform
			result.Inputs[role] = input
			if role == suite.TestOrigin.FromInput {
				result.TestOrigin = TestOrigin{Repository: producer.Source.Repository, Commit: producer.Source.Commit, Tree: producer.Source.Tree}
			}
			if role == suite.Image.FromInput {
				result.Image = producer.ToolchainImage
			}
		}
		if err := checkLaunchSize(e.CodeEngineCapability, suite.Registration, suiteReferences(suite.Registration, suite.ParameterValues, result.versions())); err != nil {
			return nil, err
		}
		bound.suites = append(bound.suites, result)
	}
	return bound, nil
}

// selectOutput requires the record to describe exactly one output named by the
// input, of its declared format.
func selectOutput(record testinput.Record, input RegistrationInput) (testinput.Output, error) {
	matches := 0
	var selected testinput.Output
	for _, output := range record.Outputs {
		if output.Name == input.Output {
			matches++
			selected = output
		}
	}
	if matches != 1 {
		return testinput.Output{}, e.New(e.CodeVerifyFailed, "Run must contain exactly one output named %q", input.Output)
	}
	if selected.Format != input.Format {
		return testinput.Output{}, e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, selected.Format, input.Format)
	}
	return selected, nil
}

// selectProducer returns the record's one producer of the input's component.
func selectProducer(output testinput.Output, input RegistrationInput) (testinput.Producer, error) {
	matches := 0
	var producer testinput.Producer
	for _, candidate := range output.Producers {
		if candidate.Component == input.Component {
			matches++
			producer = candidate
		}
	}
	if matches == 0 {
		return testinput.Producer{}, e.New(e.CodeVerifyFailed, "output %q is not built from %q", input.Output, input.Component)
	}
	if matches != 1 {
		return testinput.Producer{}, e.New(e.CodeVerifyFailed, "output %q must have exactly one %q producer", input.Output, input.Component)
	}
	return producer, nil
}

// bindInput binds an input to the one named output of the declared format and
// platform, and to its declared component's checked subject.
func bindInput(record testinput.Record, platforms []string, input RegistrationInput) (BoundInput, testinput.Producer, error) {
	selected, err := selectOutput(record, input)
	if err != nil {
		return BoundInput{}, testinput.Producer{}, err
	}
	// An image index has no single platform, and staging writes one image.
	if selected.Format == lifecycle.OutputOCI && (selected.MultiPlatform || selected.Platform == "") {
		return BoundInput{}, testinput.Producer{}, e.New(e.CodeEngineCapability, "output %q is an image index, not a single-platform image", input.Output)
	}
	// Any other index has no single platform either, and the record does not
	// select one of its native builds.
	if selected.MultiPlatform {
		return BoundInput{}, testinput.Producer{}, e.New(e.CodeEngineCapability, "output %q is a multi-platform index; bind a Run that builds it for one platform", input.Output)
	}
	if !slices.Contains(platforms, selected.Platform) {
		return BoundInput{}, testinput.Producer{}, e.New(e.CodeEngineCapability, "output %q platform %q is not a declared platform", input.Output, selected.Platform)
	}
	producer, err := selectProducer(selected, input)
	if err != nil {
		return BoundInput{}, testinput.Producer{}, err
	}
	// The bytes under test: an executable's checked member, or an image's
	// manifest. Images have no member subjects.
	digest := producer.SubjectDigest
	if selected.Format == lifecycle.OutputOCI {
		digest = selected.Digest
	}
	return BoundInput{Output: input.Output, Component: input.Component, Format: input.Format, Platform: selected.Platform,
		Digest: digest, OutputDigest: selected.Digest, BuildDigest: selected.BuildDigest}, producer, nil
}

// imageArchiveName is the tag an image input's archive names it with. The
// .invalid domain never resolves, so a node that imports the archive cannot
// pull another image under this name.
func imageArchiveName(output, version string) string {
	return imageArchiveRepository + output + ":" + version
}

// imageArchiveRepository prefixes every staged image's repository.
const imageArchiveRepository = "nvkr.invalid/"

// admitProducer requires what a registration derives from one input role's
// producer, the same before a build and at binding, and returns the role's
// version: the value of the build stamp its versionStamp names, or empty.
// format is the format of the output the producer was found in.
func admitProducer(r Registration, role, format string, producer testinput.Producer) (string, error) {
	input := r.Inputs[role]
	if producer.Component != input.Component {
		return "", e.New(e.CodeVerifyFailed, "producer differs from output %q component %q", input.Output, input.Component)
	}
	if format != input.Format {
		return "", e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, format, input.Format)
	}
	// The member is staged as a program; staging still checks the captured bytes.
	if input.Format == lifecycle.OutputExecutable && !producer.ExecutableMember {
		return "", e.New(e.CodeEngineCapability, "output %q packages no executable member %q", input.Output, input.Component)
	}
	if role == r.TestOrigin.FromInput && producer.Source == nil {
		return "", e.New(e.CodeEngineCapability, "component %q is not built from source, so it cannot give the test origin", input.Component)
	}
	// Only the image role's toolchain is launched, so only it must be admitted.
	if role == r.Image.FromInput && producer.ToolchainImage == "" {
		return "", e.New(e.CodeEngineCapability, "component %q has no pinned container toolchain to run the suite in", input.Component)
	}
	if role == r.Image.FromInput && !producer.ToolchainLocal {
		return "", e.New(e.CodeEngineCapability, "component %q toolchain %q is not admitted for local use: %s", input.Component, producer.ToolchainImage, producer.ToolchainRefusal)
	}
	if input.VersionStamp == "" {
		return "", nil
	}
	// A Run that lacks the named stamp does not match the registration; one
	// that renders it blank or unprintable has a catalog defect. Its length is
	// the launch-size check's, which names the limit a launch imposes.
	version, ok := producer.VersionStamps[input.VersionStamp]
	if !ok {
		return "", e.New(e.CodeVerifyFailed, "component %q has no %s version stamp", input.Component, input.VersionStamp)
	}
	if strings.TrimSpace(version) == "" || !safetext.Valid(version, len(version), false) {
		return "", e.New(e.CodeInvalidCatalog, "component %q %s version stamp is blank or not printable text", input.Component, input.VersionStamp)
	}
	if input.Format == lifecycle.OutputOCI {
		if _, err := name.NewTag(imageArchiveName(input.Output, version), name.StrictValidation); err != nil {
			return "", e.New(e.CodeEngineCapability, "component %q %s version stamp is not a valid image tag", input.Component, input.VersionStamp)
		}
	}
	return version, nil
}

// versions returns each bound input role's version.
func (s BoundSuite) versions() map[string]string {
	versions := make(map[string]string, len(s.Inputs))
	for role, input := range s.Inputs {
		versions[role] = input.Version
	}
	return versions
}

// Run returns the bound Run's identity.
func (b *BoundValidation) Run() RunIdentity { return b.identity }

// Suites returns detached bound suites in selection order.
func (b *BoundValidation) Suites() []BoundSuite {
	result := make([]BoundSuite, 0, len(b.suites))
	for _, suite := range b.suites {
		suite.Registration = suite.detached()
		suite.Inputs = maps.Clone(suite.Inputs)
		suite.ParameterValues = maps.Clone(suite.ParameterValues)
		result = append(result, suite)
	}
	return result
}

// Close releases the completed Run; repeated calls return the first result.
func (b *BoundValidation) Close() error {
	if b == nil {
		return nil
	}
	b.once.Do(func() {
		if b.run != nil {
			b.closeErr = b.run.Close()
		}
	})
	return b.closeErr
}

// keepCode adds context while preserving the cause's code.
func keepCode(err error, format string, args ...any) error {
	code := e.CodeInternal
	var coded *e.Error
	if errors.As(err, &coded) {
		code = coded.Code
	}
	return e.Wrap(code, err, format, args...)
}
