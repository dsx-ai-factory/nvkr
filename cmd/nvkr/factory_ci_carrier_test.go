// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPlatformCarrierCommandCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, profile, token, repoToken, user string
		code                                  e.Code
		wantMsg                               string
		pairRefused                           bool
	}{
		{"job token", definition.GitHubCarrierPlatformToken, "synthetic-job-token", "synthetic-job-token", "actor", "", "", false},
		{"missing token", definition.GitHubCarrierPlatformToken, "", "synthetic-job-token", "actor", e.CodeTrustPolicyMissing, "platform-token carrier requires matching repository and package job tokens", true},
		{"missing repository token", definition.GitHubCarrierPlatformToken, "synthetic-job-token", "", "actor", e.CodeTrustPolicyMissing, "platform-token carrier requires matching repository and package job tokens", true},
		{"both tokens empty", definition.GitHubCarrierPlatformToken, "", "", "actor", e.CodeTrustPolicyMissing, "platform-token carrier requires matching repository and package job tokens", true},
		{"mismatched token", definition.GitHubCarrierPlatformToken, "synthetic-other-token", "synthetic-job-token", "actor", e.CodeTrustPolicyMissing, "platform-token carrier requires matching repository and package job tokens", true},
		{"missing actor", definition.GitHubCarrierPlatformToken, "synthetic-job-token", "synthetic-job-token", "", e.CodeTrustPolicyMissing, "", false},
		{"unknown profile", "unknown", "synthetic-job-token", "synthetic-job-token", "actor", e.CodeEngineCapability, "", false},
		{"default", "", "", "synthetic-job-token", "", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key, value := range map[string]string{
				"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "Example/Source",
				"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "NVKR_CI_REPOSITORY_TOKEN": tc.repoToken,
				"NVKR_CI_CARRIER_PROFILE": tc.profile, "NVKR_CI_CARRIER_TOKEN": tc.token, "NVKR_CI_CARRIER_USER": tc.user,
				"NVKR_CI_STORAGE_TOKEN": "synthetic-dedicated-token", "NVKR_CI_STORAGE_USER": "dedicated-owner",
			} {
				t.Setenv(key, value)
			}
			request, options, err := factoryCIContext()
			if tc.pairRefused && err == nil {
				t.Fatal("factoryCIContext admitted an invalid carrier token pair")
			}
			if err == nil {
				request.Name = "carrier"
				err = cistore.ValidateGitHubTransfer(t.Context(), request, options)
			}
			if tc.code != "" {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != tc.code {
					t.Fatalf("got %v, want %s", err, tc.code)
				}
				if tc.wantMsg != "" && coded.Msg != tc.wantMsg {
					t.Fatalf("message = %q, want %q", coded.Msg, tc.wantMsg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.profile == "" {
				if options.PlatformTokenCarrier || options.Token != "synthetic-dedicated-token" || options.Username != "dedicated-owner" {
					t.Fatal("default credential selection changed")
				}
			} else if !options.PlatformTokenCarrier || options.Token != tc.token || options.Username != tc.user {
				t.Fatal("platform carrier used dedicated credentials")
			}
		})
	}
}
