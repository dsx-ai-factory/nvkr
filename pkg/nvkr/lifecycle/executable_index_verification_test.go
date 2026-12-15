// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

func executableConsumerFixture(t *testing.T, attested bool) (string, string, Artifact) {
	t.Helper()
	_, artifact := executableIndexRunFixture(t)
	binding := artifact.ExecutableIndex
	request := delivery.ExecutableIndexRequest{Identity: binding.Description.Identity, RequiredPlatforms: binding.Description.RequiredPlatforms}
	for _, child := range binding.Description.Children {
		path := filepath.Join(t.TempDir(), "cli")
		if err := os.WriteFile(path, []byte(child.Platform), 0o600); err != nil {
			t.Fatal(err)
		}
		request.Children = append(request.Children, delivery.ExecutableIndexChildInput{Platform: child.Platform, Executables: []string{"cli"}, Files: []delivery.BinaryFileInput{{Name: "cli", Path: path, InstallPath: "/usr/local/bin/cli", Mode: 0o755}}})
	}
	index, err := delivery.BuildExecutableIndex(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	layout := filepath.Join(t.TempDir(), "index")
	if err := index.WriteLayout(t.Context(), layout); err != nil {
		t.Fatal(err)
	}
	content, err := delivery.ContentDigest([]Artifact{artifact})
	if err != nil {
		t.Fatal(err)
	}
	objects := []delivery.ObjectInput{{Name: "cli", Kind: "executable-index", ArtifactType: delivery.MediaOCIIndex, Path: layout, Layout: true, SemanticDigest: artifact.Digest, BlobDigest: artifact.Digest,
		Output: &delivery.OutputBinding{Repository: "cli", Format: "executable", BuildDigest: artifact.BuildDigest, Components: artifact.Components, ExecutableIndex: binding}}}
	for _, native := range binding.Builds {
		subject := native.BuildSubjects[0].Digest
		bom, err := sbom.NewSubject(native.BuildDigest, "cli", subject)
		if err != nil {
			t.Fatal(err)
		}
		bom, err = sbom.ForSubject(bom, subject, "build-output", "")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := bom.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		digest, err := bom.Digest()
		if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, delivery.ObjectInput{Name: "sbom-" + strings.TrimPrefix(digest, "sha256:"), Kind: "sbom", ArtifactType: "application/vnd.cyclonedx+json", LayerMediaType: "application/vnd.cyclonedx+json", SemanticDigest: digest, Bytes: raw,
			Evidence: &delivery.EvidenceBinding{Outputs: []string{"cli"}, Platform: native.Platform, Component: "cli", Stage: "build-output", SubjectKind: "file", SubjectDigest: subject}})
	}
	prepared := filepath.Join(t.TempDir(), "prepared")
	result, err := delivery.BuildPublicationRoot(t.Context(), prepared, delivery.PublicationRequest{Release: &delivery.ReleaseMetadata{DefinitionDigest: artifact.BuildDigest, EnvironmentDigest: artifact.BuildDigest, PlanDigest: artifact.BuildDigest, ContentSubject: content}, Objects: objects})
	if err != nil {
		t.Fatal(err)
	}
	if !attested {
		return prepared, result.RootDigest, artifact
	}
	signed, result := attestFixtureLayout(t, prepared)
	return signed, result.RootDigest, artifact
}

func TestConsumerVerifyExecutableIndex(t *testing.T) {
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"complete", ""},
		{"missing index signature", e.CodeSignatureInvalid},
		{"missing amd64 signature", e.CodeSignatureInvalid},
		{"missing arm64 signature", e.CodeSignatureInvalid},
		{"missing SBOM attestation", e.CodeProvenanceMissing},
		{"bad SBOM attestation", e.CodeSignatureInvalid},
		{"verifier without SBOM support", e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout, root, artifact := executableConsumerFixture(t, tc.name != "missing SBOM attestation")
			ref := "registry.example.test/release@" + root
			v := &authenticityVerifier{}
			missing := ""
			switch tc.name {
			case "missing index signature":
				missing = artifact.Digest
			case "missing amd64 signature":
				missing = artifact.ExecutableIndex.Description.Children[0].ManifestDigest
			case "missing arm64 signature":
				missing = artifact.ExecutableIndex.Description.Children[1].ManifestDigest
			case "bad SBOM attestation":
				v.evidence = func(context.Context, string, []byte) error {
					return e.New(e.CodeSignatureInvalid, "rejected native SBOM")
				}
			}
			v.mutate = func(_ int, record *sign.VerificationRecord) {
				if record.Digest == missing {
					record.SignatureVerified = false
				}
			}
			var verifier sign.OCISigner = v
			if tc.name == "verifier without SBOM support" {
				verifier = struct{ sign.OCISigner }{v}
			}
			var held *delivery.Publication
			consumer := &Consumer{verifier: verifier, materialize: func(ctx context.Context, _ string) (*delivery.Publication, error) {
				var err error
				held, err = delivery.OpenPublication(ctx, layout, root)
				return held, err
			}}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			verified, err := consumer.Verify(ctx, ref, VerificationPolicy{Lane: LanePipeline, Scope: ScopeArtifactPublication, IdentityRegexp: "^builder$", Issuer: "issuer"})
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if verified != nil {
					t.Fatal("failure issued a capability")
				}
				if _, err := held.Description(ref); err == nil {
					t.Fatal("failed verification retained payload authority")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer verified.Close()
			description, err := verified.Description()
			if err != nil || len(description.Artifacts) != 1 || description.Artifacts[0].ExecutableIndex == nil || v.calls != 4 || v.bundles != 2 {
				t.Fatalf("incomplete verification: %+v, signatures=%d SBOMs=%d err=%v", description, v.calls, v.bundles, err)
			}
		})
	}
}
