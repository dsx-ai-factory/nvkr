// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestOutputRuntimeToolsRejectsAmbiguousOriginalOwners(t *testing.T) {
	for _, tc := range []struct {
		name, secondName, secondDigest string
		code                           e.Code
	}{
		{"one owner shared", "first", "a", ""},
		{"two equal logical owners", "second", "a", e.CodeEngineCapability},
		{"two distinct logical owners", "second", "b", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := definition.DefinitionOutput{Name: "disk", Platform: "linux/amd64", Format: definition.OutputDiskImage, RuntimeTools: map[string]string{"image": "first", "agent": tc.secondName}}
			tools := []InternalToolPlan{{Name: "first", Format: definition.OutputOCI, Platform: output.Platform, Component: "runtime", BuildDigest: "sha256:" + strings.Repeat("a", 64)}}
			if tc.secondName != "first" {
				tools = append(tools, InternalToolPlan{Name: tc.secondName, Format: definition.OutputOCI, Platform: output.Platform, Component: "runtime", BuildDigest: "sha256:" + strings.Repeat(tc.secondDigest, 64)})
			}
			selected, err := outputRuntimeTools(output, tools)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				if selected != nil {
					t.Fatal("ambiguous selection returned partial bindings")
				}
				return
			}
			if err != nil || len(selected) != 2 {
				t.Fatalf("selection/error = %v/%v", selected, err)
			}
		})
	}
}
