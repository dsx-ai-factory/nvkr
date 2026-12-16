// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// Both kubeadm-distro build commands run against a synthetic NVKE tree whose
// build-deb.sh, dpkg-deb and tar are recording stubs. A valid Makefile revision
// must reach every packaging call and the checked filename and Version; an
// invalid one must stop the build before any packaging call, and a package set
// that disagrees with the versions list (an extra file, a wrong file name, or a
// wrong Package, Architecture or Version control field) must stop it before the
// archive, in both producers.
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
echo "$1 revision=$DEB_REVISION peers=$PEER_VERSIONS arch=$ARCH" >> "$PACKAGING_LOG"
package="$3/nvke-kubeadm-distro-${1#v}_${DEB_REVISION}_${ARCH}.deb"
name="nvke-kubeadm-distro-${1#v}" arch=$ARCH version=$DEB_REVISION
if [ "$1" = "$FAULT_VERSION" ]; then
  case "$FAULT" in
    version) version=9 ;;
    package) name=nvke-kubeadm-distro-wrong ;;
    arch) if [ "$ARCH" = amd64 ]; then arch=arm64; else arch=amd64; fi ;;
    name) package="$3/nvke-kubeadm-distro-${1#v}_${DEB_REVISION}_wrong.deb" ;;
    extra) : > "$3/nvke-kubeadm-distro-extra_${DEB_REVISION}_${ARCH}.deb" ;;
  esac
