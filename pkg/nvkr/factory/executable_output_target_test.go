// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
)

func TestExecutableOutputOwnsTarget(t *testing.T) {
	for _, test := range []struct {
		name      string
		platforms []string
		target    string
		want      bool
	}{
		{"native bare name", nil, "cli", true},
		{"native other name", nil, "other", false},
		{"native child name", nil, "cli/linux/amd64", false},
		{"index bare name", []string{"linux/amd64", "linux/arm64"}, "cli", false},
		{"index amd64 child", []string{"linux/amd64", "linux/arm64"}, "cli/linux/amd64", true},
		{"index arm64 child", []string{"linux/amd64", "linux/arm64"}, "cli/linux/arm64", true},
		{"index undeclared child", []string{"linux/amd64"}, "cli/linux/arm64", false},
		{"index other output", []string{"linux/amd64"}, "other/linux/amd64", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			output := authored.DefinitionOutput{Name: "cli", Platforms: test.platforms}
			if got := executableOutputOwnsTarget(output, test.target); got != test.want {
				t.Fatalf("target %q ownership = %t, want %t", test.target, got, test.want)
			}
		})
	}
}
