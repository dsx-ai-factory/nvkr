// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

const (
	maxRegistrationDirectoryEntries = 1024
	maxRegistrations                = 1024
	maxRegistrationBytes            = 1 << 20
	maxRegistrationCatalogBytes     = 16 << 20
)

// Registration declares one suite's inputs, test origin, image, command and
// requirements. It is a description: loading it neither proves that its
// requirements can be met nor executes anything.
type Registration struct {
	envelope         `yaml:",inline"`
	ID               string                       `json:"id" yaml:"id"`
	Description      string                       `json:"description" yaml:"description"`
	Inputs           map[string]RegistrationInput `json:"inputs" yaml:"inputs"`
	TestOrigin       FromInput                    `json:"testOrigin" yaml:"testOrigin"`
	Image            FromInput                    `json:"image" yaml:"image"`
	WorkingDirectory string                       `json:"workingDirectory,omitempty" yaml:"workingDirectory,omitempty"`
	Acquisition      *Acquisition                 `json:"acquisition,omitempty" yaml:"acquisition,omitempty"`
	Command          []string                     `json:"command" yaml:"command"`
	Environment      map[string]string            `json:"environment,omitempty" yaml:"environment,omitempty"`
	// Parameters declares the run-scoped values the commands read, by name.
	Parameters map[string]Parameter `json:"parameters,omitempty" yaml:"parameters,omitempty"`
	Requires   Requirements         `json:"requires" yaml:"requires"`
	Timeout    string               `json:"timeout" yaml:"timeout"`
	// Results is optional; without it the verdict follows the process outcome.
	Results *Results `json:"results,omitempty" yaml:"results,omitempty"`
}

// Results declares the versioned interpreter that decides a suite's verdict
// from its output when the command exits zero. Settings that belong to one
// interpreter sit in that interpreter's own block, which it requires.
type Results struct {
	Interpreter string `json:"interpreter" yaml:"interpreter"`
	// GoTestJSON configures go-test-json/v1.
	GoTestJSON *GoTestJSONResults `json:"goTestJSON,omitempty" yaml:"goTestJSON,omitempty"`
	// JUnitXML configures junit-xml/v1.
	JUnitXML *JUnitXMLResults `json:"junitXML,omitempty" yaml:"junitXML,omitempty"`
}

// settings reports, for each interpreter's settings block, whether it is present.
func (r Results) settings() map[string]bool {
	return map[string]bool{GoTestJSONInterpreter: r.GoTestJSON != nil, JUnitXMLInterpreter: r.JUnitXML != nil}
}

// GoTestJSONResults configures go-test-json/v1: each required package needs a
// passing top-level test.
type GoTestJSONResults struct {
	RequiredPackages []string `json:"requiredPackages" yaml:"requiredPackages"`
}

// JUnitXMLResults configures junit-xml/v1: Report names the file, in the test
// command's report directory, that the command writes its JUnit XML report to.
type JUnitXMLResults struct {
	Report string `json:"report" yaml:"report"`
}

// Parameter is one run-scoped value a suite reads. Without a default, every
// invocation that selects the suite must supply it; an empty default is a value.
type Parameter struct {
	Default *string `json:"default,omitempty" yaml:"default,omitempty"`
}

// maxParameters bounds the parameters one suite declares, and so the values it records.
const maxParameters = 64

// Registration API versions. v2 adds the versionStamp and member selectors
// (ADR-24 §1); v1 keeps its NVKE CLI selection and version rules.
const (
	registrationV1 = "nvkr.dev/validator-registration/v1"
	registrationV2 = "nvkr.dev/validator-registration/v2"
)

// RegistrationInput names the exact Run output, producer component and format of one input role.
type RegistrationInput struct {
	Output    string `json:"output" yaml:"output"`
	Component string `json:"component" yaml:"component"`
	Format    string `json:"format" yaml:"format"`
	// VersionStamp (v2) names the producer's rendered stamp that
	// ${inputs.<role>.version} expands to. It is required when that is read.
	// Like Parameter.Default it is a pointer, so a present but empty selector
	// is refused rather than read as omitted.
	VersionStamp *string `json:"versionStamp,omitempty" yaml:"versionStamp,omitempty"`
	// Member (v2) names the attributed member to stage, exactly: patterns are
	// not expanded. Without it the producer must attribute exactly one member.
	Member *string `json:"member,omitempty" yaml:"member,omitempty"`
}

