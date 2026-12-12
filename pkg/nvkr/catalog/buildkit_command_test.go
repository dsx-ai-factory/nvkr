// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"fmt"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func TestBuildKitCommandAdmission(t *testing.T) {
	for _, profile := range []string{"", execution.RootlessNestedBuildProfile} {
		for _, token := range []string{"security.insecure", "--allow-insecure-entitlement", "BUILDKITD"} {
			for _, field := range []string{"buildCommand", "buildCommandByPlatform"} {
				t.Run(profile+"/"+token+"/"+field, func(t *testing.T) {
					component := goodComponent()
					component.BuilderType, component.OutputType = BuilderBuildKit, "oci-image"
					component.BuildKitProfile = profile
					if profile != "" {
						component.OutputType = "host-package"
					}
					if err := validateComponent("qcow-imager-amd64", component); err != nil {
						t.Fatal(err)
					}
					command := []string{"buildctl", "build", "--allow", token}
					if field == "buildCommand" {
						component.BuildCommand = command
					} else {
						component.BuildCommandByPlatform = map[string][]string{"linux/amd64": command}
					}
					err := validateComponent("qcow-imager-amd64", component)
					if token == "security.insecure" && profile != "" {
						if err != nil {
							t.Fatal(err)
						}
						return
					}
					want := fmt.Sprintf("[NVKR-E-INVALID-CATALOG] rootless BuildKit command for %q contains forbidden token %q", "qcow-imager-amd64", token)
					if codeOf(err) != e.CodeInvalidCatalog || err.Error() != want {
						t.Fatalf("catalog refusal = %v, want %s", err, want)
					}
				})
			}
		}
	}
}

func TestBuildKitPlatformCommandOrder(t *testing.T) {
	component := goodComponent()
	component.BuilderType, component.OutputType = BuilderBuildKit, "oci-image"
	component.Platforms = []string{"linux/amd64", "linux/arm64"}
	component.BuildCommandByPlatform = map[string][]string{
		"linux/arm64": {"BUILDKITD"},
		"linux/amd64": {"--allow-insecure-entitlement"},
	}
	err := validateComponent("producer", component)
	want := "[NVKR-E-INVALID-CATALOG] rootless BuildKit command for \"producer\" contains forbidden token \"--allow-insecure-entitlement\""
	if codeOf(err) != e.CodeInvalidCatalog || err.Error() != want {
		t.Fatalf("platform command order = %v, want %s", err, want)
	}
}
