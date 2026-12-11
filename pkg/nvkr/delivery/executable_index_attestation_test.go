// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// Synthetic envelopes exercise both production handoffs, not signing services.
func TestExecutableIndexAttestationPublicationModes(t *testing.T) {
	for _, mode := range []string{"single-root", "per-output-v1"} {
		t.Run(mode, func(t *testing.T) {
			source, prepared, binding := executablePublicationFixture(t)
			parent := t.TempDir()
			out := filepath.Join(parent, "final")
			seen := map[string]int{}
			attest := func(_ context.Context, subject string, document []byte) ([]byte, error) {
				seen[subject]++
				return imageIndexFixtureAttestation(subject, document)
			}
			var result Result
			var err error
			if mode == "single-root" {
				result, err = AttestPreparedEvidence(t.Context(), source, out, attest)
			} else {
				controls, signed := filepath.Join(parent, "controls"), filepath.Join(parent, "signed")
				exported, exportErr := ExportMetadataWithExpectedRoot(t.Context(), source, controls, prepared.RootDigest)
				if exportErr != nil {
					t.Fatal(exportErr)
				}
				attested, attestErr := AttestPreparedMetadata(t.Context(), controls, signed, exported.RootDigest, attest)
				if attestErr != nil {
					t.Fatal(attestErr)
				}
				result, err = CompleteAttestedPreparation(t.Context(), source, signed, out, prepared.RootDigest, attested.RootDigest,
					func(_ context.Context, subject string, bundle []byte) error {
						_, err := sbom.AttestedDocument(bundle, subject)
						return err
					})
			}
			if err != nil {
				t.Fatal(err)
			}
			inspection, err := Inspect(t.Context(), out)
			if err != nil {
				t.Fatal(err)
			}
			if inspection.RootDigest != result.RootDigest {
				t.Fatal("completion changed root")
			}
			if err := RequireAttestedEvidence(inspection); err != nil {
				t.Fatal(err)
			}
			for _, native := range binding.Builds {
				if seen[native.BuildSubjects[0].Digest] != 1 {
					t.Fatal("missing raw-file attestation")
				}
			}
			for _, object := range inspection.Root.Objects {
				if object.Evidence == nil {
					continue
				}
				manifest, err := flatManifest(t.Context(), out, object)
				if err != nil {
					t.Fatal(err)
				}
				for _, child := range binding.Description.Children {
					if child.Platform == object.Evidence.Platform &&
						(manifest.Subject == nil || manifest.Subject.MediaType != MediaOCIManifest || manifest.Subject.Digest != child.ManifestDigest || manifest.Subject.Size != child.Size) {
						t.Fatal("SBOM attachment lost native manifest identity")
					}
				}
			}
			held, err := OpenPublication(t.Context(), out, result.RootDigest)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			if err := held.RequireAttestedEvidence(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
