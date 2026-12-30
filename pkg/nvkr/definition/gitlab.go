// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"crypto/x509"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
)

const (
	GitLabRootLayoutSingleInclude = "single-include"
	GitLabRootLayoutBridge        = "bridge"
	GitLabDefaultCIConfigPath     = ".gitlab-ci.yml"
)

// GitLab configures explicit native runner selection. No private organization
// labels, credentials or default architecture routes are inferred.
type GitLab struct {
	APIURL                string                  `json:"apiURL"`
	ProjectID             uint64                  `json:"projectID"`
	APIReadCredentialRef  string                  `json:"apiReadCredentialRef"`
	APIReadCredentialKind string                  `json:"apiReadCredentialKind"`
	CertificateAuthority  string                  `json:"certificateAuthority,omitempty"`
	AdditionalRefs        []string                `json:"additionalRefs,omitempty"`
	PipelineSources       []string                `json:"pipelineSources,omitempty"`
	RootLayout            string                  `json:"rootLayout,omitempty"`
	CIConfigPath          string                  `json:"ciConfigPath,omitempty"`
	Runners               map[string]GitLabRunner `json:"runners"`
}

// EffectiveRootLayout returns the selected root layout without authoring a default.
func (policy GitLab) EffectiveRootLayout() string {
	if policy.RootLayout == "" {
		return GitLabRootLayoutSingleInclude
	}
	return policy.RootLayout
}

// EffectiveCIConfigPath returns the project-local root CI path without authoring a default.
func (policy GitLab) EffectiveCIConfigPath() string {
	if policy.CIConfigPath == "" {
		return GitLabDefaultCIConfigPath
	}
	return policy.CIConfigPath
}

// AdmittedPipelineSources returns the exact authored sources, or the bounded
// layout defaults. Callers receive their own copy, never mutable policy.
func (policy GitLab) AdmittedPipelineSources() []string {
	if len(policy.PipelineSources) == 0 {
		if policy.EffectiveRootLayout() == GitLabRootLayoutBridge {
			return []string{"parent_pipeline"}
		}
		return []string{"push", "web"}
	}
	return slices.Clone(policy.PipelineSources)
}

