// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// completedRun is what binding and execution need from one captured, completed
// Run. Execution holds the Run for a whole suite and streams checked inputs.
type completedRun interface {
	Description() (lifecycle.LocalDiagnosticDescription, error)
	Producer(output, component string) (*factory.TestInputProducer, error)
	WithDiagnosticOperation(ctx context.Context, observe func(context.Context, lifecycle.LocalDiagnosticDescription) error) error
	WriteExecutableMember(ctx context.Context, output, member, platform string, maxBytes int64, destination io.Writer) (lifecycle.ExecutableMemberDescription, error)
	Close() error
}

// localRun adapts the lifecycle owner, which requires a complete local Run and
// checks every output's bytes before issuing it.
type localRun struct {
	*lifecycle.LocalDiagnosticArtifacts
}

func openLocalRun(ctx context.Context, attempt string) (completedRun, error) {
	owner, err := lifecycle.CaptureLocalDiagnosticArtifacts(ctx, attempt)
	if err != nil {
		return nil, err
	}
	return localRun{owner}, nil
}

func (r localRun) Producer(output, component string) (*factory.TestInputProducer, error) {
	plan, err := r.Plan()
	if err != nil {
		return nil, err
	}
	return factory.SelectTestInputProducer(plan, output, component)
}

// BoundValidation holds the completed Run open and records each suite's exact
// input bindings, test origin and image. Close releases the Run.
type BoundValidation struct {
	run      completedRun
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

func (p *PreparedValidation) bind(ctx context.Context, attempt string, open func(context.Context, string) (completedRun, error)) (*BoundValidation, error) {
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

func bindRun(p *PreparedValidation, run completedRun) (*BoundValidation, error) {
	description, err := run.Description()
	if err != nil {
		return nil, err
	}
	producers := map[string]*factory.TestInputProducer{}
	bound := &BoundValidation{run: run, identity: RunIdentity{Attempt: description.Attempt, PlanDigest: description.PlanDigest,
		ContentSubject: description.ContentSubject}}
	for _, suite := range p.suites {
		result := BoundSuite{PreparedSuite: suite, Inputs: map[string]BoundInput{}}
		for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
			input, producer, err := bindInput(description, suite.Requires.Platforms, suite.Inputs[role], run, producers)
			if err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			if input.Version, err = admitProducer(suite.Registration, role, producer); err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			if result.Platform != "" && result.Platform != input.Platform {
				return nil, e.New(e.CodeEngineCapability, "suite %q inputs are built for different platforms %q and %q", suite.ID, result.Platform, input.Platform)
			}
			result.Platform = input.Platform
			result.Inputs[role] = input
			if role == suite.TestOrigin.FromInput {
				result.TestOrigin = TestOrigin{Repository: producer.Repo, Commit: producer.Commit, Tree: producer.TreeHash}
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

// bindInput requires exactly one named output of the declared format and
// platform, built from exactly one subject of the declared component, and a
// producer description that agrees with it.
func bindInput(description lifecycle.LocalDiagnosticDescription, platforms []string, input RegistrationInput, run completedRun,
	producers map[string]*factory.TestInputProducer) (BoundInput, *factory.TestInputProducer, error) {
	matches := 0
	var output int
	for i := range description.Outputs {
		if description.Outputs[i].Name == input.Output {
			matches++
			output = i
		}
	}
	if matches != 1 {
		return BoundInput{}, nil, e.New(e.CodeVerifyFailed, "Run must contain exactly one output named %q", input.Output)
	}
	selected := description.Outputs[output]
	platform := selected.OS + "/" + selected.Arch
	if selected.Kind != input.Format {
		return BoundInput{}, nil, e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, selected.Kind, input.Format)
	}
	if !slices.Contains(platforms, platform) {
		return BoundInput{}, nil, e.New(e.CodeEngineCapability, "output %q platform %q is not a declared platform", input.Output, platform)
	}
	var digest string
	subjects := 0
	for _, subject := range selected.BuildSubjects {
		if subject.Component == input.Component {
			subjects++
			digest = subject.Digest
		}
	}
	if subjects != 1 {
		return BoundInput{}, nil, e.New(e.CodeVerifyFailed, "output %q must have exactly one %q build subject", input.Output, input.Component)
	}
	key := input.Output + "\x00" + input.Component
	producer, ok := producers[key]
	if !ok {
		var err error
		if producer, err = run.Producer(input.Output, input.Component); err != nil {
			// The Run has the output, so a missing producer is a Run mismatch, not misuse.
			if coded := (*e.Error)(nil); errors.As(err, &coded) && coded.Code == e.CodeUsage {
				return BoundInput{}, nil, e.Wrap(e.CodeVerifyFailed, err, "output %q has no matching Plan producer", input.Output)
			}
			return BoundInput{}, nil, err
		}
		producers[key] = producer
	}
	if producer.BuildDigest != selected.BuildDigest || producer.Platform != platform {
		return BoundInput{}, nil, e.New(e.CodeVerifyFailed, "output %q differs from its Plan producer", input.Output)
	}
	return BoundInput{Output: input.Output, Component: input.Component, Format: input.Format, Platform: platform,
		Digest: digest, OutputDigest: selected.Digest,
		BuildDigest: selected.BuildDigest}, producer, nil
}

// admitProducer requires what a registration derives from one input role's
// producer, the same before a build and at binding, and returns the role's
// version: the value of the build stamp its versionStamp names, or empty.
func admitProducer(r Registration, role string, producer *factory.TestInputProducer) (string, error) {
	input := r.Inputs[role]
	if producer.Output != input.Output || producer.Component != input.Component {
		return "", e.New(e.CodeVerifyFailed, "Plan producer differs from output %q component %q", input.Output, input.Component)
	}
	if producer.Format != input.Format {
		return "", e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, producer.Format, input.Format)
	}
	// The member is staged as a program; staging still checks the captured bytes.
	if input.Format == lifecycle.OutputExecutable && !producer.ExecutableMember {
		return "", e.New(e.CodeEngineCapability, "output %q packages no executable member %q", input.Output, input.Component)
	}
	if role == r.TestOrigin.FromInput && (!producer.FromSource || producer.Commit == "") {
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
