// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testimager"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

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
					raw := tc.edit(testimager.UKI(arch))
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

func TestImagerDataDirectoryBounds(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, tc := range []struct {
				name        string
				headerSize  uint16
				directories uint32
				valid       bool
			}{
				{"no directories", 112, 0, true},
				{"missing directory bytes", 112, 1, false},
				{"count overflow", 112, 0xffffffff, false},
				{"partial directory", 119, 1, false},
				{"one directory", 120, 1, true},
				{"one directory too many", 120, 2, false},
				{"sixteen directories", 240, 16, true},
				{"seventeen directories", 240, 17, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					raw := testimager.UKI(arch)
					sections := append([]byte(nil), raw[264:384]...)
					clear(raw[264:512])
					copy(raw[152+int(tc.headerSize):], sections)
					binary.LittleEndian.PutUint16(raw[148:], tc.headerSize)
					binary.LittleEndian.PutUint32(raw[260:], tc.directories)
					message := "data directories exceed"
					if tc.valid {
						message = ""
					}
					checkImagerLayout(t, raw, arch, message)
				})
			}
		})
	}
}

func TestImagerAlignment(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, tc := range []struct {
				name, message string
				fields        map[int]uint32
			}{
				{"page aligned", "", nil},
				{"zero section alignment", "alignment fields", map[int]uint32{184: 0}},
				{"zero file alignment", "alignment fields", map[int]uint32{188: 0}},
				{"zero alignments", "alignment fields", map[int]uint32{184: 0, 188: 0}},
				{"non power of two section alignment", "alignment fields", map[int]uint32{184: 6144}},
				{"non power of two file alignment", "alignment fields", map[int]uint32{188: 768}},
				{"file alignment too large", "alignment fields", map[int]uint32{184: 131072, 188: 131072}},
				{"file alignment too small", "alignment fields", map[int]uint32{188: 256}},
				{"section alignment below file", "alignment fields", map[int]uint32{184: 256}},
				{"page section alignment below file", "alignment fields", map[int]uint32{188: 8192}},
				{"unequal subpage alignments", "alignment fields", map[int]uint32{184: 1024}},
				{"unaligned headers", "header or image size", map[int]uint32{212: 511}},
				{"unaligned image size", "header or image size", map[int]uint32{208: 0x4001}},
				{"unaligned initrd RVA", "virtual alignment", map[int]uint32{356: 0x3001}},
				{"unaligned raw offset", "file alignment", map[int]uint32{364: 2049}},
				{"unaligned raw size", "file alignment", map[int]uint32{360: 511}},
				{"subpage layout mismatch", "different file and memory layouts", map[int]uint32{184: 512}},
				{"subpage identical layouts", "", map[int]uint32{184: 512, 168: 512, 276: 512, 316: 1024, 356: 2048, 208: 2560}},
				{"small identical layouts", "", map[int]uint32{184: 128, 188: 128, 168: 512, 276: 512, 316: 1024, 356: 2048, 208: 2560}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					// Leave room for the misaligned raw offset without overlap or
					// truncation masking the alignment refusal.
					raw := append(testimager.UKI(arch), 0)
					for offset, value := range tc.fields {
						binary.LittleEndian.PutUint32(raw[offset:], value)
					}
					checkImagerLayout(t, raw, arch, tc.message)
				})
			}
		})
	}
}

func checkImagerLayout(t *testing.T, raw []byte, arch, message string) {
	t.Helper()
	input := filepath.Join(t.TempDir(), "imager")
	if err := os.WriteFile(input, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "bundle")
	_, err := BuildImagerBundle(t.Context(), out, imagerRequest(input, arch))
	if message == "" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	assertRegistryCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), message) {
		t.Fatalf("wrong refusal: %v; want %q", err, message)
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatalf("refusal exposed output: %v", err)
	}
}

