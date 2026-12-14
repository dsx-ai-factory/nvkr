// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestInventoryMetadataSubjectBinding(t *testing.T) {
	document := []byte("inventory: original\n")
	archive, err := derivedoutput.InventoryArchive(t.Context(), document)
	if err != nil {
		t.Fatal(err)
	}
	for _, representation := range []OCIRepresentation{"", OCINVKRCompatibleV1} {
		t.Run(string(representation), func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "inventory.tar.gz")
			if err := os.WriteFile(source, archive, 0o600); err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(t.TempDir(), "inventory")
			if _, err := BuildInventoryArtifactWithRepresentation(t.Context(), root, "inventory", source, digestBytes(archive), representation); err != nil {
				t.Fatal(err)
			}
			descriptor, raw, err := ReadArtifact(t.Context(), root)
			if err != nil || !bytes.Equal(raw, archive) {
				t.Fatalf("inventory archive changed: %v", err)
			}
			object := PublishedObject{DescriptorDigest: descriptor.Digest, Size: descriptor.Size, BlobDigest: digestBytes(archive)}
			manifest, err := flatManifest(t.Context(), root, object)
			if err != nil {
				t.Fatal(err)
			}
			if manifest.Annotations[inventoryFileDigestAnnotation] != digestBytes(document) {
				t.Fatal("manifest did not derive its subject from the preserved file")
			}
			for _, scenario := range []string{"exact", "missing binding", "substituted binding", "oversized archive"} {
				t.Run(scenario, func(t *testing.T) {
					changed := manifest
					changed.Annotations = map[string]string{}
					for key, value := range manifest.Annotations {
						changed.Annotations[key] = value
					}
					changed.Layers = append([]Descriptor(nil), manifest.Layers...)
					switch scenario {
					case "missing binding":
						delete(changed.Annotations, inventoryFileDigestAnnotation)
					case "substituted binding":
						changed.Annotations[inventoryFileDigestAnnotation] = digestBytes([]byte("substitution"))
					case "oversized archive":
						changed.Layers[0].Size = maxDerivedInventoryArchiveBytes + 1
					}
					// A self-consistent manifest hash cannot authorize a false file claim.
					metadata := t.TempDir()
					writer := layoutWriter{root: metadata, plain: true}
					d, err := writer.addJSONBlob(changed, MediaOCIManifest)
					if err != nil {
						t.Fatal(err)
					}
					o := object
					o.DescriptorDigest, o.Size = d.Digest, d.Size
					err = verifyInventoryMetadataSubject(t.Context(), metadata, o, digestBytes(document))
					var want e.Code
					if scenario != "exact" {
						want = e.CodeVerifyFailed
					}
					assertInventoryPublicationCode(t, err, want)
					if scenario == "substituted binding" {
						// Even a matching declared subject must fail when the actual file differs.
						if err := verifyInventoryMetadataSubject(t.Context(), metadata, o, changed.Annotations[inventoryFileDigestAnnotation]); err != nil {
							t.Fatal(err)
						}
						assertInventoryPublicationCode(t, inspectBundlePayload(t.Context(), root, changed), e.CodeVerifyFailed)
					}
				})
			}
		})
	}
}
