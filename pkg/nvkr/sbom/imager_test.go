// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestImagerInventory(t *testing.T) {
	for _, target := range []struct{ arch, machine string }{{"amd64", "x86-64"}, {"arm64", "arm64"}} {
		t.Run(target.arch, func(t *testing.T) {
			const all = `{"type":"deb","name":"base-files","version":"1","architecture":"all"}`
			native := `{"type":"deb","name":"libc++1","version":"1:2.0+3","architecture":"` + target.arch + `"}`
			hash := strings.Repeat("a", 64)
			source := fromComponentForArch(catalog.NamedComponent{Name: "qcow-imager-" + target.arch, Component: catalog.Component{
				FromSource: true, Repo: "https://example.test/imager.git", Tag: "v1", Commit: strings.Repeat("1", 40),
				TreeHash: strings.Repeat("2", 40), OutputType: "host-package", ToolchainImage: "example.test/tool@sha256:" + hash,
			}}, "sha256:"+strings.Repeat("b", 64), "sha256:"+hash, target.arch)
			report := hash + "  qcow-imager.efi\n" + `{"manifest_version":1,"config":{"name":"image","distribution":"ubuntu",
				"architecture":"` + target.machine + `","output_format":"uki","release":"resolute"},
				"packages":[` + all + `,` + native + `],"extension":{}}`
			project := func(input string) (*BOM, error) {
				return WithImagerInventory(source, "linux/"+target.arch, input)
			}
			bom, err := project(report)
			if err != nil {
				t.Fatal(err)
			}
			reordered, err := project(strings.Replace(report, all+","+native, native+","+all, 1))
			if err != nil {
				t.Fatal(err)
			}
			first, err := bom.Digest()
			if err != nil {
				t.Fatal(err)
			}
			second, err := reordered.Digest()
			if err != nil || first != second || len(bom.Components) != 2 ||
				bom.Components[1].PURL != "pkg:deb/ubuntu/libc%2B%2B1@1%3A2.0%2B3?arch="+target.arch+"&distro=resolute" {
				t.Fatalf("unstable or incorrect package identities: %+v, %v", bom.Components, err)
			}
			for _, tc := range []struct {
				name, old, replacement string
				want                   e.Code
			}{
				{"other EFI", hash, strings.Repeat("f", 64), e.CodeVerifyFailed},
				{"foreign member", "qcow-imager.efi", "other.efi", e.CodeVerifyFailed},
				{"wrong image", `"uki"`, `"directory"`, e.CodeVerifyFailed},
				{"wrong distribution", `"ubuntu"`, `"debian"`, e.CodeVerifyFailed},
				{"wrong release", `"resolute"`, `"noble"`, e.CodeVerifyFailed},
				{"missing name", `"image"`, `""`, e.CodeVerifyFailed},
				{"missing extension", `"extension":{}`, `"extension":null`, e.CodeVerifyFailed},
				{"field alias", `"config"`, `"Config"`, e.CodeVerifyFailed},
				{"foreign target", target.machine, "arm", e.CodeVerifyFailed},
				{"unsupported version", `"manifest_version":1`, `"manifest_version":2`, e.CodeVerifyFailed},
				{"duplicate key", `"name":"image"`, `"name":"a","name":"b"`, e.CodeVerifyFailed},
				{"unknown key", `"name":"image"`, `"name":"image","other":"image"`, e.CodeVerifyFailed},
				{"no packages", all + "," + native, "", e.CodeProvenanceMissing},
				{"duplicate package", native, all, e.CodeVerifyFailed},
				{"foreign package arch", `"all"`, `"i386"`, e.CodeVerifyFailed},
				{"foreign package type", `"deb"`, `"rpm"`, e.CodeVerifyFailed},
				{"invalid name", "base-files", "path/file", e.CodeVerifyFailed},
				{"empty name", "base-files", "", e.CodeVerifyFailed},
				{"noncanonical version", "1:2.0+3", " 1.0", e.CodeVerifyFailed},
				{"missing version", "1:2.0+3", "", e.CodeVerifyFailed},
			} {
				t.Run(tc.name, func(t *testing.T) {
					got, err := project(strings.Replace(report, tc.old, tc.replacement, 1))
					if got != nil || sbomCode(err) != tc.want {
						t.Fatalf("got %v, want %s and no document", err, tc.want)
					}
				})
			}
			// Pad inside the JSON object so only the whole report's size decides.
			for _, tc := range []struct {
				size int
				want e.Code
			}{{MaxImagerInventoryBytes, ""}, {MaxImagerInventoryBytes + 1, e.CodeVerifyFailed}} {
				padded := report[:len(report)-1] + strings.Repeat(" ", tc.size-len(report)) + "}"
				if _, err := project(padded); len(padded) != tc.size || sbomCode(err) != tc.want {
					t.Fatalf("report of %d bytes: got %v, want %q", tc.size, err, tc.want)
				}
			}
			for _, platform := range []string{"darwin/" + target.arch, "linux/unsupported"} {
				_, err := WithImagerInventory(source, platform, report)
				assertDependencyCode(t, err, e.CodeVerifyFailed)
			}
			for _, tc := range []struct {
				name string
				edit func(*BOM)
			}{
				{"other root type", func(b *BOM) { b.Metadata.Component.Type = "application" }},
				{"no source properties", func(b *BOM) { b.Metadata.Component.Properties = nil }},
				{"wrong package type", func(b *BOM) { b.Components[0].Type = "application" }},
				{"foreign purl", func(b *BOM) {
					c := &b.Components[0]
					c.PURL = strings.Replace(c.PURL, "resolute", "noble", 1)
					c.BOMRef, b.Dependencies[0].DependsOn[0] = c.PURL, c.PURL
				}},
				{"invented package hash", func(b *BOM) { b.Components[0].Hashes = b.Metadata.Component.Hashes }},
				{"invented package property", func(b *BOM) { b.Components[0].Properties = []Property{{Name: "extra", Value: "1"}} }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					changed := cloneBOM(bom)
					tc.edit(changed)
					assertDependencyCode(t, changed.Validate(), e.CodeVerifyFailed)
				})
			}
			_, err = WithDependencies(source, bom.Components, ImagerInventoryMethod, "")
			assertDependencyCode(t, err, e.CodeProvenanceMissing)
			bom.Metadata.Props = append(bom.Metadata.Props, Property{Name: "nvkr:dependencyScannerDigest", Value: "sha256:" + hash})
			assertDependencyCode(t, bom.Validate(), e.CodeVerifyFailed)
		})
	}
}
