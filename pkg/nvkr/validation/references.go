// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/prealloc"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const (
	// maxLaunchStringBytes bounds one argument or NAME=value binding: Linux
	// refuses a longer string (MAX_ARG_STRLEN, 128 KiB with its NUL) when the
	// container client or the container's own process starts.
	maxLaunchStringBytes = 128<<10 - 1
	// maxLaunchBytes bounds one command's arguments and environment bindings
	// together, with a NUL each: a quarter of the smallest supported host's
	// argument limit (1 MiB on macOS), leaving the rest for the container
	// client's own flags and environment.
	maxLaunchBytes = 256 << 10
)

// suiteReferences maps every reference a suite may use to its text. versions
// gives each input role's version; a role absent from it, before the version
// is known, maps to the empty string, the shortest text it can become.
func suiteReferences(r Registration, parameters, versions map[string]string) map[string]string {
	references := make(map[string]string, prealloc.Hint(len(r.Inputs), len(r.Inputs), len(parameters)))
	for role, input := range r.Inputs {
		references["inputs."+role+".path"] = path.Join(inputsPath, role, input.Output)
		references["inputs."+role+".version"] = versions[role]
	}
	for name, value := range parameters {
		references["parameters."+name] = value
	}
	return references
}

// suiteEnvironment returns the suite's NAME=value bindings in name order.
func suiteEnvironment(r Registration, references map[string]string) []string {
	environment := make([]string, 0, len(r.Environment))
	for _, name := range slices.Sorted(maps.Keys(r.Environment)) {
		environment = append(environment, name+"="+substitute(r.Environment[name], references))
	}
	return environment
}

// checkLaunchSize requires that the acquisition and test commands, each with
// the suite's environment, fit what a process launch accepts once references
// are replaced. It sums lengths without building the replaced text, so a
// refused registration costs no more than an admitted one. The executable
// reaches the container engine behind pipeline.IsolatedEntrypointFlag, which
// counts toward its argument. With unknown references mapped to the empty
// string, a refusal is certain and a pass is checked again once more values are
// known. A refusal carries code: usage for the registration or the caller's
// values, and engine-capability once a Run's versions are part of it.
func checkLaunchSize(code e.Code, r Registration, references map[string]string) error {
	environment := 0
	for name, value := range r.Environment {
		n := len(name) + 1 + substitutedLength(value, references)
		if n > maxLaunchStringBytes {
			return e.New(code, "suite %q has an argument or environment binding over %d bytes once references are replaced", r.ID, maxLaunchStringBytes)
		}
		environment += n + 1
	}
	commands := [][]string{r.Command}
	if r.Acquisition != nil {
		commands = append(commands, r.Acquisition.Command)
	}
	for _, command := range commands {
		total := environment
		for i, text := range command {
			n := substitutedLength(text, references)
			if i == 0 {
				n += len(pipeline.IsolatedEntrypointFlag)
			}
			if n > maxLaunchStringBytes {
				return e.New(code, "suite %q has an argument or environment binding over %d bytes once references are replaced", r.ID, maxLaunchStringBytes)
			}
			total += n + 1
		}
		if total > maxLaunchBytes {
			return e.New(code, "suite %q command and environment exceed %d bytes once references are replaced", r.ID, maxLaunchBytes)
		}
	}
	return nil
}

// substitutedLength returns the length substitute would return for value,
// without building it.
func substitutedLength(value string, references map[string]string) int {
	n := 0
	for {
		start := strings.Index(value, "${")
		if start < 0 {
			return n + len(value)
		}
		end := strings.IndexByte(value[start:], '}')
		if end < 0 {
			return n + len(value)
		}
		n += start + len(references[value[start+2:start+end]])
		value = value[start+end+1:]
	}
}

// substitute replaces each admitted ${inputs.<role>.path|version} and
// ${parameters.<name>} reference as plain text in one pass, so substituted
// text is never expanded again; loading refused every other ${ text.
func substitute(value string, references map[string]string) string {
	var output strings.Builder
	for {
		start := strings.Index(value, "${")
		if start < 0 {
			return output.String() + value
		}
		end := strings.IndexByte(value[start:], '}')
		if end < 0 {
			return output.String() + value
		}
		output.WriteString(value[:start])
		output.WriteString(references[value[start+2:start+end]])
		value = value[start+end+1:]
	}
}

func substituteAll(values []string, references map[string]string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, substitute(value, references))
	}
	return result
}