fi
printf 'Package: %s\nArchitecture: %s\nVersion: %s\n' "$name" "$arch" "$version" > "$package"
`
	const dpkgDeb = "#!/bin/sh\nsed -n \"s/^$3: //p\" \"$2\"\n"
	versions := strings.Fields(expectedKubeadmDistroVersions)
	for _, name := range []string{"nvke-kubeadm-distro", "nvke-kubeadm-distro-diagnostic"} {
		command := registry.Components[name].BuildCommand
		if len(command) != 3 || command[0] != "bash" || command[1] != "-ec" {
			t.Fatalf("%s build command is not one bash -ec script: %q", name, command)
		}
		for _, tc := range []struct {
			name, makefile, revision, fault, message string
			brokenScan                               bool
		}{
			{"revision 1", "DEB_REVISION ?= 1\n", "1", "", "", false},
			{"revision 2", "K8S_VERSIONS ?= v1.36.3\nDEB_REVISION ?= 2\n", "2", "", "", false},
			{"missing", "K8S_VERSIONS ?= v1.36.3\n", "", "", "0 lines mentioning DEB_REVISION", false},
			{"duplicated", "DEB_REVISION ?= 2\nDEB_REVISION ?= 3\n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"zero", "DEB_REVISION ?= 0\n", "", "", "declared exactly as", false},
			{"leading zero", "DEB_REVISION ?= 02\n", "", "", "declared exactly as", false},
			{"nonnumeric", "DEB_REVISION ?= 2a\n", "", "", "declared exactly as", false},
			{"other operator duplicate", "DEB_REVISION ?= 1\nDEB_REVISION := 2\n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"empty duplicate", "DEB_REVISION ?= 2\nDEB_REVISION ?= \n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"override", "DEB_REVISION ?= 1\noverride DEB_REVISION = 2\n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"override export reassignment", "DEB_REVISION ?= 1\noverride export DEB_REVISION := 2\n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"export override reassignment", "DEB_REVISION ?= 1\nexport override DEB_REVISION := 2\n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"inactive conditional", "ifdef NEVER\nDEB_REVISION ?= 2\nendif\n", "", "", "conditional or define directive", false},
			{"target-specific reassignment", "DEB_REVISION ?= 1\ndebs: DEB_REVISION := 2\n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"define reassignment", "DEB_REVISION ?= 1\ndefine DEB_REVISION\n2\nendef\n", "", "", "conditional or define directive", false},
			{"pass-through only", "DEB_REVISION ?= 2\ndebs:\n\tbuild DEB_REVISION=\"$(DEB_REVISION)\"\n", "2", "", "", false},
			{"top-level pass-through assignment", "DEB_REVISION ?= 2\nDEB_REVISION=\"$(DEB_REVISION)\"\n", "", "", "2 lines mentioning DEB_REVISION", false},
			{"declaration inside define", "define UNUSED\nDEB_REVISION ?= 2\nendef\n", "", "", "conditional or define directive", false},
			{"computed assignment name", "DEB_REVISION ?= 2\nDEB_$(strip REVISION) := 3\n", "", "", "$ reference before = outside a recipe", false},
			{"unspaced", "DEB_REVISION?=2\n", "", "", "declared exactly as 'DEB_REVISION ?= <N>'", false},
			{"inactive ifndef", "ifndef DEB_REVISION\nendif\nDEB_REVISION ?= 2\n", "", "", "conditional or define directive", false},
			{"inactive ifeq", "ifeq (a,b)\nDEB_REVISION ?= 2\nendif\n", "", "", "conditional or define directive", false},
			{"inactive ifneq", "ifneq (a,a)\nDEB_REVISION ?= 2\nendif\n", "", "", "conditional or define directive", false},
			{"modifier-prefixed define", "override define UNUSED\nDEB_REVISION ?= 2\nendef\n", "", "", "conditional or define directive", false},
			{"single-character computed name", "R := REVISION\nDEB_REVISION ?= 2\nDEB_$R := 3\n", "", "", "$ reference before = outside a recipe", false},
			{"tab-led computed name before any rule", "R := REVISION\nDEB_REVISION ?= 2\n\tDEB_$R := 3\n", "", "", "$ reference before = outside a recipe", false},
			{"computed name split by a continuation", "R := REVISION\nDEB_REVISION ?= 2\nDEB_$(R)\\\n := 3\n", "", "", "$ reference before = outside a recipe", false},
			// Broader than Make requires: a computed target refuses its target-specific assignment too.
			{"target-specific assignment on a computed target", "TARGET := debs\nDEB_REVISION ?= 2\n$(TARGET): CFLAGS += -g\n", "", "", "$ reference before = outside a recipe", false},
			{"declaration after a continued comment", "# note \\\nDEB_REVISION ?= 2\n", "", "", "continued from the previous line", false},
			{"declaration after a continued recipe", "debs:\n\tbuild \\\nDEB_REVISION ?= 2\n", "", "", "continued from the previous line", false},
			{"continued pass-through", "DEB_REVISION ?= 2\ndebs:\n\tset -e; \\\n\tbuild DEB_REVISION=\"$(DEB_REVISION)\" \\\n\t\tnext\n", "2", "", "", false},
			{"recipe with a reference before =", "DEB_REVISION ?= 2\ndebs:\n\t$(MAKE) build OUT=x DEB_REVISION=\"$(DEB_REVISION)\"\n", "2", "", "", false},
			{"pass-through with a suffix", "DEB_REVISION ?= 2\ndebs:\n\tbuild DEB_REVISION=\"$(DEB_REVISION)\"0\n", "", "", "only its declaration may", false},
			{"eval function", "R := REVISION\nDEB_REVISION ?= 2\nsetup := $(eval DEB_$(R) := 3)\n", "", "", "an eval function", false},
			{"eval in a recipe", "R := REVISION\nDEB_REVISION ?= 2\ndebs:\n\t${eval DEB_$(R) := 3}\n", "", "", "an eval function", false},
			{"custom recipe prefix", ".RECIPEPREFIX := >\nR := REVISION\nDEB_REVISION ?= 2\ndebs:\n\tDEB_$R := 3\n", "", "", "a custom recipe prefix", false},
			{"rule named like a directive", "DEB_REVISION ?= 2\ndefine-tools:\n\ttrue\n", "2", "", "", false},
			{"scan failure", "DEB_REVISION ?= 2\n", "", "", "the Makefile scan failed", true},
			// Both producers check the built packages; in each case only the last listed package (or an extra file) is wrong.
			{"control version mismatch", "DEB_REVISION ?= 2\n", "2", "version", "", false},
			{"control package name mismatch", "DEB_REVISION ?= 2\n", "2", "package", "", false},
			{"control architecture mismatch", "DEB_REVISION ?= 2\n", "2", "arch", "", false},
			{"wrong package file name", "DEB_REVISION ?= 2\n", "2", "name", "", false},
			{"extra package file", "DEB_REVISION ?= 2\n", "2", "extra", "", false},
		} {
			for _, arch := range []string{"amd64", "arm64"} {
				if tc.revision == "" && arch != "amd64" {
					// A refused revision stops the build before the architecture is used; run it once per producer.
					continue
				}
				t.Run(name+"/"+arch+"/"+tc.name, func(t *testing.T) {
					root := t.TempDir()
					src, stubs := filepath.Join(root, "src"), filepath.Join(root, "bin")
					packaging := filepath.Join(src, "os-image", "packages", "kubeadm-distro", "packaging")
					files := map[string]string{
						filepath.Join(packaging, "build-deb.sh"):   buildDeb,
						filepath.Join(packaging, "..", "Makefile"): tc.makefile,
						filepath.Join(stubs, "dpkg-deb"):           dpkgDeb,
						filepath.Join(stubs, "tar"):                "#!/bin/sh\necho tar >> \"$PACKAGING_LOG.tar\"\n",
					}
					if tc.brokenScan {
						// The scan prints a clean verdict and then fails; the failure alone must refuse the build.
						files[filepath.Join(stubs, "awk")] = "#!/bin/sh\necho none\nexit 2\n"
					}
					for path, content := range files {
						if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
							t.Fatal(err)
						}
					}
					// Relative paths from the synthetic /src keep the script independent of the temp path's spelling.
					script := strings.ReplaceAll(strings.ReplaceAll(command[2], "{{.Arch}}", arch), "/src/", "./")
					log := filepath.Join(root, "packaging.log")
					run := exec.CommandContext(t.Context(), "bash", "-ec", script)
					run.Dir = src
					run.Env = append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"), "PACKAGING_LOG="+log, "SOURCE_DATE_EPOCH=1", "FAULT="+tc.fault, "FAULT_VERSION="+versions[len(versions)-1])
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
					var want strings.Builder
					for _, version := range versions {
						want.WriteString(version + " revision=" + tc.revision + " peers=" + expectedKubeadmDistroVersions + " arch=" + arch + "\n")
					}
					if tc.fault != "" {
						// Packaging ran with the right revision; only the package checks may stop the archive.
						if err == nil || string(calls) != want.String() || len(archives) != 0 {
							t.Fatalf("%s admitted: err=%v calls=%q archives=%q", tc.name, err, calls, archives)
						}
						return
					}
					if err != nil || string(calls) != want.String() || string(archives) != "tar\n" {
						t.Fatalf("revision %s: err=%v stderr=%q calls=%q", tc.revision, err, stderr.String(), calls)
					}
				})
			}
		}
	}
}

// expectedKubeadmDistroVersions is the inventory both producers must build, written out
// independently of the catalog so that an accidental change to the catalog's versions
// list cannot validate itself. Change it together with the catalog and run
// TestKubeadmDistroVersionsMatchPinnedSource with NVKR_TEST_NVKE_SOURCE set.
const expectedKubeadmDistroVersions = "v1.37.4 v1.36.8 v1.35.12"

// Default catalog tests stay offline. Like the source-execution diagnostics,
// this opt-in check requires an explicitly supplied source repository. Read Git
// objects at the catalog's exact commit and verify its tree, rather than trusting
// the supplied checkout's HEAD or working files. Make owns evaluation of its
// variable syntax; this check does not implement a Makefile parser.
func TestKubeadmDistroVersionsMatchPinnedSource(t *testing.T) {
	repository := os.Getenv("NVKR_TEST_NVKE_SOURCE")
	if repository == "" {
		t.Skip("set NVKR_TEST_NVKE_SOURCE to a Git repository containing the pinned NVKE commit")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const catalogDir = "../../../inputs/catalogs/node-images"
	lock, err := LoadLockContext(ctx, catalogDir)
	if err != nil {
		t.Fatal(err)
	}
	pin := lock.Pins["nvke-kubeadm-distro-source"]
	if !fullSHA.MatchString(pin.Commit) || !fullSHA.MatchString(pin.TreeHash) {
		t.Fatal("kubeadm-distro requires an exact source commit and tree")
	}
	git := func(args ...string) []byte {
		t.Helper()
		command := exec.CommandContext(ctx, "git", append([]string{"-C", repository}, args...)...)
		raw, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("read pinned source: git %v: %v: %s", args, err, raw)
		}
		return raw
	}
	if got := strings.TrimSpace(string(git("rev-parse", pin.Commit+"^{tree}"))); got != pin.TreeHash {
		t.Fatalf("source tree = %s, want %s", got, pin.TreeHash)
	}
	root := t.TempDir()
	const packagePath = "os-image/packages/kubeadm-distro"
	for _, path := range []string{packagePath + "/Makefile", "make/tool-versions.mk"} {
		destination := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, git("show", pin.Commit+":"+path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	probe := filepath.Join(root, packagePath, "nvkr-probe.mk")
	if err := os.WriteFile(probe, []byte(".PHONY: nvkr-k8s-versions\nnvkr-k8s-versions:\n\t@printf '%s\\n' '$(K8S_VERSIONS_V)'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, "make", "--no-print-directory", "-s", "-f", "Makefile", "-f", probe, "nvkr-k8s-versions")
	command.Dir = filepath.Join(root, packagePath)
	// Do not let ambient Make flags or variable overrides change the source defaults.
	command.Env = []string{"PATH=" + os.Getenv("PATH")}
	raw, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("evaluate pinned Makefile: %v: %s", err, raw)
	}
	versions := strings.Fields(string(raw))
	if got := strings.Join(versions, " "); got != expectedKubeadmDistroVersions {
		t.Fatalf("pinned Makefile stages %q, producers require %q", got, expectedKubeadmDistroVersions)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, version := range versions {
			path := packagePath + "/lock/" + arch + "/" + version + ".lock"
			if len(bytes.TrimSpace(git("show", pin.Commit+":"+path))) == 0 {
				t.Fatalf("empty pinned source lock: %s", path)
			}
		}
	}
	// Read the actual selected installer's template at its immutable commit.
	// This rejects an installer default absent from the image's staged packages.
	for _, nightly := range []bool{false, true} {
		tools, err := LoadContext(ctx, Dir("../../../inputs/catalogs/tools"))
		if err != nil {
			t.Fatal(err)
		}
		if nightly {
			overlay, err := LoadOverlayContext(ctx, "../../../inputs/catalogs/tools/variants/nightly-go.json")
			if err != nil {
				t.Fatal(err)
			}
			stack, err := ApplyStack(tools, overlay)
			if err != nil {
				t.Fatal(err)
			}
			tools = stack.Catalog
		}
		installer := tools.Components["nvke-installer-sources"]
		var spec struct {
			Cluster struct {
				Version string `json:"k8sVersion"`
			} `json:"cluster"`
		}
		if err := yaml.Unmarshal(git("show", installer.Commit+":cli/internal/bootstrap/sitespec/template.yaml"), &spec); err != nil {
			t.Fatal(err)
		}
		if spec.Cluster.Version == "" || !slices.Contains(versions, "v"+spec.Cluster.Version) {
			t.Fatalf("installer %s (nightly=%t) requests %q outside staged kubeadm versions %v", installer.Commit, nightly, spec.Cluster.Version, versions)
		}
	}
	// Check both actual producer lists as well as the independent inventory.
	t.Run("producer inventories", TestKubeadmDistroProducersShareOneVersionSet)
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
		for _, use := range []string{
			`for version in "${versions[@]}"; do`,
			`PEER_VERSIONS="${versions[*]}"`,
			`"$version" "/src/os-image/packages/kubeadm-distro/dist/$version"`,
			// Both producers check the packages they built against the same list.
			`test "${#packages[@]}" -eq "${#versions[@]}"`,
			`test "$(dpkg-deb --field "$package" Version)" = "$revision"`,
		} {
			if strings.Count(script, use) == 0 {
				t.Fatalf("%s does not derive %q from its versions list", name, use)
			}
		}
		got := strings.Join(strings.Fields(matches[0][1]), " ")
		if got != expectedKubeadmDistroVersions {
			t.Fatalf("%s builds %q, want the independent inventory %q", name, got, expectedKubeadmDistroVersions)
		}
	}
}
