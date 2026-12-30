// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const GitHubCarrierPlatformToken = "platform-token-v1"

// ValidateGitHubCarrier admits the authored carrier selection before engine work.
// An empty engine validates the Environment without selecting an executor.
func (environment Environment) ValidateGitHubCarrier(engine string) error {
	if environment.GitHubCarrier == "" {
		return nil
	}
	if environment.GitHubCarrier != GitHubCarrierPlatformToken {
		return e.New(e.CodeEngineCapability, "unsupported GitHub carrier profile %q", environment.GitHubCarrier)
	}
	if engine != "" && strings.ToLower(strings.TrimSpace(engine)) != "github" ||
		environment.LocalPublication != nil || environment.GitLab != nil || environment.Tekton != nil {
		return e.New(e.CodeEngineCapability, "githubCarrier requires GitHub execution")
	}
	if publication := environment.Publication; publication != nil &&
		(publication.CredentialRef != "github:GITHUB_TOKEN" || publication.Anonymous || publication.PlainHTTP || !strings.HasPrefix(publication.RepositoryPrefix, "ghcr.io/")) {
		return e.New(e.CodeEngineCapability, "githubCarrier requires no publication or GitHub platform-token GHCR publication")
	}
	return nil
}
