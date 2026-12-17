// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkedemo

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// Compile the maintained selections through the owning boundary: a modern CLI
// paired with legacy disk packages or a different controller cannot bootstrap.
func TestNativeNVIDIADefinitionsAlignRenamedSourceContracts(t *testing.T) {
	testutil.RequireExtended(t)
	repo, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	// Compare compiled source identities with the owning locks and frozen overrides. Pin updates
	// remain data changes without another revision list in Go.
	locks := make(map[string]map[string]catalog.Pin)
	for _, dir := range []string{"node-images", "nvke", "ovn/nvidia"} {
		lock, err := catalog.LoadLockContext(t.Context(), filepath.Join(repo, "inputs/catalogs", dir))
		if err != nil {
			t.Fatal(err)
		}
		locks[dir] = lock.Pins
	}
	osPins, sitePins := locks["node-images"], locks["nvke"]
	frozen, err := catalog.LoadOverlayContext(t.Context(), filepath.Join(repo, "inputs/catalogs/node-images/variants/native-local-kvm.json"))
	if err != nil {
		t.Fatal(err)
	}
	frozenPin := func(name string) catalog.Pin {
		t.Helper()
		component := frozen.Components[name].Component
		if component == nil {
			t.Fatalf("local demo must declare its frozen %s override", name)
		}
		return catalog.Pin{Commit: component.Commit, TreeHash: component.TreeHash, SourceDateEpoch: component.SourceDate}
	}
	profilePins, ovnPins := locks["nvke"], locks["ovn/nvidia"]
	for _, conformance := range []bool{false, true} {
		name := "demo"
		if conformance {
			name = "conformance"
		}
		t.Run(name, func(t *testing.T) {
			dpath, epath, err := LocalArtifactInputsFor("ovn", conformance, "linux")
			if err != nil {
				t.Fatal(err)
			}
			plan, _, err := factory.CaptureCompileFiles(t.Context(), repo, dpath, epath, "test")
			if err != nil {
				t.Fatal(err)
			}
			definition, err := authored.LoadDefinition(t.Context(), filepath.Join(repo, dpath))
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.LifecycleOutputs) != len(definition.Outputs) {
				t.Fatalf("outputs=%d, want%d", len(plan.LifecycleOutputs), len(definition.Outputs))
			}
			rows := []struct {
				output, component string
				pin               catalog.Pin
			}{
				{"nvke-node-image-arm64", "nvke-agent", frozenPin("nvke-agent")},
				{"nvke-node-image-arm64", "nvke-kubeadm-distro", osPins["nvke-kubeadm-distro-source"]},
				{"nvke-node-image-arm64", "nvke-cni-calico", osPins["nvke-cni-calico-source"]},
				{"nvke-node-image-arm64", "nvke-node-image", frozenPin("nvke-node-image")},
				{"nvke-node-image-arm64", "nvke-image-inputs", frozenPin("nvke-image-inputs")},
				{"nvke-node-image-arm64", "nvke-spire-agent", osPins["nvke-spire-agent-source"]},
				{"nvke-node-image-arm64", "nvke-cni-ovn", ovnPins["ovn-kubernetes"]},
				{"nvke-node-image-arm64", "ovn-kube-ubuntu", ovnPins["ovn-kubernetes"]},
				{"nvke-node-image-arm64", "ovn-kubernetes-chart", ovnPins["ovn-kubernetes"]},
				{"controller-chart", "nvke-controller-chart-native-site", sitePins["nvke-controller-helm-native-site"]},
				{"controller-profiles", "nvke-local-profiles", profilePins["nvke-profiles"]},
				{"nvke-controller", "nvke-controller-native-site", sitePins["nvke-controller"]},
				{"nvkectl", "nvkectl-native-site", sitePins["nvke-cli-local-site"]},
				{"cluster-api-provider-provisioned-arm64", "cluster-api-provider-provisioned-native-site", sitePins["nvke-controller"]},
				{"ovn-image-arm64", "ovn-kube-ubuntu", ovnPins["ovn-kubernetes"]},
				{"ovn-chart-arm64", "ovn-kubernetes-chart", ovnPins["ovn-kubernetes"]},
			}
			for _, row := range rows {
				matches := 0
				for _, build := range plan.Builds {
					if build.Name != row.output {
						continue
					}
					for _, c := range build.ResolvedComponents {
						if c.Name != row.component {
							continue
						}
						matches++
						if c.Commit != row.pin.Commit || c.TreeHash != row.pin.TreeHash || c.SourceDate != row.pin.SourceDateEpoch {
							t.Fatalf("%s/%s source identity differs from its selected lock or frozen override", row.output, row.component)
						}
						if (c.Name == "nvke-node-image" || c.Name == "nvke-local-profiles") && changesUpstreamSource(c.Name, c.Patches) {
							t.Fatalf("%s must consume unchanged upstream source", c.Name)
						}
						if c.Name == "nvke-node-image" {
							if c.Packer == nil || c.Packer.BuildName != "nvke-node-non-fde.qemu.nvke-non-fde" || c.ArtifactPath != "non-fde/nvke-node.qcow2" {
								t.Fatal("disk producer does not match renamed Packer source")
							}
						}
					}
				}
				if matches != 1 {
					t.Fatalf("%s/%s matched %d times", row.output, row.component, matches)
				}
			}
		})
	}
}