// FromInput derives a value from the named input role's producer.
type FromInput struct {
	FromInput string `json:"fromInput" yaml:"fromInput"`
}

// Acquisition is optional dependency preparation, declared separately from the test command.
type Acquisition struct {
	Command []string `json:"command" yaml:"command"`
}

// Requirements are declared needs; a TestEnvironment must satisfy them before any build.
type Requirements struct {
	Platforms    []string `json:"platforms" yaml:"platforms"`
	Capabilities []string `json:"capabilities,omitempty" yaml:"capabilities,omitempty"`
}

var (
	environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,255}$`)
	inputReference  = regexp.MustCompile(`^inputs\.([a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?)\.(path|version)$`)
	// parameterName is a lowercase letter followed by at most 62 letters and digits.
	parameterName      = regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,62}$`)
	parameterReference = regexp.MustCompile(`^parameters\.([a-z][A-Za-z0-9]{0,62})$`)
	goPackage          = regexp.MustCompile(`^[A-Za-z0-9._~+-]+(?:/[A-Za-z0-9._~+-]+)*$`)
)

// validate checks one decoded registration against the identity derived from its path.
func (r *Registration) validate(id string) error {
	if (r.APIVersion != registrationV1 && r.APIVersion != registrationV2) || r.Kind != "ValidatorRegistration" {
		return usage("unsupported registration apiVersion or kind")
	}
	if !validID(r.ID) || r.ID != id {
		return e.New(e.CodeUsage, "registration id must equal its catalog path identity %q", id)
	}
	if !validText(r.Description) {
		return usage("registration requires a safe description")
	}
	if len(r.Inputs) == 0 || len(r.Inputs) > 64 {
		return usage("registration requires 1..64 input roles")
	}
	for _, role := range slices.Sorted(maps.Keys(r.Inputs)) {
		input := r.Inputs[role]
		if !segment.MatchString(role) || !safetext.Valid(input.Output, 256, false) || !validText(input.Component) || !validText(input.Format) {
			return usage("invalid registration input role")
		}
		if r.APIVersion == registrationV1 && (input.VersionStamp != nil || input.Member != nil) {
			return e.New(e.CodeUsage, "input role %q: versionStamp and member require %s", role, registrationV2)
		}
		if (input.VersionStamp != nil && *input.VersionStamp == "") || (input.Member != nil && *input.Member == "") {
			return e.New(e.CodeUsage, "input role %q: an empty versionStamp or member names nothing; omit it instead", role)
		}
		if input.VersionStamp != nil && !environmentName.MatchString(*input.VersionStamp) {
			return e.New(e.CodeUsage, "input role %q versionStamp must be a stamp name", role)
		}
		// A member is a name, matched exactly, so surrounding space can never match.
		if member := input.Member; member != nil && (!safetext.Valid(*member, 256, false) || strings.TrimSpace(*member) != *member) {
			return e.New(e.CodeUsage, "input role %q member must be a name of at most 256 bytes without surrounding space", role)
		}
		// A v2 image is staged whole, as an archive named by its version tag.
		// v1 admits no image, which admission refuses.
		if r.APIVersion == registrationV2 && input.Format == lifecycle.OutputOCI && (input.VersionStamp == nil || input.Member != nil) {
			return e.New(e.CodeUsage, "image input role %q requires a versionStamp and has no member", role)
		}
	}
	if _, ok := r.Inputs[r.TestOrigin.FromInput]; !ok {
		return usage("testOrigin must name a declared input role")
	}
	if _, ok := r.Inputs[r.Image.FromInput]; !ok {
		return usage("image must name a declared input role")
	}
	if r.WorkingDirectory != "" && !relativeDirectory(r.WorkingDirectory) {
		return usage("workingDirectory must be a clean relative path within the test origin")
	}
	if len(r.Parameters) > maxParameters {
		return e.New(e.CodeUsage, "registration declares more than %d parameters", maxParameters)
	}
	for _, name := range slices.Sorted(maps.Keys(r.Parameters)) {
		if !parameterName.MatchString(name) {
			return usage("parameter names must be a lowercase letter followed by at most 62 letters and digits")
		}
		if value := r.Parameters[name].Default; value != nil && !validParameterValue(*value) {
			return e.New(e.CodeUsage, "parameter %q default must be printable text of at most 4096 bytes", name)
		}
	}
	if !r.validCommand(r.Command) {
		return usage("command requires 1..256 safe, non-empty arguments with declared input and parameter references")
	}
	if r.Acquisition != nil && !r.validCommand(r.Acquisition.Command) {
		return usage("acquisition command requires 1..256 safe, non-empty arguments with declared input and parameter references")
	}
	// Acquisition runs without inputs, so no staged input path exists for it.
	if r.Acquisition != nil && slices.ContainsFunc(r.Acquisition.Command, referencesPath) {
		return usage("acquisition command cannot reference an input path; acquisition runs without inputs")
	}
	if len(r.Environment) > 256 {
		return usage("registration environment exceeds 256 bindings")
	}
	for _, name := range slices.Sorted(maps.Keys(r.Environment)) {
		value := r.Environment[name]
		if !environmentName.MatchString(name) || !safetext.Valid(value, 4096, true) || !r.validReferences(value) {
			return e.New(e.CodeUsage, "invalid environment binding %q", name)
		}
	}
	// A v2 version reference expands to one named stamp, so the role must name it.
	if r.APIVersion == registrationV2 {
		for _, role := range slices.Sorted(maps.Keys(r.versionReads())) {
			if r.Inputs[role].VersionStamp == nil {
				return e.New(e.CodeUsage, "input role %q is read as ${inputs.%s.version} but declares no versionStamp", role, role)
			}
		}
	}
	if !validList(r.Requires.Platforms, false, func(p string) bool {
		system, arch, ok := strings.Cut(p, "/")
		return ok && segment.MatchString(system) && segment.MatchString(arch)
	}) {
		return usage("requires.platforms requires 1..64 unique os/arch values")
	}
	if !validList(r.Requires.Capabilities, true, segment.MatchString) {
		return usage("requires.capabilities requires unique lowercase names")
	}
	timeout, err := time.ParseDuration(r.Timeout)
	if err != nil || timeout <= 0 {
		return usage("timeout requires a positive duration")
	}
	if r.Results != nil {
		interpreter, known := resultInterpreters[r.Results.Interpreter]
		if !known {
			return usage("results.interpreter must be one of " + strings.Join(slices.Sorted(maps.Keys(resultInterpreters)), ", "))
		}
		settings := r.Results.settings()
		for _, owner := range slices.Sorted(maps.Keys(settings)) {
			if settings[owner] && owner != r.Results.Interpreter {
				return usage("results holds settings of " + owner + ", which is not its interpreter")
			}
		}
		if err := interpreter.check(*r.Results); err != nil {
			return err
		}
	}
	// Its literal text alone must already fit a process launch.
	if err := checkLaunchSize(e.CodeUsage, *r, suiteReferences(*r, nil, nil)); err != nil {
		return err
	}
	sort.Strings(r.Requires.Platforms)
	sort.Strings(r.Requires.Capabilities)
	return nil
}

