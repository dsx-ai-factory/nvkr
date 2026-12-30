// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// Synthetic documents exercise release membership, not live scanner authority.
func TestDiskPublicationRequiresMaterialBuildProvenance(t *testing.T) {
	const architecture = "amd64"
	for _, method := range []string{"syft-cyclonedx/v1", sbom.DiskGuestInventoryMethod} {
		t.Run(method, func(t *testing.T) {
			request, _ := diskPublicationRequest(t, architecture)
			changeDiskFixtureComponentBOM(&request, "agent", func(bom *sbom.BOM) {
				if method == sbom.DiskGuestInventoryMethod {
					// Keep the wrong-method document structurally valid so the
					// release's material-specific gate rejects its membership.
					bom.Metadata.Component.Type = "operating-system"
				}
				inventory, err := sbom.WithDependencies(bom, []sbom.Component{{Type: "library", Name: "unbound", Version: "1"}}, method, request.Objects[0].Output.BuildDigest)
				if err != nil {
					t.Fatal(err)
				}
				*bom = *inventory
			})
			output := filepath.Join(t.TempDir(), "rejected")
			_, err := BuildPublicationRoot(t.Context(), output, request)
			assertRegistryCode(t, err, e.CodeVerifyFailed)
			if _, err := os.Lstat(output); !os.IsNotExist(err) {
				t.Fatalf("rejected material evidence exposed output: %v", err)
			}
		})
	}
}

func TestDiskEvidenceScannerPinUsesOneProvenanceGate(t *testing.T) {
	for _, pin := range []string{"", "not-a-digest"} {
		t.Run(pin, func(t *testing.T) {
			request, _ := diskPublicationRequest(t, "amd64")
			changeDiskFixtureComponentBOM(&request, "image", func(bom *sbom.BOM) {
				for index, property := range bom.Metadata.Props {
					if property.Name == "nvkr:dependencyScannerDigest" {
						if pin == "" {
							bom.Metadata.Props = append(bom.Metadata.Props[:index], bom.Metadata.Props[index+1:]...)
						} else {
							bom.Metadata.Props[index].Value = pin
						}
						return
					}
				}
				t.Fatal("fixture has no scanner pin")
			})
			_, err := BuildPublicationRoot(t.Context(), filepath.Join(t.TempDir(), "refused"), request)
			assertRegistryCode(t, err, e.CodeUnverifiedRef)
			if !strings.Contains(err.Error(), "scanner pin") {
				t.Fatalf("wrong scanner provenance gate: %v", err)
			}
		})
	}
}
