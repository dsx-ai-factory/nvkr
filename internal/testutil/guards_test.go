// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testutil

import (
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestCheckGuards(t *testing.T) {
	guard := e.New(e.CodeVerifyFailed, "unsafe name")
	other := e.New(e.CodeVerifyFailed, "unsorted entries")
	wrapped := e.Wrap(e.CodeVerifyFailed, guard, "invalid file record")
	check := func(input error) error { return input }
	if err := CheckGuards(func() error { return nil }, check, nil); err == nil {
		t.Fatal("accepted an empty guard table")
	}
	for _, tc := range []struct {
		name     string
		baseline error
		mutated  error
		code     e.Code
		detail   string
		cause    string
		want     string
	}{
		{"valid control and rejection", nil, guard, e.CodeVerifyFailed, "unsafe name", "", ""},
		{"outer message only", nil, wrapped, e.CodeVerifyFailed, "unsafe name", "", "filename"},
		{"explicit cause", nil, wrapped, e.CodeVerifyFailed, "invalid file record", "unsafe name", ""},
		{"wrong cause", nil, wrapped, e.CodeVerifyFailed, "invalid file record", "unsorted entries", "want cause"},
		{"code prefix", nil, wrapped, e.CodeVerifyFailed, "[NVKR-E-VERIFY-FAILED]", "", "filename"},
		{"broken control", guard, guard, e.CodeVerifyFailed, "unsafe name", "", "invalid baseline"},
		{"same code, wrong guard", nil, other, e.CodeVerifyFailed, "unsafe name", "", "unsorted entries"},
		{"wrong code", nil, guard, e.CodeInvalidCatalog, "unsafe name", "", "NVKR-E-INVALID-CATALOG"},
		{"uncoded error", nil, errors.New("unsafe name"), e.CodeVerifyFailed, "unsafe name", "", "filename"},
		{"accepted mutation", nil, nil, e.CodeVerifyFailed, "unsafe name", "", "got <nil>"},
		{"empty code", nil, e.New("", "unsafe name"), "", "unsafe name", "", "requires"},
		{"empty detail", nil, guard, e.CodeVerifyFailed, "", "", "requires"},
		{"blank detail", nil, guard, e.CodeVerifyFailed, " ", "", "requires"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckGuards(func() error { return tc.baseline }, check, []GuardCase[error]{
				{Name: "filename", Change: func(input *error) { *input = tc.mutated }, Code: tc.code, Detail: tc.detail, CauseDetail: tc.cause},
			})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("CheckGuards = %v, want %q", err, tc.want)
			}
		})
	}
}
