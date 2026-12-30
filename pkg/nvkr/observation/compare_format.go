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
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/observation/internal/evidencefiles"
)

const maxPrivateOutputBytes = 16 << 20

// CheckPrivateOutputDir admits a diagnostic destination without creating output.
// Publication repeats admission, including no-replace and safe-parent checks.
func CheckPrivateOutputDir(ctx context.Context, dir string) error {
	return evidencefiles.CheckOutputDir(ctx, dir)
}

// FormatComparisonJSON emits only descriptive allowlisted records, never an
// authenticated protocol. Provenance and capture coverage accompany the outcome.
func FormatComparisonJSON(w io.Writer, report *ComparisonReport) error {
	// Compatibility adapter: existing callers have no cancellation context.
	if w == nil || report == nil {
		return e.New(e.CodeUsage, "observation: writer and report are required")
	}
	raw, err := renderComparisonJSON(report)
	if err != nil {
		return err
	}
	return writePrivateBytes(w, raw)
}

// FormatComparisonJSONContext checks cancellation before rendering and writing.
// The writer must separately bound its own I/O; context cannot interrupt Write.
func FormatComparisonJSONContext(ctx context.Context, w io.Writer, report *ComparisonReport) error {
	return formatComparisonContext(ctx, w, report, renderComparisonJSON)
}

func formatComparisonContext(ctx context.Context, w io.Writer, report *ComparisonReport, render func(*ComparisonReport) ([]byte, error)) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "observation: context is required")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "observation: formatting interrupted")
	}
	if w == nil || report == nil {
		return e.New(e.CodeUsage, "observation: writer and report are required")
	}
	raw, err := render(report)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "observation: output interrupted")
	}
	return writePrivateBytes(w, raw)
}

func renderComparisonJSON(report *ComparisonReport) ([]byte, error) {
	if !admitPrivateReport(report) {
		return nil, e.New(e.CodeUsage, "observation: output exceeds comparison limits")
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "observation: encode comparison")
	}
	return append(raw, '\n'), nil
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
	// Compatibility adapter: existing callers have no cancellation context.
	if w == nil || r == nil {
		return e.New(e.CodeUsage, "observation: writer and report are required")
	}
	raw, err := renderComparisonText(r)
	if err != nil {
		return err
	}
	return writePrivateBytes(w, raw)
}

// FormatComparisonTextContext is the cancellation-aware text formatter. The
// writer remains responsible for bounding a blocking Write after it starts.
func FormatComparisonTextContext(ctx context.Context, w io.Writer, r *ComparisonReport) error {
	return formatComparisonContext(ctx, w, r, renderComparisonText)
}

