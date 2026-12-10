// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func carrierEnvironment() Environment {
	return Environment{APIVersion: EnvironmentAPIVersion, Kind: EnvironmentKind, Metadata: Metadata{Name: "carrier"},
		UtilityPlatform: "linux/amd64", UtilityContainer: "busybox@sha256:" + strings.Repeat("a", 64)}
}

func TestGitHubCarrierAdmission(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*Environment)
		valid bool
	}{
		{"omitted", func(*Environment) {}, true},
		{"build only", func(v *Environment) { v.GitHubCarrier = GitHubCarrierPlatformToken }, true},
		{"job token publication", func(v *Environment) {
			v.GitHubCarrier = GitHubCarrierPlatformToken
			v.Publication = &Publication{RepositoryPrefix: "ghcr.io/example/source/releases", CredentialRef: "github:GITHUB_TOKEN"}
		}, true},
		{"unknown", func(v *Environment) { v.GitHubCarrier = "unknown" }, false},
		{"independent writer", func(v *Environment) {
			v.GitHubCarrier = GitHubCarrierPlatformToken
			v.Publication = &Publication{RepositoryPrefix: "ghcr.io/example/source/releases", CredentialRef: ProductionRegistryWriteCredential}
		}, false},
		{"anonymous publication", func(v *Environment) {
			v.GitHubCarrier = GitHubCarrierPlatformToken
			v.Publication = &Publication{RepositoryPrefix: "ghcr.io/example/source/releases", CredentialRef: "github:GITHUB_TOKEN", Anonymous: true}
		}, false},
		{"plain HTTP publication", func(v *Environment) {
			v.GitHubCarrier = GitHubCarrierPlatformToken
			v.Publication = &Publication{RepositoryPrefix: "ghcr.io/example/source/releases", CredentialRef: "github:GITHUB_TOKEN", PlainHTTP: true}
		}, false},
		{"non-GHCR publication", func(v *Environment) {
			v.GitHubCarrier = GitHubCarrierPlatformToken
			v.Publication = &Publication{RepositoryPrefix: "registry.example/source/releases", CredentialRef: "github:GITHUB_TOKEN"}
		}, false},
		{"local", func(v *Environment) {
			v.GitHubCarrier = GitHubCarrierPlatformToken
			v.LocalPublication = &LocalPublication{}
		}, false},
		{"gitlab", func(v *Environment) { v.GitHubCarrier = GitHubCarrierPlatformToken; v.GitLab = &GitLab{} }, false},
		{"tekton", func(v *Environment) { v.GitHubCarrier = GitHubCarrierPlatformToken; v.Tekton = &TektonExecution{} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := carrierEnvironment()
			tc.edit(&v)
			err := v.Validate()
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
				t.Fatalf("got %v, want engine capability", err)
			}
		})
	}
}

func TestGitHubCarrierIdentityAndEngine(t *testing.T) {
	v := carrierEnvironment()
	before, err := v.Digest()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := canonical.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("githubCarrier")) {
		t.Fatal("omitted profile changed canonical bytes")
	}
	v.GitHubCarrier = GitHubCarrierPlatformToken
	after, err := v.Clone().Digest()
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("carrier is not bound to Environment identity")
	}
	for _, engine := range []string{"github", "local", "gitlab", "tekton"} {
		t.Run(engine, func(t *testing.T) {
			err := v.ValidateGitHubCarrier(engine)
			if engine == "github" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
				t.Fatalf("got %v, want engine capability", err)
			}
		})
	}
}
