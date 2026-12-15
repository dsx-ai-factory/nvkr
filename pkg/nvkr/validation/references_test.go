// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// The size check counts what substitution would produce without producing it.
func TestSubstitutedLengthMatchesSubstitution(t *testing.T) {
	references := map[string]string{"parameters.a": "value", "inputs.x.version": "", "parameters.b": "${parameters.a}"}
	for _, value := range []string{
		"", "plain", "${parameters.a}", "a${parameters.a}b${parameters.a}c", "${inputs.x.version}",
		"${parameters.b}", "${parameters.unknown}", "unterminated ${parameters.a", "$ {parameters.a}", "}${}{",
	} {
		if got, want := substitutedLength(value, references), len(substitute(value, references)); got != want {
			t.Errorf("substitutedLength(%q) = %d, substitute gives %d bytes", value, got, want)
		}
	}
}

// A refusal must not first build the oversized launch, in either path: an
// environment binding of 255 references to a 4 KiB value would expand to 1 MiB,
// and 199 arguments each just under the string limit to 24 MiB.
func TestCheckLaunchSizeDoesNotBuildTheLaunch(t *testing.T) {
	arguments := []string{"make"}
	for range 199 {
		arguments = append(arguments, strings.Repeat("${parameters.a}", 30))
	}
	references := map[string]string{"parameters.a": strings.Repeat("v", 4096)}
	for _, tc := range []struct {
		name         string
		registration Registration
	}{
		{"environment", Registration{ID: "s", Command: []string{"make"}, Environment: map[string]string{"A": strings.Repeat("${parameters.a}", 255)}}},
		// Each argument fits the string limit, so only the command's total refuses it.
		{"command", Registration{ID: "s", Command: arguments}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if allocations := testing.AllocsPerRun(5, func() { err = checkLaunchSize(e.CodeUsage, tc.registration, references) }); allocations > 10 {
				t.Fatalf("%v allocations to refuse an oversized launch", allocations)
			}
			catalogMessage(t, err, e.CodeUsage, "once references are replaced")
		})
	}
}

// Preparation asks whether a value empties a program, before the size check,
// and must answer without building the program: 8000 references to a 4 KiB
// value would expand to about 31 MiB.
func TestResolveParametersDoesNotBuildTheProgram(t *testing.T) {
	r := Registration{ID: "s", Command: []string{strings.Repeat("${parameters.a}", 8000)}, Parameters: map[string]Parameter{"a": {}}}
	supplied := map[string]string{"a": strings.Repeat("v", 4096)}
	var err error
	if allocations := testing.AllocsPerRun(5, func() { _, err = resolveParameters(r, supplied) }); allocations > 20 {
		t.Fatalf("%v allocations to refuse an oversized program", allocations)
	}
	catalogMessage(t, err, e.CodeUsage, "once references are replaced")
}
