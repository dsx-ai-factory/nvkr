// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"strings"

	"github.com/distribution/reference"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/opencontainers/go-digest"
)

type OCIDigestKind string

const (
	OCIDigestKindUnknown        OCIDigestKind = "unknown"
	OCIDigestKindConfig         OCIDigestKind = "config"
	OCIDigestKindNativeManifest OCIDigestKind = "native-manifest"
	OCIDigestKindImageIndex     OCIDigestKind = "image-index"
)

type OCIIdentityLevel string

const (
	OCIIdentityLevelNone           OCIIdentityLevel = "none"
	OCIIdentityLevelIndex          OCIIdentityLevel = "index"
	OCIIdentityLevelNativeManifest OCIIdentityLevel = "native-manifest"
)

type OCIClassificationStatus string

const (
	OCIClassificationMatched    OCIClassificationStatus = "matched"
	OCIClassificationMismatched OCIClassificationStatus = "mismatched"
	OCIClassificationUnverified OCIClassificationStatus = "unverified"
)

type ParsedRuntimeImageID struct {
	Raw, Scheme, Repository, Digest, LocalConfigID string
	Kind                                           OCIDigestKind
}

// OCIAdmissionPolicy is opaque so a caller cannot widen the admitted schemes.
type OCIAdmissionPolicy struct{ strict bool }

func ValidateOCIAdmissionPolicy() OCIAdmissionPolicy    { return OCIAdmissionPolicy{strict: true} }
func ObservationOCIAdmissionPolicy() OCIAdmissionPolicy { return ValidateOCIAdmissionPolicy() }

type ExpectedOCIArtifact struct {
	Repository, ImageIndex    string
	NativeManifests           map[string]string
	KnownOtherManifestDigests map[string]OCIDigestKind
}
type RuntimeImageInput struct {
	RequestedImage, RawImageID     string
	ObservedDigestKind             OCIDigestKind
	NodePlatform, ExpectedPlatform string
}
type RuntimeImageClassification struct {
	Status                                     OCIClassificationStatus
	IdentityLevel                              OCIIdentityLevel
	Parsed                                     ParsedRuntimeImageID
	ResolvedDigestKind                         OCIDigestKind
	ExpectedNativeDigest                       string
	NativeChildMeasured, RequestedMatchesIndex bool
	Reason                                     string
}

// ParseRuntimeImageID extracts facts with the existing OCI reference and digest
// libraries. Bare digests are local config IDs, never registry subjects.
func ParseRuntimeImageID(raw string) ParsedRuntimeImageID {
	p := ParsedRuntimeImageID{Raw: raw, Kind: OCIDigestKindUnknown}
	value := raw
	if scheme, rest, ok := strings.Cut(raw, "://"); ok {
		p.Scheme = scheme + "://"
		switch scheme {
		case "containerd", "cri-o", "docker", "docker-pullable":
			value = rest
		default:
			return p
		}
	}
	if d, err := digest.Parse(value); err == nil {
		p.LocalConfigID = d.String()
		p.Kind = OCIDigestKindConfig
		return p
	}
	parsed, err := reference.Parse(value)
	if err != nil {
		return p
	}
	if d, ok := parsed.(reference.Digested); ok {
		if n, ok := parsed.(reference.Named); ok {
			p.Repository = n.Name()
			p.Digest = d.Digest().String()
		}
	}
	return p
}

// exactOCIReference preserves conformance's strict byte-for-byte reference
// admission. Fact parsing deliberately accepts more than this consumer boundary.
func exactOCIReference(value string, policy OCIAdmissionPolicy) (string, string) {
	if !safetext.Valid(value, 1100, false) {
		return "", "runtime image ID is not bounded safe text"
	}
	if strings.HasPrefix(value, "docker-pullable://") {
		value = strings.TrimPrefix(value, "docker-pullable://")
	} else if strings.Contains(value, "://") {
		return "", "runtime image ID scheme cannot establish native manifest identity"
	}
	if !policy.strict {
		return "", "runtime image ID scheme cannot establish native manifest identity"
	}
	ref, err := name.NewDigest(value, name.StrictValidation)
	if err != nil || ref.Name() != value || !canonical.IsDigest(ref.DigestStr()) {
		return "", "runtime image ID requires an exact repository and native manifest digest"
	}
	return value, ""
}

// ClassifyRuntimeImage is pure description, not verification or a conformance
// gate. The caller must authenticate expectations before relying on them.
func ClassifyRuntimeImage(input RuntimeImageInput, expected ExpectedOCIArtifact, policy OCIAdmissionPolicy) RuntimeImageClassification {
	p := ParseRuntimeImageID(input.RawImageID)
	r := RuntimeImageClassification{Status: OCIClassificationUnverified, IdentityLevel: OCIIdentityLevelNone, Parsed: p, ResolvedDigestKind: p.Kind, Reason: "unsupported-runtime-identity"}
	r.RequestedMatchesIndex = expected.ImageIndex != "" && input.RequestedImage == expected.Repository+"@"+expected.ImageIndex
	if input.NodePlatform == "" {
		r.Reason = "node-platform-unknown"
		return r
	}
	if input.ExpectedPlatform != "" && input.ExpectedPlatform != input.NodePlatform {
		r.Status = OCIClassificationMismatched
		r.Reason = "node-platform-constraint-mismatch"
		return r
	}
	if _, reason := exactOCIReference(input.RawImageID, policy); reason != "" || p.Digest == "" {
		return r
	}
	r.ExpectedNativeDigest = expected.NativeManifests[input.NodePlatform]
	if !canonical.IsDigest(r.ExpectedNativeDigest) {
		r.Reason = "no-authenticated-child-for-platform"
		return r
	}

	if input.ObservedDigestKind == OCIDigestKindConfig {
		r.ResolvedDigestKind = OCIDigestKindConfig
		r.Reason = "config-not-manifest"
		return r
	}

	kind := input.ObservedDigestKind
	if known := expected.KnownOtherManifestDigests[p.Digest]; known == OCIDigestKindNativeManifest || known == OCIDigestKindImageIndex {
		kind = known
	}
	for _, d := range expected.NativeManifests {
		if d == p.Digest {
			kind = OCIDigestKindNativeManifest
		}
	}
	if p.Digest == expected.ImageIndex {
		kind = OCIDigestKindImageIndex
	}
	r.ResolvedDigestKind = kind
	if kind != OCIDigestKindNativeManifest && kind != OCIDigestKindImageIndex {
		r.ResolvedDigestKind = OCIDigestKindUnknown
		r.Reason = "unknown-digest-kind"
		return r
	}
	if expected.Repository != "" && expected.Repository != p.Repository {
		r.Status = OCIClassificationMismatched
		r.Reason = "repository-mismatch"
		return r
	}
	switch p.Digest {
	case r.ExpectedNativeDigest:
		r.Status = OCIClassificationMatched
		r.IdentityLevel = OCIIdentityLevelNativeManifest
		r.NativeChildMeasured = true
		r.ResolvedDigestKind = OCIDigestKindNativeManifest
		r.Reason = "native-manifest-match"
	case expected.ImageIndex:
		r.Status = OCIClassificationMatched
		r.IdentityLevel = OCIIdentityLevelIndex
		r.ResolvedDigestKind = OCIDigestKindImageIndex
		r.Reason = "index-match-native-child-unmeasured"
	default:
		r.Status = OCIClassificationMismatched
		r.Reason = "different-manifest"
	}
	return r
}
