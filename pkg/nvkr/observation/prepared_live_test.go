// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"os"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPreparedLiveRetainsAdmittedTarget(t *testing.T) {
	for _, comparison := range []bool{false, true} {
		t.Run(map[bool]string{false: "observation", true: "comparison"}[comparison], func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			prepared, err := PrepareLive(t.Context(), api.opts)
			if err != nil {
				t.Fatal(err)
			}
			defer prepared.Close()
			if api.hitCount() != 0 {
				t.Fatal("preparation made API requests")
			}
			// Changing both the input file and caller's scope must not change the
			// target captured before Release authentication.
			if err := os.WriteFile(api.opts.KubeconfigPath, []byte("invalid replacement"), 0600); err != nil {
				t.Fatal(err)
			}
			api.opts.Scope.Namespaces[0] = "changed"
			var plan *FrozenComparisonPlan
			if comparison {
				d, p, _ := comparisonFixture(t)
				plan = fixturePlan(t, d, p)
			}
			snap, report, err := prepared.Collect(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if snap == nil || len(snap.Containers) == 0 || (report != nil) != comparison {
				t.Fatal("lost admitted collection")
			}
			if err := prepared.Close(); err != nil {
				t.Fatal(err)
			}
			_, _, err = prepared.Collect(t.Context(), plan)
			assertLiveCode(t, err, e.CodeUsage)
		})
	}
}

func TestPreparedLiveRefusesUnissuedTarget(t *testing.T) {
	for _, prepared := range []*PreparedLive{nil, {}} {
		snap, report, err := prepared.Collect(t.Context(), nil)
		assertLiveCode(t, err, e.CodeUsage)
		if snap != nil || report != nil {
			t.Fatal("unissued target returned facts")
		}
		if err := prepared.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
