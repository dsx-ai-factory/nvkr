// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestDiagnosticFormatsAndExport(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		for _, comparison := range []bool{false, true} {
			t.Run(format+map[bool]string{false: " observation", true: " comparison"}[comparison], func(t *testing.T) {
				d, p, s := comparisonFixture(t)
				var r *ComparisonReport
				if comparison {
					r = compareFixture(t, s, fixturePlan(t, d, p))
				}
				var out bytes.Buffer
				if err := FormatDiagnosticContext(t.Context(), &out, s, r, format); err != nil {
					t.Fatal(err)
				}
				if format == "json" {
					if !json.Valid(out.Bytes()) {
						t.Fatalf("not one JSON document: %s", out.String())
					}
					if comparison {
						var got struct {
							Observation Snapshot
							Comparison  ComparisonReport
						}
						if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Comparison.OverallOutcome != r.OverallOutcome || len(got.Observation.Containers) != 1 {
							t.Fatalf("lost records: %v %s", err, out.String())
						}
					}
				} else if comparison && (!strings.Contains(out.String(), "Selected artifact:") || !strings.Contains(out.String(), "Runtime measurement:")) {
					t.Fatal("text lost separate identity claims")
				}
				parent, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(parent, "observation")
				result, err := WritePrivateOutputDirFormat(t.Context(), dir, s, r, format)
				if err != nil {
					t.Fatal(err)
				}
				files := []string{result.ObservationPath}
				if comparison {
					files = append(files, result.ComparisonPath)
				}
				for _, path := range files {
					info, err := os.Stat(path)
					if err != nil || info.Mode().Perm() != 0600 {
						t.Fatalf("private file: %v %v", info, err)
					}
				}
				info, err := os.Stat(dir)
				if err != nil || info.Mode().Perm() != 0700 {
					t.Fatalf("private directory: %v %v", info, err)
				}
			})
		}
	}
}

func TestDiagnosticAdmissionBeforeOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		format string
		cancel bool
		code   e.Code
	}{
		{"format", "yaml", false, e.CodeUsage},
		{"canceled", "json", true, e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			_, _, s := comparisonFixture(t)
			var out bytes.Buffer
			assertLiveCode(t, FormatDiagnosticContext(ctx, &out, s, nil, tc.format), tc.code)
			if out.Len() != 0 {
				t.Fatal("failed admission emitted bytes")
			}
			dir := filepath.Join(t.TempDir(), "must-not-exist")
			_, err := WritePrivateOutputDirFormat(ctx, dir, s, nil, tc.format)
			assertLiveCode(t, err, tc.code)
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("failed admission created output")
			}
		})
	}
}
