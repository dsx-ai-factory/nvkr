// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testinput

import (
	"errors"
	"os"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestDecode(t *testing.T) {
	raw, err := os.ReadFile("../validation/testdata/test-inputs/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(raw); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, from, to string }{
		{"version", SchemaVersion, "nvkr.dev/test-inputs/v2"},
		{"unknown field", `"attempt":`, `"another":true,"attempt":`},
		{"duplicate field", `"kind":"run"`, `"kind":"run","kind":"run"`},
		{"release", `"kind":"run"`, `"kind":"release"`},
		{"missing attempt", `"attempt":"fixture",`, ""},
		{"noncanonical", `{"outputs"`, `{ "outputs"`},
		{"output order", `"renamed-cli"`, `"zz"`},
		{"duplicate output", `"renamed-cli"`, `"tools"`},
		{"native and index", `"multiPlatform":true`, `"multiPlatform":true,"platform":"linux/amd64"`},
		{"missing observed digest", `"digest":"sha256:` + strings.Repeat("2", 64) + `",`, ""},
		{"missing subject", `"subjectDigest":"sha256:` + strings.Repeat("3", 64) + `",`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edited := strings.Replace(string(raw), tc.from, tc.to, 1)
			got, err := Decode([]byte(edited))
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed || got.Outputs != nil {
				t.Fatalf("expected verify-failed without a record, got %+v, %v", got, err)
			}
		})
	}
}
