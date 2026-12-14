// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import "testing"

func TestEvidenceLaneWireNames(t *testing.T) {
	for _, tc := range []struct{ lane, wire string }{
		{LaneQualified, "qualified"},
		{LanePipeline, "pipeline-attested"},
		{LaneUnqualified, "static-unqualified"},
		{LaneLocalExecution, "unqualified-local-execution"},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			if tc.lane != tc.wire {
				t.Fatalf("lane = %q, want %q", tc.lane, tc.wire)
			}
		})
	}
}
