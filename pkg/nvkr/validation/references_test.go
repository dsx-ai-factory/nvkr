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

// A refusal must not first build the oversized launch: 199 arguments of 255
// references to a 4 KiB value would expand to about 200 MiB.
func TestCheckLaunchSizeDoesNotBuildTheLaunch(t *testing.T) {
	r := Registration{ID: "s", Command: []string{"make"}, Environment: map[string]string{"A": strings.Repeat("${parameters.a}", 255)}}
	for range 199 {
		r.Command = append(r.Command, strings.Repeat("${parameters.a}", 255))
	}
	references := map[string]string{"parameters.a": strings.Repeat("v", 4096)}
	var err error
	if allocations := testing.AllocsPerRun(5, func() { err = checkLaunchSize(e.CodeUsage, r, references) }); allocations > 10 {
		t.Fatalf("%v allocations to refuse an oversized launch", allocations)
	}
	catalogMessage(t, err, e.CodeUsage, "once references are replaced")
}
