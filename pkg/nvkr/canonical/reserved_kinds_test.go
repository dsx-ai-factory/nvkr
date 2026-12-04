// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package canonical

import "testing"

func TestReservedRegisteredKindsRetainTheirTags(t *testing.T) {
	for _, tc := range []struct{ kind, tag string }{
		{KindBuilderProfile, "nvkr.builder-profile"},
		{KindValidationVector, "nvkr.validation-vector"},
		{KindEvidence, "nvkr.evidence"},
		{KindPublisherEvidence, "nvkr.publisher-evidence"},
		{KindReproductionObservation, "nvkr.reproduction-observation"},
		{KindPromotionPolicy, "nvkr.promotion-policy"},
		{KindProvenanceStatement, "nvkr.provenance-statement"},
		{KindInventory, "nvkr.inventory"},
		{KindReleaseSet, "nvkr.release-set"},
		{KindStatus, "nvkr.status"},
		{KindStatusCheckpoint, "nvkr.status-checkpoint"},
		{KindQualifiedObservation, "nvkr.attest.qualified-observation/v1"},
		{KindQualifiedPublication, "nvkr.attest.qualified-observation/v1/publication"},
		{KindQualifiedReport, "nvkr.pipeline.qualified-report/v1"},
		{KindStatusCheckpointPolicy, "nvkr.status-checkpoint-policy/v1"},
		{KindHostObservation, "nvkr.profile.host-observation/v1"},
		{KindExecutionSelection, "nvkr.profile.execution-selection/v1"},
		{KindExecutionObservation, "nvkr.profile.execution-observation/v1"},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			if tc.kind != tc.tag {
				t.Fatalf("tag = %q, want %q", tc.kind, tc.tag)
			}
			if _, err := Digest(tc.tag, struct{}{}); err != nil {
				t.Fatalf("reserved registered family cannot mint: %v", err)
			}
		})
	}
}
