// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Both kubeadm-distro build commands run against a synthetic NVKE tree whose
// build-deb.sh, dpkg-deb and tar are recording stubs. A valid Makefile revision
// must reach every packaging call and the checked filename and Version; an
// invalid one must stop the build before any packaging call, and a package
// whose control Version disagrees must stop it before the archive.
func TestKubeadmDistroBuildCommandsTakeTheSourceRevision(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is required to execute the authored build commands")
	}
	bound, err := BindContext(t.Context(), Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	registry, err := readRegistry(bound)
	if err != nil {
		t.Fatal(err)
	}
	const buildDeb = `#!/bin/sh
set -e
echo "$1 revision=$DEB_REVISION peers=$PEER_VERSIONS" >> "$PACKAGING_LOG"
package="$3/nvke-kubeadm-distro-${1#v}_${DEB_REVISION}_${ARCH}.deb"
printf 'Package: nvke-kubeadm-distro-%s\nArchitecture: %s\nVersion: %s\n' "${1#v}" "$ARCH" "${CONTROL_VERSION:-$DEB_REVISION}" > "$package"
`
	const dpkgDeb = "#!/bin/sh\nsed -n \"s/^$3: //p\" \"$2\"\n"
	for _, name := range []string{"nvke-kubeadm-distro", "nvke-kubeadm-distro-diagnostic"} {
		command := registry.Components[name].BuildCommand
		if len(command) != 3 || command[0] != "bash" || command[1] != "-ec" {
			t.Fatalf("%s build command is not one bash -ec script: %q", name, command)
		}
		for _, tc := range []struct{ name, makefile, revision, controlVersion, message string }{
			{"revision 1", "DEB_REVISION ?= 1\n", "1", "", ""},
			{"revision 2", "K8S_VERSIONS ?= v1.36.3\nDEB_REVISION ?= 2\n", "2", "", ""},
			{"missing", "K8S_VERSIONS ?= v1.36.3\n", "", "", ""},
			{"duplicated", "DEB_REVISION ?= 2\nDEB_REVISION ?= 3\n", "", "", ""},
			{"zero", "DEB_REVISION ?= 0\n", "", "", ""},
			{"leading zero", "DEB_REVISION ?= 02\n", "", "", ""},
			{"nonnumeric", "DEB_REVISION ?= 2a\n", "", "", ""},
			{"other operator duplicate", "DEB_REVISION ?= 1\nDEB_REVISION := 2\n", "", "", ""},
			{"empty duplicate", "DEB_REVISION ?= 2\nDEB_REVISION ?= \n", "", "", ""},
			{"override", "DEB_REVISION ?= 1\noverride DEB_REVISION = 2\n", "", "", ""},
			{"override export reassignment", "DEB_REVISION ?= 1\noverride export DEB_REVISION := 2\n", "", "", ""},
			{"export override reassignment", "DEB_REVISION ?= 1\nexport override DEB_REVISION := 2\n", "", "", ""},
			{"inactive conditional", "ifdef NEVER\nDEB_REVISION ?= 2\nendif\n", "", "", ""},
			{"target-specific reassignment", "DEB_REVISION ?= 1\ndebs: DEB_REVISION := 2\n", "", "", ""},
			{"define reassignment", "DEB_REVISION ?= 1\ndefine DEB_REVISION\n2\nendef\n", "", "", ""},
			{"pass-through only", "DEB_REVISION ?= 2\ndebs:\n\tbuild DEB_REVISION=\"$(DEB_REVISION)\"\n", "2", "", ""},
			{"top-level pass-through assignment", "DEB_REVISION ?= 2\nDEB_REVISION=\"$(DEB_REVISION)\"\n", "", "", ""},
			{"declaration inside define", "define UNUSED\nDEB_REVISION ?= 2\nendef\n", "", "", ""},
			{"computed assignment name", "DEB_REVISION ?= 2\nDEB_$(strip REVISION) := 3\n", "", "", ""},
			{"unspaced", "DEB_REVISION?=2\n", "", "", "declared exactly as 'DEB_REVISION ?= <N>'"},
			// Only the production command checks package control fields.
			{"control version mismatch", "DEB_REVISION ?= 2\n", "2", "9", ""},
		} {
			if tc.controlVersion != "" && name != "nvke-kubeadm-distro" {
				continue
			}
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				src, stubs := filepath.Join(root, "src"), filepath.Join(root, "bin")
				packaging := filepath.Join(src, "os-image", "packages", "kubeadm-distro", "packaging")
				for path, content := range map[string]string{
					filepath.Join(packaging, "build-deb.sh"):   buildDeb,
					filepath.Join(packaging, "..", "Makefile"): tc.makefile,
					filepath.Join(stubs, "dpkg-deb"):           dpkgDeb,
					filepath.Join(stubs, "tar"):                "#!/bin/sh\necho tar >> \"$PACKAGING_LOG.tar\"\n",
				} {
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				// Relative paths from the synthetic /src keep the script independent of the temp path's spelling.
				script := strings.ReplaceAll(strings.ReplaceAll(command[2], "{{.Arch}}", "amd64"), "/src/", "./")
				log := filepath.Join(root, "packaging.log")
				run := exec.CommandContext(t.Context(), "bash", "-ec", script)
				run.Dir = src
				run.Env = append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"), "PACKAGING_LOG="+log, "SOURCE_DATE_EPOCH=1", "CONTROL_VERSION="+tc.controlVersion)
				var stderr bytes.Buffer
				run.Stderr = &stderr
				err := run.Run()
				calls, _ := os.ReadFile(log)
				archives, _ := os.ReadFile(log + ".tar")
				if tc.revision == "" {
					if err == nil || !strings.Contains(stderr.String(), "DEB_REVISION must be one positive integer") || !strings.Contains(stderr.String(), tc.message) || len(calls) != 0 {
						t.Fatalf("invalid revision admitted: err=%v stderr=%q calls=%q", err, stderr.String(), calls)
					}
					return
				}
				want := "v1.36.3 revision=" + tc.revision + " peers=v1.36.3 v1.35.3\nv1.35.3 revision=" + tc.revision + " peers=v1.36.3 v1.35.3\n"
				if tc.controlVersion != "" {
					// Packaging ran with the right revision; only the control Version check may stop the archive.
					if err == nil || string(calls) != want || len(archives) != 0 {
						t.Fatalf("control version mismatch admitted: err=%v calls=%q archives=%q", err, calls, archives)
					}
					return
				}
				if err != nil || string(calls) != want || string(archives) != "tar\n" {
					t.Fatalf("revision %s: err=%v stderr=%q calls=%q", tc.revision, err, stderr.String(), calls)
				}
			})
		}
	}
}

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
