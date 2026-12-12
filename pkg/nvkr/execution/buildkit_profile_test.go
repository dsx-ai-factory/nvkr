// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package execution

import (
	"fmt"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestValidateBuildKitCommand(t *testing.T) {
	for _, test := range []struct {
		name    string
		command []string
		token   string
	}{
		{"benign", []string{"buildctl-daemonless.sh", "build", "--frontend", "dockerfile.v0", "--local", "context=.", "--local", "dockerfile=.", "--output", "type=oci,dest=/out/image.tar"}, ""},
		{"security", []string{"buildctl", "build", "--allow", "security.insecure"}, "security.insecure"},
		{"security-case", []string{"SECURITY.INSECURE"}, "security.insecure"},
		{"security-quoted", []string{"sh", "-c", "buildctl build --allow 'security.insecure'"}, "security.insecure"},
		{"security-equals", []string{"--allow=security.insecure"}, "security.insecure"},
		{"entitlement", []string{"--allow-insecure-entitlement"}, "--allow-insecure-entitlement"},
		{"entitlement-case", []string{"--Allow-Insecure-Entitlement"}, "--allow-insecure-entitlement"},
		{"entitlement-quoted", []string{"sh", "-c", "daemon '--allow-insecure-entitlement' network.host"}, "--allow-insecure-entitlement"},
		{"entitlement-equals", []string{"--allow-insecure-entitlement=network.host"}, "--allow-insecure-entitlement"},
		{"daemon", []string{"BUILDKITD"}, "BUILDKITD"},
		{"daemon-case", []string{"buildkitd"}, "BUILDKITD"},
		{"daemon-quoted", []string{"sh", "-c", "'buildkitd'"}, "BUILDKITD"},
		{"daemon-equals", []string{"BUILDKITD_FLAGS=1"}, "BUILDKITD"},
	} {
		for _, allow := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/allow=%t", test.name, allow), func(t *testing.T) {
				err := ValidateBuildKitCommand("producer", test.command, allow)
				if test.token == "" || test.token == "security.insecure" && allow {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				want := fmt.Sprintf("[NVKR-E-INVALID-CATALOG] rootless BuildKit command for %q contains forbidden token %q", "producer", test.token)
				if errorCode(err) != e.CodeInvalidCatalog || err.Error() != want {
					t.Fatalf("command refusal = %v, want %s", err, want)
				}
			})
		}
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
