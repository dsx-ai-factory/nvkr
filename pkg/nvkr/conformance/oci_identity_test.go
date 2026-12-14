// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	stderrors "errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestParseRuntimeImageID(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	for _, scheme := range []string{"", "docker-pullable://", "containerd://", "cri-o://", "docker://"} {
		for _, bare := range []bool{false, true} {
			t.Run(scheme+map[bool]string{false: "named", true: "bare"}[bare], func(t *testing.T) {
				raw := scheme + "registry.example/app@" + d
				if bare {
					raw = scheme + d
				}
				p := ParseRuntimeImageID(raw)
				if p.Raw != raw || p.Scheme != scheme {
					t.Fatalf("lost raw facts: %+v", p)
				}
				if bare {
					if p.Digest != "" || p.LocalConfigID != d || p.Kind != OCIDigestKindConfig {
						t.Fatalf("config became manifest: %+v", p)
					}
				} else if p.Digest != d || p.Repository != "registry.example/app" || p.Kind != OCIDigestKindUnknown {
					t.Fatalf("lost named facts: %+v", p)
				}
			})
		}
	}
	for _, raw := range []string{"", "registry.example/app:latest", "registry.example/app@sha256:no", "garbage://registry.example/app@" + d} {
		t.Run(raw, func(t *testing.T) {
			p := ParseRuntimeImageID(raw)
			if p.Digest != "" || p.LocalConfigID != "" {
				t.Fatal(p)
			}
		})
	}
}
func TestClassifyRuntimeImage(t *testing.T) {
	a := "sha256:" + strings.Repeat("a", 64)
	b := "sha256:" + strings.Repeat("b", 64)
	index := "sha256:" + strings.Repeat("c", 64)
	unknown := "sha256:" + strings.Repeat("d", 64)
	expected := ExpectedOCIArtifact{Repository: "registry.example/app", ImageIndex: index, NativeManifests: map[string]string{"linux/arm64": a, "linux/amd64": b}}
	for _, tc := range []struct {
		name, id, platform, constraint string
		kind                           OCIDigestKind
		status                         OCIClassificationStatus
		level                          OCIIdentityLevel
		reason                         string
	}{
		{"arm child", a, "linux/arm64", "", OCIDigestKindUnknown, OCIClassificationMatched, OCIIdentityLevelNativeManifest, "native-manifest-match"},
		{"amd child", b, "linux/amd64", "", OCIDigestKindUnknown, OCIClassificationMatched, OCIIdentityLevelNativeManifest, "native-manifest-match"},
		{"index", index, "linux/arm64", "", OCIDigestKindUnknown, OCIClassificationMatched, OCIIdentityLevelIndex, "index-match-native-child-unmeasured"},
		{"wrong child requested index", b, "linux/arm64", "", OCIDigestKindUnknown, OCIClassificationMismatched, OCIIdentityLevelNone, "different-manifest"},
		{"unknown", unknown, "linux/arm64", "", OCIDigestKindUnknown, OCIClassificationUnverified, OCIIdentityLevelNone, "unknown-digest-kind"},
		{"known wrong", unknown, "linux/arm64", "", OCIDigestKindNativeManifest, OCIClassificationMismatched, OCIIdentityLevelNone, "different-manifest"},
		{"config", a, "linux/arm64", "", OCIDigestKindConfig, OCIClassificationUnverified, OCIIdentityLevelNone, "config-not-manifest"},
		{"missing node", a, "", "linux/arm64", OCIDigestKindUnknown, OCIClassificationUnverified, OCIIdentityLevelNone, "node-platform-unknown"},
		{"constraint", a, "linux/arm64", "linux/amd64", OCIDigestKindUnknown, OCIClassificationMismatched, OCIIdentityLevelNone, "node-platform-constraint-mismatch"},
		{"no child", a, "windows/amd64", "", OCIDigestKindUnknown, OCIClassificationUnverified, OCIIdentityLevelNone, "no-authenticated-child-for-platform"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyRuntimeImage(RuntimeImageInput{RawImageID: "registry.example/app@" + tc.id, RequestedImage: "registry.example/app@" + index, NodePlatform: tc.platform, ExpectedPlatform: tc.constraint, ObservedDigestKind: tc.kind}, expected, ObservationOCIAdmissionPolicy())
			if got.Status != tc.status || got.IdentityLevel != tc.level || got.Reason != tc.reason || got.NativeChildMeasured != (tc.level == OCIIdentityLevelNativeManifest) || !got.RequestedMatchesIndex {
				t.Fatalf("classification: %+v", got)
			}
			if tc.level == OCIIdentityLevelIndex && got.ExpectedNativeDigest != a {
				t.Fatal("index lost expected child")
			}
		})
	}
	for _, scheme := range []string{"containerd://", "cri-o://", "docker://"} {
		t.Run(scheme, func(t *testing.T) {
			raw := scheme + "registry.example/app@" + a
			if got := ClassifyRuntimeImage(RuntimeImageInput{RawImageID: raw, NodePlatform: "linux/arm64"}, expected, ObservationOCIAdmissionPolicy()); got.Status != OCIClassificationUnverified || got.Parsed.Digest != a {
				t.Fatal(got)
			}
			_, err := exactRuntimeReference(raw)
			var coded *e.Error
			if !stderrors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
				t.Fatalf("strict validate code: %v", err)
			}
		})
	}
	got := ClassifyRuntimeImage(RuntimeImageInput{RawImageID: "registry.example/other@" + a, NodePlatform: "linux/arm64"}, expected, ObservationOCIAdmissionPolicy())
	if got.Status != OCIClassificationMismatched || got.Reason != "repository-mismatch" {
		t.Fatal(got)
	}
}

func TestUnknownRuntimeKindAndIndependentPlatformConstraint(t *testing.T) {
	a := "sha256:" + strings.Repeat("a", 64)
	unknown := "sha256:" + strings.Repeat("d", 64)
	expected := ExpectedOCIArtifact{Repository: "registry.example/app", NativeManifests: map[string]string{"linux/arm64": a}}
	for _, tc := range []struct {
		name, raw, platform, constraint string
		kind                            OCIDigestKind
		status                          OCIClassificationStatus
		reason                          string
	}{
		{"unknown foreign repository", "registry.example/other@" + unknown, "linux/arm64", "", OCIDigestKindUnknown, OCIClassificationUnverified, "unknown-digest-kind"},
		{"known foreign repository", "registry.example/other@" + a, "linux/arm64", "", OCIDigestKindUnknown, OCIClassificationMismatched, "repository-mismatch"},
		{"missing image independent platform mismatch", "", "linux/arm64", "linux/amd64", OCIDigestKindUnknown, OCIClassificationMismatched, "node-platform-constraint-mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyRuntimeImage(RuntimeImageInput{RawImageID: tc.raw, NodePlatform: tc.platform, ExpectedPlatform: tc.constraint, ObservedDigestKind: tc.kind}, expected, ObservationOCIAdmissionPolicy())
			if got.Status != tc.status || got.Reason != tc.reason {
				t.Fatalf("classification: %+v", got)
			}
		})
	}
}
