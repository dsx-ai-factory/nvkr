// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const inventoryFileDigestAnnotation = "dev.nvkr.inventory.file.digest"

func standaloneInventory(binding *OutputBinding) bool {
	return binding != nil && binding.Format == outputFormatBundle && binding.Bundle == nil && len(binding.Components) == 1 && len(binding.InventoryProducers) == 1 && binding.InventoryProducers[0].Component == binding.Components[0]
}

func validateInventoryMembership(outputs map[string]PublishedObject) error {
	for _, object := range outputs {
		for _, producer := range object.Output.InventoryProducers {
			for i, input := range producer.Binding.Inputs {
				sibling, present := outputs[input.Output]
				if !present {
					// Output-local publication is joined against the complete Run at finalization.
					if len(outputs) == 1 {
						continue
					}
					return e.New(e.CodeReleaseIncomplete, "inventory producer lacks an exact sibling in the aggregate publication")
				}
				if sibling.Output == nil || sibling.Output.Derived != nil || sibling.Output.Format != input.Kind || sibling.Output.BuildDigest != input.BuildDigest || sibling.Output.Repository != input.Output || sibling.DescriptorDigest != producer.Materials[i].Digest {
					return e.New(e.CodeVerifyFailed, "inventory producer materials differ from exact sibling publication objects")
				}
			}
		}
	}
	return nil
}

func verifyInventoryFileSubject(ctx context.Context, root string, object PublishedObject, subject string) error {
	manifest, err := flatManifest(ctx, root, object)
	if err != nil {
		return err
	}
	if len(manifest.Layers) != 1 || manifest.Layers[0].Digest != object.BlobDigest {
		return e.New(e.CodeVerifyFailed, "inventory requires its exact single archive layer")
	}
	raw, err := readBlob(ctx, root, manifest.Layers[0], maxDerivedInventoryArchiveBytes)
	if err != nil {
		return err
	}
	document, err := derivedoutput.ReadInventoryArchive(ctx, raw)
	if err != nil {
		return err
	}
	if digestBytes(document) != subject {
		return e.New(e.CodeVerifyFailed, "inventory build subject differs from the preserved file")
	}
	return nil
}

// Metadata authenticates the manifest's file-subject binding, not payload bytes.
// Full descriptor inspection separately checks this binding against the archive.
// Older inventories without the binding require full inspection and cannot be
// admitted as JSON-only metadata.
func verifyInventoryMetadataSubject(ctx context.Context, root string, object PublishedObject, subject string) error {
	manifest, err := flatManifest(ctx, root, object)
	if err != nil {
		return err
	}
	if !isDigest(subject) || manifest.Annotations[inventoryFileDigestAnnotation] != subject ||
		len(manifest.Layers) != 1 || manifest.Layers[0].Digest != object.BlobDigest ||
		manifest.Layers[0].Size <= 0 || manifest.Layers[0].Size > maxDerivedInventoryArchiveBytes {
		return e.New(e.CodeVerifyFailed, "inventory metadata lacks its exact bounded file-subject binding")
	}
	return nil
}
