// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestInventoryProducerPreparedControls(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			plan, artifacts := inventoryProducerWorkspace(t, platform, func(_ *authored.Definition, environment *authored.Environment, _ *catalog.Catalog) {
				environment.Publication.Mode = "per-output-v1"
			})
			plan.DefinitionPath, plan.EnvironmentPath = "definition.yaml", "environment.yaml"
			node := planNode(plan, "inventory/build-inventory")
			_, instruction, err := plan.producerInstruction(node)
			if err != nil {
				t.Fatal(err)
			}
			if err := executeInventoryProducer(t.Context(), inventoryFixturePlan(plan, artifacts), node, instruction); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"chart/sbom", "inventory/sbom"} {
				if err := executeSBOM(t.Context(), plan, planNode(plan, id), artifacts, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{"package/inventory", "package/publication-inventory"} {
				if err := executePackage(t.Context(), plan, planNode(plan, id), artifacts, io.Discard); err != nil {
					t.Fatalf("%s: %v", id, err)
				}
			}
			controls := artifacts[preparedEvidenceMetadataID(outputPublicationRoute("inventory"))]
			inspection, err := delivery.InspectMetadata(t.Context(), controls.Path)
			if err != nil {
				t.Fatal(err)
			}
			_, inventory, err := delivery.ReadArtifact(t.Context(), artifacts["package/inventory"].Path)
			if err != nil {
				t.Fatal(err)
			}
			blob := filepath.Join("blobs", "sha256", strings.TrimPrefix(pipeline.FileDigest(inventory), "sha256:"))
			copied := filepath.Join(t.TempDir(), "copied")
			if _, err := delivery.CopyMetadataWithExpectedRoot(t.Context(), controls.Path, copied, inspection.RootDigest); err != nil {
				t.Fatal(err)
			}
			_, planned := planIndex(plan)
			t.Chdir(strings.TrimSuffix(controls.Path, planned[controls.ID].Path))
			roundtripProducedGitHubMetadata(t, plan, planned[controls.ID])
			// Synthetic attestation exercises the control handoff, not cryptography.
			attestedArtifact := artifacts[attestedEvidenceMetadataID(outputPublicationRoute("inventory"))]
			attested := attestedArtifact.Path
			signer := &referenceSigner{}
			if _, err := delivery.AttestPreparedMetadata(t.Context(), controls.Path, attested, inspection.RootDigest, signer.AttestSBOM); err != nil {
				t.Fatal(err)
			}
			roundtripProducedGitHubMetadata(t, plan, planned[attestedArtifact.ID])
			server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
			defer server.Close()
			prepared, err := signNodeOutput(planNode(plan, "package/publication-inventory"), artifacts, PackageOCI)
			if err != nil {
				t.Fatal(err)
			}
			options := delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}
			ref, err := delivery.Push(t.Context(), prepared.Path, strings.TrimPrefix(server.URL, "http://")+"/releases-inventory", options)
			if err != nil {
				t.Fatal(err)
			}
			pulled := filepath.Join(t.TempDir(), "pulled")
			if _, err := delivery.PullMetadata(t.Context(), ref, pulled, options); err != nil {
				t.Fatal(err)
			}
			checked, err := delivery.PullCheckedPublication(t.Context(), ref, t.TempDir(), options)
			if err != nil {
				t.Fatal(err)
			}
			if err := checked.Close(); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{controls.Path, copied, attested, pulled} {
				if err := delivery.ValidatePublicMetadata(t.Context(), path); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(path, blob)); !os.IsNotExist(err) {
					t.Fatalf("metadata transported inventory archive: %v", err)
				}
			}
			var manifestBlob string
			for _, object := range inspection.Root.Objects {
				if object.Name == "inventory" {
					manifestBlob = filepath.Join("blobs", "sha256", strings.TrimPrefix(object.DescriptorDigest, "sha256:"))
				}
			}
			if manifestBlob == "" {
				t.Fatal("inventory manifest missing")
			}
			for _, scenario := range []string{"missing inventory manifest", "changed inventory manifest"} {
				t.Run(scenario, func(t *testing.T) {
					broken := filepath.Join(t.TempDir(), "broken")
					if _, err := delivery.CopyMetadataWithExpectedRoot(t.Context(), controls.Path, broken, inspection.RootDigest); err != nil {
						t.Fatal(err)
					}
					path := filepath.Join(broken, manifestBlob)
					if scenario == "missing inventory manifest" {
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
					} else {
						changed, err := os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
						changed[0] ^= 1
						if err := os.WriteFile(path, changed, 0o600); err != nil {
							t.Fatal(err)
						}
					}
					_, err := delivery.InspectMetadata(t.Context(), broken)
					assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
				})
			}
			// Metadata must not carry the sibling chart payload either.
			_, chart, err := delivery.ReadArtifact(t.Context(), artifacts["package/chart"].Path)
			if err != nil {
				t.Fatal(err)
			}
			chartBlob := filepath.Join(controls.Path, "blobs", "sha256", strings.TrimPrefix(pipeline.FileDigest(chart), "sha256:"))
			if _, err := os.Stat(chartBlob); !os.IsNotExist(err) {
				t.Fatalf("prepared controls contain sibling chart payload: %v", err)
			}
		})
	}
}
