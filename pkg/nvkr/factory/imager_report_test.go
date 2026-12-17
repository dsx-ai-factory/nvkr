// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestImagerReportOwner(t *testing.T) {
	identity := "sha256:" + strings.Repeat("c", 64)
	plan := &Plan{identityDigest: identity}
	efi := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		name string
		// act runs against an owner that already holds producer "p" for efi; t is the subtest.
		act  func(*testing.T, *LocalRunResult) error
		want e.Code
	}{
		{"exact", func(t *testing.T, o *LocalRunResult) error {
			report, err := o.imagerReport(t.Context(), plan, "p", efi)
			if err == nil && report != "report" {
				t.Fatalf("report = %q", report)
			}
			return err
		}, ""},
		{"second report for the producer", func(t *testing.T, o *LocalRunResult) error {
			return o.retainImagerReport(t.Context(), plan, "p", &pipeline.ArtifactResult{SHA256: efi, ImagerInventory: "other"})
		}, e.CodeImmutableViolation},
		{"other EFI bytes", func(t *testing.T, o *LocalRunResult) error {
			_, err := o.imagerReport(t.Context(), plan, "p", "sha256:"+strings.Repeat("b", 64))
			return err
		}, e.CodeVerifyFailed},
		{"other producer", func(t *testing.T, o *LocalRunResult) error {
			_, err := o.imagerReport(t.Context(), plan, "q", efi)
			return err
		}, e.CodeProvenanceMissing},
		{"closed Run", func(t *testing.T, o *LocalRunResult) error {
			if err := o.Close(); err != nil {
				t.Fatal(err)
			}
			if o.imagerReports != nil {
				t.Fatal("Close kept the package report")
			}
			_, err := o.imagerReport(t.Context(), plan, "p", efi)
			return err
		}, e.CodeGateUnmet},
		{"retain after Close", func(t *testing.T, o *LocalRunResult) error {
			if err := o.Close(); err != nil {
				t.Fatal(err)
			}
			err := o.retainImagerReport(t.Context(), plan, "q", &pipeline.ArtifactResult{SHA256: efi, ImagerInventory: "report"})
			if o.imagerReports != nil {
				t.Fatal("a closed Run accepted a package report")
			}
			return err
		}, e.CodeGateUnmet},
		{"closing Run reads", func(t *testing.T, o *LocalRunResult) error {
			o.diskMu.Lock()
			o.diskClosing = true
			o.diskMu.Unlock()
			report, err := o.imagerReport(t.Context(), plan, "p", efi)
			if report != "" {
				t.Fatal("a closing Run returned a package report")
			}
			return err
		}, e.CodeGateUnmet},
		{"closing Run retains", func(t *testing.T, o *LocalRunResult) error {
			o.diskMu.Lock()
			o.diskClosing = true
			o.diskMu.Unlock()
			err := o.retainImagerReport(t.Context(), plan, "q", &pipeline.ArtifactResult{SHA256: efi, ImagerInventory: "report"})
			if _, held := o.imagerReports["q"]; held {
				t.Fatal("a closing Run accepted a package report")
			}
			return err
		}, e.CodeGateUnmet},
		{"no owner", func(t *testing.T, _ *LocalRunResult) error {
			var none *LocalRunResult
			_, err := none.imagerReport(t.Context(), plan, "p", efi)
			return err
		}, e.CodeEngineCapability},
		{"canceled", func(t *testing.T, o *LocalRunResult) error {
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := o.imagerReport(canceled, plan, "p", efi)
			return err
		}, e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := &LocalRunResult{PlanDigest: identity}
			if err := owner.retainImagerReport(t.Context(), plan, "p", &pipeline.ArtifactResult{SHA256: efi, ImagerInventory: "report"}); err != nil {
				t.Fatal(err)
			}
			err := tc.act(t, owner)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, tc.want)
		})
	}
}
