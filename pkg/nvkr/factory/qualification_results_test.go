// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestQualificationResultsAdmissionBeforeRendering(t *testing.T) {
	for _, engine := range []string{EngineGitLab, EngineTekton} {
		t.Run(engine, func(t *testing.T) {
			// Deliberately incomplete Plan: capability admission must precede
			// graph validation, projection and any possible provider work.
			plan := &Plan{Environment: definition.Environment{QualificationResults: &definition.QualificationResults{
				GitHubEnvironment: "nvkr-results", BucketRef: "github:BUCKET", WorkloadIdentityProviderRef: "github:PROVIDER", ServiceAccountRef: "github:ACCOUNT",
			}}}
			bundle, err := Render(t.Context(), plan, engine)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if bundle != nil {
				t.Fatal("unsupported results route emitted a bundle")
			}
		})
	}
}