func renderComparisonText(r *ComparisonReport) ([]byte, error) {
	// Apply the same bounded representation admission in both output modes.
	raw, err := renderComparisonJSON(r)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxPrivateOutputBytes {
		return nil, e.New(e.CodeUsage, "observation: private output exceeds byte limit")
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "Source: %s\nCapture coverage: %s\nRelease: %s\nOverall: %s\nTarget: %s (expected %s, observed %s)\n", textField(r.Assertion), textField(r.CaptureCoverage), textField(r.ReleaseID), textField(r.OverallOutcome), textField(r.TargetIdentity.Status), textField(r.TargetIdentity.ExpectedClusterUID), textField(r.TargetIdentity.ObservedClusterUID))
	for _, g := range r.Gaps {
		fmt.Fprintf(&b, "Gap: %s: %s\n", textField(g.Code), textField(g.Detail))
	}
	for _, o := range r.Outputs {
		fmt.Fprintf(&b, "Output %s: %s\n  Selected artifact: %s %s %s\n  Installation attribution: %s\n", textField(o.Selected.OutputName), textField(o.Outcome), textField(o.Selected.Class), textField(o.Selected.DigestDomain), textField(o.Selected.SubjectDigest), textField(o.Installation.Status))
		if o.Installation.Detail != "" {
			fmt.Fprintf(&b, "  Installation detail: %s\n", textField(o.Installation.Detail))
		}
		for _, p := range o.Placements {
			level := string(p.RequiredIdentityLevel)
			if level == "" {
				level = "index-or-native"
			}
			fmt.Fprintf(&b, "  Placement %s: %s; required %d, observed %d; coverage %s; required identity %s\n", textField(p.PlacementID), textField(p.Outcome), p.ExpectedCount, p.ObservedCount, textField(p.Coverage.Status), textField(level))
			for _, instances := range [][]ObservedInstanceComparison{p.Instances, p.AmbiguousInstances} {
				for _, i := range instances {
					m := i.Measurement
					fmt.Fprintf(&b, "    %s/%s %s: %s (%s)\n      Runtime measurement: %s %s %s; expected child %s; native child measured: %t\n      Limits: %s\n", textField(i.Namespace), textField(i.PodName), textField(i.ContainerName), textField(i.Outcome), textField(i.Reason), textField(m.IdentityLevel), textField(m.ObservedDigestKind), textField(m.ObservedDigest), textField(m.ExpectedNativeDigest), m.NativeChildMeasured, textField(m.ScopeNote))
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
			fmt.Fprintf(&b, "%s: %s/%s %s (%s), requested %s, runtime %s\n", group.name, textField(row.Namespace), textField(row.Pod), textField(row.Container), textField(row.ContainerType), textField(row.RequestedImage), textField(row.RuntimeImageID))
		}
	}
	return b.Bytes(), nil
}

// Preserve ordinary text presentation while making control characters and
// invisible formatting characters visible within a single report line.
func textField[S ~string](value S) string {
	s := string(value)
	if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	}) {
		return strconv.QuoteToASCII(s)
	}
	return s
}

// WritePrivateOutputDir validates and renders before filesystem work. It uses
// the existing no-replace, synced evidence writer (0700 directory, 0600 files).
func WritePrivateOutputDir(ctx context.Context, dir string, snap *Snapshot, report *ComparisonReport) (*PrivateExportResult, error) {
	return WritePrivateOutputDirFormat(ctx, dir, snap, report, "json")
}

// WritePrivateOutputDirFormat uses the same private no-replace owner for text
// and JSON diagnostics. These files are descriptions, not importable receipts.
func WritePrivateOutputDirFormat(ctx context.Context, dir string, snap *Snapshot, report *ComparisonReport, format string) (*PrivateExportResult, error) {
	if ctx == nil || snap == nil {
		return nil, e.New(e.CodeUsage, "observation: context and projected snapshot are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "observation: export interrupted")
	}
	observation, err := renderObservation(snap, format)
	if err != nil {
		return nil, err
	}
	if len(observation) > maxPrivateOutputBytes {
		return nil, e.New(e.CodeUsage, "observation: projected output exceeds byte limit")
	}
	var comparison bytes.Buffer
	if report != nil {
		formatter := FormatComparisonJSONContext
		if format == "text" {
			formatter = FormatComparisonTextContext
		}
		if err := formatter(ctx, &comparison, report); err != nil {
			return nil, err
		}
	}
	files, err := evidencefiles.OpenEvidenceFiles(ctx, dir, maxPrivateOutputBytes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = files.Close() }()
	ext := ".json"
	if format == "text" {
		ext = ".txt"
	}
	if err = files.WriteComponent(ctx, "observation"+ext, bytes.NewReader(observation)); err != nil {
		return nil, err
	}
	result := &PrivateExportResult{Dir: dir, ObservationPath: filepath.Join(dir, "observation"+ext)}
	if report != nil {
		if err = files.WriteComponent(ctx, "comparison"+ext, &comparison); err != nil {
			return nil, err
		}
		result.ComparisonPath = filepath.Join(dir, "comparison"+ext)
	}
	if err := files.Close(); err != nil {
		return nil, err
	}
	return result, nil
}
