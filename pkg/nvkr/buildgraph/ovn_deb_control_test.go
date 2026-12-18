// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

// Execute the real loaded/compiled producer, with the existing fixture modeling
// dpkg-deb and timestamps. This is a packaging contract, not native image proof.
func TestOVNDebRepositoryFields(t *testing.T) {
	for _, tc := range []struct {
		name, base, stream string
		overlays           []string
	}{
		{name: "node-images", base: "catalogs/node-images", stream: "2.4.2"},
		{name: "nvidia", base: "catalogs/ovn/nvidia", stream: "2.4.2"},
		{name: "upstream", base: "catalogs/ovn/upstream", stream: "1.4.0"},
		{name: "native-copy", base: "catalogs/node-images", stream: "2.4.2", overlays: []string{"catalogs/node-images/variants/native-nvidia.json"}},
		{name: "nvidia-copy", base: "catalogs/node-images", stream: "2.4.2", overlays: []string{"catalogs/node-images/variants/nvidia-tcg.json"}},
		{name: "upstream-copy", base: "catalogs/node-images", stream: "1.4.0", overlays: []string{"catalogs/node-images/variants/nvidia-tcg.json", "catalogs/node-images/variants/upstream-tcg.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/"+tc.base))
			if err != nil {
				t.Fatal(err)
			}
			var overlays []catalog.Overlay
			for _, name := range tc.overlays {
				overlay, err := catalog.LoadOverlayContext(t.Context(), "../../../inputs/"+name)
				if err != nil {
					t.Fatal(err)
				}
				overlays = append(overlays, overlay)
			}
			stack, err := catalog.ApplyStack(base, overlays...)
			if err != nil {
				t.Fatal(err)
			}
			base = stack.Catalog
			for _, arch := range []string{"amd64", "arm64"} {
				for _, mutation := range []struct{ field, kind string }{
					{},
					{"Section", "charts"},
					{"Section", "images"},
					{"Priority", "charts"},
					{"Priority", "images"},
				} {
					// Copies use the same producer logic; exercise mutations once per authored
					// template while retaining both architectures for every valid copy.
					if mutation.field != "" && (arch != "amd64" || len(tc.overlays) != 0) {
						continue
					}
					name := arch + "/valid"
					if mutation.field != "" {
						name = arch + "/missing-" + mutation.field + "-" + mutation.kind
					}
					t.Run(name, func(t *testing.T) {
						candidate := *base
						candidate.Components = maps.Clone(base.Components)
						component := candidate.Components["nvke-cni-ovn"]
						component.BuildCommand = slices.Clone(component.BuildCommand)
						if mutation.field != "" {
							// Delete the whole field line; a blank line ends the control stanza.
							// The last loop builds packages; the earlier loop writes control files.
							command := component.BuildCommand[2]
							index := strings.LastIndex(command, "for kind in charts images; do")
							if index < 0 {
								t.Fatal("missing package build loop")
							}
							path := "$out/" + mutation.kind + "/DEBIAN/control"
							deletion := "sed '/^" + mutation.field + ": /d' \"" + path + "\" >\"" + path + ".tmp\"\n" +
								"mv \"" + path + ".tmp\" \"" + path + "\"\n"
							component.BuildCommand[2] = command[:index] + deletion + command[index:]
						}
						candidate.Components["nvke-cni-ovn"] = component
						root, err := runOVNPackageFixture(t, &candidate, arch, tc.stream)
						if mutation.field != "" {
							var exit *exec.ExitError
							if !errors.As(err, &exit) || exit.ExitCode() != 1 {
								t.Fatalf("expected field check exit 1, got %v", err)
							}
							args, readErr := os.ReadFile(filepath.Join(root, "deb-args"))
							if readErr != nil {
								t.Fatal(readErr)
							}
							lines := strings.Split(strings.TrimSpace(string(args)), "\n")
							if len(lines) < 3 || lines[len(lines)-3] != "--field" || !strings.Contains(filepath.Base(lines[len(lines)-2]), "-"+mutation.kind+"-") || lines[len(lines)-1] != mutation.field {
								t.Fatalf("expected final check of %s %s, got %q", mutation.kind, mutation.field, args)
							}
							if _, statErr := os.Stat(filepath.Join(root, "nvkr-output/nvke-cni-ovn.tar")); !os.IsNotExist(statErr) {
								t.Fatalf("rejected package produced final archive: %v", statErr)
							}
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						for _, kind := range []string{"charts", "images"} {
							control, err := os.ReadFile(filepath.Join(root, "nvkr-output", kind, "DEBIAN/control"))
							if err != nil {
								t.Fatal(err)
							}
							for _, field := range []string{"Section: admin\n", "Priority: optional\n"} {
								if !strings.Contains(string(control), field) {
									t.Errorf("%s control missing %q", kind, field)
								}
							}
						}
					})
				}
			}
		})
	}
}