// Read only authored selections and lock records. Full compilation also
// authenticates source-derived chart pins and belongs to the extended suite.
func TestNativeNVIDIASelectionsAndPinsOffline(t *testing.T) {
	repo, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	osLock, err := catalog.LoadLockContext(t.Context(), filepath.Join(repo, "inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	integration := osLock.Pins["nvke-os"]
	release := osLock.Pins["nvke-cni-calico-source"]
	for _, tc := range []struct {
		dir     string
		sources []string
		want    catalog.Pin
	}{
		// Remove this exact source-name exception; tracked in
		// https://github.com/dsx-ai-factory/nvkr/issues/839.
		{"node-images", []string{"nvke-os", "nvke-spire-agent-source"}, integration},
		{"node-images", []string{"nvke-cni-calico-source", "nvke-kubeadm-distro-source"}, release},
		// NKTP has its own repository. TestNVKEReleasePinsStayAligned checks its tag against its constraint.
		{"nvke", []string{"nvke-cli-local-site", "nvke-controller", "nvke-controller-helm-native-site", "nvke-deploy"}, release},
		{"nvke", []string{"nvke-profiles"}, release},
		{"tools", []string{"nvke-cli", "nvke-deploy", "nvke-nicosim"}, release},
		{"runtime-dependencies", []string{"nvke-deployment-selection"}, release},
	} {
		lock, err := catalog.LoadLockContext(t.Context(), filepath.Join(repo, "inputs/catalogs", tc.dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, source := range tc.sources {
			if pin, ok := lock.Pins[source]; !ok || pin.Commit == "" || pin.TreeHash == "" || pin.SourceDateEpoch <= 0 {
				t.Fatalf("%s/%s lost selected NVKE source", tc.dir, source)
			} else if pin.Tag != tc.want.Tag || pin.Commit != tc.want.Commit || pin.TreeHash != tc.want.TreeHash || pin.SourceDateEpoch != tc.want.SourceDateEpoch {
				t.Fatalf("%s/%s differs from its selected NVKE source cohort", tc.dir, source)
			}
		}
	}
	for _, conformance := range []bool{false, true} {
		path, _, err := LocalArtifactInputsFor("ovn", conformance, "linux")
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(repo, path)
		doc, err := authored.LoadDefinition(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		expected := map[string]string{"nvke-node-image-arm64": "inputs/catalogs/node-images", "nvke-controller": "inputs/catalogs/nvke", "nvkectl": "inputs/catalogs/nvke", "controller-chart": "inputs/catalogs/nvke", "controller-profiles": "inputs/catalogs/nvke"}
		hostPlatforms := map[string]string{}
		if conformance {
			expected["conformance-image-arm64"] = "inputs/catalogs/kubernetes-conformance"
			for _, host := range []struct{ suffix, platform string }{{"arm64", "linux/arm64"}, {"darwin-arm64", "darwin/arm64"}} {
				expected["hydrophone-"+host.suffix] = "inputs/catalogs/kubernetes-conformance"
				expected["kubectl-"+host.suffix] = "inputs/catalogs/kubernetes-conformance"
				hostPlatforms["hydrophone-"+host.suffix] = host.platform
				hostPlatforms["kubectl-"+host.suffix] = host.platform
			}
		}
		for _, output := range doc.Outputs {
			dir, selected := expected[output.Name]
			if !selected {
				continue
			}
			if output.Catalog == nil || filepath.Clean(filepath.Join(filepath.Dir(file), output.Catalog.Base)) != filepath.Join(repo, dir) {
				t.Fatalf("%s lost its native catalog selection", output.Name)
			}
			if platform, host := hostPlatforms[output.Name]; host && output.Platform != platform {
				t.Fatalf("%s platform=%s, want %s", output.Name, output.Platform, platform)
			}
			delete(expected, output.Name)
		}
		if len(expected) != 0 {
			t.Fatalf("missing native outputs: %v", expected)
		}
	}
}

// Loading the selected native catalogs and overlay requires no derived private
// source. Keep accelerator, material and unchanged-source checks in default CI.
func TestNativeNVIDIAProducerRequirementsOffline(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "inputs", "catalogs")
	base, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(root, "node-images")))
	if err != nil {
		t.Fatal(err)
	}
	var overlays []catalog.Overlay
	for _, name := range []string{"native-nvidia.json", "native-local-kvm.json"} {
		overlay, err := catalog.LoadOverlayContext(t.Context(), filepath.Join(root, "node-images/variants", name))
		if err != nil {
			t.Fatal(err)
		}
		overlays = append(overlays, overlay)
	}
	stack, err := catalog.ApplyStack(base, overlays...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(stack.Catalog.Components["ovn-kube-ubuntu"].BuildCommand, "\n"), "build-arg:BUILDER_IMAGE=") {
		t.Fatal("native fork compiler must not carry an unused builder override")
	}
	disk := stack.Catalog.Components["nvke-node-image"]
	if disk.BuilderType != catalog.BuilderVMImage || disk.Packer == nil || disk.BuildRequirements == nil {
		t.Fatal("native disk lost its VM/Packer execution contract")
	}
	if !reflect.DeepEqual(disk.BuildRequirements.Capabilities, []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: execution.CapabilityRequired}}) ||
		!reflect.DeepEqual(disk.BuildRequirements.AllowedHostPlatforms, []execution.HostPlatform{execution.HostPlatformLinuxARM64}) {
		t.Fatal("native Linux disk no longer requires ARM64 KVM")
	}
	if disk.Packer.BuildName != "nvke-node-non-fde.qemu.nvke-non-fde" || disk.Packer.Variables["cpu_model"] != "host" || disk.Packer.Variables["ssh_timeout"] != "60m" || disk.ArtifactPath != "non-fde/nvke-node.qcow2" {
		t.Fatal("native disk lost its selected Packer build, native CPU or artifact path")
	}
	if disk.Packer.Variables["ubuntu_series"] != "26.04" {
		t.Fatal("native disk must select Ubuntu 26.04 to match its installer ISO")
	}
	if !reflect.DeepEqual(disk.Materials, map[string]string{"image-inputs": "nvke-image-inputs", "installer-iso": "nvke-patched-installer-iso"}) {
		t.Fatal("native disk material selection changed")
	}
	profiles, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(root, "nvke")))
	if err != nil {
		t.Fatal(err)
	}
	for name, component := range map[string]catalog.Component{"nvke-node-image": disk, "nvke-local-profiles": profiles.Components["nvke-local-profiles"]} {
		if changesUpstreamSource(name, component.Patches) {
			t.Fatal("native source producer must not apply source patches")
		}
	}
}

// The disk carries exactly its Packer version-pin patch; every other producer carries no patch.
func changesUpstreamSource(component string, patches []catalog.Patch) bool {
	if component != "nvke-node-image" {
		return len(patches) != 0
	}
	return len(patches) != 1 || patches[0].SHA256 != "sha256:63343836aa3e1057769c19c1aaa1e63ef3b520174cdcf4b5a6bb5ce614c9c227"
}
