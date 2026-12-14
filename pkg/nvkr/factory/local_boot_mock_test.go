// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build nvkrbootmock

package factory

import (
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
)

// The mock binds only the Environment's own selected imager, only under the
// local publication profile.
func TestLocalBootMockBindsOnlyTheSelectedImager(t *testing.T) {
	selection := &authored.BootSelection{SchemaVersion: authored.BootSelectionSchemaVersion,
		Disks:   []authored.BootDisk{{Output: "disk", Platform: "linux/amd64"}},
		Imagers: []authored.BootImager{{Output: "imager", Member: "imager", Platform: "linux/amd64", Profile: "mock-v1"}}}
	plan := &Plan{Environment: authored.Environment{LocalPublication: &authored.LocalPublication{Signer: authored.LocalSignerEphemeralKey},
		Publication: &authored.Publication{BootSelection: selection}}}
	binding := localBootMockBinding(plan, "imager")
	if binding == nil || binding.Member != "imager" || binding.Profile != "mock-v1" {
		t.Fatalf("selected imager binding = %+v", binding)
	}
	if localBootMockBinding(plan, "disk") != nil {
		t.Fatal("bound a non-imager output")
	}
	plan.Environment.LocalPublication = nil
	if localBootMockBinding(plan, "imager") != nil {
		t.Fatal("bound an imager outside the local publication profile")
	}
}
