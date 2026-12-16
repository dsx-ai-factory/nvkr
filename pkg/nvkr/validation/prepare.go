// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// testEnvironment declares what a validation run may use. Only the built-in
// local environment exists; any other name is refused rather than defaulted.
type testEnvironment struct {
	name         string
	capabilities []string
}

var testEnvironments = map[string]testEnvironment{
	"local": {name: "local", capabilities: []string{"docker"}},
}

// executorPlatforms are the container platforms the suite executor runs.
var executorPlatforms = []string{"linux/amd64", "linux/arm64"}

// PreparedValidation is an accepted, frozen selection: ordered suites, their
// exact source-document digests and the admitted test environment. Preparing
// performs no build, Run access or execution.
type PreparedValidation struct {
	environment testEnvironment
	suites      []PreparedSuite
}

// PreparedSuite is one selected registration, its source-document SHA-256 and
// the parameter values it receives: those it declares, supplied or defaulted.
type PreparedSuite struct {
	Registration
	DocumentSHA256  string
	ParameterValues map[string]string
}

// ParameterValue is one run-scoped value supplied for an invocation.
type ParameterValue struct {
	Name, Value string
}

// Prepare loads the catalog, resolves selections in order, admits every
// selected suite against the named test environment and the executor, and
// resolves each suite's parameter values from those supplied.
func Prepare(ctx context.Context, catalog string, selections []string, environment string, parameters []ParameterValue) (*PreparedValidation, error) {
	if ctx == nil {
		return nil, usage("validation requires context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "validation canceled before preparation")
	}
	if environment == "" {
		return nil, usage("validation requires a test environment")
	}
	selected, ok := testEnvironments[environment]
	if !ok {
		return nil, e.New(e.CodeUnsupported, "unknown test environment %q", environment)
	}
	registrations, err := LoadRegistrations(ctx, catalog)
	if err != nil {
		return nil, err
	}
	ids, err := registrations.resolve(selections)
	if err != nil {
		return nil, err
	}
	supplied, err := suppliedParameters(parameters)
	if err != nil {
		return nil, err
	}
	declared := map[string]bool{}
	for _, id := range ids {
		r := registrations.entries[id]
		if err := admitSuite(r, selected); err != nil {
			return nil, e.Wrap(e.CodeEngineCapability, err, "suite %q", id)
		}
		for name := range r.Parameters {
			declared[name] = true
		}
	}
	// A misspelled name would otherwise run a suite on its default unnoticed.
	for _, name := range slices.Sorted(maps.Keys(supplied)) {
		if !declared[name] {
			return nil, e.New(e.CodeUsage, "no selected suite declares parameter %q", name)
		}
	}
	prepared := &PreparedValidation{environment: selected}
	for _, id := range ids {
		r := registrations.entries[id]
		values, err := resolveParameters(r, supplied)
		if err != nil {
			return nil, err
		}
		prepared.suites = append(prepared.suites, PreparedSuite{Registration: r.detached(), DocumentSHA256: registrations.documents[id], ParameterValues: values})
	}
	return prepared, nil
}

// suppliedParameters checks the supplied values by name. A refusal never
// repeats a value, and names the parameter only when its name is valid.
func suppliedParameters(parameters []ParameterValue) (map[string]string, error) {
	supplied := make(map[string]string, len(parameters))
	for _, parameter := range parameters {
		if !parameterName.MatchString(parameter.Name) {
			return nil, usage("parameter names must be a lowercase letter followed by at most 62 letters and digits")
		}
		if _, repeated := supplied[parameter.Name]; repeated {
			return nil, e.New(e.CodeUsage, "parameter %q is given more than once", parameter.Name)
		}
		if !validParameterValue(parameter.Value) {
			return nil, e.New(e.CodeUsage, "parameter %q value must be printable text of at most 4096 bytes", parameter.Name)
		}
		supplied[parameter.Name] = parameter.Value
	}
	return supplied, nil
}

// resolveParameters gives a suite each name it declares, supplied or else
// defaulted, and nothing else.
func resolveParameters(r Registration, supplied map[string]string) (map[string]string, error) {
	if len(r.Parameters) == 0 {
		return nil, nil
	}
	values := make(map[string]string, len(r.Parameters))
	for _, name := range slices.Sorted(maps.Keys(r.Parameters)) {
		value, ok := supplied[name]
		if !ok {
			if r.Parameters[name].Default == nil {
				return nil, e.New(e.CodeUsage, "suite %q requires parameter %q", r.ID, name)
			}
			value = *r.Parameters[name].Default
		}
		values[name] = value
	}
	// The program a command runs cannot be empty. Input paths and versions are
	// never empty, so only parameters can empty it, and that is known before
	// any build; the role name stands in for a version not yet known.
	present := make(map[string]string, len(r.Inputs))
	for role := range r.Inputs {
		present[role] = role
	}
	references := suiteReferences(r, values, present)
	if substitutedLength(r.Command[0], references) == 0 || (r.Acquisition != nil && substitutedLength(r.Acquisition.Command[0], references) == 0) {
		return nil, e.New(e.CodeUsage, "suite %q parameters leave a command without a program", r.ID)
	}
	// Input versions are not known yet; binding checks again with them.
	if err := checkLaunchSize(e.CodeUsage, r, suiteReferences(r, values, nil)); err != nil {
		return nil, err
	}
	return values, nil
}

// resolve expands exact IDs and parent paths in argument order, keeping the
// first occurrence of each suite. Parent paths expand in ID order.
func (c *Registrations) resolve(selections []string) ([]string, error) {
	if len(selections) == 0 {
		return nil, usage("validation requires at least one selection")
	}
	all := slices.Sorted(func(yield func(string) bool) {
		for id := range c.entries {
			if !yield(id) {
				return
			}
		}
	})
	var ids []string
	seen := map[string]bool{}
	for _, selection := range selections {
		parts := strings.Split(selection, "/")
		// Segments may repeat (nvke/nvkectl/nvkectl); each must be a valid name.
		if len(parts) > 3 || slices.ContainsFunc(parts, func(p string) bool { return !segment.MatchString(p) }) {
			return nil, e.New(e.CodeUsage, "selection %q must be a suite ID or parent path", selection)
		}
		var matches []string
		if len(parts) == 3 {
			if _, ok := c.entries[selection]; ok {
				matches = []string{selection}
			}
		} else {
			for _, id := range all {
				if strings.HasPrefix(id, selection+"/") {
					matches = append(matches, id)
				}
			}
		}
		if len(matches) == 0 {
			return nil, e.New(e.CodeUnsupported, "no validator matches selection %q", selection)
		}
		for _, id := range matches {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

// imageRepositoryComponent is the distribution reference grammar's path
// component, which containerd applies when it imports an archive's name.
var imageRepositoryComponent = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*$`)

// admitSuite refuses requirements the environment or executor cannot meet.
// The executor stages executables and single-platform images, of any
// component, and each output name must be one file name it can stage.
func admitSuite(r Registration, environment testEnvironment) error {
	for _, capability := range r.Requires.Capabilities {
		if !slices.Contains(environment.capabilities, capability) {
			return e.New(e.CodeEngineCapability, "test environment %q does not provide capability %q", environment.name, capability)
		}
	}
	for _, platform := range r.Requires.Platforms {
		if !slices.Contains(executorPlatforms, platform) {
			return e.New(e.CodeEngineCapability, "executor does not support platform %q", platform)
		}
	}
	for _, role := range slices.Sorted(maps.Keys(r.Inputs)) {
		input := r.Inputs[role]
		if input.Format != lifecycle.OutputExecutable && input.Format != lifecycle.OutputOCI {
			return e.New(e.CodeEngineCapability, "input role %q format %q cannot be staged; the executor stages executables and images", role, input.Format)
		}
		// Definition output names are single file names, staged as /inputs/<role>/<output>.
		if !definition.ValidName(input.Output) {
			return e.New(e.CodeEngineCapability, "input role %q output %q is not a Definition output name", role, input.Output)
		}
		// An image is named after its output in the archive it is staged as, so
		// the output must be a repository path component importers accept.
		if input.Format == lifecycle.OutputOCI && !imageRepositoryComponent.MatchString(input.Output) {
			return e.New(e.CodeEngineCapability, "input role %q output %q cannot name an image repository", role, input.Output)
		}
	}
	return nil
}

// Environment returns the admitted test environment's name.
func (p *PreparedValidation) Environment() string { return p.environment.name }

// Suites returns detached prepared suites in selection order.
func (p *PreparedValidation) Suites() []PreparedSuite {
	result := make([]PreparedSuite, 0, len(p.suites))
	for _, suite := range p.suites {
		suite.Registration = suite.detached()
		suite.ParameterValues = maps.Clone(suite.ParameterValues)
		result = append(result, suite)
	}
	return result
}
