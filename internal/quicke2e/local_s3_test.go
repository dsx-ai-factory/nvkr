// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The quick E2E and the boot S3 harness pin one SeaweedFS image; a bump in
// either must bump both.
func TestSeaweedImageMatchesTheBootHarness(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "scripts", "boot-s3-harness.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "\nimage='"+seaweedImage+"'\n") {
		t.Fatalf("scripts/boot-s3-harness.sh does not pin %s", seaweedImage)
	}
}
