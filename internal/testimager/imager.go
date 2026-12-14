// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package testimager supplies synthetic UKI headers for contract tests only.
package testimager

import "encoding/binary"

// UKI returns a structural PE/UKI fixture, not executable firmware or a Linux kernel.
func UKI(arch string) []byte {
	raw := make([]byte, 2560)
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
	put32(184, 4096) // SectionAlignment
	put32(188, 512)  // FileAlignment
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
	put32(312, 1024)
	put32(320, 1024)
	put32(364, 2048)
	if arch == "arm64" {
		copy(raw[1024+0x38:], "ARM\x64")
	} else {
		copy(raw[1024+0x202:], "HdrS")
		put16(1024+0x206, 0x020f) // boot protocol 2.15
		put16(1024+0x236, 1)      // XLF_KERNEL_64
	}
	return raw
}
