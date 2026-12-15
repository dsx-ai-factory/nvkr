// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package lifecycle owns the Definition-to-Run-to-Release workflow.
// PrepareFiles freezes a Run attempt for ExecuteLocal; GenerateFiles prepares
// hosted execution, and Consumer.Verify verifies published Release payloads under
// consumer policy. Consumer.Authenticate checks signed claims without payloads.
// This package owns frozen output requirements, attempt state,
// outer publication membership and public projections. Definition owns authored
// admission, factory owns compilation and typed payload observation, and delivery
// owns publication bytes.
package lifecycle

import (
	"regexp"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/signkey"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

const (
	DefinitionAPIVersion              = definition.DefinitionAPIVersion
	DefinitionKind                    = definition.DefinitionKind
	EnvironmentAPIVersion             = definition.EnvironmentAPIVersion
	EnvironmentObjectStoresAPIVersion = definition.EnvironmentObjectStoresAPIVersion
	EnvironmentKind                   = definition.EnvironmentKind
	RunSchemaVersion                  = "nvkr.dev/run/v4"
	// CompositeRunSchemaVersion is the Run major carrying an ADR-26
	// composition record; plain Run records keep v4 bytes.
	CompositeRunSchemaVersion = "nvkr.dev/run/v5"
	// BootRunSchemaVersion is the Run major compiled from a selective boot Plan.
	// A complete Run carries its bootInventories; a composite one also carries
	// its composition record.
	BootRunSchemaVersion = "nvkr.dev/run/v6"
	ReleaseSchemaVersion = "nvkr.dev/release/v4"
)

const (
	OutputExecutable           = definition.OutputExecutable
	OutputOCI                  = definition.OutputOCI
	OutputAPT                  = definition.OutputAPT
	OutputHelm                 = definition.OutputHelm
	OutputBundle               = definition.OutputBundle
	OutputDiskImage            = definition.OutputDiskImage
	OutputDebianPackage        = definition.OutputDebianPackage
	LaneQualified              = string(factory.TierQualified)
	LanePipeline               = string(factory.TierPipelineAttested)
	LaneUnqualified            = string(factory.TierStaticUnqualified)
	LaneLocalExecution         = string(factory.TierLocalExecution) // ADR-18 §8 local publication profile; never release scope
	ScopeAuthenticity          = "authenticity"
	ScopeArtifactPublication   = "artifact-publication"
	ScopeSelectedBootArtifacts = "selected-boot-artifacts"
	ScopeRelease               = "release"
)

// DiskEvidenceRequirement is the minimum disk evidence a consumer accepts.
// Pipeline-attested verification defaults to producer-only evidence. Qualified
// verification requires strict evidence and cannot select the weaker minimum.
type DiskEvidenceRequirement string

const (
	DiskEvidenceStrict          DiskEvidenceRequirement = "strict"
	DiskEvidencePackages        DiskEvidenceRequirement = "packages"
	DiskEvidenceBuildProvenance DiskEvidenceRequirement = sbom.DiskBuildProvenance
	DiskEvidenceGuestInventory  DiskEvidenceRequirement = sbom.DiskGuestInventory
)

var namePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?$`)

type Metadata = definition.Metadata
type Definition = definition.Definition
type Catalog = definition.Catalog
type DefinitionOutput = definition.DefinitionOutput
type HelmOutput = definition.HelmOutput
type APTOutput = definition.APTOutput
type Environment = definition.Environment
type SourceAccess = definition.SourceAccess
type ToolchainAccess = definition.ToolchainAccess
type ToolchainReader = definition.ToolchainReader
type Publication = definition.Publication
type ObjectStoreDestination = definition.ObjectStoreDestination
type S3ObjectStoreDestination = definition.S3ObjectStoreDestination
type ObjectStoreTransfer = definition.ObjectStoreTransfer
type Runtime = definition.Runtime
type Signing = definition.Signing

// Artifact is an immutable public output or evidence reference. It always names
// exact observed bytes; required output slots use a separate internal record.
type Artifact = delivery.Output

// GitLabInvocation describes the provider-authenticated finalizer invocation.
// Serialized metadata does not restore a provider receipt or publication authority.
type GitLabInvocation struct {
	APIURL     string `json:"apiURL"`
	ProjectID  uint64 `json:"projectID"`
	PipelineID uint64 `json:"pipelineID"`
	JobID      uint64 `json:"jobID"`
	Commit     string `json:"commit"`
	Ref        string `json:"ref"`
	Source     string `json:"source"`
}

// Run joins frozen expectations to observations without deriving requirements
// from success. Plans and node reports are inspectable internal records.
type Run struct {
	SchemaVersion     string                              `json:"schemaVersion"`
	Attempt           string                              `json:"attempt"`
	DefinitionDigest  string                              `json:"definitionDigest"`
	EnvironmentDigest string                              `json:"environmentDigest"`
	PlanDigest        string                              `json:"planDigest"`
	Lane              string                              `json:"lane"`
	Status            string                              `json:"status"`
	Expected          []requiredOutput                    `json:"expected"`
	Observed          []Artifact                          `json:"observed,omitempty"`
	Failure           *runFailure                         `json:"failure,omitempty"`
	ContentSubject    string                              `json:"contentSubject,omitempty"`
	NativeSelection   *factory.NativeSelectionDescription `json:"nativeSelection,omitempty"`
	// GitLab is descriptive finalizer metadata, not serialized provider authority.
	GitLab *GitLabInvocation `json:"gitlab,omitempty"`

	// Composition binds a composite Run's members and per-output attribution;
	// definitionDigest then names the composite (ADR-26 §4).
	Composition *definition.CompositionRecord `json:"composition,omitempty"`
	// BootInventories locate each selective destination's committed inventory
	// after every provider job succeeded. They are descriptive locators for
	// consumers to pin, never selected-artifact receipts (ADR-20).
	BootInventories []factory.BootInventoryLocator `json:"bootInventories,omitempty"`
}

type requiredOutput struct {
	ExecutableIndex  *factory.ExecutableIndexPlan `json:"executableIndex,omitempty"`
	Derived          *derivedoutput.Binding       `json:"derived,omitempty"`
	ImageIndex       *factory.ImageIndexPlan      `json:"imageIndex,omitempty"`
	Name             string                       `json:"name"`
	Kind             string                       `json:"kind"`
	ArtifactID       string                       `json:"artifactId"`
	MemberArtifactID string                       `json:"memberArtifactId"`
	BuildDigest      string                       `json:"buildDigest"`
	Components       []string                     `json:"components"`
	ComponentResults []string                     `json:"componentResults"`
}

type runFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Release is the public, immutable projection returned after lane-specific
// closure verification. Wire manifests and qualified receipts retain their own
// schemas and identities behind this view.
type Release struct {
	SchemaVersion  string     `json:"schemaVersion"`
	Subject        string     `json:"subject"`
	Lane           string     `json:"lane"`
	Scope          string     `json:"scope"`
	Artifacts      []Artifact `json:"artifacts"`
	ContentSubject string     `json:"contentSubject"`
	PolicyDigest   string     `json:"policyDigest"`
}

// VerificationPolicy identifies the exact lane and trust requirements a
// consumer accepts. Empty signer policy never authorizes pipeline evidence.
type VerificationPolicy struct {
	// PublicKey and KeyIdentity select an explicit key authority. Empty fields
	// retain keyless verification; there is no certificate-to-key fallback.
	PublicKey           string                  `json:"publicKey,omitempty"`
	KeyIdentity         string                  `json:"keyIdentity,omitempty"`
	Lane                string                  `json:"lane"`
	Scope               string                  `json:"scope"`
	IdentityRegexp      string                  `json:"identityRegexp,omitempty"`
	Issuer              string                  `json:"issuer,omitempty"`
	MinimumDiskEvidence DiskEvidenceRequirement `json:"minimumDiskEvidence,omitempty"`
}

func (policy VerificationPolicy) Validate() error {
	if policy.PublicKey != "" || policy.KeyIdentity != "" {
		if (policy.Lane != LanePipeline && policy.Lane != LaneLocalExecution) || policy.KeyIdentity == "" || policy.IdentityRegexp != "^"+regexp.QuoteMeta(policy.KeyIdentity)+"$" {
			return e.New(e.CodeTrustPolicyMissing, "explicit-key verification requires an exact key identity in the pipeline-attested or local execution lane")
		}
		if _, err := signkey.NormalizePublicKey([]byte(policy.PublicKey)); err != nil {
			return err
		}
	}
	switch policy.MinimumDiskEvidence {
	case "", DiskEvidenceBuildProvenance, DiskEvidenceGuestInventory:
	case DiskEvidenceStrict:
		if policy.Lane != LaneQualified {
			return e.New(e.CodeTrustPolicyMissing, "strict out-of-band disk evidence is retired")
		}
	default:
		return e.New(e.CodeTrustPolicyMissing, "minimum disk evidence %q is unsupported", policy.MinimumDiskEvidence)
	}
	switch policy.Lane {
	case LaneQualified:
		if policy.Scope != ScopeRelease {
			return e.New(e.CodeTrustPolicyMissing, "qualified verification requires full release scope")
		}
		if policy.MinimumDiskEvidence != "" && policy.MinimumDiskEvidence != DiskEvidenceStrict {
			return e.New(e.CodeTrustPolicyMissing, "qualified verification requires strict disk evidence")
		}
		return nil
	case LanePipeline:
		if policy.Scope != ScopeAuthenticity && policy.Scope != ScopeArtifactPublication && policy.Scope != ScopeSelectedBootArtifacts && policy.Scope != ScopeRelease {
			return e.New(e.CodeTrustPolicyMissing, "pipeline-attested verification requires an explicit supported scope")
		}
		if strings.TrimSpace(policy.IdentityRegexp) == "" || strings.TrimSpace(policy.Issuer) == "" {
			return e.New(e.CodeTrustPolicyMissing, "pipeline-attested verification requires identity and issuer")
		}
		// A local profile key names only the local execution lane.
		if policy.KeyIdentity == definition.LocalKeyIdentity {
			return e.New(e.CodeTrustPolicyMissing, "pipeline-attested verification cannot trust the local publication key identity")
		}
		if _, err := regexp.Compile(policy.IdentityRegexp); err != nil {
			return e.Wrap(e.CodeTrustPolicyMissing, err, "compiling verification identity policy")
		}
		return nil
	case LaneLocalExecution:
		if policy.Scope != ScopeArtifactPublication && policy.Scope != ScopeSelectedBootArtifacts {
			return e.New(e.CodeTrustPolicyMissing, "local execution verification is limited to artifact publication scopes, never release")
		}
		if policy.PublicKey == "" {
			return e.New(e.CodeEngineCapability, "local execution keyless verification is not implemented")
		}
		// The key block above already bound the identity regexp to KeyIdentity.
		if policy.KeyIdentity != definition.LocalKeyIdentity || policy.Issuer != definition.LocalKeyIssuer {
			return e.New(e.CodeTrustPolicyMissing, "local execution verification requires the fixed local key identity and issuer")
		}
		return nil
	default:
		return e.New(e.CodeTrustPolicyMissing, "verification policy lane %q is unsupported", policy.Lane)
	}
}

func (policy VerificationPolicy) Digest() (string, error) {
	if err := policy.Validate(); err != nil {
		return "", err
	}
	policy.MinimumDiskEvidence = policy.diskEvidenceMinimum()
	return canonical.Digest(canonical.KindVerificationPolicy, policy)
}

func (policy VerificationPolicy) diskEvidenceMinimum() DiskEvidenceRequirement {
	if policy.MinimumDiskEvidence != "" {
		return policy.MinimumDiskEvidence
	}
	if policy.Lane == LaneQualified {
		return DiskEvidenceStrict
	}
	return DiskEvidenceBuildProvenance
}
