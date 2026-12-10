// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestQualificationResultsEnvironmentAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, engine string
		edit         func(*Environment)
		code         e.Code
	}{
		{"github", "github", func(*Environment) {}, ""},
		{"local", "local", func(*Environment) {}, e.CodeEngineCapability},
		{"tekton", "tekton", func(*Environment) {}, e.CodeEngineCapability},
		{"gitlab", "gitlab", func(*Environment) {}, e.CodeEngineCapability},
		{"development", "github", func(x *Environment) { x.GitHubDevelopment = true }, e.CodeEngineCapability},
		{"release environment", "github", func(x *Environment) { x.QualificationResults.GitHubEnvironment = "nvkr-release" }, e.CodeEngineCapability},
		{"missing bucket", "github", func(x *Environment) { x.QualificationResults.BucketRef = "" }, e.CodeInvalidCatalog},
		{"bucket value", "github", func(x *Environment) { x.QualificationResults.BucketRef = "synthetic-bucket" }, e.CodeInvalidCatalog},
		{"provider value", "github", func(x *Environment) { x.QualificationResults.WorkloadIdentityProviderRef = "synthetic-provider" }, e.CodeInvalidCatalog},
		{"missing service account", "github", func(x *Environment) { x.QualificationResults.ServiceAccountRef = "" }, e.CodeInvalidCatalog},
		{"reserved secret", "github", func(x *Environment) { x.QualificationResults.ServiceAccountRef = "github:GITHUB_TOKEN" }, e.CodeInvalidCatalog},
		{"case-insensitive collision", "github", func(x *Environment) { x.QualificationResults.ServiceAccountRef = "github:bucket" }, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := Environment{QualificationResults: &QualificationResults{GitHubEnvironment: "nvkr-results", BucketRef: "github:BUCKET", WorkloadIdentityProviderRef: "github:PROVIDER", ServiceAccountRef: "github:ACCOUNT"}}
			tc.edit(&env)
			err := env.ValidateQualificationResults(tc.engine)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
}

func TestQualificationResultsDecodeAndClone(t *testing.T) {
	raw := []byte("apiVersion: nvkr.dev/environment/v1\nkind: Environment\nmetadata: {name: results}\nutilityPlatform: linux/amd64\nutilityContainer: busybox@sha256:" + strings.Repeat("a", 64) + "\nqualificationResults:\n  githubEnvironment: nvkr-results\n  bucketRef: github:BUCKET\n  workloadIdentityProviderRef: github:PROVIDER\n  serviceAccountRef: github:ACCOUNT\n")
	env, err := DecodeEnvironment(raw)
	if err != nil {
		t.Fatal(err)
	}
	clone := env.Clone()
	clone.QualificationResults.BucketRef = "github:OTHER"
	if env.QualificationResults.BucketRef != "github:BUCKET" {
		t.Fatal("clone aliases results target")
	}
	_, err = DecodeEnvironment([]byte(strings.Replace(string(raw), "github:BUCKET", "literal-bucket", 1)))
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog {
		t.Fatalf("authored value admitted: %v", err)
	}
}
