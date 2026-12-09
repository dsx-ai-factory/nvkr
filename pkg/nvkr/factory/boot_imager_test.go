// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const interimProfile = "nke-prebuilt-interim-v1"

// structuralImager is a PE/UKI layout fixture, not firmware or a Linux kernel.
func structuralImager(arch string) []byte {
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

func imagerPlan(selection ...definition.BootImager) *Plan {
	plan := &Plan{Builds: []BuildPlan{
		{Name: "qcow-imager-amd64", Platform: "linux/amd64"},
		{Name: "qcow-imager-arm64", Platform: "linux/arm64"},
		{Name: "tool", Platform: "linux/amd64"},
	}}
	plan.Environment.Publication = &definition.Publication{BootSelection: &definition.BootSelection{
		SchemaVersion: definition.BootSelectionSchemaVersion,
		Disks:         []definition.BootDisk{{Output: "disk-amd64", Platform: "linux/amd64"}},
		Imagers:       selection,
	}}
	return plan
}

func imagerInput(t *testing.T, build string, raw []byte) []Artifact {
	t.Helper()
	path := filepath.Join(t.TempDir(), "qcow-imager.efi")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return []Artifact{{Name: "qcow-imager.efi", Kind: "executable", BuildTarget: build, Path: path}}
}

func TestBootImagerBinding(t *testing.T) {
	amd64 := definition.BootImager{Output: "qcow-imager-amd64", Member: "qcow-imager.efi", Platform: "linux/amd64", Profile: interimProfile}
	arm64 := definition.BootImager{Output: "qcow-imager-arm64", Member: "qcow-imager.efi", Platform: "linux/arm64", Profile: interimProfile}
	for _, tc := range []struct {
		name   string
		plan   *Plan
		output string
		want   *delivery.BinaryBootBinding
		code   e.Code
	}{
		{name: "selected", plan: imagerPlan(amd64, arm64), output: "qcow-imager-arm64",
			want: &delivery.BinaryBootBinding{Member: "qcow-imager.efi", Profile: interimProfile}},
		{name: "sibling output stays unbound", plan: imagerPlan(amd64), output: "qcow-imager-arm64"},
		{name: "other output stays unbound", plan: imagerPlan(amd64, arm64), output: "tool"},
		{name: "no boot selection", plan: &Plan{}, output: "qcow-imager-amd64"},
		{name: "duplicate selection", plan: imagerPlan(amd64, amd64), output: "qcow-imager-amd64", code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := bootImagerBinding(tc.plan, tc.output)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			if err != nil || (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Fatalf("binding = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSelectedImagerIsInspectedAndBoundToItsOutput(t *testing.T) {
	if localBootMockBuild {
		t.Skip("nvkrbootmock build packages a synthetic imager without PE inspection")
	}
	amd64 := definition.BootImager{Output: "qcow-imager-amd64", Member: "qcow-imager.efi", Platform: "linux/amd64", Profile: interimProfile}
	plan := imagerPlan(amd64)
	good := structuralImager("amd64")

	t.Run("binding is signed into the original bundle", func(t *testing.T) {
		out := Artifact{Name: "qcow-imager-amd64", Path: filepath.Join(t.TempDir(), "bundle")}
		if err := executeBinaryPackage(t.Context(), plan, out, imagerInput(t, "qcow-imager-amd64", good)); err != nil {
			t.Fatal(err)
		}
		bundle, _, err := delivery.InspectBinaryBundle(t.Context(), out.Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bundle.BootMember(amd64); err != nil {
			t.Fatalf("expected boot member binding: %v", err)
		}
		wrong := amd64
		wrong.Profile = "nke-prebuilt-interim-v2"
		if _, err := bundle.BootMember(wrong); err == nil {
			t.Fatal("a different profile must not match the signed binding")
		}
		sibling := amd64
		sibling.Output = "qcow-imager-arm64"
		if _, err := bundle.BootMember(sibling); err == nil {
			t.Fatal("a sibling output must not match the signed binding")
		}
	})

	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{name: "wrong architecture", raw: structuralImager("arm64")},
		{name: "not a PE image", raw: []byte("opaque bytes, not an EFI application")},
		{name: "truncated", raw: good[:200]},
	} {
		t.Run("refuses "+tc.name+" and writes no bundle", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bundle")
			out := Artifact{Name: "qcow-imager-amd64", Path: path}
			err := executeBinaryPackage(t.Context(), plan, out, imagerInput(t, "qcow-imager-amd64", tc.raw))
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
			if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
				t.Fatalf("partial bundle left behind: %v", statErr)
			}
		})
	}

	t.Run("an unselected output packages without inspection", func(t *testing.T) {
		out := Artifact{Name: "tool", Path: filepath.Join(t.TempDir(), "bundle")}
		if err := executeBinaryPackage(t.Context(), plan, out, imagerInput(t, "tool", []byte("opaque tool bytes"))); err != nil {
			t.Fatal(err)
		}
		bundle, _, err := delivery.InspectBinaryBundle(t.Context(), out.Path)
		if err != nil || bundle.Boot != nil {
			t.Fatalf("unselected output gained a boot binding: %+v, %v", bundle.Boot, err)
		}
	})
}

// The maintained interim catalog acquires each imager by pinned digest and
// builds nothing. Its component names are the only member names the selection
// can use, so the Definition and the selection must agree on them exactly.
func TestInterimImagerCatalogAcquiresPinnedBytesAndJoinsTheSelection(t *testing.T) {
	root := filepath.Join("..", "..", "..", "inputs")
	base, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(root, "catalogs", "interim-imagers")))
	if err != nil {
		t.Fatal(err)
	}
	for name, arch := range map[string]string{"qcow-imager-amd64": "amd64", "qcow-imager-arm64": "arm64"} {
		component, ok := base.Components[name]
		if !ok {
			t.Fatalf("catalog lacks component %q", name)
		}
		if component.FromSource || component.Prebuilt == nil || component.Prebuilt.URL == "" || component.Prebuilt.Evidence == nil || !component.Prebuilt.Evidence.None {
			t.Fatalf("component %q is not an acquired component without claimed evidence: %+v", name, component)
		}
		if len(component.Prebuilt.Digests) != 1 || !canonical.IsDigest(component.Prebuilt.Digests[arch]) {
			t.Fatalf("component %q must pin exactly its own architecture %q: %v", name, arch, component.Prebuilt.Digests)
		}
		if !slices.Equal(component.Platforms, []string{"linux/" + arch}) {
			t.Fatalf("component %q platforms = %v", name, component.Platforms)
		}
	}
	authored, err := definition.LoadDefinition(t.Context(), filepath.Join(root, "definitions", "nvke", "disks-boot.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	selection := definition.BootSelection{SchemaVersion: definition.BootSelectionSchemaVersion,
		Disks: []definition.BootDisk{
			{Output: "nvke-node-image-amd64", Platform: "linux/amd64"},
			{Output: "nvke-node-image-arm64", Platform: "linux/arm64"}},
		Imagers: []definition.BootImager{
			{Output: "qcow-imager-amd64", Member: "qcow-imager-amd64", Platform: "linux/amd64", Profile: interimProfile},
			{Output: "qcow-imager-arm64", Member: "qcow-imager-arm64", Platform: "linux/arm64", Profile: interimProfile}}}
	if err := selection.ValidateOutputs(authored.Outputs); err != nil {
		t.Fatalf("selection does not join the Definition: %v", err)
	}
	swapped := selection
	swapped.Imagers = slices.Clone(selection.Imagers)
	swapped.Imagers[0].Member = "qcow-imager-arm64"
	if err := swapped.ValidateOutputs(authored.Outputs); err == nil {
		t.Fatal("an imager output must not select a sibling architecture's member")
	}
}
