// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testimager"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

func syntheticImager(arch string) []byte { return testimager.UKI(arch) }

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
				{"empty kernel", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[312:], 0); return b }},
				{"virtual kernel tail", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[312:], 1025); return b }},
				{"truncated payload", func(b []byte) []byte { return b[:2500] }},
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
					if err != nil || checked != result || bundle.Boot == nil || bundle.Boot.Inspection != ImagerInspectionVersion {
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
	for _, scenario := range []string{"missing binding", "ambiguous members", "missing profile", "unsupported platform", "unsupported architecture"} {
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
			case "unsupported architecture":
				request.Arch = "riscv64"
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

// These cases pin each refusal: removing the named guard must change the
// expected result (including a panic for the short optional header).
func TestImagerRefusalGuards(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, tc := range []struct {
				name, message string
				edit          func([]byte) []byte
			}{
				{"short optional header", "header counts", func(b []byte) []byte { binary.LittleEndian.PutUint16(b[148:], 16); return b }},
				{"large optional header", "header counts", oversizedImagerOptionalHeader},
				{"no sections", "header counts", func(b []byte) []byte { binary.LittleEndian.PutUint16(b[134:], 0); return b }},
				{"DOS overlaps PE", "bounded DOS/PE", func(b []byte) []byte {
					copy(b[32:288], b[128:384])
					binary.LittleEndian.PutUint32(b[60:], 32)
					return b
				}},
				{"headers exceed file", "header size", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[212:], 4096); return b }},
				{"duplicate section", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, ".linux") }},
				{"multiple profiles", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, ".profile") }},
				{"string table name", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, "/42") }},
				{"raw overlaps headers", "captured payload bytes", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[284:], 480); return b }},
				{"virtual overlaps headers", "image address range", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[356:], 480); return b }},
				{"virtual exceeds image", "image address range", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[208:], 0x3100); return b }},
				{"entry before text", "executable stub", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[168:], 0xfff); return b }},
				{"entry in file padding", "executable stub", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[168:], 0x100a); return b }},
				{"entry in zero fill", "executable stub", func(b []byte) []byte {
					binary.LittleEndian.PutUint32(b[272:], 1024)
					binary.LittleEndian.PutUint32(b[168:], 0x1200)
					return b
				}},
				{"kernel header too short", "kernel header is too short", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[312:], 16); return b }},
				{"zero kernel", "kernel architecture", func(b []byte) []byte { clear(b[1024:2048]); return b }},
				{"wrong kernel architecture", "kernel architecture", func(b []byte) []byte {
					other := "amd64"
					if arch == other {
						other = "arm64"
					}
					copy(b[1024:2048], syntheticImager(other)[1024:2048])
					return b
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					input := filepath.Join(t.TempDir(), "imager")
					if err := os.WriteFile(input, tc.edit(syntheticImager(arch)), 0o600); err != nil {
						t.Fatal(err)
					}
					out := filepath.Join(t.TempDir(), "bundle")
					_, err := BuildImagerBundle(t.Context(), out, imagerRequest(input, arch))
					assertRegistryCode(t, err, e.CodeVerifyFailed)
					if !strings.Contains(err.Error(), tc.message) {
						t.Fatalf("wrong refusal: %v; want %q", err, tc.message)
					}
					if _, err := os.Lstat(out); !os.IsNotExist(err) {
						t.Fatalf("refusal exposed output: %v", err)
					}
				})
			}
		})
	}
}

func extraImagerSection(b []byte, name string) []byte {
	binary.LittleEndian.PutUint16(b[134:], 4)
	copy(b[384:], name)
	return b
}

// Relocate the existing section table and payload, preserving a valid image
// apart from the optional-header cap. A truncated file would mask that guard.
func oversizedImagerOptionalHeader(b []byte) []byte {
	const extra = 4096
	raw := make([]byte, len(b)+extra)
	copy(raw, b[:264])
	copy(raw[264+extra:], b[264:])
	binary.LittleEndian.PutUint16(raw[148:], 112+extra)
	binary.LittleEndian.PutUint32(raw[168:], 0x2000)
	binary.LittleEndian.PutUint32(raw[208:], 0x5000)
	binary.LittleEndian.PutUint32(raw[212:], 512+extra)
	for i := range 3 {
		offset := 264 + extra + i*40
		binary.LittleEndian.PutUint32(raw[offset+12:], binary.LittleEndian.Uint32(raw[offset+12:])+extra)
		binary.LittleEndian.PutUint32(raw[offset+20:], binary.LittleEndian.Uint32(raw[offset+20:])+extra)
	}
	return raw
}

func TestImagerRejectsDistinctExtraMember(t *testing.T) {
	input := filepath.Join(t.TempDir(), "imager")
	if err := os.WriteFile(input, syntheticImager("amd64"), 0o600); err != nil {
		t.Fatal(err)
	}
	request := imagerRequest(input, "amd64")
	request.Files = append(request.Files, BinaryFileInput{Name: "other.efi", Path: input, InstallPath: "/efi/other.efi", Mode: 0o644})
	out := filepath.Join(t.TempDir(), "bundle")
	_, err := BuildImagerBundle(t.Context(), out, request)
	assertRegistryCode(t, err, e.CodeInvalidCatalog)
	if !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("wrong refusal: %v", err)
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatalf("refusal exposed output: %v", err)
	}
}

func TestImagerPayloadFlagsAreNotABootClaim(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			raw := syntheticImager(arch)
			binary.LittleEndian.PutUint32(raw[340:], 0)
			binary.LittleEndian.PutUint32(raw[380:], 0)
			input := filepath.Join(t.TempDir(), "imager")
			if err := os.WriteFile(input, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := BuildImagerBundle(t.Context(), filepath.Join(t.TempDir(), "bundle"), imagerRequest(input, arch)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBinaryBundleBootRequiresImagerConstructor(t *testing.T) {
	for _, payload := range []string{"valid UKI", "not PE"} {
		t.Run(payload, func(t *testing.T) {
			raw := syntheticImager("amd64")
			if payload == "not PE" {
				raw = []byte("not executable firmware")
			}
			input := filepath.Join(t.TempDir(), "imager")
			if err := os.WriteFile(input, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "bundle")
			request := imagerRequest(input, "amd64")
			request.Boot.Inspection = ImagerInspectionVersion
			_, err := BuildBinaryBundle(t.Context(), out, request)
			if mockBootBinding {
				if err != nil {
					t.Fatal(err)
				}
				bundle, _, err := InspectBinaryBundle(t.Context(), out)
				if err != nil || bundle.Boot == nil || bundle.Boot.Inspection != "" {
					t.Fatalf("mock accepted caller inspection claim: %+v, %v", bundle.Boot, err)
				}
				return
			}
			assertRegistryCode(t, err, e.CodeInvalidCatalog)
			if !strings.Contains(err.Error(), "BuildImagerBundle") {
				t.Fatalf("wrong refusal: %v", err)
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				t.Fatalf("refusal exposed output: %v", err)
			}
		})
	}
}
