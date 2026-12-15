// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package definition owns authored Definition and Environment admission and identity.
// Start with LoadDefinition and LoadEnvironment for strict, bounded document reads;
// Validate and Digest apply the same schema and canonical identity to in-memory inputs.
// Compilation and execution belong to factory.
package definition

import (
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/containerruntime"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/development"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/discoverytags"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/ociformat"
	"github.com/google/go-containerregistry/pkg/name"
)

const (
	DefinitionAPIVersion              = "nvkr.dev/definition/v5"
	DefinitionKind                    = "Definition"
	EnvironmentAPIVersion             = "nvkr.dev/environment/v1"
	EnvironmentObjectStoresAPIVersion = "nvkr.dev/environment/v2"
	EnvironmentBootAPIVersion         = "nvkr.dev/environment/v3"
	EnvironmentKind                   = "Environment"
	OutputExecutable                  = "executable"
	OutputOCI                         = "oci"
	OutputAPT                         = "apt-repository"
	OutputHelm                        = "helm-oci"
	OutputBundle                      = "bundle-oci"
	OutputDiskImage                   = "disk-image"
	OutputDebianPackage               = "debian-package"
	PublicationTransportAPT           = "apt"
	PublicationTransportOCI           = "oci"
	BuildNetworkOfflineOnly           = "offline-only"
	BuildNetworkProducerDeclared      = "producer-declared"
)

var dispatchBranchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

var namePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?$`)

// ValidName reports whether value follows the name rule of Definition outputs:
// lowercase letters, digits, '.', '_' and '-', starting and ending with a
// letter or digit. Such a name is also one file name, never "." or "..".
func ValidName(value string) bool { return namePattern.MatchString(value) }

var containerPinPattern = regexp.MustCompile(`(?:@|^)sha256:[0-9a-f]{64}$`)

type Metadata struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Export selects a consumer-owned spec from the root catalog lock.
type Export struct {
	// Push overrides the publication/profile default when present.
	Push *bool         `json:"push,omitempty"`
	Name string        `json:"name"`
	Spec ExportFileRef `json:"spec"`
}

type ExportFileRef struct {
	Pin string `json:"pin"`
}

// Definition declares named outputs and their exact producer selections. Its compiler
// derives package envelopes, routes, plans, and execution graphs.
type Definition struct {
	Exports    []Export           `json:"exports,omitempty"`
	APIVersion string             `json:"apiVersion"`
	Kind       string             `json:"kind"`
	Metadata   Metadata           `json:"metadata"`
	Catalog    Catalog            `json:"catalog"`
	Catalogs   []Catalog          `json:"catalogs,omitempty"`
	SBOMTool   string             `json:"sbomTool,omitempty"`
	CosignTool string             `json:"cosignTool,omitempty"`
	Outputs    []DefinitionOutput `json:"outputs"`
	// InternalTools selects required Run producers, never delivered output slots.
	InternalTools []InternalTool `json:"internalTools,omitempty"`
}

type Catalog struct {
	Base     string   `json:"base"`
	Overlays []string `json:"overlays,omitempty"`
}

// DefinitionOutput is a named artifact slot frozen before a run. Components
// selects exact outputs of one build; format selects the standard envelope.
type DefinitionOutput struct {
	// RuntimeTools binds exact producer components to required in-Run OCI tools.
	// These are build inputs, not Environment overrides or delivery members.
	RuntimeTools map[string]string        `json:"runtimeTools,omitempty"`
	Derived      *derivedoutput.Selection `json:"derived,omitempty"`
	Name         string                   `json:"name"`
	Platform     string                   `json:"platform,omitempty"`
	Platforms    []string                 `json:"platforms,omitempty"`
	Catalog      *Catalog                 `json:"catalog,omitempty"`
	Components   []string                 `json:"components,omitempty"`
	Format       string                   `json:"format"`
	APT          *APTOutput               `json:"apt,omitempty"`
	Helm         *HelmOutput              `json:"helm,omitempty"`
	Imager       *ImagerOutput            `json:"imager,omitempty"`
}

// HelmOutput maps chart image slots to named OCI outputs. Repository locations
// are supplied at deployment time and are never embedded from the Environment.
type HelmOutput struct {
	Images map[string]string `json:"images"`
}

type APTOutput struct {
	Distribution string `json:"distribution"`
	Component    string `json:"component"`
}

// Environment contains settings independently selected for one run. Publish
// uses a registry namespace; output repositories and routes are derived.
type Environment struct {
	// Tekton selects the explicit cluster execution and signer trust contract.
	// It contains public configuration only; credentials stay in scoped Secrets.
	Tekton *TektonExecution `json:"tekton,omitempty"`
	// GitLab explicitly selects native runner routes for the GitLab adapter.
	// Runner selectors and bootstrap pins are configuration, not runtime proof.
	GitLab *GitLab `json:"gitlab,omitempty"`
	// LocalPublication admits loopback publication and a fixed local signer for
	// local execution only (ADR-18 §8). No generated engine accepts it.
	LocalPublication *LocalPublication `json:"localPublication,omitempty"`
	// GitHubBundle selects an independent generated workflow namespace; empty
	// preserves the original generated Run paths. Paths are never authored.
	GitHubBundle string `json:"githubBundle,omitempty"`
	// GitHubRuntimePlan compiles current catalog pins at dispatch while retaining
	// the reviewed named production workflow and its complete execution policy.
	GitHubRuntimePlan bool `json:"githubRuntimePlan,omitempty"`
	// GitHubExecutionPartitions permits one Run to be distributed across
	// same-commit worker workflows when its flat workflow exceeds a provider
	// size limit, while preserving the Definition's single release boundary.
	GitHubExecutionPartitions bool `json:"githubExecutionPartitions,omitempty"`
	// GitHubRuntimeSource permits one exact repository revision to be frozen
	// for this production runtime Plan; the coordinator selects the main commit.
	GitHubRuntimeSource *GitHubRuntimeSource `json:"githubRuntimeSource,omitempty"`
	// GitHubRuntimeSources freezes each allowed main ref once in the first bootstrap.
	GitHubRuntimeSources []GitHubRuntimeSource `json:"githubRuntimeSources,omitempty"`
	// GitHubDevelopment admits branch-dispatched hosted builds and, when explicitly
	// configured, isolated signed publications under a disposable attempt namespace.
	GitHubDevelopment bool `json:"githubDevelopment,omitempty"`
	// GitHubARC explicitly selects the trusted native KVM pool policy. It is
	// configuration, not provider isolation or runtime-capacity evidence.
	GitHubARC string `json:"githubARC,omitempty"`
	// GitHubCarrier selects the explicit job-token carrier policy; omission
	// preserves dedicated storage credentials and the unlinked package policy.
	GitHubCarrier string `json:"githubCarrier,omitempty"`
	// DiskEvidence selects the disk evidence contract; empty selects build provenance.
	DiskEvidence string `json:"diskEvidence,omitempty"`
	// DiskEvidenceOverrides selects an explicit evidence contract for an exact disk output.
	DiskEvidenceOverrides map[string]string `json:"diskEvidenceOverrides,omitempty"`
	// GitHubDispatchBranches adds exact branch names to default-branch manual execution.
	GitHubDispatchBranches []string          `json:"githubDispatchBranches,omitempty"`
	APIVersion             string            `json:"apiVersion"`
	Kind                   string            `json:"kind"`
	Metadata               Metadata          `json:"metadata"`
	RunsOn                 string            `json:"runsOn,omitempty"`
	ExecutionClasses       []execution.Class `json:"executionClasses,omitempty"`

	PackageInspectionProfiles map[string]PackageInspectionProfile `json:"packageInspectionProfiles,omitempty"`
	UtilityContainer          string                              `json:"utilityContainer"`
	UtilityPlatform           string                              `json:"utilityPlatform"`
	// UtilityContainers enables native output utilities with an exhaustive platform map.
	// UtilityPlatform still selects release and aggregate operations.
	UtilityContainers map[string]string `json:"utilityContainers,omitempty" yaml:"utilityContainers,omitempty"`
	// GitHubRunners selects explicit native hosted routes by execution platform.
	GitHubRunners map[string]string `json:"githubRunners,omitempty"`

	SourceAccess    map[string]SourceAccess `json:"sourceAccess,omitempty"`
	ToolchainAccess *ToolchainAccess        `json:"toolchainAccess,omitempty"`
	Publication     *Publication            `json:"publication,omitempty"`
	Runtime         Runtime                 `json:"runtime,omitempty"`
	Signing         *Signing                `json:"signing,omitempty"`
	// QualificationResults publishes the release qualifier's outcomes (ADR-31).
	// Absent, the Environment and its digest are unchanged.
	QualificationResults *QualificationResults `json:"qualificationResults,omitempty"`
}

// SourceAccess configures transport-only authentication and mirroring for one
// canonical catalog source URL. It cannot alter source commits, tree hashes, or
// Build identity.
type SourceAccess struct {
	Mirror        string `json:"mirror"`
	CredentialRef string `json:"credentialRef"`
}

// Publication selects required transports. The admitted OCI route uses one namespace;
// release metadata/evidence use /releases and outputs use named sibling repositories.
type Publication struct {
	// OCIRepresentation is an authored construction choice, never negotiated by push.
	OCIRepresentation ociformat.Representation `json:"ociRepresentation,omitempty"`
	ObjectStores      []ObjectStoreDestination `json:"objectStores,omitempty" yaml:"objectStores,omitempty"`
	BootSelection     *BootSelection           `json:"bootSelection,omitempty" yaml:"bootSelection,omitempty"`
	// Transports is a sorted, unique selection. Omission preserves the OCI route.
	// APT is recognized but unavailable until its publication adapter is admitted.
	Transports []string `json:"transports,omitempty"`
	// Mode selects output-local publication and metadata-only release assembly.
	Mode string `json:"mode,omitempty"`
	// ImageTags selects mutable discovery aliases for exact aggregate OCI outputs.
	ImageTags        map[string]string `json:"imageTags,omitempty"`
	RepositoryPrefix string            `json:"repositoryPrefix"`
	CredentialRef    string            `json:"credentialRef,omitempty"`
	Anonymous        bool              `json:"anonymous,omitempty"`
	PlainHTTP        bool              `json:"plainHTTP,omitempty"`
	// AllowPublicPackages permits public GHCR destinations only with the GitHub
	// platform token. Omission preserves private/internal package admission.
	AllowPublicPackages bool `json:"allowPublicPackages,omitempty"`
}

// NativeToolchain locates an existing local NVKR binary-bundle output.
// The map key in Runtime is its exact semantic identity; paths are descriptions
// authenticated by the consuming toolchain owner, never execution proof.
type NativeToolchain struct {
	Layout string `json:"layout,omitempty"`
	Bundle string `json:"bundle,omitempty"`
	// The installed Go form is local only. The consumer remeasures these
	// descriptive locations against the canonical manifest and map key.
	GoManifest string `json:"goManifest,omitempty"`
	GoRoot     string `json:"goRoot,omitempty"`
	Compiler   string `json:"compiler,omitempty"`
}

type Runtime struct {
	// BuildKitProfiles independently allows versioned rootless inner-build privileges.
	BuildKitProfiles    []string                   `json:"buildKitProfiles,omitempty"`
	NativeToolchains    map[string]NativeToolchain `json:"nativeToolchains,omitempty"`
	PodmanStorageDriver PodmanStorageDriver        `json:"podmanStorageDriver,omitempty"`
	Runtime             string                     `json:"runtime,omitempty"`
	RuntimeImage        string                     `json:"runtimeImage,omitempty"`
	HelperImage         string                     `json:"helperImage,omitempty"`
	// BuilderImage retains the retired GitLab bootstrap schema allocation.
	// Nonempty values are unsupported by maintained execution targets.
	BuilderImage      string            `json:"builderImage,omitempty"`
	Services          []string          `json:"services,omitempty"`
	Variables         map[string]string `json:"variables,omitempty"`
	Setup             []string          `json:"setup,omitempty"`
	ToolchainRegistry string            `json:"toolchainRegistry,omitempty"`
	// ImageLocations binds exact source repositories (including mirror.invalid
	// keys) to transport repositories. Image content digests are preserved.
	ImageLocations map[string]string `json:"imageLocations,omitempty"`
	// BuildNetworkPolicy independently controls whether a producer declaration
	// may request network access during its build. Omission is offline-only.
	BuildNetworkPolicy string `json:"buildNetworkPolicy,omitempty"`
}

type Signing struct {
	Mode     string `json:"mode"`
	Identity string `json:"identity"`
	Issuer   string `json:"issuer"`
}

func validateExports(exports []Export) error {
	names := make(map[string]bool, len(exports))
	for _, export := range exports {
		if !namePattern.MatchString(export.Name) || !namePattern.MatchString(export.Spec.Pin) || names[export.Name] {
			return e.New(e.CodeInvalidCatalog, "export %q requires a unique canonical name and spec pin", export.Name)
		}
		names[export.Name] = true
	}
	return nil
}

func (definition Definition) Validate() error {
	if err := validateExports(definition.Exports); err != nil {
		return err
	}
	if definition.APIVersion != DefinitionAPIVersion || definition.Kind != DefinitionKind {
		return e.New(e.CodeInvalidCatalog, "definition has unsupported apiVersion/kind %q/%q", definition.APIVersion, definition.Kind)
	}
	if !namePattern.MatchString(definition.Metadata.Name) || definition.Catalog.Base == "" || len(definition.Outputs) == 0 {
		return e.New(e.CodeInvalidCatalog, "definition requires a canonical name, catalog and outputs")
	}
	if len(definition.Catalogs) > 64 {
		return e.New(e.CodeInvalidCatalog, "definition catalogs exceeds 64 stacks")
	}
	for i, candidate := range definition.Catalogs {
		if candidate.Base == "" {
			return e.New(e.CodeInvalidCatalog, "definition catalogs[%d] has an empty base", i)
		}
		for _, earlier := range definition.Catalogs[:i] {
			if sameCatalog(candidate, earlier) {
				return e.New(e.CodeInvalidCatalog, "definition repeats catalog stack %q", candidate.Base)
			}
		}
	}
	for _, tool := range []string{definition.SBOMTool, definition.CosignTool} {
		if tool != "" && !namePattern.MatchString(tool) {
			return e.New(e.CodeInvalidCatalog, "invalid catalog tool selector %q", tool)
		}
	}
	previous := ""
	outputs := make(map[string]bool, len(definition.Outputs))
	for _, output := range definition.Outputs {
		if err := definition.validateRuntimeTools(output); err != nil {
			return err
		}
		// Outputs are listed once each, in name order, so equal Definitions have equal bytes.
		switch {
		case !namePattern.MatchString(output.Name):
			return e.New(e.CodeInvalidCatalog, "definition output name %q must be lowercase letters, digits, '.', '_' or '-', starting and ending with a letter or digit", output.Name)
		case outputs[output.Name]:
			return e.New(e.CodeInvalidCatalog, "definition output %q is repeated", output.Name)
		case output.Name < previous:
			return e.New(e.CodeInvalidCatalog, "definition outputs must be sorted by name: %q comes after %q", output.Name, previous)
		}
		if err := output.validatePlatforms(); err != nil {
			return err
		}
		if output.Catalog != nil && output.Catalog.Base == "" {
			return e.New(e.CodeInvalidCatalog, "output %q has an empty catalog override", output.Name)
		}
		if output.Format != OutputExecutable && output.Format != OutputOCI && output.Format != OutputAPT && output.Format != OutputHelm && output.Format != OutputBundle && output.Format != OutputDiskImage && output.Format != OutputDebianPackage {
			return e.New(e.CodeInvalidCatalog, "definition output %q has unsupported format %q", output.Name, output.Format)
		}
		if err := output.validateImager(); err != nil {
			return err
		}
		if output.Format == OutputHelm {
			if len(output.Components) != 1 {
				return e.New(e.CodeInvalidCatalog, "definition Helm output %q requires exactly one source archive or acquired chart component", output.Name)
			}
		} else if len(output.Components) == 0 && output.Derived == nil {
			return e.New(e.CodeInvalidCatalog, "definition output %q requires components", output.Name)
		}
		if output.Format == OutputOCI && len(output.Components) != 1 {
			return e.New(e.CodeInvalidCatalog, "definition OCI output %q requires exactly one image component", output.Name)
		}
		if output.Format == OutputDebianPackage && len(output.Components) != 1 {
			return e.New(e.CodeInvalidCatalog, "Debian output %q requires one source producer", output.Name)
		}
		if output.Format == OutputAPT {
			if output.APT == nil || !namePattern.MatchString(output.APT.Distribution) || !namePattern.MatchString(output.APT.Component) {
				return e.New(e.CodeInvalidCatalog, "definition APT output %q requires canonical distribution and component", output.Name)
			}
		} else if output.APT != nil {
			return e.New(e.CodeInvalidCatalog, "definition output %q has APT-only settings", output.Name)
		}
		if output.Helm != nil {
			if output.Format != OutputHelm || len(output.Components) != 1 {
				return e.New(e.CodeInvalidCatalog, "definition output %q requires a source Helm archive for image binding", output.Name)
			}

			if err := output.Helm.ValidateBindings(); err != nil {
				return err
			}
			for _, slot := range sortedImageSlots(output.Helm.Images) {
				binding := output.Helm.Images[slot]
				found := false
				for _, candidate := range definition.Outputs {
					if candidate.Name == binding && candidate.Format == OutputOCI && candidate.SupportsPlatform(output.Platform) {
						found = true
					}
				}
				if !found {
					return e.New(e.CodeInvalidCatalog, "Helm output %q slot %q references a missing or incompatible OCI output %q", output.Name, slot, binding)
				}
			}
		}
		if err := sortedUnique("output components", output.Components); err != nil {
			return err
		}
		outputs[output.Name] = true
		previous = output.Name
	}

	if err := definition.validateDerivedOutputs(); err != nil {
		return err
	}
	return definition.validateInternalTools()
}

func (definition Definition) Digest() (string, error) {
	if err := definition.Validate(); err != nil {
		return "", err
	}
	return canonical.Digest(canonical.KindDefinition, definition)
}

func (environment Environment) Validate() error {
	if (environment.APIVersion != EnvironmentAPIVersion && environment.APIVersion != EnvironmentObjectStoresAPIVersion && environment.APIVersion != EnvironmentBootAPIVersion) || environment.Kind != EnvironmentKind || !namePattern.MatchString(environment.Metadata.Name) {
		return e.New(e.CodeInvalidCatalog, "environment has unsupported apiVersion/kind or invalid name")
	}
	if err := environment.ValidateGitHubCarrier(""); err != nil {
		return err
	}
	if err := environment.validateObjectStores(); err != nil {
		return err
	}
	if err := environment.validateLocalPublication(); err != nil {
		return err
	}
	if err := environment.validateTekton(); err != nil {
		return err
	}
	if err := environment.ToolchainAccess.Validate(); err != nil {
		return err
	}
	if access := environment.ToolchainAccess; access != nil && access.Reader != nil {
		ref := access.Reader.CredentialRef
		if strings.EqualFold(ref, development.WriteCredentialRef) ||
			strings.EqualFold(ref, ProductionRegistryWriteCredential) ||
			(environment.Publication != nil && strings.EqualFold(ref, environment.Publication.CredentialRef)) {
			return e.New(e.CodeInvalidCatalog, "toolchainAccess reader must not use a publication writer credential")
		}
	}
	if environment.GitHubDevelopment && environment.GitHubBundle != "" {
		if err := environment.admitNamedDevelopment(); err != nil {
			return err
		}
	}
	if environment.GitHubRuntimePlan && (environment.GitHubDevelopment || environment.GitHubBundle == "") {
		return e.New(e.CodeEngineCapability, "githubRuntimePlan requires a named production githubBundle")
	}
	if err := environment.validateGitHubRuntimeSource(); err != nil {
		return err
	}
	if err := environment.validateQualificationResults(); err != nil {
		return err
	}
	if err := ValidateGitHubBundleName(environment.GitHubBundle); err != nil {
		return err
	}
	if environment.GitHubDevelopment {
		if err := environment.validateGitHubDevelopment(); err != nil {
			return err
		}
	}
	if environment.GitHubDevelopment && (len(environment.Runtime.Setup) != 0 || len(environment.Runtime.Variables) != 0) {
		return e.New(e.CodeEngineCapability, "githubDevelopment does not support runtime setup or variables; credentials must remain in their scoped source and image preparation steps")
	}
	if environment.GitHubDevelopment && environment.RunsOn != "" {
		// ARC execution is selected only through its explicit native policy and
		// execution classes, never through the legacy label override.
		if _, err := GitHubRunnerPlatform(environment.RunsOn); err != nil {
			return err
		}
	}
	if environment.UtilityContainer == "" || (environment.UtilityPlatform != "linux/amd64" && environment.UtilityPlatform != "linux/arm64") {
		return e.New(e.CodeUnpinnedSource, "environment requires a digest-pinned utilityContainer and linux/amd64|linux/arm64 utilityPlatform")
	}
	if !containerPinPattern.MatchString(environment.UtilityContainer) {
		return e.New(e.CodeUnpinnedSource, "environment utilityContainer must be digest-pinned")
	}
	if err := environment.validateUtilityContainers(); err != nil {
		return err
	}
	if strings.ContainsAny(environment.RunsOn, "\r\n\x00") {
		return e.New(e.CodeInvalidCatalog, "environment runner contains control characters")
	}
	if err := validateGitHubRunners(environment.GitHubRunners, environment.RunsOn); err != nil {
		return err
	}
	if err := environment.validateGitLab(); err != nil {
		return err
	}
	if len(environment.GitHubDispatchBranches) > 32 {
		return e.New(e.CodeInvalidCatalog, "too many GitHub dispatch branches")
	}
	if environment.GitHubARC != "" && environment.GitHubARC != "native-kvm-v1" {
		return e.New(e.CodeEngineCapability, "unsupported GitHub ARC policy %q", environment.GitHubARC)
	}
	if err := environment.validateDiskEvidence(); err != nil {
		return err
	}
	previousBranch := ""
	for _, branch := range environment.GitHubDispatchBranches {
		if !dispatchBranchPattern.MatchString(branch) || branch <= previousBranch || strings.HasPrefix(branch, "refs/") || strings.Contains(branch, "..") || strings.Contains(branch, "//") || strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".") {
			return e.New(e.CodeInvalidCatalog, "GitHub dispatch branches must be sorted, unique exact branch names")
		}
		for _, part := range strings.Split(branch, "/") {
			if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
				return e.New(e.CodeInvalidCatalog, "invalid GitHub dispatch branch %q", branch)
			}
		}
		previousBranch = branch
	}
	for _, class := range environment.ExecutionClasses {
		if environment.GitLab == nil && class.RunsOn == "" {
			return e.New(e.CodeInvalidCatalog, "execution class %q requires a nonempty runsOn route outside GitLab", class.Name)
		}
	}
	if err := execution.ValidateClasses(environment.ExecutionClasses); err != nil {
		return err
	}
	packagePlatforms := make([]string, 0, len(environment.PackageInspectionProfiles))
	for platform := range environment.PackageInspectionProfiles {
		packagePlatforms = append(packagePlatforms, platform)
	}
	sort.Strings(packagePlatforms)
	for _, platform := range packagePlatforms {
		if err := environment.PackageInspectionProfiles[platform].Validate(platform); err != nil {
			return err
		}
	}
	for source, access := range environment.SourceAccess {
		if err := validateHTTPSURL("environment sourceAccess source", source); err != nil {
			return err
		}
		if err := validateHTTPSURL("environment sourceAccess mirror", access.Mirror); err != nil {
			return err
		}
		if !githubCredentialRefPattern.MatchString(access.CredentialRef) {
			return e.New(e.CodeInvalidCatalog,
				"environment sourceAccess %q credentialRef must be github:SECRET_NAME", source)
		}
	}
	if publication := environment.Publication; publication != nil {
		if !ociformat.Valid(publication.OCIRepresentation) {
			return e.New(e.CodeEngineCapability, "OCI publication representation %q is unsupported", publication.OCIRepresentation)
		}
		if err := publication.validateTransports(); err != nil {
			return err
		}
		if publication.Mode != "" && (publication.Mode != "per-output-v1" || environment.Signing == nil || environment.Signing.Mode != "cosign") {
			return e.New(e.CodeEngineCapability, "per-output publication requires production cosign signing")
		}
		if err := discoverytags.Validate(publication.ImageTags); err != nil {
			return err
		}
		if strings.ContainsAny(publication.CredentialRef, "\r\n\x00") {
			return e.New(e.CodeInvalidCatalog, "publication credentialRef must not contain control characters")
		}
		prefix := publication.RepositoryPrefix
		repository, err := name.NewRepository(prefix, name.StrictValidation)
		if err != nil || repository.Name() != prefix || strings.ContainsAny(prefix[strings.LastIndex(prefix, "/")+1:], ":@") || strings.Contains(prefix, "@") || publication.Anonymous == (publication.CredentialRef != "") {
			return e.New(e.CodeInvalidCatalog, "publication requires a canonical untagged repositoryPrefix and exactly one credential mode")
		}
		if publication.AllowPublicPackages && (publication.CredentialRef != "github:GITHUB_TOKEN" || repository.RegistryStr() != "ghcr.io" || publication.PlainHTTP || environment.GitLab != nil || environment.Tekton != nil) {
			return e.New(e.CodeEngineCapability, "publication allowPublicPackages requires the GitHub platform-token GHCR profile")
		}
	}
	if environment.Signing != nil {
		if environment.Signing.Mode != "dry-run" && environment.Signing.Mode != "cosign" {
			return e.New(e.CodeUnsupported, "environment signing mode %q is unsupported", environment.Signing.Mode)
		}
		if strings.TrimSpace(environment.Signing.Identity) == "" || strings.TrimSpace(environment.Signing.Issuer) == "" {
			return e.New(e.CodeTrustPolicyMissing, "environment signing requires identity and issuer")
		}
	}

	if err := environment.Runtime.validate(); err != nil {
		return err
	}
	if signing := environment.Signing; signing != nil {
		if environment.Publication == nil {
			return e.New(e.CodeInvalidCatalog, "environment signing requires publication")
		}
		if strings.TrimSpace(signing.Identity) != signing.Identity || strings.TrimSpace(signing.Issuer) != signing.Issuer || strings.ContainsAny(signing.Identity+signing.Issuer, "\r\n\x00") {
			return e.New(e.CodeTrustPolicyMissing, "environment signing requires a canonical identity and issuer")
		}
		if _, err := regexp.Compile(signing.Identity); err != nil {
			return e.Wrap(e.CodeTrustPolicyMissing, err, "compiling signing identity policy")
		}
	}

	return nil
}

// admitNamedDevelopment admits a named development bundle only with signed
// publication in its own development-<bundle> namespace (ADR-26 §9). Plain
// Definitions are refused by the compiler, which knows the Definition kind.
func (environment Environment) admitNamedDevelopment() error {
	publication := environment.Publication
	if publication == nil || environment.Signing == nil {
		return e.New(e.CodeEngineCapability, "githubDevelopment with a named githubBundle requires isolated signed publication")
	}
	namespace, err := development.ParseNamespace(publication.RepositoryPrefix)
	if err != nil || namespace.Bundle() != environment.GitHubBundle {
		return e.New(e.CodeEngineCapability, "githubDevelopment with githubBundle %q requires its own development-%s publication namespace", environment.GitHubBundle, environment.GitHubBundle)
	}
	return nil
}

func (environment Environment) validateGitHubDevelopment() error {
	if len(environment.GitHubDispatchBranches) != 0 {
		return e.New(e.CodeEngineCapability, "githubDevelopment does not support githubDispatchBranches")
	}
	publication, signing := environment.Publication, environment.Signing
	if publication == nil && signing == nil {
		if environment.GitHubARC != "" || environment.DiskEvidence != "" {
			return e.New(e.CodeEngineCapability, "development disk execution requires isolated signed publication")
		}
		return nil
	}
	if publication == nil || signing == nil || publication.Mode != "per-output-v1" || signing.Mode != "cosign" ||
		publication.CredentialRef != development.WriteCredentialRef || publication.Anonymous || publication.PlainHTTP || len(publication.ImageTags) != 0 {
		return e.New(e.CodeEngineCapability, "development publication requires per-output-v1, cosign and its dedicated registry write credential without anonymous access, plain HTTP or image tags")
	}
	namespace, err := development.ParseNamespace(publication.RepositoryPrefix)
	if err != nil {
		return err
	}
	if namespace.Bundle() != environment.GitHubBundle {
		return e.New(e.CodeEngineCapability, "development namespace %s does not belong to githubBundle %q", publication.RepositoryPrefix, environment.GitHubBundle)
	}
	if signing.Identity != namespace.Identity() || signing.Issuer != development.Issuer {
		return e.New(e.CodeEngineCapability, "development signing requires its exact repository nvkr-dev workflow identity and GitHub issuer")
	}
	return nil
}

var githubCredentialRefPattern = regexp.MustCompile(`^github:[A-Za-z_][A-Za-z0-9_]*$`)

func validateHTTPSURL(label, value string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.ContainsAny(value, "?#") ||
		parsed.Opaque != "" || parsed.String() != value {
		return e.New(e.CodeInvalidCatalog, "%s %q must be a canonical HTTPS URL without userinfo, query, or fragment", label, value)
	}
	return nil
}

func (environment Environment) Digest() (string, error) {
	if err := environment.Validate(); err != nil {
		return "", err
	}
	return canonical.Digest(canonical.KindEnvironment, environment)
}

func sortedUnique(label string, values []string) error {
	copyValues := append([]string(nil), values...)
	sort.Strings(copyValues)
	for i, value := range values {
		if !namePattern.MatchString(value) || value != copyValues[i] || (i > 0 && value == values[i-1]) {
			return e.New(e.CodeInvalidCatalog, "%s must be canonical, sorted, and duplicate-free", label)
		}
	}
	return nil
}

func (profile Environment) RuntimeBinary() string {
	return containerruntime.Default(profile.Runtime.Runtime)
}

func (profile Runtime) validate() error {
	if len(profile.NativeToolchains) > 256 {
		return e.New(e.CodeInvalidCatalog, "native toolchain inventory exceeds 256 entries")
	}
	for digest, toolchain := range profile.NativeToolchains {
		if toolchain.GoManifest != "" || toolchain.GoRoot != "" || toolchain.Compiler != "" {
			if !canonical.IsDigest(digest) || toolchain.Layout != "" || toolchain.Bundle != "" {
				return e.New(e.CodeInvalidCatalog, "native Go and binary-bundle toolchain locations cannot be mixed")
			}
			for _, location := range []string{toolchain.GoManifest, toolchain.GoRoot, toolchain.Compiler} {
				if !filepath.IsAbs(location) || filepath.Clean(location) != location || strings.ContainsAny(location, "\r\n\x00") {
					return e.New(e.CodeInvalidCatalog, "native Go toolchain requires three clean absolute local paths")
				}
			}
			continue
		}
		if !canonical.IsDigest(digest) || !namePattern.MatchString(toolchain.Bundle) || strings.TrimSpace(toolchain.Layout) == "" || strings.ContainsAny(toolchain.Layout, "\r\n\x00") {
			return e.New(e.CodeInvalidCatalog, "native toolchain requires an exact digest, canonical bundle name and safe local layout path")
		}
	}
	if err := profile.PodmanStorageDriver.Validate(profile.Runtime); err != nil {
		return err
	}
	if profile.BuilderImage != "" {
		return e.New(e.CodeEngineCapability, "runtime builderImage requires the retired GitLab bootstrap adapter")
	}
	if _, err := containerruntime.Select(profile.Runtime, ""); err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err, "delivery runtime")
	}
	for label, image := range map[string]string{"runtimeImage": profile.RuntimeImage, "helperImage": profile.HelperImage} {
		if image != "" && !strings.Contains(image, "@sha256:") {
			return e.New(e.CodeUnpinnedSource, "delivery %s %q must be digest-pinned (name@sha256:...)", label, image)
		}
	}
	for _, service := range profile.Services {
		if !strings.Contains(service, "@sha256:") {
			return e.New(e.CodeUnpinnedSource, "delivery service %q must be digest-pinned (name@sha256:...)", service)
		}
	}
	for name, value := range profile.Variables {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\r\n\x00 ") || strings.ContainsAny(value, "\r\n\x00") {
			return e.New(e.CodeInvalidCatalog, "delivery variable %q has an unsafe name or value", name)
		}
	}
	for _, line := range profile.Setup {
		if strings.ContainsAny(line, "\r\n\x00") {
			return e.New(e.CodeInvalidCatalog, "delivery setup line must not contain control characters")
		}
	}
	if profile.ToolchainRegistry != "" {
		return e.New(e.CodeEngineCapability, "runtime.toolchainRegistry is retired; declare exact runtime.imageLocations source/repository bindings")
	}
	if err := validateImageLocations(profile.ImageLocations); err != nil {
		return err
	}
	if err := execution.ValidateBuildKitProfiles(profile.BuildKitProfiles); err != nil {
		return err
	}
	if profile.BuildNetworkPolicy != "" && profile.BuildNetworkPolicy != BuildNetworkOfflineOnly &&
		profile.BuildNetworkPolicy != BuildNetworkProducerDeclared {
		return e.New(e.CodeInvalidCatalog,
			"delivery buildNetworkPolicy %q is unsupported (offline-only|producer-declared)",
			profile.BuildNetworkPolicy)
	}
	return nil
}
