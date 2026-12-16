// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"reflect"
	"strings"
	"testing"
)

// The dedicated NVIDIA Workload Identity catalog owns one source-built host-package
// producer for the public DSX IMDS NodeAttestor agent. These checks protect
// the authored declarations and the resolved pin identities; they do not execute a
// producer or establish hosted acceptance.
func TestWLIIMDSAgentCatalogIdentity(t *testing.T) {
	dir := Dir("../../../inputs/catalogs/nvidia-workload-identity")
	cat, err := LoadContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLockContext(t.Context(), "../../../inputs/catalogs/nvidia-workload-identity")
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Components) != 1 {
		t.Fatalf("catalog declares %d components, want exactly the agent producer", len(cat.Components))
	}
	component, ok := cat.Components["dsx-imds-node-attestor-agent"]
	if !ok {
		t.Fatal("catalog does not declare the dsx-imds-node-attestor-agent producer")
	}
	if !component.FromSource || component.Prebuilt != nil || component.ExclusionReason != "" {
		t.Fatal("agent producer is not a plain from-source selection")
	}
	if component.BuilderType != "oci-hermetic" || component.OutputType != "host-package" || component.CGO {
		t.Fatalf("unexpected producer route: %+v", component)
	}
	if want := []string{"linux/amd64", "linux/arm64"}; !reflect.DeepEqual(component.Platforms, want) {
		t.Fatalf("platforms = %v, want %v", component.Platforms, want)
	}
	if component.Helm != nil || component.Disk != nil || component.Packer != nil || len(component.Materials) != 0 || component.Tool != "" {
		t.Fatal("agent producer declares an image, chart, disk or tool route outside the executable scope")
	}
	if component.ArtifactPath != "nvkr-output/dsx-imds-node-attestor-agent" || component.WriteDir != "nvkr-output" {
		t.Fatalf("unexpected artifact placement %q in %q", component.ArtifactPath, component.WriteDir)
	}
	build := strings.Join(component.BuildCommand, "\n")
	for _, required := range []string{
		"./cmd/dsx-imds-node-attestor-agent", "CGO_ENABLED=0", "-mod=vendor", "-trimpath",
		"-buildvcs=false", "GOPROXY=off", `test "$(go env GOARCH)" = "{{.Arch}}"`,
	} {
		if !strings.Contains(build, required) {
			t.Fatalf("build command omits %q", required)
		}
	}
	vendor := strings.Join(component.VendorCommand, "\n")
	for _, required := range []string{"go mod download", "go mod verify", "go mod vendor", `test "$before" = "$after"`} {
		if !strings.Contains(vendor, required) {
			t.Fatalf("vendor command omits %q", required)
		}
	}

	pin, ok := lock.Pins["nvidia-workload-identity"]
	if !ok {
		t.Fatal("lock does not pin the workload-identity source")
	}
	got := Pin{Tag: component.Tag, Commit: component.Commit, TreeHash: component.TreeHash, SourceDateEpoch: component.SourceDate}
	if !exactPinSetVersion(pin.Tag) || !reflect.DeepEqual(got, pin) {
		t.Fatalf("agent source pin = %+v, want locked release %+v", got, pin)
	}
	if len(cat.Sources) != 6 {
		t.Fatalf("catalog declares %d sources, want the agent source plus five admitted actions", len(cat.Sources))
	}
	source := cat.Sources["nvidia-workload-identity"]
	if source.Repo != "https://github.com/dsx-ai-factory/nvidia-workload-identity" || source.ToolchainBaseImage != "" || source.Kind != "" {
		t.Fatalf("unexpected source declaration: %+v", source)
	}
	// The compiler image is authored in the registry, not the source lock.
	maintained, err := ReadSourcesContext(t.Context(), Dir("../../../inputs/catalogs/nvke"))
	if err != nil {
		t.Fatal(err)
	}
	image := maintained["nvke-profiles"].ToolchainImage
	wantImages := map[string]string{"amd64": image, "arm64": image}
	if !strings.HasPrefix(image, "docker.io/library/golang:"+repositoryGoVersion(t)+"@sha256:") || !reflect.DeepEqual(component.ToolchainImages, wantImages) {
		t.Fatalf("agent toolchain images = %v, want maintained Go images %v", component.ToolchainImages, wantImages)
	}

	// The generated workflow actions must stay on the maintained shared cohort: the
	// dedicated lock resolves the same exact pins the maintained NVKE catalog records.
	cohort, err := LoadLockContext(t.Context(), "../../../inputs/catalogs/nvke")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"checkout", "download-artifact", "google-auth", "setup-go", "upload-artifact"} {
		selected, selectedOK := lock.Pins[name]
		maintained, maintainedOK := cohort.Pins[name]
		if !selectedOK || !maintainedOK {
			t.Fatalf("action pin %q is missing: selected=%t maintained=%t", name, selectedOK, maintainedOK)
		}
		if !reflect.DeepEqual(selected, maintained) {
			t.Fatalf("action pin %q drifted from the maintained cohort: %+v != %+v", name, lock.Pins[name], cohort.Pins[name])
		}
	}
}
