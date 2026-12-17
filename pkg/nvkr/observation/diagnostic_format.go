// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func renderObservation(s *Snapshot, format string) ([]byte, error) {
	if format != "text" && format != "json" {
		return nil, e.New(e.CodeUsage, "observation: format must be text or json")
	}
	if s == nil || !admitPrivateSnapshot(s) {
		return nil, e.New(e.CodeUsage, "observation: projected output exceeds allocation budget")
	}
	if format == "json" {
		raw, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return nil, e.Wrap(e.CodeInternal, err, "observation: encode projected observation")
		}
		return append(raw, '\n'), nil
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "Source: %s\nCapture coverage: %s\nProjection: %s\n", textField(s.Assertion), textField(s.Coverage), textField(s.Projection))
	if s.Source.SHA256 != "" {
		fmt.Fprintf(&b, "Imported bytes: %d (%s)\n", s.Source.Length, textField(s.Source.SHA256))
	}
	if s.CapturedAt != nil {
		fmt.Fprintf(&b, "Captured at: %s\n", s.CapturedAt.UTC().Format(time.RFC3339Nano))
	}
	if s.Live == nil {
		fmt.Fprintln(&b, "Scope: unknown (imported capture)")
	} else {
		m := s.Live
		fmt.Fprintf(&b, "Collection started: %s\n", m.StartedAt.UTC().Format(time.RFC3339Nano))
		fmt.Fprintf(&b, "Target: %s (observed UID %s)\nScope namespaces:", textField(m.Target), textField(m.ClusterUID))
		for _, ns := range m.Scope.Namespaces {
			fmt.Fprintf(&b, " %s", textField(ns))
		}
		fmt.Fprintf(&b, "\nPod selector: %s\nAPI warnings withheld: %d\n", textField(m.Scope.PodLabelSelector), m.DroppedWarnings)
		for _, l := range m.Lists {
			fmt.Fprintf(&b, "List: %s %s; pages %d; complete %t\n", textField(l.Resource), textField(l.Namespace), l.Pages, l.Complete)
			for _, version := range l.ResourceVersions {
				fmt.Fprintf(&b, "  Resource version: %s\n", textField(version))
			}
		}
		for _, n := range m.Nodes {
			fmt.Fprintf(&b, "Node: %s (UID %s) %s/%s\n", textField(n.Name), textField(n.UID), textField(n.OS), textField(n.Architecture))
		}
	}
	fmt.Fprintf(&b, "Containers: %d\n", len(s.Containers))
	for _, c := range s.Containers {
		digest := "unavailable"
		if c.Digest != "" {
			digest = textField(c.Digest) + " (kind unknown)"
		}
		fmt.Fprintf(&b, "  %s/%s %s (%s): %s\n    Pod UID: %s\n    Requested: %s\n    Runtime imageID: %s\n    Observed digest: %s\n    Node: %s (UID %s) %s/%s\n", textField(c.Namespace), textField(c.Pod), textField(c.Container), textField(c.ContainerType), textField(c.Status), textField(c.PodUID), textField(c.RequestedImage), textField(c.RuntimeImageID), digest, textField(c.Node.Name), textField(c.Node.UID), textField(c.Node.OS), textField(c.Node.Architecture))
	}
	for _, g := range s.Gaps {
		fmt.Fprintf(&b, "Gap: %s: %s\n", textField(g.Code), textField(g.Detail))
	}
	fmt.Fprintln(&b, "Unsigned diagnostic; no qualification or release authority.")
	return b.Bytes(), nil
}

// FormatDiagnosticContext emits one private descriptive document containing the
// allowlisted observation and optional comparison. The writer must bound I/O.
func FormatDiagnosticContext(ctx context.Context, w io.Writer, snap *Snapshot, report *ComparisonReport, format string) error {
	if ctx == nil || w == nil {
		return e.New(e.CodeUsage, "observation: context and writer are required")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "observation: output interrupted")
	}
	raw, err := renderObservation(snap, format)
	if err != nil {
		return err
	}
	if report != nil {
		var comparison []byte
		if format == "json" {
			comparison, err = renderComparisonJSON(report)
		} else {
			comparison, err = renderComparisonText(report)
		}
		if err != nil {
			return err
		}
		if format == "json" {
			raw, err = json.MarshalIndent(struct {
				Observation json.RawMessage
				Comparison  json.RawMessage
			}{Observation: raw, Comparison: comparison}, "", "  ")
			if err != nil {
				return e.Wrap(e.CodeInternal, err, "observation: encode diagnostic")
			}
			raw = append(raw, '\n')
		} else {
			raw = append(append(raw, '\n'), comparison...)
		}
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "observation: output interrupted")
	}
	return writePrivateBytes(w, raw)
}
