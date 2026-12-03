// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"go.yaml.in/yaml/v3"
)

// These maintained-catalog checks preserve exact pinned upstream filenames.
// They are not framework requirements for customer catalogs or component names.
func TestNVKEControllerPinnedChartFilename(t *testing.T) {
	for _, tc := range []struct{ catalog, source, component string }{
		{"../../../inputs/catalogs/nvke", "nvke-helm", "nvke-controller-chart"},
		{"../../../inputs/catalogs/nvke", "nvke-controller-helm", "nvke-controller-chart-local-site"},
	} {
		t.Run(tc.catalog, func(t *testing.T) {
			cat, err := catalog.LoadContext(t.Context(), catalog.Dir(tc.catalog))
			if err != nil {
				t.Fatal(err)
			}
			pin, err := cat.SourcePin(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(tc.catalog, "registry.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			var declarations struct {
				Components map[string]struct {
					Source string `yaml:"source"`
				} `yaml:"components"`
			}
			if err := yaml.Unmarshal(raw, &declarations); err != nil {
				t.Fatal(err)
			}
			declaration, declared := declarations.Components[tc.component]
			component, ok := cat.Components[tc.component]
			version := catalog.NormalizeVersion(pin.Tag)
			artifact := "charts/nvke-controller-" + version + ".tgz"
			if !declared || declaration.Source != tc.source || !ok || component.ArtifactPath != artifact {
				t.Fatalf("controller chart must use source %q and pinned upstream artifact %q, got %+v", tc.source, artifact, component)
			}
			if component.Tag != pin.Tag || component.Commit != pin.Commit || component.TreeHash != pin.TreeHash || component.SourceDate != pin.SourceDateEpoch {
				t.Fatal("resolved chart does not retain the selected source pin")
			}
			command := strings.Join(component.BuildCommand, " ")
			for _, required := range []string{"controller/deploy/charts/controller", "--version=" + version, "--app-version=" + catalog.StripTagPrefix(pin.Tag), "--destination=charts/"} {
				if !slices.Contains(strings.Fields(command), required) {
					t.Fatalf("controller chart packaging must retain %q, got %q", required, command)
				}
			}
		})
	}
}

func TestMaintainedNVKENativeCaptureGraph(t *testing.T) {
	const inputRoot = "../../../inputs/definitions/nvke"
	authored, err := definition.LoadDefinition(t.Context(), filepath.Join(inputRoot, "definition.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]struct{ platform, root, variant, encryption string }{
		"nvke-node-fde-amd64":   {"linux/amd64", "nvke-node-fde-amd64", "fde", "luks2"},
		"nvke-node-fde-arm64":   {"linux/arm64", "nvke-node-fde-arm64", "fde", "luks2"},
		"nvke-node-image-amd64": {"linux/amd64", "nvke-node-image-amd64", "non-fde", "none"},
		"nvke-node-image-arm64": {"linux/arm64", "nvke-node-image", "non-fde", "none"},
	}
	seen := make(map[string]bool)
	for _, output := range authored.Outputs {
		if output.Format != definition.OutputDiskImage {
			continue
		}
		want, ok := expected[output.Name]
		if !ok || output.Platform != want.platform {
			t.Fatalf("unexpected native disk output %s/%s", output.Name, output.Platform)
		}
		if seen[output.Name] {
			t.Fatalf("duplicate native disk output %s", output.Name)
		}
		seen[output.Name] = true
		t.Run(output.Name, func(t *testing.T) {
			index := slices.IndexFunc(authored.Catalogs, func(spec definition.Catalog) bool { return spec.Base == "../../catalogs/node-images" })
			if index < 0 || output.Catalog != nil {
				t.Fatal("disk catalog must be declared once in the shared list")
			}
			cat, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(inputRoot, authored.Catalogs[index].Base)))
			if err != nil {
				t.Fatal(err)
			}
			selectedSource, err := cat.SourcePin("nvke-os")
			if err != nil {
				t.Fatal(err)
			}
			// Only [nvke-os, nvke-spire-agent-source] may use the IMDS revision.
			// Remove this exception once an NVKE rc includes
			// https://github.com/dsx-ai-factory/nvke/pull/2419.
			exceptions := []string{"nvke-os", "nvke-spire-agent-source"}
			releaseSource, err := cat.SourcePin("nvke-cni-calico-source")
			if err != nil {
				t.Fatal(err)
			}
			for _, selection := range []struct {
				component, source string
			}{
				{"nvke-agent", "nvke-os"},
				{"nvke-cni-calico", "nvke-cni-calico-source"},
				{"nvke-kubeadm-distro", "nvke-kubeadm-distro-source"},
				{"nvke-spire-agent", "nvke-spire-agent-source"},
			} {
				pin, err := cat.SourcePin(selection.source)
				if err != nil {
					t.Fatal(err)
				}
				wantSource := releaseSource
				if slices.Contains(exceptions, selection.source) {
					wantSource = selectedSource
				}
				if pin.Tag != wantSource.Tag || pin.Commit != wantSource.Commit || pin.TreeHash != wantSource.TreeHash || pin.SourceDateEpoch != wantSource.SourceDateEpoch {
					t.Fatalf("%s must share its selected source identity, got %+v, want %+v", selection.source, pin, wantSource)
				}
				component, ok := cat.Components[selection.component]
				if !ok || component.Tag != pin.Tag || component.Commit != pin.Commit || component.TreeHash != pin.TreeHash || component.SourceDate != pin.SourceDateEpoch {
					t.Fatalf("%s does not retain its validated source tag/commit/tree/epoch", selection.component)
				}
			}
			spire := cat.Components["nvke-spire-agent"]
			if len(spire.Materials) != 1 || spire.Materials["imds-agent"] != "dsx-imds-node-attestor-agent" ||
				!strings.Contains(strings.Join(spire.VendorCommand, "\n"), "make -C os-image/packages/spire-agent bundle nfpm") ||
				!strings.Contains(strings.Join(spire.BuildCommand, "\n"), "/src/nvkr-output/work/os-image/packages/spire-agent/packaging/build-deb.sh") {
				t.Fatal("SPIRE producer must retain source-owned acquisition and offline packaging with its native IMDS material")
			}
			if _, exists := cat.Components["dsx-imds-node-attestor-agent"]; !exists || !slices.Contains(output.Components, "dsx-imds-node-attestor-agent") {
				t.Fatal("SPIRE selection omits its IMDS producer")
			}
			agent := cat.Components["nvke-agent"]
			if agent.VersionStamp["BUILD_VERSION"] != catalog.StripTagPrefix(selectedSource.Tag) || !strings.Contains(strings.Join(agent.BuildCommand, "\n"), `VERSION="${BUILD_VERSION:?}"`) {
				t.Fatal("agent version must derive from the selected source tag")
			}
			selected, err := Resolve(cat, Selection{Components: output.Components, Platform: output.Platform, OutputFormat: output.Format})
			if err != nil {
				t.Fatal(err)
			}
			root, err := DiskRootName(selected.Components)
			if err != nil || root != want.root {
				t.Fatalf("selected disk root = %q, want %q: %v", root, want.root, err)
			}
			graph, err := CompileWithRuntimeTools(selected, map[string]execution.HostPlatform{root: execution.HostPlatform(output.Platform)}, fixtureRuntimeTools(selected))
			if err != nil {
				t.Fatal(err)
			}
			found := false
			compositionFound := false
			spireFound := false
			for _, node := range graph.Nodes {
				if node.Kind == ir.KindBuild && node.Component == "nvke-spire-agent" {
					spireFound = true
					if node.SourceCommit != spire.Commit || node.Network != ir.NetworkNone || len(node.Materials) != 1 {
						t.Fatal("SPIRE packaging must use its selected source and acquired closure offline")
					}
					binding := node.Materials[0]
					if binding.Binding != "imds-agent" || binding.Component != "dsx-imds-node-attestor-agent" || !slices.Contains(node.Needs, binding.Producer) {
						t.Fatal("SPIRE packaging lost its explicit IMDS producer dependency")
					}
				}
				if node.Kind == ir.KindBuild && node.Component == "nvke-image-inputs" {
					compositionFound = true
					arch := strings.TrimPrefix(output.Platform, "linux/")
					if node.SourceCommit != selectedSource.Commit || !strings.Contains(strings.Join(node.Command, "\n"), "--architecture "+arch) {
						t.Fatal("image composition must use the selected source's required native architecture argument")
					}
					spireMaterial := false
					for _, binding := range node.Materials {
						if binding.Component == "nvke-spire-agent" && slices.Contains(node.Needs, binding.Producer) {
							spireMaterial = true
						}
					}
					if !spireMaterial {
						t.Fatal("image composition must consume the selected SPIRE package")
					}
				}
				if node.Kind != ir.KindBuild || node.Component != root {
					continue
				}
				found = true
				if node.Platform != output.Platform || node.ToolchainPlatform != output.Platform || node.SourceCommit != selectedSource.Commit {
					t.Fatalf("native source/toolchain binding changed: %+v", node)
				}
				if node.Packer == nil || node.Packer.AcquisitionArchive != want.variant+"/apt-acquisitions.tar" {
					t.Fatal("capture carrier did not reach compiled graph")
				}
				if len(node.Patches) != 2 || node.Patches[0].SHA256 != "sha256:63343836aa3e1057769c19c1aaa1e63ef3b520174cdcf4b5a6bb5ce614c9c227" ||
					node.Patches[1].SHA256 != "sha256:51b93bfbd9dea1927d1340442681efd9436a6ba937719101b7e868cfc12bb2fc" ||
					node.Packer.GuestSBOMFile != want.variant+"/guest.cdx.json" || node.Packer.GuestScannerBinding != "guest-syft" {
					t.Fatal("capture producer lost its version and guest-inventory patches or report binding")
				}
				if node.ArtifactPath != want.variant+"/nvke-node.qcow2" || node.Disk == nil || node.Disk.Encryption != want.encryption ||
					node.Packer.BuildName != "nvke-node-"+want.variant+".qemu.nvke-"+want.variant {
					t.Fatal("selected disk variant did not reach the source target and output paths")
				}
				capture := false
				for _, variable := range node.Packer.Variables {
					if variable.Name == "capture_apt_acquisitions" && variable.Value == "true" {
						capture = true
					}
				}
				if !capture {
					t.Fatal("source capture opt-in did not reach Packer")
				}
				if node.Packer.MaterialManifest == nil || node.Packer.MaterialManifest.SchemaVersion != "nvke.nvidia.com/os-image-materials/v1" {
					t.Fatal("source material projection is absent")
				}
				kinds := node.Packer.MaterialManifest.Kinds
				if len(kinds) != 3 || kinds["guest-syft"] != "executable" || kinds["image-inputs"] != "archive" || kinds["installer-iso"] != "disk-image" {
					t.Fatalf("source material kinds changed: %+v", kinds)
				}
				if len(node.Materials) != 3 {
					t.Fatalf("disk material bindings changed: %+v", node.Materials)
				}
				for _, binding := range node.Materials {
					if _, ok := kinds[binding.Binding]; !ok {
						t.Fatalf("unprojected disk material %+v", binding)
					}
					matched := false
					for _, producer := range graph.Nodes {
						if producer.ID == binding.Producer {
							matched = true
							if producer.Component != binding.Component || producer.Platform != output.Platform {
								t.Fatalf("material is not bound to its native producer: %+v / %+v", binding, producer)
							}
						}
					}
					if !matched {
						t.Fatalf("material producer is absent: %+v", binding)
					}
				}
			}
			if !found {
				t.Fatal("disk producer missing from graph")
			}
			if !compositionFound {
				t.Fatal("image-input composition producer missing from graph")
			}
			if !spireFound {
				t.Fatal("disk graph must retain the selected SPIRE packaging producer")
			}
		})
	}
	if len(seen) != len(expected) {
		t.Fatal("both FDE and non-FDE capture graphs are required on each native architecture")
	}
}