// validGoPackage admits a Go package path; Go has no path element . or ..
func validGoPackage(p string) bool {
	return len(p) <= 256 && goPackage.MatchString(p) &&
		!slices.ContainsFunc(strings.Split(p, "/"), func(element string) bool { return element == "." || element == ".." })
}

// validParameterValue admits a parameter value or default under the policy
// for environment values: printable text, which the empty string is, that
// cannot reorder, hide or split what an operator reads in the record.
func validParameterValue(value string) bool {
	return safetext.Valid(value, 4096, true)
}

// validReferences admits only ${inputs.<declared role>.path|version} and
// ${parameters.<declared name>}; other text is literal.
func (r *Registration) validReferences(value string) bool {
	for {
		start := strings.Index(value, "${")
		if start < 0 {
			return true
		}
		end := strings.IndexByte(value[start:], '}')
		if end < 0 {
			return false
		}
		reference := value[start+2 : start+end]
		if match := inputReference.FindStringSubmatch(reference); match != nil {
			if _, ok := r.Inputs[match[1]]; !ok {
				return false
			}
		} else if match := parameterReference.FindStringSubmatch(reference); match != nil {
			if _, ok := r.Parameters[match[1]]; !ok {
				return false
			}
		} else {
			return false
		}
		value = value[start+end+1:]
	}
}

