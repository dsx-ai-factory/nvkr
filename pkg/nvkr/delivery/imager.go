// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

// BuildImagerBundle packages one architecture-checked, single-profile UKI using
// the original binary-bundle member/profile binding. Inspection and the archive
// consume the same immutable capture. This proves neither firmware trust nor
// kernel/initrd behavior, compatibility with a disk image, or successful boot.
func BuildImagerBundle(ctx context.Context, out string, request BinaryBundleRequest) (Result, error) {
	if err := deliveryContext(ctx); err != nil {
		return Result{}, err
	}
	if request.Boot == nil || len(request.Files) != 1 {
		return Result{}, e.New(e.CodeInvalidCatalog, "imager requires exactly one original member/profile binding")
	}
	return buildBinaryBundle(ctx, out, request, inspectImager)
}

// Read only bounded PE and kernel headers; do not ask debug/pe.NewFile to allocate symbol
// or relocation tables from untrusted counts. The standard library supplies the
// on-disk COFF/section structures. Payload integrity comes from the held capture.
func inspectImager(ctx context.Context, file *heldfile.File, arch string) error {
	read := func(offset int64, count int) ([]byte, error) {
		if err := deliveryContext(ctx); err != nil {
			return nil, err
		}
		if offset < 0 || offset > file.Size() || int64(count) > file.Size()-offset {
			return nil, e.New(e.CodeVerifyFailed, "imager PE header exceeds captured bytes")
		}
		raw := make([]byte, count)
		if _, err := file.ReadAt(raw, offset); err != nil {
			return nil, e.Wrap(e.CodeVerifyFailed, err, "read captured imager header")
		}
		return raw, nil
	}
	dos, err := read(0, 64)
	if err != nil {
		return err
	}
	peOffset := int64(binary.LittleEndian.Uint32(dos[60:64]))
	if string(dos[:2]) != "MZ" || peOffset < 64 || peOffset > 1<<20 {
		return e.New(e.CodeVerifyFailed, "imager lacks a bounded DOS/PE header")
	}
	header, err := read(peOffset, 24)
	if err != nil {
		return err
	}
	var coff pe.FileHeader
	if err := binary.Read(bytes.NewReader(header[4:]), binary.LittleEndian, &coff); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decode imager COFF header")
	}
	machine := uint16(pe.IMAGE_FILE_MACHINE_AMD64)
	if arch == "arm64" {
		machine = pe.IMAGE_FILE_MACHINE_ARM64
	}
	if string(header[:4]) != "PE\x00\x00" || coff.Machine != machine || coff.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || coff.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		return e.New(e.CodeVerifyFailed, "imager is not an executable PE image for %s", arch)
	}
	if coff.NumberOfSections == 0 || coff.NumberOfSections > 96 || coff.SizeOfOptionalHeader < 112 || coff.SizeOfOptionalHeader > 4096 {
		return e.New(e.CodeVerifyFailed, "imager PE header counts exceed supported bounds")
	}
	optional, err := read(peOffset+24, int(coff.SizeOfOptionalHeader))
	if err != nil {
		return err
	}
	if binary.LittleEndian.Uint16(optional[:2]) != 0x20b || binary.LittleEndian.Uint16(optional[68:70]) != pe.IMAGE_SUBSYSTEM_EFI_APPLICATION {
		return e.New(e.CodeVerifyFailed, "imager requires a PE32+ EFI application")
	}
	if binary.LittleEndian.Uint32(optional[108:112]) > uint32((len(optional)-112)/8) {
		return e.New(e.CodeVerifyFailed, "imager PE data directories exceed the optional header")
	}
	sectionAlignment := uint64(binary.LittleEndian.Uint32(optional[32:36]))
	fileAlignment := uint64(binary.LittleEndian.Uint32(optional[36:40]))
	// PE permits sub-page alignment when file and memory layouts coincide.
	// The admitted amd64/arm64 EFI images use a 4 KiB page boundary.
	if sectionAlignment == 0 || sectionAlignment&(sectionAlignment-1) != 0 ||
		fileAlignment == 0 || fileAlignment&(fileAlignment-1) != 0 || fileAlignment > 65536 ||
		sectionAlignment < fileAlignment || (sectionAlignment < 4096 && fileAlignment != sectionAlignment) ||
		(sectionAlignment >= 4096 && fileAlignment < 512) {
		return e.New(e.CodeVerifyFailed, "imager PE alignment fields are invalid")
	}
	sectionOffset := peOffset + 24 + int64(coff.SizeOfOptionalHeader)
	table, err := read(sectionOffset, int(coff.NumberOfSections)*40)
	if err != nil {
		return err
	}
	headerSize := uint64(binary.LittleEndian.Uint32(optional[60:64]))
	imageSize := uint64(binary.LittleEndian.Uint32(optional[56:60]))
	entry := uint64(binary.LittleEndian.Uint32(optional[16:20]))
	if headerSize < uint64(sectionOffset)+uint64(len(table)) || headerSize > uint64(file.Size()) {
		return e.New(e.CodeVerifyFailed, "imager PE header size does not contain its section table")
	}
	if headerSize%fileAlignment != 0 || imageSize%sectionAlignment != 0 {
		return e.New(e.CodeVerifyFailed, "imager PE header or image size violates alignment")
	}
	type span struct{ start, end uint64 }
	var rawSpans, virtualSpans []span
	seen := make(map[string]bool)
	entryExecutable := false
	for index := 0; index < int(coff.NumberOfSections); index++ {
		if err := deliveryContext(ctx); err != nil {
			return err
		}
		var section pe.SectionHeader32
		if err := binary.Read(bytes.NewReader(table[index*40:(index+1)*40]), binary.LittleEndian, &section); err != nil {
			return e.Wrap(e.CodeVerifyFailed, err, "decode imager PE section")
		}
		name := strings.TrimRight(string(section.Name[:]), "\x00")
		if name == "" || strings.ContainsRune(name, '\x00') || strings.HasPrefix(name, "/") || seen[name] || name == ".profile" {
			return e.New(e.CodeVerifyFailed, "imager requires unambiguous single-profile PE sections")
		}
		seen[name] = true
		raw := span{uint64(section.PointerToRawData), uint64(section.PointerToRawData) + uint64(section.SizeOfRawData)}
		virtual := span{uint64(section.VirtualAddress), uint64(section.VirtualAddress) + max(uint64(section.VirtualSize), uint64(section.SizeOfRawData))}
		if section.SizeOfRawData > 0 {
			if raw.start < headerSize || raw.end > uint64(file.Size()) {
				return e.New(e.CodeVerifyFailed, "imager section %q exceeds captured payload bytes", name)
			}
			if raw.start%fileAlignment != 0 || uint64(section.SizeOfRawData)%fileAlignment != 0 {
				return e.New(e.CodeVerifyFailed, "imager PE section %q violates file alignment", name)
			}
			if sectionAlignment < 4096 && raw.start != virtual.start {
				return e.New(e.CodeVerifyFailed, "imager PE section %q has different file and memory layouts under sub-page alignment", name)
			}
			for _, previous := range rawSpans {
				if raw.start < previous.end && previous.start < raw.end {
					return e.New(e.CodeVerifyFailed, "imager PE raw sections overlap")
				}
			}
			rawSpans = append(rawSpans, raw)
		}
		if virtual.end > virtual.start {
			if virtual.start < headerSize || virtual.end > imageSize {
				return e.New(e.CodeVerifyFailed, "imager PE section exceeds its image address range")
			}
			if virtual.start%sectionAlignment != 0 {
				return e.New(e.CodeVerifyFailed, "imager PE section %q violates virtual alignment", name)
			}
			for _, previous := range virtualSpans {
				if virtual.start < previous.end && previous.start < virtual.end {
					return e.New(e.CodeVerifyFailed, "imager PE virtual sections overlap")
				}
			}
			virtualSpans = append(virtualSpans, virtual)
		}
		if name == ".text" && section.Characteristics&pe.IMAGE_SCN_MEM_EXECUTE != 0 && entry >= virtual.start && entry < virtual.start+uint64(min(section.VirtualSize, section.SizeOfRawData)) {
			entryExecutable = true
		}
		if (name == ".linux" || name == ".initrd") && (section.VirtualSize == 0 || section.VirtualSize > section.SizeOfRawData) {
			return e.New(e.CodeVerifyFailed, "imager requires a nonempty, file-backed %s section", name)
		}
		if name == ".linux" {
			// Check the embedded kernel independently of the EFI stub. This is
			// architecture identification, not validation of the whole kernel.
			offset, magic := uint32(0x202), "HdrS"
			if arch == "arm64" {
				offset, magic = 0x38, "ARM\x64"
			}
			if section.VirtualSize < offset+uint32(len(magic)) {
				return e.New(e.CodeVerifyFailed, "imager kernel header is too short for %s", arch)
			}
			kernel, err := read(int64(raw.start)+int64(offset), len(magic))
			if err != nil {
				return err
			}
			if string(kernel) != magic {
				// arm64 may carry a compressed EFI zboot image instead of an
				// uncompressed Image. Its generic Linux magic does not identify
				// an architecture: also bind the nested PE machine, within .linux.
				if arch != "arm64" || section.VirtualSize < 64 {
					return e.New(e.CodeVerifyFailed, "imager kernel architecture differs from %s", arch)
				}
				zboot, err := read(int64(raw.start), 64)
				if err != nil {
					return err
				}
				if string(zboot[:4]) != "MZ\x00\x00" || string(zboot[4:8]) != "zimg" || binary.LittleEndian.Uint32(zboot[0x38:]) != 0x818223cd {
					return e.New(e.CodeVerifyFailed, "imager kernel architecture differs from %s", arch)
				}
				kernelPE := uint64(binary.LittleEndian.Uint32(zboot[60:]))
				if kernelPE < 64 || kernelPE > 1<<20 || kernelPE+6 > uint64(section.VirtualSize) {
					return e.New(e.CodeVerifyFailed, "imager zboot PE header exceeds kernel bounds")
				}
				header, err := read(int64(raw.start+kernelPE), 6)
				if err != nil {
					return err
				}
				if string(header[:4]) != "PE\x00\x00" || binary.LittleEndian.Uint16(header[4:]) != pe.IMAGE_FILE_MACHINE_ARM64 {
					return e.New(e.CodeVerifyFailed, "imager zboot kernel architecture differs from %s", arch)
				}
			}
			if arch == "amd64" {
				// Linux boot protocol: XLF_KERNEL_64 is bit 0 of xloadflags.
				// HdrS alone also identifies 32-bit x86 kernels. Keep the
				// flag read inside the initialized virtual kernel bytes.
				if section.VirtualSize < 0x238 {
					return e.New(e.CodeVerifyFailed, "imager kernel header is too short for x86 load flags")
				}
				header, err := read(int64(raw.start)+0x206, 0x32)
				if err != nil {
					return err
				}
				// xloadflags is defined only from Linux boot protocol 2.12.
				if binary.LittleEndian.Uint16(header) < 0x020c {
					return e.New(e.CodeVerifyFailed, "imager x86 kernel requires boot protocol 2.12 or newer")
				}
				if binary.LittleEndian.Uint16(header[0x30:])&1 == 0 {
					return e.New(e.CodeVerifyFailed, "imager kernel is not a 64-bit x86 kernel")
				}
			}
		}
	}
	if !entryExecutable || !seen[".linux"] || !seen[".initrd"] {
		return e.New(e.CodeVerifyFailed, "imager requires executable stub, kernel and initrd sections")
	}
	return nil
}
