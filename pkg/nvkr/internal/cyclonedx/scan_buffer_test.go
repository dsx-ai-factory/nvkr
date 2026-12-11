// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cyclonedx

import "testing"

func TestScanBufferRejectsOverflowBeforeAppend(t *testing.T) {
	var buffer ScanBuffer
	block := make([]byte, 1<<20)
	for range 32 {
		if n, err := buffer.Write(block); err != nil || n != len(block) {
			t.Fatalf("bounded write: %d %v", n, err)
		}
	}
	if n, err := buffer.Write([]byte("x")); n != 0 || err == nil {
		t.Fatalf("overflow: %d %v", n, err)
	}
	if buffer.Len() != 32<<20 || len(buffer.Bytes()) != 32<<20 {
		t.Fatal("overflow changed report bytes")
	}
}
