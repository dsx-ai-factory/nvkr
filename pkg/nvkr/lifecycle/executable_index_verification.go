// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

func (consumer *Consumer) verifyExecutablePublication(ctx context.Context, reference string, policy VerificationPolicy, publication *delivery.Publication) error {
	description, err := publication.Description(reference)
	if err != nil {
		return err
	}
	var outputs []delivery.PublicationOutput
	names := map[string]bool{}
	for _, output := range description.Outputs {
		if output.ExecutableIndex != nil {
			outputs = append(outputs, output)
			names[output.Name] = true
		}
	}
	if len(outputs) == 0 {
		return nil
	}
	verifier := consumer.verifier
	if verifier == nil {
		verifier, err = consumer.verifierFor(policy)
		if err != nil {
			return err
		}
	}
	attester, ok := verifier.(sign.SBOMAttester)
	if !ok {
		return e.New(e.CodeEngineCapability, "executable index verification requires signed SBOM verification")
	}
	if _, err := authenticateReleaseOutputs(ctx, outputs, func(ctx context.Context, subject string) error {
		return authenticateReleaseSubject(ctx, verifier, subject, policy)
	}); err != nil {
		return err
	}
	return publication.VisitEvidence(ctx, func(ctx context.Context, binding delivery.EvidenceBinding, raw []byte) error {
		for _, output := range binding.Outputs {
			if names[output] {
				return attester.VerifySBOM(ctx, binding.SubjectDigest, raw)
			}
		}
		return nil
	})
}
