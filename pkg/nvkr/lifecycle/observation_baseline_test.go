// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestObservationBaselineLifecycleBoundary(t *testing.T) {
	for _, source := range []*AuthenticatedRelease{nil, {}} {
		_, err := source.ObservationBaseline()
		assertCode(t, err, e.CodeUnverifiedRef)
	}
	for _, b := range []*ObservationBaseline{nil, {}} {
		_, err := b.Description()
		assertCode(t, err, e.CodeUnverifiedRef)
	}
	layout, digest := authenticityMetadataFixture(t)
	consumer := &Consumer{verifier: &authenticityVerifier{}, inspection: InspectionOptions{LayoutPath: layout}}
	source, err := consumer.Authenticate(t.Context(), "registry.example.test/releases@"+digest, authenticityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := source.ObservationBaseline()
	if err != nil {
		t.Fatal(err)
	}
	d, err := baseline.Description()
	if err != nil {
		t.Fatal(err)
	}
	d.Artifacts[0].Digest = "mutated"
	d.Artifacts[0].Components[0] = "mutated"
	d.PolicyDigest = "mutated"
	again, err := baseline.Description()
	if err != nil || again.Artifacts[0].Digest == "mutated" || again.Artifacts[0].Components[0] == "mutated" || again.PolicyDigest == "mutated" {
		t.Fatalf("mutable baseline: %+v %v", again, err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = source.ObservationBaseline()
	assertCode(t, err, e.CodeUnverifiedRef)
	if _, err = baseline.Description(); err != nil {
		t.Fatalf("immutable projection revoked with source: %v", err)
	}
	raw, err := json.Marshal(again)
	if err != nil {
		t.Fatal(err)
	}
	var forged ObservationBaseline
	//nolint:staticcheck // Prove detached data cannot restore the capability.
	if err = json.Unmarshal(raw, &forged); err != nil {
		t.Fatal(err)
	}
	_, err = forged.Description()
	assertCode(t, err, e.CodeUnverifiedRef)
}

func TestObservationBaselineProjectsAuthenticatedNativeChildren(t *testing.T) {
	for _, arches := range [][]string{{"amd64"}, {"amd64", "arm64"}} {
		t.Run(fmt.Sprint(arches), func(t *testing.T) {
			sourceLayout, digest := indexPublicationLayout(t, arches...)
			layout := filepath.Join(t.TempDir(), "metadata")
			if _, err := delivery.ExportMetadata(t.Context(), sourceLayout, layout); err != nil {
				t.Fatal(err)
			}
			consumer := &Consumer{verifier: &authenticityVerifier{}, inspection: InspectionOptions{LayoutPath: layout}}
			source, err := consumer.Authenticate(t.Context(), "registry.example.test/releases@"+digest, authenticityPolicy())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = source.Close() }()
			baseline, err := source.ObservationBaseline()
			if err != nil {
				t.Fatal(err)
			}
			description, err := baseline.Description()
			if err != nil {
				t.Fatal(err)
			}
			index := description.Artifacts[0].ImageIndex
			if index == nil || len(index.Children) != len(arches) {
				t.Fatalf("native children lost: %+v", description)
			}
			child := index.Children[0].ManifestDigest
			index.Children[0].ManifestDigest = "mutated"
			index.RequiredPlatforms[0] = "mutated"
			again, err := baseline.Description()
			if err != nil || again.Artifacts[0].ImageIndex.Children[0].ManifestDigest != child || again.Artifacts[0].ImageIndex.RequiredPlatforms[0] == "mutated" {
				t.Fatalf("mutable native children: %+v %v", again, err)
			}
		})
	}
}

func TestObservationBaselineRejectsMalformedAuthenticatedSelection(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		name   string
		change func(*authenticatedReleaseState)
		code   e.Code
	}{
		{"chart archive", func(*authenticatedReleaseState) {}, ""},
		{"closed", func(s *authenticatedReleaseState) { s.valid = false }, e.CodeUnverifiedRef},
		{"empty selection", func(s *authenticatedReleaseState) { s.description.Artifacts = nil }, e.CodeUnverifiedRef},
		{"duplicate output", func(s *authenticatedReleaseState) {
			s.description.Artifacts = append(s.description.Artifacts, s.description.Artifacts[0])
		}, e.CodeUnverifiedRef},
		{"malformed output", func(s *authenticatedReleaseState) { s.description.Artifacts[0].Digest = "unverified" }, e.CodeUnverifiedRef},
		{"missing archive", func(s *authenticatedReleaseState) { s.chartArchiveDigests = nil }, e.CodeUnverifiedRef},
		{"missing policy", func(s *authenticatedReleaseState) { s.description.PolicyDigest = "" }, e.CodeUnverifiedRef},
		{"unsupported class is descriptive", func(s *authenticatedReleaseState) { s.description.Artifacts[0].Kind = "unsupported-class" }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Private malformed state is a defense-in-depth fixture. External callers
			// cannot issue this state; the normal Authenticate route is tested above.
			source := &AuthenticatedRelease{state: &authenticatedReleaseState{valid: true, description: AuthenticityDescription{Subject: "registry.example/releases@" + digest, PolicyDigest: digest, Artifacts: []Artifact{{Name: "chart", Kind: OutputHelm, Digest: digest}}}, chartArchiveDigests: map[string]string{"chart": digest}}}
			tc.change(source.state)
			baseline, err := source.ObservationBaseline()
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if baseline != nil {
					t.Fatal("invalid baseline issued")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			view, err := baseline.Description()
			if err != nil {
				t.Fatal(err)
			}
			view.ChartArchiveDigests["chart"] = "mutated"
			again, err := baseline.Description()
			if err != nil || again.ChartArchiveDigests["chart"] != digest {
				t.Fatal("archive digest map was not frozen")
			}
		})
	}
}
