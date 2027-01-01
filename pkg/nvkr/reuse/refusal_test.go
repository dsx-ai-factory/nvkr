// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reuse

import "testing"

func TestRefusalVocabulary(t *testing.T) {
	for _, tc := range []struct {
		reason refusalReason
		text   string
	}{
		{refusalDisabled, "disabled"}, {refusalNotFound, "not-found"},
		{refusalStale, "stale"}, {refusalIncomplete, "incomplete"},
		{refusalCorrupt, "corrupt"}, {refusalIncompatible, "incompatible"},
		{refusalConflict, "conflict"}, {refusalBounded, "bounded"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			if string(tc.reason) != tc.text {
				t.Fatalf("got %q", tc.reason)
			}
		})
	}
}
