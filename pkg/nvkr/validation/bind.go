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

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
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
	WriteImageArchive(ctx context.Context, output, platform, imageName, out string) (lifecycle.ImageArchiveDescription, error)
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
	// SourceMismatches lists every input of each repository whose source-built
	// inputs were not all built at one commit. They do not stop the suite: its
	// result records them beside the verdict.
	SourceMismatches []SourceMismatch
}

// SourceMismatch is one input, built from Repository at Commit, of a
// repository whose inputs to the suite were built at more than one commit.
type SourceMismatch struct {
	Repository string
	Role       string
	Component  string
	Commit     string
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
		platform, chosen, err := selectInputs(described, suite)
		if err != nil {
			return nil, err
		}
		result := BoundSuite{PreparedSuite: suite, Inputs: map[string]BoundInput{}, Platform: platform}
		for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
			input, err := bindInput(description, chosen[role], suite.Inputs[role], platform, suite.use(role))
			if err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			result.Inputs[role] = input
			producer := chosen[role].producer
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
		result.SourceMismatches = sourceMismatches(chosen)
		bound.suites = append(bound.suites, result)
	}
	return bound, nil
}

// sourceMismatches groups the inputs NVKR built from source by repository and
// lists every input of each repository whose inputs were not all built at one
// commit, ordered by repository and then role. The test origin is one of the
// inputs, so its repository is covered too. Acquired inputs record no source
// and are not compared.
func sourceMismatches(chosen map[string]selectedInput) []SourceMismatch {
	byRepository := map[string][]string{}
	for role, input := range chosen {
		if source := input.producer.Source; source != nil {
			repository := cleanRepository(source.Repository)
			byRepository[repository] = append(byRepository[repository], role)
		}
	}
	var mismatches []SourceMismatch
	for _, repository := range slices.Sorted(maps.Keys(byRepository)) {
		roles := byRepository[repository]
		slices.Sort(roles)
		commits := map[string]bool{}
		for _, role := range roles {
			commits[chosen[role].producer.Source.Commit] = true
		}
		if len(commits) < 2 {
			continue
		}
		for _, role := range roles {
			producer := chosen[role].producer
			mismatches = append(mismatches, SourceMismatch{Repository: producer.Source.Repository, Role: role,
				Component: producer.Component, Commit: producer.Source.Commit})
		}
	}
	return mismatches
}

// cleanRepository drops a trailing slash or .git suffix, which catalogs spell
// either way for the same repository.
func cleanRepository(repository string) string {
	return strings.TrimSuffix(strings.TrimSuffix(repository, "/"), ".git")
}

// bindInput requires the checked Run to hold exactly the native bytes the
// provenance selected for platform: an executable's member of the declared
// component, matching its one build subject, or an image's manifest, a
// single-platform image's own or an image index's child for platform.
func bindInput(description lifecycle.LocalDiagnosticDescription, chosen selectedInput, input RegistrationInput, platform string,
	use inputUse) (BoundInput, error) {
	matches := 0
	var output int
	for i := range description.Outputs {
		if description.Outputs[i].Name == input.Output {
			matches++
			output = i
		}
	}
	if matches != 1 {
		return BoundInput{}, e.New(e.CodeVerifyFailed, "Run must contain exactly one output named %q", input.Output)
	}
	selected := description.Outputs[output]
	if selected.Kind != input.Format {
		return BoundInput{}, e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, selected.Kind, input.Format)
	}
	if selected.BuildDigest != chosen.output.BuildDigest || selected.Digest != chosen.output.Digest {
		return BoundInput{}, e.New(e.CodeVerifyFailed, "output %q differs from its provenance", input.Output)
	}
	bound := BoundInput{Output: input.Output, Component: input.Component, Format: input.Format, Platform: platform,
		OutputDigest: selected.Digest, BuildDigest: chosen.buildDigest, Version: chosen.version}
	if input.Format == lifecycle.OutputOCI {
		manifest, err := checkedImage(selected, chosen, input, platform)
		if err != nil {
			return BoundInput{}, err
		}
		bound.Digest = manifest
		return bound, nil
	}
	if selected.ExecutableIndex != nil || selected.OS+"/"+selected.Arch != platform {
		return BoundInput{}, e.New(e.CodeVerifyFailed, "output %q is not built for %s as its provenance says", input.Output, platform)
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
		return BoundInput{}, e.New(e.CodeVerifyFailed, "output %q must have exactly one %q build subject", input.Output, input.Component)
	}
	member, memberDigest, err := stagedMember(chosen.producer, input, use.v1)
	if err != nil {
		return BoundInput{}, err
	}
	// The staged bytes are the component's build subject.
	if memberDigest != digest {
		return BoundInput{}, e.New(e.CodeVerifyFailed, "output %q member %q differs from its build subject", input.Output, member)
	}
	bound.Member, bound.Digest = member, digest
	return bound, nil
}

// checkedImage returns the manifest digest the checked Run holds for an image
// input on platform, which must be the one its provenance selected: a
// single-platform image's own, or the image index's one child for platform,
// built from the declared component.
func checkedImage(selected delivery.PublicationOutput, chosen selectedInput, input RegistrationInput, platform string) (string, error) {
	if selected.ImageIndex == nil {
		if selected.OS+"/"+selected.Arch != platform || selected.Digest != chosen.subject || !slices.Contains(selected.Components, input.Component) {
			return "", e.New(e.CodeVerifyFailed, "image %q differs from its provenance", input.Output)
		}
		return selected.Digest, nil
	}
	children := 0
	var child delivery.ImageIndexChildBinding
	for _, candidate := range selected.ImageIndex.Children {
		if candidate.Platform == platform {
			children++
			child = candidate
		}
	}
	if children != 1 || child.ManifestDigest != chosen.subject || child.BuildDigest != chosen.buildDigest || child.Component != input.Component {
		return "", e.New(e.CodeVerifyFailed, "image index %q child for %s differs from its provenance", input.Output, platform)
	}
	return child.ManifestDigest, nil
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
