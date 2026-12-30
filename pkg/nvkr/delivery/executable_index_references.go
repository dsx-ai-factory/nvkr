// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
)

// ExecutableIndexChildReferences derives native signing subjects from the exact
// index locator and complete binding. These descriptions confer no signer trust.
func ExecutableIndexChildReferences(reference string, binding *ExecutableIndexBinding) ([]string, error) {
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	if err := ValidatePublicationReference(reference); err != nil {
		return nil, err
	}
	ref, err := name.NewDigest(reference, name.StrictValidation)
	if err != nil || ref.DigestStr() != binding.Description.Digest {
		return nil, e.New(e.CodeVerifyFailed, "executable reference differs from its index binding")
	}
	var references []string
	for _, child := range binding.Description.Children {
		references = append(references, ref.Context().Digest(child.ManifestDigest).Name())
	}
	return references, nil
}
