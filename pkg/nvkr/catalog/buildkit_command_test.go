// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func TestBuildKitCommandAdmission(t *testing.T) {
	for _, profile := range []string{"", execution.RootlessNestedBuildProfile} {
		for _, token := range []string{"security.insecure", "--allow-insecure-entitlement", "BUILDKITD"} {
			t.Run(profile+"/"+token, func(t *testing.T) {
				component := goodComponent()
				component.BuilderType, component.OutputType = BuilderBuildKit, "oci-image"
				component.BuildKitProfile = profile
				if profile != "" {
					component.OutputType = "host-package"
				}
				if err := validateComponent("qcow-imager-amd64", component); err != nil {
					t.Fatal(err)
				}
				component.BuildCommand = []string{"sh", "-c", "echo " + token}
				err := validateComponent("qcow-imager-amd64", component)
				if codeOf(err) != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "rootless BuildKit command contains forbidden token") {
					t.Fatalf("catalog accepted forbidden command: %v", err)
				}
			})
		}
	}
}
