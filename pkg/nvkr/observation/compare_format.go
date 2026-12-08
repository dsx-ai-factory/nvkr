// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/observation/internal/evidencefiles"
)

const maxPrivateOutputBytes = 16 << 20

// FormatComparisonJSON emits only descriptive allowlisted records, never an
// authenticated protocol. Provenance and capture coverage accompany the outcome.
func FormatComparisonJSON(w io.Writer, report *ComparisonReport) error {
	if w == nil || report == nil {
		return e.New(e.CodeUsage, "observation: writer and report are required")
	}
	if !admitPrivateReport(report) {
		return e.New(e.CodeUsage, "observation: output exceeds comparison limits")
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "observation: encode comparison")
	}
	return writePrivateBytes(w, append(raw, '\n'))
}
func writePrivateBytes(w io.Writer, raw []byte) error {
	if len(raw) > maxPrivateOutputBytes {
		return e.New(e.CodeUsage, "observation: private output exceeds byte limit")
	}
	n, err := w.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return e.Wrap(e.CodeImmutableViolation, err, "observation: write private diagnostic")
	}
	return nil
}
func FormatComparisonText(w io.Writer, r *ComparisonReport) error {
	if w == nil || r == nil {
		return e.New(e.CodeUsage, "observation: writer and report are required")
	}
	// Apply the same bounded representation admission in both output modes.
	if err := FormatComparisonJSON(io.Discard, r); err != nil {
		return err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "Source: %s\nCapture coverage: %s\nRelease: %s\nOverall: %s\nTarget: %s (expected %s, observed %s)\n", r.Assertion, r.CaptureCoverage, r.ReleaseID, r.OverallOutcome, r.TargetIdentity.Status, r.TargetIdentity.ExpectedClusterUID, r.TargetIdentity.ObservedClusterUID)
	for _, g := range r.Gaps {
		fmt.Fprintf(&b, "Gap: %s: %s\n", g.Code, g.Detail)
	}
	for _, o := range r.Outputs {
		fmt.Fprintf(&b, "Output %s: %s\n  Selected artifact: %s %s %s\n  Installation attribution: %s\n", o.Selected.OutputName, o.Outcome, o.Selected.Class, o.Selected.DigestDomain, o.Selected.SubjectDigest, o.Installation.Status)
		if o.Installation.Detail != "" {
			fmt.Fprintf(&b, "  Installation detail: %s\n", o.Installation.Detail)
		}
		for _, p := range o.Placements {
			fmt.Fprintf(&b, "  Placement %s: %s; required %d, observed %d; coverage %s\n", p.PlacementID, p.Outcome, p.ExpectedCount, p.ObservedCount, p.Coverage.Status)
			for _, instances := range [][]ObservedInstanceComparison{p.Instances, p.AmbiguousInstances} {
				for _, i := range instances {
					m := i.Measurement
					fmt.Fprintf(&b, "    %s/%s %s: %s (%s)\n      Runtime measurement: %s %s %s; expected child %s; native child measured: %t\n      Limits: %s\n", i.Namespace, i.PodName, i.ContainerName, i.Outcome, i.Reason, m.IdentityLevel, m.ObservedDigestKind, m.ObservedDigest, m.ExpectedNativeDigest, m.NativeChildMeasured, m.ScopeNote)
				}
			}
		}
	}
	fmt.Fprintf(&b, "Unexpected containers: %d\nAmbiguous containers: %d\n", len(r.Unexpected), len(r.Ambiguous))
	for _, group := range []struct {
		name string
		rows []ContainerImage
	}{{"Unexpected", r.Unexpected}, {"Ambiguous", r.Ambiguous}} {
		for _, row := range group.rows {
			fmt.Fprintf(&b, "%s: %s/%s %s (%s), requested %s, runtime %s\n", group.name, row.Namespace, row.Pod, row.Container, row.ContainerType, row.RequestedImage, row.RuntimeImageID)
		}
	}
	return writePrivateBytes(w, b.Bytes())
}

// WritePrivateOutputDir validates and renders before filesystem work. It uses
// the existing no-replace, synced evidence writer (0700 directory, 0600 files).
func WritePrivateOutputDir(ctx context.Context, dir string, snap *Snapshot, report *ComparisonReport) (*PrivateExportResult, error) {
	if ctx == nil || snap == nil {
		return nil, e.New(e.CodeUsage, "observation: context and projected snapshot are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "observation: export interrupted")
	}
	if !admitPrivateSnapshot(snap) {
		return nil, e.New(e.CodeUsage, "observation: projected output exceeds allocation budget")
	}
	observation, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "observation: encode projected observation")
	}
	observation = append(observation, '\n')
	if len(observation) > maxPrivateOutputBytes {
		return nil, e.New(e.CodeUsage, "observation: projected output exceeds byte limit")
	}
	var comparison bytes.Buffer
	if report != nil {
		if err := FormatComparisonJSON(&comparison, report); err != nil {
			return nil, err
		}
	}
	files, err := evidencefiles.OpenEvidenceFiles(ctx, dir, maxPrivateOutputBytes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = files.Close() }()
	if err = files.WriteComponent(ctx, "observation.json", bytes.NewReader(observation)); err != nil {
		return nil, err
	}
	result := &PrivateExportResult{Dir: dir, ObservationPath: filepath.Join(dir, "observation.json")}
	if report != nil {
		if err = files.WriteComponent(ctx, "comparison.json", &comparison); err != nil {
			return nil, err
		}
		result.ComparisonPath = filepath.Join(dir, "comparison.json")
	}
	if err := files.Close(); err != nil {
		return nil, err
	}
	return result, nil
}
