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
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func guestInventoryScript(t *testing.T) (string, string) {
	t.Helper()
	raw, err := os.ReadFile("../../inputs/catalogs/node-images/patches/guest-syft.patch")
	if err != nil {
		t.Fatal(err)
	}
	patch := string(raw)
	_, added, ok := strings.Cut(patch, "+++ b/os-image/packer/scripts/guest-inventory.sh\n")
	if !ok {
		t.Fatal("missing shared guest inventory script")
	}
	var script strings.Builder
	for _, line := range strings.Split(added, "\n") {
		if strings.HasPrefix(line, "+") {
			script.WriteString(line[1:] + "\n")
		}
	}
	return patch, script.String()
}

// Validate the real guest command, independently of the fake scanner used by
// transport tests. Syft's directory source rejects exclusions without these
// prefixes before it scans anything (directory_source.go).
func TestGuestSyftDirectoryScanArguments(t *testing.T) {
	patch, script := guestInventoryScript(t)
	if strings.Count(patch, `+      "NVKR_GUEST_ACTION=scan"`) != 2 || strings.Count(script, "scan dir:/") != 1 {
		t.Fatal("plain and FDE provisioners must select the shared directory scan")
	}
	for _, command := range strings.Split(strings.ReplaceAll(script, "\\\n", " "), "\n") {
		if !strings.Contains(command, "scan dir:/") {
			continue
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
				t.Errorf("Syft rejects directory exclusion %q", value)
			}
			exclusions = append(exclusions, value)
		}
		want := []string{"./proc", "./sys", "./dev", "./run", "./var/tmp/nvkr-syft", "./var/tmp/nvkr-guest-scan"}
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
}

func TestGuestSyftCleanupFailureStopsProvisioning(t *testing.T) {
	patch, script := guestInventoryScript(t)
	if strings.Count(patch, `+      "NVKR_GUEST_ACTION=cleanup"`) != 2 {
		t.Fatal("plain and FDE provisioners must select the shared cleanup")
	}
	for _, failed := range []string{"find", "unlink", "test ! -e /var/tmp/nvkr-guest-scan", "test ! -L /var/tmp/nvkr-guest-scan", "test ! -e /var/tmp/nvkr-syft", "test ! -L /var/tmp/nvkr-syft"} {
		t.Run(failed, func(t *testing.T) {
			dir := t.TempDir()
			stub := `#!/bin/sh
set -eu
if [ "$1" = "$FAILED_COMMAND" ]; then exit 42; fi
if [ "$1" = find ]; then touch "$CLEANUP_STARTED"; fi
if [ -f "$CLEANUP_STARTED" ] && [ "$*" = "$FAILED_COMMAND" ]; then exit 42; fi
exit 0
`
			if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(stub), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			command := exec.CommandContext(ctx, "sh", "-ec", script+"\nprintf 'cleanup continued'\n")
			command.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "FAILED_COMMAND=" + failed, "NVKR_GUEST_ACTION=cleanup", "CLEANUP_STARTED=" + filepath.Join(dir, "started")}
			output, err := command.CombinedOutput()
			cancel()
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 42 || strings.Contains(string(output), "cleanup continued") {
				t.Fatalf("failed %s did not stop sh -e: %v %s", failed, err, output)
			}
		})
	}
}

type toolPin struct {
	Version            string
	Archives, Binaries map[string]string
}

type acquisitionLock struct {
	BaseImage, DownloadImage, UbuntuSnapshot        string
	Packer, QEMUPlugin, Go, Crane, NFPM, Helm, ORAS toolPin
}

func readAcquisitionLocks(t *testing.T) (lock, nightly acquisitionLock) {
	t.Helper()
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
	read("nightly-packer.lock.json", &nightly)
	return lock, nightly
}

func checkRuntimeBaseImages(t *testing.T, lock acquisitionLock) {
	t.Helper()
	dockerfile, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	// Matching the lock isn't enough if the lock itself moves to a mutable tag.
	pinned := regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)
	for _, image := range []string{lock.BaseImage, lock.DownloadImage} {
		if !pinned.MatchString(image) {
			t.Fatalf("runtime base image %q is not digest-pinned", image)
		}
	}
	const (
		archives = "FROM scratch AS nvkr_archives"
		download = "FROM ${DOWNLOAD_IMAGE} AS download"
		fetch    = "FROM --platform=$BUILDPLATFORM ${BASE_IMAGE} AS fetch"
		final    = "FROM ${BASE_IMAGE}"
	)
	want := []string{"ARG DOWNLOAD_IMAGE=" + lock.DownloadImage, "ARG BASE_IMAGE=" + lock.BaseImage, archives, download, fetch, final}
	source := string(dockerfile)
	for _, tc := range []struct {
		name, source string
		match        bool
	}{
		{"locked stages", source, true},
		{"overridden default", strings.Replace(source, archives, "ARG BASE_IMAGE=ubuntu:latest\n"+archives, 1), false},
		{"disconnected download", strings.Replace(source, download, "FROM curlimages/curl AS download", 1), false},
		{"disconnected fetch", strings.Replace(source, fetch, "FROM --platform=$BUILDPLATFORM ubuntu AS fetch", 1), false},
		{"disconnected final", strings.Replace(source, final, "FROM ubuntu:latest", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Compare all global instructions and every FROM. Stage-local ARGs
			// cannot change the image selected by a later FROM.
			var got []string
			global := true
			for line := range strings.SplitSeq(tc.source, "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if strings.EqualFold(strings.Fields(line)[0], "FROM") {
					global = false
				} else if !global {
					continue
				}
				got = append(got, line)
			}
			if slices.Equal(got, want) != tc.match {
				t.Fatalf("Dockerfile globals and stages %q, expected match=%t against %q", got, tc.match, want)
			}
		})
	}
}

// Capture actual shell arguments without starting BuildKit. This guards the
// separately authored runtime catalog against drifting from acquisition locks.
func TestRuntimeCatalogMatchesAcquisitionLocks(t *testing.T) {
	lock, nightly := readAcquisitionLocks(t)
	checkRuntimeBaseImages(t, lock)
	resolved, err := catalog.LoadContext(t.Context(), catalog.Dir("../../inputs/catalogs/tools/packer-runtime"))
	if err != nil {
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
			command := resolved.Components[tc.component].BuildCommand
			if len(command) != 6 || command[0] != "sh" || command[1] != "-ec" {
				t.Fatal("runtime lost its bounded shell recipe")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			args := make([]string, len(command)-1)
			for i, arg := range command[1:] {
				args[i] = strings.ReplaceAll(arg, "{{.Arch}}", tc.arch)
			}
			cmd := exec.CommandContext(ctx, command[0], args...)
			cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("runtime argument projection: %v: %s", err, output)
			}
			actual := map[string]string{}
			arguments := strings.Split(strings.TrimSpace(string(output)), "\n")
			for flag, want := range map[string]string{
				"--output": "type=oci,dest=/src/" + resolved.Components[tc.component].ArtifactPath + ",oci-mediatypes=true",
				"--opt":    "platform=linux/" + tc.arch,
			} {
				found := false
				for i := 0; i+1 < len(arguments); i++ {
					if arguments[i] == flag && arguments[i+1] == want {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing %s %s in %q", flag, want, arguments)
				}
			}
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
