// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import "github.com/dsx-ai-factory/nvkr/pkg/nvkr/conformance"

type ComparisonOutcome string

const (
	OutcomeMatched                 ComparisonOutcome = "matched"
	OutcomeMismatched              ComparisonOutcome = "mismatched"
	OutcomeNotObserved             ComparisonOutcome = "not-observed"
	OutcomeUnverified              ComparisonOutcome = "unverified"
	OutcomeExplicitlyNonApplicable ComparisonOutcome = "explicitly-non-applicable"
)

type ArtifactClass string

const (
	ArtifactClassOCIImage   ArtifactClass = "oci-image"
	ArtifactClassHelmChart  ArtifactClass = "helm-chart"
	ArtifactClassOSImage    ArtifactClass = "os-image"
	ArtifactClassPackage    ArtifactClass = "package"
	ArtifactClassExecutable ArtifactClass = "executable" // Native binary delivery; ADR-28 joins remain unsupported.
)

// WorkloadSelector identifies where a selected output is expected in the frozen scope.
type WorkloadSelector struct {
	Namespace     string        // required non-empty
	PodNamePrefix string        // optional prefix match
	LabelSelector string        // optional label selector match
	ContainerName string        // optional exact container name
	ContainerType ContainerType // optional container type constraint
}

// ExpectedPlacement maps one Release output to one required deployment placement (ADR-19 downstream input).
// Evaluated independently so surplus at one placement cannot mask a shortfall at another.
type ExpectedPlacement struct {
	PlacementID           string // unique within profile
	OutputName            string // must reference an output in Baseline
	Selector              WorkloadSelector
	ExpectedCount         int                          // required distinct Pod UIDs; must be >= 1
	ExpectedPlatform      string                       // optional constraint on observed node platform; never an override
	RequiredIdentityLevel conformance.OCIIdentityLevel // empty accepts index or native; native-manifest requires a measured child
}

// NonApplicableOutput pre-declares a selected baseline output as explicitly non-applicable (ADR-29 §3).
type NonApplicableOutput struct {
	OutputName string
	Reason     string // required non-empty
}

// ComparisonProfile is caller invocation settings, distinct from Verification Policy (ADR-29 §2).
// Contains no ArtifactClass field; class is owned strictly by the lifecycle-authenticated Baseline.
type ComparisonProfile struct {
	ExpectedClusterUID string // compared only when non-empty (ADR-29 §3)
	Placements         []ExpectedPlacement
	NonApplicable      []NonApplicableOutput
}

// Separate claims per ADR-29 §1: produced/acquired identity, installation attribution, runtime measurement.

type SelectedArtifactClaim struct {
	OutputName              string
	Class                   ArtifactClass
	DigestDomain            string            // e.g. oci-image-index | oci-native-manifest | helm-chart-archive | os-disk-image | package | binary-bundle-manifest
	SubjectDigest           string            // exact authenticated digest of the selected output (e.g. index digest or chart archive digest)
	Repository              string            // OCI repository, if applicable
	ExpectedNativeManifests map[string]string // platform -> canonical native digest, if OCI
}

type InstallationAttributionClaim struct {
	Status      string // profile-placement | ambiguous-join | owner-record-unavailable | explicitly-non-applicable | unmapped
	PlacementID string
	Detail      string
}

type RuntimeMeasurementClaim struct {
	IdentityLevel         conformance.OCIIdentityLevel
	ObservedDigest        string
	ObservedDigestKind    conformance.OCIDigestKind
	LocalConfigID         string
	ExpectedNativeDigest  string
	NativeChildMeasured   bool
	RequestedMatchesIndex bool
	ScopeNote             string // explicit measurement limits (e.g. native child unmeasured on index match; no writable-layer/memory measurement)
}

type RequirementCoverage struct {
	Status           string // complete | incomplete | unknown | not-covered
	NamespaceCovered bool
	SelectorCovered  bool
	NodesCovered     bool
	Gaps             []Gap
}

type ObservedInstanceComparison struct {
	Namespace      string
	PodName        string
	PodUID         string
	NodeName       string
	NodeUID        string
	NodePlatform   string
	ContainerName  string
	ContainerType  ContainerType
	RequestedImage string
	RawImageID     string
	Outcome        ComparisonOutcome
	Measurement    RuntimeMeasurementClaim
	Reason         string
}

type PlacementComparison struct {
	PlacementID           string
	Selector              WorkloadSelector
	ExpectedPlatform      string
	RequiredIdentityLevel conformance.OCIIdentityLevel
	ExpectedCount         int
	ObservedCount         int // distinct, unambiguously joined Pod UIDs only
	Coverage              RequirementCoverage
	Outcome               ComparisonOutcome
	Instances             []ObservedInstanceComparison
	// AmbiguousInstances includes overlapping placements, duplicate/conflicting
	// identities, missing Pod UIDs and unknown selector joins. Never counted
	// toward ObservedCount; ambiguity does not establish placement overlap.
	AmbiguousInstances []ObservedInstanceComparison
	Reason             string
}

type OutputComparison struct {
	Selected     SelectedArtifactClaim
	Installation InstallationAttributionClaim
	Outcome      ComparisonOutcome
	Placements   []PlacementComparison // evaluated separately; never pooled across placements
	Reason       string
}

type TargetIdentityCheck struct {
	ExpectedClusterUID string
	ObservedClusterUID string
	Status             ComparisonOutcome // matched | mismatched | unverified | explicitly-non-applicable
}

type ComparisonReport struct {
	Assertion             string
	Source                Source
	CaptureCoverage       Coverage
	Gaps                  []Gap
	TargetIdentity        TargetIdentityCheck
	ReleaseID             string
	BaselineAuthenticated bool
	OverallOutcome        ComparisonOutcome
	Outputs               []OutputComparison // accounts for EVERY selected output in Baseline
	Unexpected            []ContainerImage   // observed containers in scope matching 0 placements
	// Ambiguous retains unresolved joins: placement overlap, duplicate or
	// conflicting Pod/container identities, missing Pod UIDs, or unknown
	// selector evidence. It does not establish placement overlap.
	Ambiguous []ContainerImage
}

type PrivateExportResult struct {
	Dir             string
	ObservationPath string
	ComparisonPath  string
}
