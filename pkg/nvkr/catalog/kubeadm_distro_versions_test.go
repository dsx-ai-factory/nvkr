// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"regexp"
	"strings"
	"testing"
)

// The production and diagnostic kubeadm-distro producers must build the same
// Kubernetes versions and pass that same set to build-deb.sh as its peers.
// Order is part of the contract: both commands build and list peers in the
// same order, so the lists are compared as declared, not sorted.
func TestKubeadmDistroProducersShareOneVersionSet(t *testing.T) {
	bound, err := BindContext(t.Context(), Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	registry, err := readRegistry(bound)
	if err != nil {
		t.Fatal(err)
	}
	declaration := regexp.MustCompile(`(?m)^versions=\(([^)]*)\)$`)
	var want string
	for _, name := range []string{"nvke-kubeadm-distro", "nvke-kubeadm-distro-diagnostic"} {
		component, ok := registry.Components[name]
		if !ok || len(component.BuildCommand) == 0 {
			t.Fatalf("%s has no build command", name)
		}
		script := component.BuildCommand[len(component.BuildCommand)-1]
		matches := declaration.FindAllStringSubmatch(script, -1)
		if len(matches) != 1 || len(strings.Fields(matches[0][1])) == 0 {
			t.Fatalf("%s must declare one non-empty versions list, got %q", name, matches)
		}
		for _, use := range []string{`for version in "${versions[@]}"; do`, `PEER_VERSIONS="${versions[*]}"`, `"$version" "/src/os-image/packages/kubeadm-distro/dist/$version"`} {
			if strings.Count(script, use) == 0 {
				t.Fatalf("%s does not derive %q from its versions list", name, use)
			}
		}
		if got := strings.Join(strings.Fields(matches[0][1]), " "); want == "" {
			want = got
		} else if got != want {
			t.Fatalf("%s builds %q, production builds %q", name, got, want)
		}
	}
}
