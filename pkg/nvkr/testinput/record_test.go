// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testinput

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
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
		// An image index lists each native child once, in platform order, with its observed manifest.
		{"index without children", `"children":[`, `"other":[`},
		{"children of a native output", `"format":"executable","name":"renamed-cli"`,
			`"children":[{"buildDigest":"sha256:` + strings.Repeat("8", 64) + `","platform":"linux/amd64"}],"format":"executable","name":"renamed-cli"`},
		{"unordered children", `"platform":"linux/arm64"}`, `"platform":"linux/aaa"}`},
		{"missing child digest", `"digest":"sha256:` + strings.Repeat("6", 64) + `",`, ""},
		// A refusal reason describes only a toolchain the Environment does not admit.
		{"refusal of an admitted toolchain", `"toolchainRefusal":`, `"toolchainLocal":true,"toolchainRefusal":`},
		{"refusal without a toolchain", `"toolchainImage":"source.example/cli@sha256:` + strings.Repeat("a", 64) + `","toolchainRefusal":`,
			`"toolchainRefusal":`},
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

func TestDecodeRequiresCompleteRevision(t *testing.T) {
	raw, err := os.ReadFile("../validation/testdata/test-inputs/planned.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Revision)
	}{
		{"repository", func(src *Revision) { src.Repository = "" }},
		{"commit", func(src *Revision) { src.Commit = "" }},
		{"tree", func(src *Revision) { src.Tree = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record, err := Decode(raw)
			if err != nil {
				t.Fatal(err)
			}
			tc.edit(record.Outputs[0].Producers[0].Source)
			edited, err := canonical.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Decode(edited)
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed || got.Outputs != nil {
				t.Fatalf("incomplete source returned %+v, %v", got, err)
			}
		})
	}
}
