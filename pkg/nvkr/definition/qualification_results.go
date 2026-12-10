// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// QualificationResults contains references only. The dedicated GitHub Environment
// owns the actual bucket and short-lived workload identity configuration.
type QualificationResults struct {
	GitHubEnvironment           string `json:"githubEnvironment"`
	BucketRef                   string `json:"bucketRef"`
	WorkloadIdentityProviderRef string `json:"workloadIdentityProviderRef"`
	ServiceAccountRef           string `json:"serviceAccountRef"`
}

// ValidateQualificationResults admits the only supported index route before
// provider, input, or output work. Empty engine checks authored configuration.
func (environment Environment) ValidateQualificationResults(engine string) error {
	target := environment.QualificationResults
	if target == nil {
		return nil
	}
	if engine != "" && !strings.EqualFold(strings.TrimSpace(engine), "github") ||
		environment.GitHubDevelopment || environment.GitLab != nil || environment.Tekton != nil || environment.LocalPublication != nil {
		return e.New(e.CodeEngineCapability, "qualification results require production GitHub execution")
	}
	if target.GitHubEnvironment != "nvkr-results" {
		return e.New(e.CodeEngineCapability, "qualification results require the dedicated nvkr-results GitHub Environment")
	}
	seen := map[string]bool{}
	for _, ref := range []string{target.BucketRef, target.WorkloadIdentityProviderRef, target.ServiceAccountRef} {
		key := strings.ToUpper(ref)
		if !githubCredentialRefPattern.MatchString(ref) || strings.HasPrefix(key, "GITHUB:GITHUB_") || seen[key] {
			return e.New(e.CodeInvalidCatalog, "qualification results require three distinct github:SECRET_NAME references outside GitHub's reserved namespace")
		}
		seen[key] = true
	}
	return nil
}
