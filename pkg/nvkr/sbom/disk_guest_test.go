// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"sort"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const guestInventoryFixture = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"type":"library","name":"libc6","version":"2.39","purl":"pkg:deb/ubuntu/libc6@2.39?arch=arm64"}]}`

func TestDiskGuestInventoryProjection(t *testing.T) {
	for _, test := range []struct {
		name, raw string
		want      e.Code
	}{
		{"exact", guestInventoryFixture, ""},
		{"nested package", strings.Replace(guestInventoryFixture, `"type":"library"`, `"components":[{"type":"library","name":"child"}],"type":"library"`, 1), e.CodeVerifyFailed},
		{"nested package under file", strings.Replace(guestInventoryFixture, `"type":"library"`, `"components":[{"type":"library","name":"child"}],"type":"file"`, 1), e.CodeVerifyFailed},
		{"empty", `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}`, e.CodeProvenanceMissing},
		{"OS only", strings.Replace(guestInventoryFixture, "library", "operating-system", 1), e.CodeProvenanceMissing},
		{"files only", strings.Replace(guestInventoryFixture, "library", "file", 1), e.CodeProvenanceMissing},
		{"wrong schema", strings.Replace(guestInventoryFixture, "1.5", "1.6", 1), e.CodeVerifyFailed},
		{"duplicate key", strings.Replace(guestInventoryFixture, `"specVersion":"1.5"`, `"specVersion":"1.5","specVersion":"1.5"`, 1), e.CodeVerifyFailed},
		{"malformed", `{`, e.CodeVerifyFailed},
		{"unsupported package", strings.Replace(guestInventoryFixture, "library", "unsupported", 1), e.CodeInvalidCatalog},
	} {
		t.Run(test.name, func(t *testing.T) {
			base, err := NewSubject("sha256:"+strings.Repeat("a", 64), "disk", "sha256:"+strings.Repeat("b", 64))
			if err != nil {
				t.Fatal(err)
			}
			final := "sha256:" + strings.Repeat("d", 64)
			bom, err := ForDiskGuestInventory(base, final, []byte(test.raw), "sha256:"+strings.Repeat("c", 64))
			assertDiskScopeCode(t, err, test.want)
			if err != nil {
				if bom != nil {
					t.Fatal("failed projection returned partial evidence")
				}
				return
			}
			if "sha256:"+bom.Metadata.Component.Hashes[0].Content != final {
				t.Fatal("guest report replaced final disk subject")
			}
			if err := ValidateDiskGuestInventory(bom); err != nil {
				t.Fatal(err)
			}
			assertDiskScopeCode(t, ValidateDiskBuildProvenance(bom), e.CodeVerifyFailed)
			if len(base.Components) != 0 {
				t.Fatal("projection mutated source document")
			}
		})
	}
}

func TestDiskGuestInventoryDropsScannerAttemptMetadata(t *testing.T) {
	base, err := NewSubject("sha256:"+strings.Repeat("a", 64), "disk", "sha256:"+strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	var want string
	for _, raw := range []string{guestInventoryFixture, strings.Replace(guestInventoryFixture, `"bomFormat"`, `"serialNumber":"urn:uuid:attempt-specific","metadata":{"timestamp":"2026-11-20T00:00:00Z"},"bomFormat"`, 1)} {
		bom, err := ForDiskGuestInventory(base, "sha256:"+strings.Repeat("b", 64), []byte(raw), "sha256:"+strings.Repeat("c", 64))
		if err != nil {
			t.Fatal(err)
		}
		digest, err := bom.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if want != "" && digest != want {
			t.Fatal("scanner attempt metadata changed semantic evidence")
		}
		want = digest
	}
}

func TestDiskGuestInventoryRejectsIndependentInspectionClaims(t *testing.T) {
	for _, property := range []Property{
		{Name: "nvkr:diskInspectorDigest", Value: "sha256:" + strings.Repeat("e", 64)},
		{Name: "nvkr:diskCodecDigest", Value: "sha256:" + strings.Repeat("e", 64)},
		{Name: "nvkr:diskInspectionRuntimeDigest", Value: "sha256:" + strings.Repeat("e", 64)},
	} {
		t.Run(property.Name, func(t *testing.T) {
			base, err := NewSubject("sha256:"+strings.Repeat("a", 64), "disk", "sha256:"+strings.Repeat("b", 64))
			if err != nil {
				t.Fatal(err)
			}
			bom, err := ForDiskGuestInventory(base, "sha256:"+strings.Repeat("b", 64), []byte(guestInventoryFixture), "sha256:"+strings.Repeat("c", 64))
			if err != nil {
				t.Fatal(err)
			}
			bom.Metadata.Props = append(bom.Metadata.Props, property)
			sort.Slice(bom.Metadata.Props, func(i, j int) bool { return bom.Metadata.Props[i].Name < bom.Metadata.Props[j].Name })
			assertDiskScopeCode(t, ValidateDiskGuestInventory(bom), e.CodeVerifyFailed)
		})
	}
}