// referencesPath reports whether an already validated value contains an
// ${inputs.<role>.path} reference.
func referencesPath(value string) bool {
	return slices.ContainsFunc(inputReferences(value), func(match []string) bool { return match[2] == "path" })
}

// inputReferences returns each ${inputs.<role>.path|version} in value as
// {reference, role, field}.
func inputReferences(value string) [][]string {
	var matches [][]string
	for {
		start := strings.Index(value, "${")
		if start < 0 {
			return matches
		}
		end := strings.IndexByte(value[start:], '}')
		if end < 0 {
			return matches
		}
		if match := inputReference.FindStringSubmatch(value[start+2 : start+end]); match != nil {
			matches = append(matches, match)
		}
		value = value[start+end+1:]
	}
}

// versionReads returns the input roles whose version a command or
// environment binding reads.
func (r *Registration) versionReads() map[string]bool {
	values := slices.Clone(r.Command)
	if r.Acquisition != nil {
		values = append(values, r.Acquisition.Command...)
	}
	for _, value := range r.Environment {
		values = append(values, value)
	}
	roles := map[string]bool{}
	for _, value := range values {
		for _, match := range inputReferences(value) {
			if match[2] == "version" {
				roles[match[1]] = true
			}
		}
	}
	return roles
}

func relativeDirectory(dir string) bool {
	return pathText(dir) && !strings.HasPrefix(dir, "/") && !strings.Contains(dir, "\\") && path.Clean(dir) == dir &&
		dir != "." && dir != ".." && !strings.HasPrefix(dir, "../")
}

func (r *Registration) validCommand(arguments []string) bool {
	if len(arguments) == 0 || len(arguments) > 256 {
		return false
	}
	for _, argument := range arguments {
		if !validText(argument) || !r.validReferences(argument) {
			return false
		}
	}
	return true
}

func validList(values []string, allowEmpty bool, valid func(string) bool) bool {
	if (!allowEmpty && len(values) == 0) || len(values) > 64 || !unique(values) {
		return false
	}
	for _, value := range values {
		if !valid(value) {
			return false
		}
	}
	return true
}

// Registrations holds validated registrations discovered beneath one catalog directory.
type Registrations struct {
	entries map[string]Registration
	// documents maps each registration ID to the hex SHA-256 of the exact file
	// bytes it was decoded from, so a validation can record which version of the
	// registration it used.
	documents map[string]string
}

// LoadRegistrations discovers {repository}/{suite-group}/{suite}.yaml beneath
// path through one held directory. Any other entry, symlink or invalid
// document fails the whole catalog. It performs no acquisition or execution.
func LoadRegistrations(ctx context.Context, path string) (*Registrations, error) {
	if ctx == nil {
		return nil, usage("validator catalog requires context")
	}
	if !pathText(path) {
		return nil, usage("validator catalog requires a directory path")
	}
	// Cleaning drops a trailing separator or dot, which would otherwise make
	// the final component follow a symlink; the root open then refuses links.
	root, err := openCatalogRoot(ctx, filepath.Clean(path))
	if err != nil {
		return nil, configurationError(ctx, err, "opening validator catalog")
	}
	defer func() { _ = root.Close() }()
	return loadRegistrationRoot(ctx, root)
}

