// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"sync"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// completedRun is what binding and execution need from one captured, completed
// Run. Execution holds the Run for a whole suite and streams checked inputs.
type completedRun interface {
	Description() (lifecycle.LocalDiagnosticDescription, error)
	Provenance() (provenance.Description, error)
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
	Output    string
	Component string
	Format    string
	Platform  string
	// Member names the attributed member staged; Digest is its digest.
	Member       string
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
	described, err := run.Provenance()
	if err != nil {
		return nil, err
	}
	if described.Attempt != description.Attempt || described.PlanDigest != description.PlanDigest || described.ContentSubject != description.ContentSubject {
		return nil, e.New(e.CodeVerifyFailed, "Run provenance describes another Run")
	}
	bound := &BoundValidation{run: run, identity: RunIdentity{Attempt: description.Attempt, PlanDigest: description.PlanDigest,
		ContentSubject: description.ContentSubject}}
	for _, suite := range p.suites {
		result := BoundSuite{PreparedSuite: suite, Inputs: map[string]BoundInput{}}
		for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
			input, producer, err := bindInput(description, described, suite.Requires.Platforms, suite.Inputs[role], suite.use(role))
			if err != nil {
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

// bindInput requires exactly one named output of the declared format and
// platform in the checked Run, built from exactly one subject of the declared
// component, and provenance that selects the same output, producer and member.
func bindInput(description lifecycle.LocalDiagnosticDescription, described provenance.Description, platforms []string,
	input RegistrationInput, use inputUse) (BoundInput, provenance.Producer, error) {
	matches := 0
	var output int
	for i := range description.Outputs {
		if description.Outputs[i].Name == input.Output {
			matches++
			output = i
		}
	}
	if matches != 1 {
		return BoundInput{}, provenance.Producer{}, e.New(e.CodeVerifyFailed, "Run must contain exactly one output named %q", input.Output)
	}
	selected := description.Outputs[output]
	platform := selected.OS + "/" + selected.Arch
	if selected.Kind != input.Format {
		return BoundInput{}, provenance.Producer{}, e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, selected.Kind, input.Format)
	}
	if selected.ImageIndex != nil || selected.ExecutableIndex != nil {
		return BoundInput{}, provenance.Producer{}, e.New(e.CodeEngineCapability, "output %q is a multi-platform index; bind a Run that builds it for one platform", input.Output)
	}
	if !slices.Contains(platforms, platform) {
		return BoundInput{}, provenance.Producer{}, e.New(e.CodeEngineCapability, "output %q platform %q is not a declared platform", input.Output, platform)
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
		return BoundInput{}, provenance.Producer{}, e.New(e.CodeVerifyFailed, "output %q must have exactly one %q build subject", input.Output, input.Component)
	}
	chosen, err := selectInput(described, platforms, input, use)
	if err != nil {
		return BoundInput{}, provenance.Producer{}, err
	}
	if chosen.output.BuildDigest != selected.BuildDigest || chosen.output.Digest != selected.Digest || chosen.output.Platform != platform {
		return BoundInput{}, provenance.Producer{}, e.New(e.CodeVerifyFailed, "output %q differs from its provenance", input.Output)
	}
	member, memberDigest, err := stagedMember(chosen.producer, input, use.v1)
	if err != nil {
		return BoundInput{}, provenance.Producer{}, err
	}
	// The staged bytes are the component's build subject.
	if memberDigest != digest {
		return BoundInput{}, provenance.Producer{}, e.New(e.CodeVerifyFailed, "output %q member %q differs from its build subject", input.Output, member)
	}
	return BoundInput{Output: input.Output, Component: input.Component, Format: input.Format, Platform: platform,
		Member: member, Digest: digest, OutputDigest: selected.Digest,
		BuildDigest: selected.BuildDigest, Version: chosen.version}, chosen.producer, nil
}

// use says which facts the role must supply under the suite's registration version.
func (s PreparedSuite) use(role string) inputUse {
	return inputUse{v1: s.APIVersion == registrationV1, testOrigin: role == s.TestOrigin.FromInput, image: role == s.Image.FromInput}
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