// GitLabBranchNameAdmitted selects the same bounded literal branch-name subset
// as authored GitHub dispatch policy. Git itself remains the ref-syntax owner.
func GitLabBranchNameAdmitted(ref string) bool {
	if !dispatchBranchPattern.MatchString(ref) || len(ref) > 255 || strings.HasPrefix(ref, "refs/") || strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// GitLabRunner declares scheduling selectors and an immutable bootstrap image.
// Its actual platform, Go installation and runtime remain execution preflights.
type GitLabRunner struct {
	Disk           *GitLabDiskRunner `json:"disk,omitempty"`
	Tags           []string          `json:"tags"`
	BootstrapImage string            `json:"bootstrapImage"`
}

// ValidateGitLabCIConfigPath admits a project-local operator CI file outside the
// generated namespace. An empty path selects the default CI file.
func ValidateGitLabCIConfigPath(p string) error {
	if p == "" {
		return nil
	}
	if strings.Contains(p, "://") || strings.Contains(p, "@") {
		return e.New(e.CodeEngineCapability, "gitlab.ciConfigPath requires a project-local root CI file")
	}
	if len(p) > 255 || path.IsAbs(p) || strings.Contains(p, "\\") ||
		strings.ContainsFunc(p, unicode.IsControl) || strings.TrimSpace(p) != p || path.Clean(p) != p ||
		p == "." || p == ".." || strings.HasPrefix(p, "../") || p == ".gitlab" ||
		p == ".gitlab/nvkr-run" || strings.HasPrefix(p, ".gitlab/nvkr-run/") {
		return e.New(e.CodeInvalidCatalog, "gitlab.ciConfigPath requires a clean relative file path outside the generated namespace")
	}
	return nil
}

func (environment Environment) validateGitLab() error {
	if environment.GitLab == nil {
		return nil
	}
	policy := environment.GitLab
	if layout := policy.EffectiveRootLayout(); layout != GitLabRootLayoutSingleInclude && layout != GitLabRootLayoutBridge {
		return e.New(e.CodeEngineCapability, "gitlab.rootLayout must be single-include or bridge")
	}
	if err := ValidateGitLabCIConfigPath(policy.CIConfigPath); err != nil {
		return err
	}
	if policy.EffectiveRootLayout() == GitLabRootLayoutBridge && len(policy.PipelineSources) != 0 && !slices.Equal(policy.PipelineSources, []string{"parent_pipeline"}) {
		return e.New(e.CodeEngineCapability, "GitLab bridge pipelineSources must be exactly parent_pipeline")
	}
	if err := validateHTTPSURL("gitlab.apiURL", policy.APIURL); err != nil {
		return e.New(e.CodeInvalidCatalog, "gitlab.apiURL requires an HTTPS API base ending in /api/v4 without credentials, query or fragment")
	}
	api, _ := url.Parse(policy.APIURL) // The shared URL owner admitted canonical HTTPS above.
	if api.Hostname() == "" || api.RawPath != "" || api.Path != "/api/v4" || strings.ContainsAny(policy.APIURL, "\r\n\x00") {
		return e.New(e.CodeInvalidCatalog, "gitlab.apiURL requires an HTTPS API base ending in /api/v4 without credentials, query or fragment")
	}
	if policy.ProjectID == 0 {
		return e.New(e.CodeInvalidCatalog, "gitlab.projectID requires the exact positive native project ID")
	}
	if policy.CertificateAuthority != "" && (len(policy.CertificateAuthority) > 64<<10 || !x509.NewCertPool().AppendCertsFromPEM([]byte(policy.CertificateAuthority))) {
		return e.New(e.CodeTrustPolicyMissing, "gitlab.certificateAuthority must contain a bounded explicit PEM certificate authority")
	}
	if len(policy.AdditionalRefs) > 32 || len(policy.PipelineSources) > 16 {
		return e.New(e.CodeInvalidCatalog, "GitLab invocation policy exceeds its exact ref/source bounds")
	}
	previousRef := ""
	for _, ref := range policy.AdditionalRefs {
		// Reuse the existing authored dispatch-branch subset. Git remains the
		// owner of Git ref syntax; these are literal policy selectors, not globs.
		if !GitLabBranchNameAdmitted(ref) || ref <= previousRef {
			return e.New(e.CodeInvalidCatalog, "GitLab additionalRefs must be sorted, unique exact branch names")
		}
		previousRef = ref
	}
	previousSource := ""
	for _, source := range policy.PipelineSources {
		if source <= previousSource || !slices.Contains([]string{"api", "merge_request_event", "parent_pipeline", "pipeline", "push", "schedule", "trigger", "web", "webide"}, source) {
			return e.New(e.CodeEngineCapability, "GitLab pipelineSources must be sorted, unique supported native sources")
		}
		previousSource = source
	}
	// Reuse the established credential-variable grammar; only the provider
	// namespace changes. This validates a reference, never a credential value.
	variable, ok := strings.CutPrefix(policy.APIReadCredentialRef, "gitlab:")
	if !ok || !githubCredentialRefPattern.MatchString("github:"+variable) || variable == "CI_JOB_TOKEN" || variable == "CI_REGISTRY_PASSWORD" {
		return e.New(e.CodeInvalidCatalog, "gitlab.apiReadCredentialRef must name a separately provisioned gitlab:VARIABLE_NAME reader")
	}
	if policy.APIReadCredentialKind != "job-token" && policy.APIReadCredentialKind != "private-token" {
		return e.New(e.CodeEngineCapability, "GitLab API credential kind must explicitly be job-token or private-token")
	}
	if environment.RunsOn != "" || environment.GitHubBundle != "" || len(environment.GitHubRunners) != 0 ||
		environment.GitHubDevelopment || environment.GitHubRuntimePlan || environment.GitHubExecutionPartitions ||
		environment.GitHubRuntimeSource != nil || len(environment.GitHubRuntimeSources) != 0 ||
		environment.GitHubARC != "" || len(environment.GitHubDispatchBranches) != 0 || environment.QualificationResults != nil {
		return e.New(e.CodeEngineCapability, "GitLab runner policy cannot be combined with GitHub runner or workflow policy")
	}
	runners := environment.GitLab.Runners
	if len(runners) == 0 || len(runners) > 2 {
		return e.New(e.CodeInvalidCatalog, "gitlab.runners requires one or two explicit native platform routes")
	}
	for _, platform := range slices.Sorted(maps.Keys(runners)) {
		if platform != "linux/amd64" && platform != "linux/arm64" {
			return e.New(e.CodeEngineCapability, "GitLab execution platform %q is unsupported", platform)
		}
		runner := runners[platform]
		if err := validateGitLabTags("gitlab.runners."+platform+".tags", runner.Tags); err != nil {
			return err
		}
		if runner.Disk != nil {
			if err := validateGitLabTags("gitlab.runners."+platform+".disk.tags", runner.Disk.Tags); err != nil {
				return err
			}
			for _, ordinaryPlatform := range slices.Sorted(maps.Keys(runners)) {
				ordinary := runners[ordinaryPlatform]
				if gitlabTagsContain(runner.Disk.Tags, ordinary.Tags) || gitlabTagsContain(ordinary.Tags, runner.Disk.Tags) {
					return e.New(e.CodeInvalidCatalog, "gitlab.runners.%s.disk.tags and gitlab.runners.%s.tags must each contain a tag the other lacks", platform, ordinaryPlatform)
				}
			}
			for _, otherPlatform := range slices.Sorted(maps.Keys(runners)) {
				other := runners[otherPlatform]
				if otherPlatform == platform || other.Disk == nil {
					continue
				}
				if gitlabTagsContain(runner.Disk.Tags, other.Disk.Tags) || gitlabTagsContain(other.Disk.Tags, runner.Disk.Tags) {
					return e.New(e.CodeInvalidCatalog, "gitlab.runners.%s.disk.tags and gitlab.runners.%s.disk.tags must each contain a tag the other lacks", platform, otherPlatform)
				}
			}
		}
		image, err := name.NewDigest(runner.BootstrapImage, name.StrictValidation)
		if err != nil || image.Name() != runner.BootstrapImage || !canonical.IsDigest(image.DigestStr()) ||
			strings.ContainsAny(runner.BootstrapImage, "$\r\n\x00") {
			return e.New(e.CodeUnpinnedSource, "GitLab runner %s bootstrapImage must be a digest-pinned OCI image", platform)
		}
	}
	return nil
}

// GitLabDiskRunner selects operator-provisioned runners for every disk build.
// Tags describe placement and grant no device or isolation authority.
type GitLabDiskRunner struct {
	Tags []string `json:"tags"`
}

func gitlabTagsContain(tags, other []string) bool {
	return !slices.ContainsFunc(other, func(tag string) bool { return !slices.Contains(tags, tag) })
}

func validateGitLabTags(path string, tags []string) error {
	if len(tags) == 0 || len(tags) > 16 {
		return e.New(e.CodeInvalidCatalog, "%s requires one to sixteen explicit tags", path)
	}
	previous := ""
	for _, tag := range tags {
		if tag == "" || len(tag) > 128 || tag <= previous || strings.TrimSpace(tag) != tag || strings.ContainsAny(tag, "$`\\") || strings.ContainsFunc(tag, unicode.IsControl) {
			return e.New(e.CodeInvalidCatalog, "%s must be bounded, sorted, unique literal selectors", path)
		}
		previous = tag
	}
	return nil
}
