// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func TestQCOWImagerCandidatePreparation(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "inputs", "experiments", "qcow-imager", "catalog")
	provider, err := BindContext(t.Context(), Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	sources, err := ReadSourcesContext(t.Context(), Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if sources["qcow-imager"].Repo != "https://github.com/NVIDIA/infra-controller.git" {
		t.Fatal("candidate substituted the selected upstream source")
	}
	lock, err := LoadLockContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"complete", "missing mkosi pin", "missing ipxe pin", "missing doca-platform pin", "missing nv-rms pin", "missing external-attacher pin", "changed parent patch", "changed child patch"} {
		t.Run(scenario, func(t *testing.T) {
			candidate := clonePinLock(lock)
			files := bytesProvider{}
			for _, source := range sources {
				for _, patch := range source.Patches {
					raw, err := provider.ReadFile(patch.Name)
					if err != nil {
						t.Fatal(err)
					}
					files[patch.Name] = raw
				}
			}
			switch scenario {
			case "missing mkosi pin":
				delete(candidate.Pins, "qcow-imager-mkosi")
			case "missing ipxe pin":
				delete(candidate.Pins, "qcow-imager-ipxe")
			case "missing doca-platform pin":
				delete(candidate.Pins, "qcow-imager-doca-platform")
			case "missing nv-rms pin":
				delete(candidate.Pins, "qcow-imager-nv-rms")
			case "missing external-attacher pin":
				delete(candidate.Pins, "qcow-imager-external-attacher")
			case "changed parent patch":
				name := sources["qcow-imager"].Patches[0].Name
				files[name] = append(files[name], '\n')
			case "changed child patch":
				name := sources["qcow-imager-mkosi"].Patches[0].Name
				files[name] = append(files[name], '\n')
			}
			prepared, err := resolveSourcePreparation(files, sources, candidate, "qcow-imager", nil)
			if scenario != "complete" {
				if codeOf(err) != e.CodeUnpinnedSource {
					t.Fatalf("preparation error = %v, want unpinned source", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(prepared.Patches) != 1 || len(prepared.Submodules) != 4 {
				t.Fatalf("incomplete source preparation: %+v", prepared)
			}
			for _, child := range prepared.Submodules {
				name := sources["qcow-imager"].Submodules[child.Path]
				pin := candidate.Pins[name]
				if child.Commit != pin.Commit || child.TreeHash != pin.TreeHash || child.Repo != sources[name].Repo {
					t.Fatalf("child %s lost its independent source pin", child.Path)
				}
				if child.Path == "pxe/mkosi" && (child.Preparation == nil || len(child.Preparation.Patches) != 1) {
					t.Fatal("mkosi patch was not bound to the child preparation")
				}
				if child.Path == "helm-prereqs/doca-platform" && (child.Preparation == nil || len(child.Preparation.Submodules) != 1 ||
					child.Preparation.Submodules[0].Commit != candidate.Pins["qcow-imager-external-attacher"].Commit) {
					t.Fatal("external-attacher pin was not bound to the doca-platform preparation")
				}
			}
		})
	}
	cat, err := LoadContext(t.Context(), Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Components) != 2 {
		t.Fatalf("want two imager producers, got %d", len(cat.Components))
	}
	read := func(name string) string {
		t.Helper()
		raw, err := provider.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	// Hosted CI does not build this recipe, so these text checks stand in for its own.
	build, script, dockerfile := read("scripts/build-imager.sh"), read("imager/imager.sh"), read("imager/Dockerfile")
	_, acquire, ok := strings.Cut(script, "\nacquire() {\n")
	acquire, _, _ = strings.Cut(acquire, "\n}")
	const archCase = `    case "$arch" in
        amd64|arm64) ;;
        *) echo 'unsupported imager architecture' >&2; exit 1 ;;
    esac`
	if !ok || !strings.Contains(acquire, "\n"+archCase+"\n") {
		t.Fatal("acquire must admit exactly amd64 and arm64")
	}
	buildLines := strings.Split(build, "\n")
	for _, tc := range []struct{ arch, profile, kernel string }{
		{"amd64", "qcow-imager", "linux-image-nvidia-hwe-26.04"},
		{"arm64", "qcow-imager-aarch64", "linux-image-nvidia-64k-hwe-26.04"},
	} {
		t.Run(tc.arch, func(t *testing.T) {
			c := cat.Components["qcow-imager-"+tc.arch]
			if !c.FromSource || c.BuildKitProfile != execution.RootlessNestedBuildProfile ||
				c.Commit != lock.Pins["qcow-imager"].Commit || c.Prebuilt != nil || len(c.Materials) != 0 || c.ToolchainFromRun ||
				!slices.Equal(c.Platforms, []string{"linux/" + tc.arch}) {
				t.Fatal("producer must build the pinned source natively under the nested profile")
			}
			inventory := read("imager/" + tc.arch + ".lock")
			want := []string{"sh", "-ec", build, "qcow-imager", tc.arch, dockerfile, script, inventory}
			if !slices.Equal(c.BuildCommand, want) {
				t.Fatal("producer must use the shared recipe with its own profile and inventory")
			}
			if !slices.Contains(buildLines, "  "+tc.arch+") profile="+tc.profile+" ;;") {
				t.Fatalf("expected %s to select mkosi profile %q", tc.arch, tc.profile)
			}
			checkImagerInventory(t, inventory, build, tc.arch, tc.kernel)
		})
	}
	for _, want := range []string{"sha256sum -c --strict ", " --with-network=no --cache-only=always ", " --root-password= ", `"--remove-files=/etc/ssh/ssh_host_*"`, `sed -i '/^ *openssh-server$/d'`,
		// Fail when upstream no longer lists the SSH server the recipe removes.
		"grep -q '^ *openssh-server$' \"$conf\" || {\n        echo 'upstream profile no longer lists openssh-server' >&2\n        exit 1\n    }"} {
		if !strings.Contains(script, want) {
			t.Fatalf("imager script lost %q", want)
		}
	}
	testImagerProfileEdit(t, script)
	if !strings.Contains(script, "--manifest-format=json") ||
		!strings.Contains(script, "sha256sum qcow-imager.efi\n        cat \"$work/out/qcow-imager.manifest\"") ||
		!strings.Contains(script, ") >/nvkr/out/qcow-imager.efi.manifest") ||
		!strings.Contains(dockerfile, "COPY --from=build /nvkr/out/qcow-imager.efi.manifest /qcow-imager.efi.manifest") {
		t.Fatal("the build must export the EFI checksum and target image manifest together")
	}
	// Each RUN instruction, with its continuation lines, ends in the step it runs.
	step := func(command string) string {
		match := regexp.MustCompile(`(?m)^RUN ((?:.*\\\n)*.*` + regexp.QuoteMeta(command) + `)`).FindStringSubmatch(dockerfile)
		if match == nil {
			t.Fatalf("Dockerfile has no RUN instruction for %q", command)
		}
		return match[1]
	}
	for command, want := range map[string]struct{ online, insecure bool }{
		"imager.sh acquire": {online: true}, "imager.sh runtime": {}, "disk_imaging_test.sh": {}, "imager.sh build": {insecure: true},
	} {
		run := step(command)
		if strings.Contains(run, "--network=none") == want.online || strings.Contains(run, "--security=insecure") != want.insecure {
			t.Fatalf("the %q step has the wrong network or insecure entitlement: %s", command, run)
		}
	}
	if strings.Count(dockerfile, "\nRUN ") != 4 || strings.Count(dockerfile, "--security=insecure") != 1 {
		t.Fatal("the Dockerfile has an unexpected RUN instruction or insecure entitlement")
	}
}

// testImagerProfileEdit runs the script's profile edit, from the conf assignment
// through the SSH server removal, under the recipe's sh -eu on profiles with and
// without that server.
func testImagerProfileEdit(t *testing.T, script string) {
	t.Helper()
	edit := regexp.MustCompile(`(?s)\n\s*(conf=mkosi\.profiles/.*?sed -i '/\^ \*openssh-server\$/d' "\$conf")\n`).FindStringSubmatch(script)
	if edit == nil {
		t.Fatal("imager script lost its profile edit")
	}
	for _, tc := range []struct {
		name, profile, want string
	}{
		{"lists openssh-server", "[Content]\nPackages=\n        openssh-server\n        systemd\n", "[Content]\nPackages=\n        systemd\n"},
		{"no openssh-server", "[Content]\nPackages=\n        systemd\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The recipe runs GNU sed in its Ubuntu image; BSD sed parses -i differently.
			if exec.Command("sed", "--version").Run() != nil {
				t.Skip("GNU sed is required to run the imager profile edit")
			}
			dir := t.TempDir()
			conf := filepath.Join(dir, "mkosi.profiles", "test", "mkosi.conf")
			if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(conf, []byte(tc.profile), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "sh", "-euc", "profile=test\n"+edit[1])
			cmd.Dir = dir
			output, err := cmd.CombinedOutput()
			got, readErr := os.ReadFile(conf)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.want == "" {
				if err == nil || !strings.Contains(string(output), "no longer lists openssh-server") || string(got) != tc.profile {
					t.Fatalf("edit of a profile without openssh-server: err=%v output=%s profile=%q", err, output, got)
				}
				return
			}
			if err != nil || string(got) != tc.want {
				t.Fatalf("edit of a profile with openssh-server: err=%v output=%s profile=%q", err, output, got)
			}
		})
	}
}

func checkImagerInventory(t *testing.T, inventory, build, arch, kernel string) {
	t.Helper()
	entry := regexp.MustCompile(`^([a-z0-9][a-z0-9+.-]+) [A-Za-z0-9.+~:-]+ (` + arch + `|all) [0-9a-f]{64}$`)
	previous, foundKernel := "", false
	for line := range strings.SplitSeq(strings.TrimSuffix(inventory, "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		match := entry.FindStringSubmatch(line)
		if match == nil || match[1] <= previous {
			t.Fatalf("inventory line %q is malformed, unsorted or repeats a package", line)
		}
		previous = match[1]
		if match[1] == kernel && match[2] == arch {
			foundKernel = true
		}
		for _, server := range []string{"openssh-server", "openssh-sftp-server", "dropbear", "tinysshd", "telnetd"} {
			if strings.HasPrefix(match[1], server) {
				t.Fatalf("inventory lists %s, a login server the image must not carry", match[1])
			}
		}
	}
	if !foundKernel {
		t.Fatalf("inventory lacks native kernel package %s", kernel)
	}
	snapshot := regexp.MustCompile(`UBUNTU_SNAPSHOT=(\S+)`).FindStringSubmatch(build)
	if snapshot == nil || !strings.Contains(inventory, "# "+snapshot[1]+":") {
		t.Fatal("inventory header must name the snapshot the build uses")
	}
}
