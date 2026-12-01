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
	"strconv"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// Validate the real guest command, independently of the fake scanner used by
// transport tests. Syft's directory source rejects exclusions without these
// prefixes before it scans anything (pinned v1.51.1 directory_source.go).
func TestGuestSyftDirectoryScanArguments(t *testing.T) {
	raw, err := os.ReadFile("../../inputs/catalogs/node-images/patches/guest-syft.patch")
	if err != nil {
		t.Fatal(err)
	}
	scans := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "+") || !strings.Contains(line, "scan dir:/") {
			continue
		}
		scans++
		command, err := strconv.Unquote(strings.TrimSuffix(strings.TrimSpace(line[1:]), ","))
		if err != nil {
			t.Fatal(err)
		}
		var exclusions []string
		args := strings.Fields(command)
		for i, arg := range args {
			if arg != "--exclude" {
				continue
			}
			if i+1 == len(args) {
				t.Fatal("missing exclusion value")
			}
			value := strings.Trim(args[i+1], "'\"")
			if !strings.HasPrefix(value, "./") && !strings.HasPrefix(value, "*/") && !strings.HasPrefix(value, "**/") {
				t.Errorf("Syft v1.51.1 rejects directory exclusion %q", value)
			}
			exclusions = append(exclusions, value)
		}
		want := []string{"./proc", "./sys", "./dev", "./run", "./var/tmp/nvkr-syft", "./var/tmp/nvkr-guest.cdx.json"}
		if !reflect.DeepEqual(exclusions, want) {
			t.Errorf("guest scan exclusions = %v; want %v", exclusions, want)
		}
		if !strings.Contains(command, "SYFT_CACHE_TTL=0 ") {
			t.Error("guest scan must disable Syft's filesystem cache")
		}
		if !strings.Contains(command, "SYFT_FILE_METADATA_SELECTION=none ") {
			t.Error("guest scan must omit per-file metadata within the bounded report")
		}
	}
	if scans != 2 {
		t.Fatalf("expected plain and FDE scan commands, got %d", scans)
	}
}

func TestGuestSyftCleanupFailureStopsProvisioning(t *testing.T) {
	raw, err := os.ReadFile("../../inputs/catalogs/node-images/patches/guest-syft.patch")
	if err != nil {
		t.Fatal(err)
	}
	var blocks []string
	var commands []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "+") {
			continue
		}
		if strings.Contains(line, "sudo unlink /var/tmp/nvkr-syft") {
			commands = []string{}
		}
		if commands == nil {
			continue
		}
		value := strings.TrimSuffix(strings.TrimSpace(line[1:]), ",")
		if strings.HasPrefix(value, `"`) {
			command, err := strconv.Unquote(value)
			if err != nil {
				t.Fatal(err)
			}
			commands = append(commands, command)
		}
		if strings.TrimSpace(line[1:]) == "]" {
			blocks = append(blocks, strings.Join(commands, "\n"))
			commands = nil
		}
	}
	if len(blocks) != 2 {
		t.Fatalf("expected two cleanup provisioners, got %d", len(blocks))
	}
	for _, failed := range []string{"/var/tmp/nvkr-syft", "/var/tmp/nvkr-guest.cdx.json"} {
		for _, block := range blocks {
			dir := t.TempDir()
			script := "#!/bin/sh\nif [ \"$1\" = unlink ] && [ \"$2\" = \"$FAILED_PATH\" ]; then exit 42; fi\nexit 0\n"
			if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			command := exec.CommandContext(ctx, "sh", "-ec", block+"\nprintf 'cleanup continued'\n")
			command.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "FAILED_PATH=" + failed}
			output, err := command.CombinedOutput()
			cancel()
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 42 || strings.Contains(string(output), "cleanup continued") {
				t.Fatalf("failed unlink did not stop sh -e: %v %s", err, output)
			}
		}
	}
}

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