func TestImagerInspectionAndPackagingUseSameCapture(t *testing.T) {
	raw := testimager.UKI("amd64")
	input := filepath.Join(t.TempDir(), "imager")
	if err := os.WriteFile(input, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "bundle")
	_, err := buildBinaryBundle(t.Context(), out, imagerRequest(input, "amd64"), func(ctx context.Context, held *heldfile.File, arch string) error {
		if err := inspectImager(ctx, held, arch); err != nil {
			return err
		}
		// Keep the replacement length unchanged so a reopened path would still
		// produce a complete archive and matching descriptor, but wrong bytes.
		return os.WriteFile(input, bytes.Repeat([]byte("x"), len(raw)), 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	bundle, _, err := InspectBinaryBundle(t.Context(), out)
	if err != nil || bundle.Entries[0].SHA256 != digestBytes(raw) {
		t.Fatalf("config lost captured digest: %+v, %v", bundle, err)
	}
	index, _, err := readIndex(t.Context(), out)
	if err != nil {
		t.Fatal(err)
	}
	manifestRaw, err := readBlob(t.Context(), out, index.Manifests[0], 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	manifest, _, err := readBinaryBundleConfig(t.Context(), out, manifestRaw)
	if err != nil {
		t.Fatal(err)
	}
	layer, err := readBlob(t.Context(), out, manifest.Layers[0], 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(layer))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gz.Close() }()
	archive := tar.NewReader(gz)
	header, err := archive.Next()
	if err != nil || header.Name != "files/qcow-imager.efi" {
		t.Fatalf("wrong archived member: %+v, %v", header, err)
	}
	payload, err := io.ReadAll(archive)
	if err != nil || !bytes.Equal(payload, raw) {
		t.Fatalf("archived member differs from inspected capture: %v", err)
	}
	if _, err := archive.Next(); err != io.EOF {
		t.Fatalf("unexpected archive member: %v", err)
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
				{"too many sections", "header counts", func(b []byte) []byte { b[134] = 97; return b }},
				{"PE offset beyond cap", "bounded DOS/PE", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[60:], 0xffffffff); return b }},
				{"DOS overlaps PE", "bounded DOS/PE", func(b []byte) []byte {
					copy(b[32:288], b[128:384])
					binary.LittleEndian.PutUint32(b[60:], 32)
					return b
				}},
				{"headers exceed file", "header size", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[212:], 4096); return b }},
				{"duplicate section", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, ".linux") }},
				{"multiple profiles", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, ".profile") }},
				{"string table name", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, "/42") }},
				{"empty section name", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, "") }},
				{"embedded NUL section name", "unambiguous single-profile", func(b []byte) []byte { return extraImagerSection(b, ".a\x00b") }},
				{"raw overlaps headers", "captured payload bytes", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[284:], 480); return b }},
				{"virtual overlaps headers", "image address range", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[356:], 480); return b }},
				{"virtual exceeds image", "image address range", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[208:], 0x3000); return b }},
				{"entry before text", "executable stub", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[168:], 0xfff); return b }},
				{"entry in executable payload section", "executable stub", func(b []byte) []byte {
					binary.LittleEndian.PutUint32(b[340:], 0x60000020)
					binary.LittleEndian.PutUint32(b[168:], 0x2000)
					return b
				}},
				{"entry in file padding", "executable stub", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[168:], 0x100a); return b }},
				{"entry in zero fill", "executable stub", func(b []byte) []byte {
					binary.LittleEndian.PutUint32(b[272:], 1024)
					binary.LittleEndian.PutUint32(b[168:], 0x1200)
					return b
				}},
				{"kernel header too short", "kernel header is too short", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[312:], 16); return b }},
				{"zero kernel", "kernel architecture", func(b []byte) []byte { clear(b[1024:2048]); return b }},
				{"empty initrd", "nonempty, file-backed .initrd", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[352:], 0); return b }},
				{"virtual initrd tail", "nonempty, file-backed .initrd", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[352:], 513); return b }},
				{"wrong kernel architecture", "kernel architecture", func(b []byte) []byte {
					other := "amd64"
					if arch == other {
						other = "arm64"
					}
					copy(b[1024:2048], testimager.UKI(other)[1024:2048])
					return b
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					input := filepath.Join(t.TempDir(), "imager")
					if err := os.WriteFile(input, tc.edit(testimager.UKI(arch)), 0o600); err != nil {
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
	if err := os.WriteFile(input, testimager.UKI("amd64"), 0o600); err != nil {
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
			raw := testimager.UKI(arch)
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

func TestImagerZbootKernelArchitectureAndBounds(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, tc := range []struct {
				name, message string
				edit          func([]byte)
			}{
				{"valid arm64 zboot", "", func([]byte) {}},
				{"DOS signature", "kernel architecture", func(k []byte) { k[0] = 0 }},
				{"DOS reserved bytes", "kernel architecture", func(k []byte) { k[2] = 1 }},
				{"zboot signature", "kernel architecture", func(k []byte) { k[4] = 0 }},
				{"Linux magic", "kernel architecture", func(k []byte) { k[0x38] = 0 }},
				{"PE overlaps DOS", "kernel bounds", func(k []byte) { binary.LittleEndian.PutUint32(k[60:], 32) }},
				{"PE offset overflow", "kernel bounds", func(k []byte) { binary.LittleEndian.PutUint32(k[60:], 0xffffffff) }},
				{"PE outside virtual kernel", "kernel bounds", func(k []byte) { binary.LittleEndian.PutUint32(k[60:], 768) }},
				{"PE crosses virtual kernel end", "kernel bounds", func(k []byte) { binary.LittleEndian.PutUint32(k[60:], 763) }},
				{"PE at virtual kernel end", "", func(k []byte) {
					copy(k[762:768], k[64:70])
					binary.LittleEndian.PutUint32(k[60:], 762)
				}},
				{"PE signature", "zboot kernel architecture", func(k []byte) { k[64] = 0 }},
				{"x86 machine", "zboot kernel architecture", func(k []byte) { binary.LittleEndian.PutUint16(k[68:], 0x8664) }},
				{"unknown machine", "zboot kernel architecture", func(k []byte) { binary.LittleEndian.PutUint16(k[68:], 0xffff) }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					raw := testimager.UKI(arch)
					kernel := raw[1024:2048]
					clear(kernel)
					// Linux v6.8 zboot-header.S: generic Linux magic plus a
					// nested architecture-specific PE header; no bootable payload.
					copy(kernel, "MZ\x00\x00zimg")
					binary.LittleEndian.PutUint32(kernel[0x38:], 0x818223cd)
					binary.LittleEndian.PutUint32(kernel[60:], 64)
					copy(kernel[64:], "PE\x00\x00")
					binary.LittleEndian.PutUint16(kernel[68:], 0xaa64)
					binary.LittleEndian.PutUint32(raw[312:], 768)
					tc.edit(kernel)
					input := filepath.Join(t.TempDir(), "imager")
					if err := os.WriteFile(input, raw, 0o600); err != nil {
						t.Fatal(err)
					}
					out := filepath.Join(t.TempDir(), "bundle")
					_, err := BuildImagerBundle(t.Context(), out, imagerRequest(input, arch))
					message := tc.message
					if arch == "amd64" {
						message = "kernel architecture differs from amd64"
					}
					if message == "" {
						if err != nil {
							t.Fatal(err)
						}
						return
					}
					assertRegistryCode(t, err, e.CodeVerifyFailed)
					if !strings.Contains(err.Error(), message) {
						t.Fatalf("wrong refusal: %v; want %q", err, message)
					}
					if _, err := os.Lstat(out); !os.IsNotExist(err) {
						t.Fatalf("refusal exposed output: %v", err)
					}
				})
			}
		})
	}
}

