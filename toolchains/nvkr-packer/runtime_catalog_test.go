// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packer_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// Capture actual shell arguments without starting BuildKit. This guards the
// separately authored runtime catalog against drifting from acquisition locks.
func TestRuntimeCatalogMatchesAcquisitionLocks(t *testing.T) {
	type toolPin struct {
		Version            string
		Archives, Binaries map[string]string
	}
	var lock struct {
		BaseImage, DownloadImage, UbuntuSnapshot        string
		Packer, QEMUPlugin, Go, Crane, NFPM, Helm, ORAS toolPin
	}
	read := func(path string, target any) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, target); err != nil {
			t.Fatal(err)
		}
	}
	read("toolchain.lock.json", &lock)
	var nightly struct{ Packer, QEMUPlugin toolPin }
	read("nightly-packer.lock.json", &nightly)
	var catalog struct {
		Components map[string]struct{ BuildCommand []string }
	}
	raw, err := os.ReadFile("../../inputs/catalogs/tools/packer-runtime/registry.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		component, arch string
		nightly         bool
	}{
		{"nvkr-packer-runtime", "amd64", false},
		{"nvkr-packer-runtime", "arm64", false},
		{"nvkr-packer-runtime-nightly", "amd64", true},
	} {
		t.Run(tc.component+"/"+tc.arch, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "buildctl-daemonless.sh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			command := catalog.Components[tc.component].BuildCommand
			if len(command) != 3 || command[0] != "sh" || command[1] != "-ec" {
				t.Fatal("runtime lost its bounded shell recipe")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-ec", strings.ReplaceAll(command[2], "{{.Arch}}", tc.arch))
			cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("runtime argument projection: %v: %s", err, output)
			}
			actual := map[string]string{}
			for _, argument := range strings.Split(string(output), "\n") {
				if value, ok := strings.CutPrefix(argument, "build-arg:"); ok {
					key, value, ok := strings.Cut(value, "=")
					if !ok || actual[key] != "" {
						t.Fatalf("invalid or duplicate argument %q", argument)
					}
					actual[key] = value
				}
			}
			expected := map[string]string{"BASE_IMAGE": lock.BaseImage, "DOWNLOAD_IMAGE": lock.DownloadImage, "UBUNTU_SNAPSHOT": lock.UbuntuSnapshot}
			pins := map[string]toolPin{"PACKER": lock.Packer, "QEMU_PLUGIN": lock.QEMUPlugin, "GO": lock.Go, "CRANE": lock.Crane, "NFPM": lock.NFPM, "HELM": lock.Helm, "ORAS": lock.ORAS}
			if tc.nightly {
				pins["PACKER"], pins["QEMU_PLUGIN"] = nightly.Packer, nightly.QEMUPlugin
			}
			for prefix, pin := range pins {
				expected[prefix+"_VERSION"] = pin.Version
				expected[prefix+"_ARCHIVE_SHA256"] = strings.TrimPrefix(pin.Archives[tc.arch], "sha256:")
				if pin.Binaries != nil {
					expected[prefix+"_BINARY_SHA256"] = strings.TrimPrefix(pin.Binaries[tc.arch], "sha256:")
				}
			}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("runtime acquisition inputs differ from locks:\ngot %v\nwant %v", actual, expected)
			}
		})
	}
}
