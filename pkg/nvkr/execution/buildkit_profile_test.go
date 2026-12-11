// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package execution

import (
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestValidateBuildKitCommand(t *testing.T) {
	for _, token := range []string{"", "security.insecure", "--allow-insecure-entitlement", "BUILDKITD"} {
		t.Run(token, func(t *testing.T) {
			err := ValidateBuildKitCommand([]string{"sh", "-c", "echo prefix-" + token + "-suffix"})
			if token == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			want := "[NVKR-E-INVALID-CATALOG] rootless BuildKit command contains forbidden token \"" + token + "\""
			if errorCode(err) != e.CodeInvalidCatalog || err.Error() != want {
				t.Fatalf("command refusal = %v, want %s", err, want)
			}
		})
	}
}

func TestValidateBuildKitProfiles(t *testing.T) {
	for _, test := range []struct {
		name     string
		profiles []string
		want     e.Code
	}{
		{"omitted", nil, ""},
		{"empty", []string{}, ""},
		{"known", []string{RootlessNestedBuildProfile}, ""},
		{"unknown", []string{"rootless-nested-build-v2"}, e.CodeEngineCapability},
		{"empty entry", []string{""}, e.CodeEngineCapability},
		{"repeated", []string{RootlessNestedBuildProfile, RootlessNestedBuildProfile}, e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateBuildKitProfiles(test.profiles)
			if errorCode(err) != test.want || (test.want == "" && err != nil) {
				t.Fatalf("allowlist error = %v, want %s", err, test.want)
			}
		})
	}
}

func TestValidateNestedBuildRequest(t *testing.T) {
	for _, test := range []struct {
		name, profile, component, platform, output string
		want                                       e.Code
	}{
		{"omitted", "", "", "", "", ""},
		{"amd64", RootlessNestedBuildProfile, "qcow-imager-amd64", "linux/amd64", "host-package", ""},
		{"arm64", RootlessNestedBuildProfile, "qcow-imager-arm64", "linux/arm64", "host-package", ""},
		{"unknown profile", "rootless-nested-build-v2", "qcow-imager-amd64", "linux/amd64", "host-package", e.CodeEngineCapability},
		{"OCI output", RootlessNestedBuildProfile, "qcow-imager-amd64", "linux/amd64", "oci-image", e.CodeEngineCapability},
		{"other OS", RootlessNestedBuildProfile, "qcow-imager-arm64", "darwin/arm64", "host-package", e.CodeEngineCapability},
		{"other architecture", RootlessNestedBuildProfile, "qcow-imager-riscv64", "linux/riscv64", "host-package", e.CodeEngineCapability},
		{"empty platform", RootlessNestedBuildProfile, "qcow-imager-amd64", "", "host-package", e.CodeEngineCapability},
		{"short platform", RootlessNestedBuildProfile, "qcow-imager-amd64", "bad", "host-package", e.CodeEngineCapability},
		{"missing architecture", RootlessNestedBuildProfile, "qcow-imager-amd64", "linux/", "host-package", e.CodeEngineCapability},
		{"wrong prefix", RootlessNestedBuildProfile, "qcow-imager-amd64", "xxxxx/amd64", "host-package", e.CodeEngineCapability},
		{"mismatched name", RootlessNestedBuildProfile, "qcow-imager-arm64", "linux/amd64", "host-package", e.CodeEngineCapability},
		{"other component", RootlessNestedBuildProfile, "other", "linux/amd64", "host-package", e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateNestedBuildRequest(test.profile, test.component, test.platform, test.output)
			if errorCode(err) != test.want || (test.want == "" && err != nil) {
				t.Fatalf("request error = %v, want %s", err, test.want)
			}
		})
	}
}
