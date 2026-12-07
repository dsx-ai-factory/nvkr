// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func filePayloadSubject(t *testing.T) *BOM {
	t.Helper()
	bom := dependencySubject(t)
	for i := range bom.Metadata.Component.Properties {
		if bom.Metadata.Component.Properties[i].Name == "nvkr:outputType" {
			bom.Metadata.Component.Properties[i].Value = "file"
		}
	}
	return bom
}

func TestFilePayloadEvidenceSemantics(t *testing.T) {
	pin := "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name       string
		components []Component
		pin        string
		code       e.Code
	}{
		{"no packages discovered", nil, pin, ""},
		{"package discovered", []Component{{Type: "library", Name: "package", Version: "1"}}, pin, ""},
		{"scanner omitted", nil, "", e.CodeUnverifiedRef},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bom, err := WithDependencies(filePayloadSubject(t), tc.components, FilePayloadMethod, tc.pin)
			if tc.code != "" {
				assertDependencyCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := bom.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			var decoded BOM
			if err := canonical.UnmarshalExact(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if err := decoded.Validate(); err != nil {
				t.Fatal(err)
			}
			if len(decoded.Components) != len(tc.components) || len(decoded.Dependencies) != 1 {
				t.Fatalf("scan lost inventory or root edge: %+v", decoded)
			}
			for i := range decoded.Metadata.Component.Properties {
				if decoded.Metadata.Component.Properties[i].Name == "nvkr:outputType" {
					decoded.Metadata.Component.Properties[i].Value = "tarball"
				}
			}
			assertDependencyCode(t, decoded.Validate(), e.CodeVerifyFailed)
		})
	}
}

func TestFilePayloadScannerProtocol(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("held scanner execution is Linux-only")
	}
	const report = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}`
	const packageReport = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"type":"library","name":"example","version":"1","purl":"pkg:generic/example@1"},{"type":"file","name":"/tmp/nvkr-sbom-scan-example/subject"}]}`
	for _, tc := range []struct {
		name, body                   string
		wrongPin, wrongSubject, omit bool
		code                         e.Code
		components                   []Component
	}{
		{name: "empty successful scan", body: "printf '%s' '" + report + "'"},
		{name: "package and location", body: "printf '%s' '" + packageReport + "'", components: []Component{{Type: "library", Name: "example", Version: "1", PURL: "pkg:generic/example@1"}}},
		{name: "scanner omitted", omit: true, code: e.CodeProvenanceMissing},
		{name: "wrong pin", body: "exit 0", wrongPin: true, code: e.CodeVerifyFailed},
		{name: "wrong subject", body: "exit 0", wrongSubject: true, code: e.CodeVerifyFailed},
		{name: "failure", body: "exit 23", code: e.CodeProvenanceMissing},
		{name: "invalid report", body: "printf '{}'", code: e.CodeProvenanceMissing},
		{name: "mutation", body: "file=${2#file:}; chmod u+w \"$file\"; printf changed > \"$file\"; printf '%s' '" + report + "'", code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			subject := filepath.Join(dir, "recipe.yaml")
			scannerPath := filepath.Join(dir, "scanner")
			raw := []byte("kind: Recipe\n")
			if err := os.WriteFile(subject, raw, 0600); err != nil {
				t.Fatal(err)
			}
			script := []byte("#!/bin/sh\n" + tc.body + "\n")
			if err := os.WriteFile(scannerPath, script, 0700); err != nil {
				t.Fatal(err)
			}
			scanner := Scanner{Path: scannerPath, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(script))}
			digest := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
			if tc.wrongPin {
				scanner.Digest = "sha256:" + strings.Repeat("0", 64)
			}
			if tc.wrongSubject {
				digest = "sha256:" + strings.Repeat("0", 64)
			}
			if tc.omit {
				scanner = Scanner{}
			}
			got, err := InspectDependencies(t.Context(), subject, digest, "file", scanner)
			if tc.code != "" {
				assertDependencyCode(t, err, tc.code)
				return
			}
			if err != nil || got.Method != FilePayloadMethod || got.ScannerDigest != scanner.Digest || !reflect.DeepEqual(got.Components, tc.components) {
				t.Fatalf("inventory=%+v error=%v", got, err)
			}
		})
	}
}