func TestImagerZbootHeaderBounds(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		virtualSize   uint32
		peOffset      uint32
	}{
		{"short zboot header", "kernel architecture", 63, 64},
		{"nested PE beyond cap", "kernel bounds", 1<<20 + 7, 1<<20 + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep the complete nested header file-backed, including for the
			// cap case: a later read error must not mask the intended guard.
			rawSize := (max(tc.virtualSize, 1024) + 511) &^ 511
			raw := make([]byte, 1024+rawSize+512)
			copy(raw, testimager.UKI("arm64"))
			binary.LittleEndian.PutUint32(raw[312:], tc.virtualSize)
			binary.LittleEndian.PutUint32(raw[320:], rawSize)
			binary.LittleEndian.PutUint32(raw[364:], 1024+rawSize)
			initrdRVA := (0x2000 + rawSize + 4095) &^ 4095
			binary.LittleEndian.PutUint32(raw[356:], initrdRVA)
			binary.LittleEndian.PutUint32(raw[208:], initrdRVA+4096)
			kernel := raw[1024 : 1024+rawSize]
			clear(kernel)
			copy(kernel, "MZ\x00\x00zimg")
			binary.LittleEndian.PutUint32(kernel[0x38:], 0x818223cd)
			binary.LittleEndian.PutUint32(kernel[60:], tc.peOffset)
			copy(kernel[tc.peOffset:], "PE\x00\x00")
			binary.LittleEndian.PutUint16(kernel[tc.peOffset+4:], 0xaa64)
			input := filepath.Join(t.TempDir(), "imager")
			if err := os.WriteFile(input, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "bundle")
			_, err := BuildImagerBundle(t.Context(), out, imagerRequest(input, "arm64"))
			assertRegistryCode(t, err, e.CodeVerifyFailed)
			if !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("wrong refusal: %v; want %q", err, tc.message)
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				t.Fatalf("refusal exposed output: %v", err)
			}
		})
	}
}

func TestImagerX86KernelLoadFlags(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		flags         uint16
		virtualSize   uint32
	}{
		{"64 bit", "", 1, 0x238},
		{"64 bit with other flags", "", 3, 0x238},
		{"32 bit", "not a 64-bit x86 kernel", 0, 1024},
		{"other flag alone", "not a 64-bit x86 kernel", 2, 1024},
		{"flags cross virtual end", "too short for x86 load flags", 1, 0x237},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := testimager.UKI("amd64")
			binary.LittleEndian.PutUint16(raw[1024+0x236:], tc.flags)
			binary.LittleEndian.PutUint32(raw[312:], tc.virtualSize)
			input := filepath.Join(t.TempDir(), "imager")
			if err := os.WriteFile(input, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "bundle")
			_, err := BuildImagerBundle(t.Context(), out, imagerRequest(input, "amd64"))
			if tc.message == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertRegistryCode(t, err, e.CodeVerifyFailed)
			if !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("wrong refusal: %v; want %q", err, tc.message)
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				t.Fatalf("refusal exposed output: %v", err)
			}
		})
	}
}

func TestBinaryBundleBootRequiresImagerConstructor(t *testing.T) {
	for _, payload := range []string{"valid UKI", "not PE"} {
		t.Run(payload, func(t *testing.T) {
			raw := testimager.UKI("amd64")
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