func loadRegistrationRoot(ctx context.Context, root *catalogRoot) (*Registrations, error) {
	list := func(dir string) ([]string, error) {
		names, err := root.names(ctx, dir, maxRegistrationDirectoryEntries)
		if err != nil {
			return nil, configurationError(ctx, err, "listing validator catalog")
		}
		if len(names) == 0 && dir == "" {
			return nil, usage("validator catalog has no registrations")
		}
		if len(names) == 0 {
			return nil, e.New(e.CodeUsage, "validator catalog directory %q is empty", dir)
		}
		return names, nil
	}
	result := &Registrations{entries: map[string]Registration{}, documents: map[string]string{}}
	budget := maxRegistrationCatalogBytes
	repositories, err := list("")
	if err != nil {
		return nil, err
	}
	for _, repository := range repositories {
		if !segment.MatchString(repository) {
			return nil, e.New(e.CodeUsage, "invalid repository directory %q", repository)
		}
		groups, err := list(repository)
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			if !segment.MatchString(group) {
				return nil, e.New(e.CodeUsage, "invalid suite group directory %q", repository+"/"+group)
			}
			files, err := list(repository + "/" + group)
			if err != nil {
				return nil, err
			}
			for _, file := range files {
				suite, ok := strings.CutSuffix(file, ".yaml")
				relative := repository + "/" + group + "/" + file
				if !ok || !segment.MatchString(suite) {
					return nil, e.New(e.CodeUsage, "catalog entry %q must be a <suite>.yaml registration", relative)
				}
				if len(result.entries) == maxRegistrations {
					return nil, usage("validator catalog exceeds its registration limit")
				}
				raw, err := root.read(ctx, relative, maxRegistrationBytes)
				if err != nil {
					return nil, configurationError(ctx, err, "reading validator registration")
				}
				if budget -= len(raw); budget < 0 {
					return nil, usage("validator catalog exceeds its byte limit")
				}
				var registration Registration
				if err := decodeDocument(raw, &registration); err != nil {
					return nil, e.Wrap(e.CodeUsage, err, "registration %q", relative)
				}
				if err := registration.validate(repository + "/" + group + "/" + suite); err != nil {
					return nil, e.Wrap(e.CodeUsage, err, "registration %q", relative)
				}
				result.entries[registration.ID] = registration
				result.documents[registration.ID] = blobDigest(raw)
			}
		}
	}
	return result, nil
}

// List returns detached registrations in ID order.
func (c *Registrations) List() []Registration {
	ids := slices.Sorted(maps.Keys(c.entries))
	result := make([]Registration, 0, len(ids))
	for _, id := range ids {
		result = append(result, c.entries[id].detached())
	}
	return result
}

// Describe requires an exact registration ID; parent paths and aliases are not accepted.
func (c *Registrations) Describe(id string) (Registration, error) {
	r, ok := c.entries[id]
	if !ok {
		return Registration{}, e.New(e.CodeUnsupported, "unknown validator %q", id)
	}
	return r.detached(), nil
}

// clonedText copies an optional string, so a detached registration shares none.
func clonedText(value *string) *string {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func (r Registration) detached() Registration {
	if r.Inputs != nil {
		inputs := make(map[string]RegistrationInput, len(r.Inputs))
		for role, input := range r.Inputs {
			input.VersionStamp, input.Member = clonedText(input.VersionStamp), clonedText(input.Member)
			inputs[role] = input
		}
		r.Inputs = inputs
	}
	r.Command = slices.Clone(r.Command)
	if r.Acquisition != nil {
		r.Acquisition = &Acquisition{Command: slices.Clone(r.Acquisition.Command)}
	}
	r.Environment = maps.Clone(r.Environment)
	if r.Parameters != nil {
		parameters := make(map[string]Parameter, len(r.Parameters))
		for name, parameter := range r.Parameters {
			parameter.Default = clonedText(parameter.Default)
			parameters[name] = parameter
		}
		r.Parameters = parameters
	}
	r.Requires.Platforms = slices.Clone(r.Requires.Platforms)
	r.Requires.Capabilities = slices.Clone(r.Requires.Capabilities)
	if r.Results != nil {
		results := Results{Interpreter: r.Results.Interpreter}
		if r.Results.GoTestJSON != nil {
			results.GoTestJSON = &GoTestJSONResults{RequiredPackages: slices.Clone(r.Results.GoTestJSON.RequiredPackages)}
		}
		if r.Results.JUnitXML != nil {
			junit := *r.Results.JUnitXML
			results.JUnitXML = &junit
		}
		r.Results = &results
	}
	return r
}
