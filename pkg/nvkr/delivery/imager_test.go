// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

// This is a structural PE/UKI fixture, not executable firmware or a Linux kernel.
func syntheticImager(arch string) []byte {
	raw := make([]byte, 2048)
	put16 := func(offset int, value uint16) { binary.LittleEndian.PutUint16(raw[offset:], value) }
	put32 := func(offset int, value uint32) { binary.LittleEndian.PutUint32(raw[offset:], value) }
	copy(raw, "MZ")
	put32(60, 128)
	copy(raw[128:], "PE\x00\x00")
	put16(132, 0x8664)
	if arch == "arm64" {
		put16(132, 0xaa64)
	}
	put16(134, 3)
	put16(148, 112)
	put16(150, 2)
	put16(152, 0x20b)
	put32(168, 0x1000)
	put32(208, 0x4000)
	put32(212, 512)
	put16(220, 10)
	for index, name := range []string{".text", ".linux", ".initrd"} {
		offset := 264 + index*40
		copy(raw[offset:], name)
		put32(offset+8, 10)
		put32(offset+12, uint32(index+1)*0x1000)
		put32(offset+16, 512)
		put32(offset+20, uint32(index+1)*512)
		put32(offset+36, 0x40000040)
	}
	put32(300, 0x60000020)
	return raw
}

func imagerRequest(path, arch string) BinaryBundleRequest {
	return BinaryBundleRequest{OS: "linux", Arch: arch, Purpose: "imager-" + arch,
		Boot:  &BinaryBootBinding{Member: "qcow-imager.efi", Profile: "synthetic-test-v1"},
		Files: []BinaryFileInput{{Name: "qcow-imager.efi", Path: path, InstallPath: "/efi/qcow-imager.efi", Mode: 0o644}}}
}

func TestBuildImagerBundleChecksCapturedArchitectureAndLayout(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				edit func([]byte) []byte
			}{
				{"valid", func(b []byte) []byte { return b }},
				{"truncated DOS", func(b []byte) []byte { return b[:12] }},
				{"DOS signature", func(b []byte) []byte { b[0] = 0; return b }},
				{"PE offset overflow", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[60:], 0xffffffff); return b }},
				{"PE signature", func(b []byte) []byte { b[128] = 0; return b }},
				{"wrong architecture", func(b []byte) []byte {
					machine := uint16(0xaa64)
					if arch == "arm64" {
						machine = 0x8664
					}
					binary.LittleEndian.PutUint16(b[132:], machine)
					return b
				}},
				{"unknown machine", func(b []byte) []byte { b[132] ^= 1; return b }},
				{"not executable", func(b []byte) []byte { b[150] = 0; return b }},
				{"DLL", func(b []byte) []byte { b[151] = 0x20; return b }},
				{"too many sections", func(b []byte) []byte { b[134] = 97; return b }},
				{"PE32", func(b []byte) []byte { b[153] = 1; return b }},
				{"wrong subsystem", func(b []byte) []byte { b[220] = 3; return b }},
				{"small headers", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[212:], 128); return b }},
				{"missing kernel", func(b []byte) []byte { copy(b[304:], ".other"); return b }},
				{"missing initrd", func(b []byte) []byte { copy(b[344:], ".other"); return b }},
				{"duplicate section", func(b []byte) []byte { copy(b[344:352], b[304:312]); return b }},
				{"multiple profiles", func(b []byte) []byte { copy(b[344:], ".profile"); return b }},
				{"empty kernel", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[312:], 0); return b }},
				{"virtual kernel tail", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[312:], 513); return b }},
				{"truncated payload", func(b []byte) []byte { return b[:2000] }},
				{"raw overlap", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[364:], 1024); return b }},
				{"virtual overlap", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[356:], 0x2000); return b }},
				{"entry outside stub", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[168:], 0x2000); return b }},
				{"nonexecuting stub", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[300:], 0x40000040); return b }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					raw := tc.edit(syntheticImager(arch))
					input := filepath.Join(t.TempDir(), "imager")
					if err := os.WriteFile(input, raw, 0o600); err != nil {
						t.Fatal(err)
					}
					out := filepath.Join(t.TempDir(), "bundle")
					result, err := BuildImagerBundle(t.Context(), out, imagerRequest(input, arch))
					if tc.name != "valid" {
						assertRegistryCode(t, err, e.CodeVerifyFailed)
						if _, err := os.Lstat(out); !os.IsNotExist(err) {
							t.Fatalf("refusal exposed output: %v", err)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					bundle, checked, err := InspectBinaryBundle(t.Context(), out)
					if err != nil || checked != result {
						t.Fatalf("bundle inspection = %+v, %v", checked, err)
					}
					entry, err := bundle.BootMember(definition.BootImager{Output: "imager-" + arch, Member: "qcow-imager.efi", Platform: "linux/" + arch, Profile: "synthetic-test-v1"})
					if err != nil || entry.SHA256 != digestBytes(raw) || entry.Size != int64(len(raw)) {
						t.Fatalf("original member binding = %+v, %v", entry, err)
					}
				})
			}
		})
	}
}

func TestBuildImagerBundleAdmissionBeforeCapture(t *testing.T) {
	for _, scenario := range []string{"missing binding", "ambiguous members", "missing profile", "unsupported platform"} {
		t.Run(scenario, func(t *testing.T) {
			request := imagerRequest("/missing/never-read", "amd64")
			switch scenario {
			case "missing binding":
				request.Boot = nil
			case "ambiguous members":
				request.Files = append(request.Files, request.Files[0])
			case "missing profile":
				request.Boot.Profile = ""
			case "unsupported platform":
				request.OS = "darwin"
			}
			_, err := BuildImagerBundle(t.Context(), filepath.Join(t.TempDir(), "out"), request)
			assertRegistryCode(t, err, e.CodeInvalidCatalog)
		})
	}
}

func TestImagerInspectionAndPackagingUseSameCapture(t *testing.T) {
	raw := syntheticImager("amd64")
	input := filepath.Join(t.TempDir(), "imager")
	if err := os.WriteFile(input, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "bundle")
	_, err := buildBinaryBundle(t.Context(), out, imagerRequest(input, "amd64"), func(ctx context.Context, held *heldfile.File, arch string) error {
		if err := inspectImager(ctx, held, arch); err != nil {
			return err
		}
		return os.WriteFile(input, []byte("substituted after inspection"), 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	bundle, _, err := InspectBinaryBundle(t.Context(), out)
	if err != nil || bundle.Entries[0].SHA256 != digestBytes(raw) {
		t.Fatalf("packaging reopened mutable path: %+v, %v", bundle, err)
	}
}
