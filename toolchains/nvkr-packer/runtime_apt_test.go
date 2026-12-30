// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packer_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func patchedRuntimeDir(t *testing.T) string {
	t.Helper()
	resolved, err := catalog.LoadContext(t.Context(), catalog.Dir("../../inputs/catalogs/tools/packer-runtime"))
	if err != nil {
		t.Fatal(err)
	}
	normal := resolved.Components["nvkr-packer-runtime"].Patches
	nightly := resolved.Components["nvkr-packer-runtime-nightly"].Patches
	if len(normal) != 2 || !slices.Equal(normal, nightly) || normal[0].Name != "patches/apt-stall.patch" || normal[1].Name != "patches/signed-repository.patch" {
		t.Fatal("normal and nightly must select the same authenticated APT stall policy")
	}
	script, err := os.ReadFile("build.sh")
	if err != nil {
		t.Fatal(err)
	}
	var pins strings.Builder
	for _, patch := range normal {
		fmt.Fprintf(&pins, "%s %s\n", strings.TrimPrefix(patch.SHA256, "sha256:"), filepath.Base(patch.Name))
	}
	if !strings.Contains(string(script), "done <<'PATCHES'\n"+pins.String()+"PATCHES\n") {
		t.Fatal("local helper must authenticate exactly the catalog's ordered runtime patches")
	}
	root := t.TempDir()
	source := filepath.Join(root, "toolchains/nvkr-packer")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Dockerfile", "ubuntu-sources.sh"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// TMPDIR may itself be inside another checkout. Give git apply its own root
	// so it cannot silently skip paths outside an enclosing repository prefix.
	init := exec.CommandContext(ctx, "git", "init", "--quiet", root)
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("initialize patch scratch: %v: %s", err, out)
	}
	for _, patch := range normal {
		apply := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "apply", "--no-index", "--whitespace=error-all", "-")
		apply.Dir, apply.Stdin = root, strings.NewReader(patch.Content)
		if out, err := apply.CombinedOutput(); err != nil {
			t.Fatalf("apply admitted patch %s: %v: %s", patch.Name, err, out)
		}
	}
	return source
}

func TestInRunAPTStallPolicy(t *testing.T) {
	source := patchedRuntimeDir(t)
	dockerfile, err := os.ReadFile(filepath.Join(source, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dockerfile), "apt_get()") || strings.Count(string(dockerfile), "nvkr_ubuntu_apt update --error-on=any") != 2 || strings.Count(string(dockerfile), "nvkr_ubuntu_apt install --yes --no-install-recommends") != 2 {
		t.Fatal("both Dockerfile APT stages must use the shared helper without overriding it")
	}
	if !strings.Contains(string(dockerfile), "        reprepro \\") || !strings.Contains(string(dockerfile), "command -v reprepro;") {
		t.Fatal("the runtime must install and check the signed-repository publisher's reprepro tool")
	}
	patched, err := os.ReadFile(filepath.Join(source, "ubuntu-sources.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(patched), "timeout --") || strings.Contains(string(patched), "124|137") {
		t.Fatal("whole-command timeout policy remains")
	}
	for _, step := range []string{"update", "install"} {
		for _, mirror := range []bool{false, true} {
			for _, tc := range []struct {
				name, behavior   string
				status, attempts int
			}{
				{"success", "success", 0, 1}, {"failure", "failure", 42, 3},
				{"recovered", "recovered", 0, 3}, {"APT stall", "stall", 100, 3},
				{"status 124", "status124", 124, 3}, {"status 137", "status137", 137, 3},
			} {
				t.Run(fmt.Sprintf("%s/mirror=%t/%s", step, mirror, tc.name), func(t *testing.T) {
					dir := t.TempDir()
					var secret *string
					location := "https://mirror.example/synthetic-secret"
					if mirror {
						secret = &location
					}
					// Redirect the package executable, retaining the actual retry logic.
					helper := ubuntuHelperFrom(t, []byte(strings.ReplaceAll(string(patched), "/usr/bin/apt-get", `"$TEST_ROOT/apt-get"`)), secret)
					apt := `#!/bin/sh
[ "$DEBIAN_FRONTEND" = noninteractive ] || exit 90
[ "$1 $2 $3 $4 $5 $6" = '-o Acquire::Retries=5 -o Acquire::http::Timeout=60 -o Acquire::https::Timeout=60' ] || exit 91
shift 6
[ "$#" -eq 5 ] && [ "$1" = "$TEST_STEP" ] && [ "$2" = --representative-option ] && [ "$3" = package-one ] && [ "$4" = package-two ] && [ "$5" = "two words" ] || exit 92
printf '%s\n' "$1" >> "$TEST_ROOT/calls"
printf 'APT stdout %s\n' "$TEST_DIAGNOSTIC"
printf 'APT stderr %s\n' "$TEST_DIAGNOSTIC" >&2
case "$TEST_BEHAVIOR" in
 success) exit 0 ;;
 failure) exit 42 ;;
 recovered) [ "$(wc -l < "$TEST_ROOT/calls")" -ge 3 ] && exit 0; exit 42 ;;
 stall) echo 'Connection timed out' >&2; exit 100 ;;
 status124) exit 124 ;;
 status137) exit 137 ;;
esac
`
					if err := os.WriteFile(filepath.Join(dir, "apt-get"), []byte(apt), 0700); err != nil {
						t.Fatal(err)
					}
					body := `. "$1"
sleep() { printf '%s\n' "$1" >> "$TEST_ROOT/backoffs"; }
nvkr_ubuntu_apt "$TEST_STEP" --representative-option package-one package-two "two words"
`
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, "sh", "-ec", body, "test", helper)
					cmd.WaitDelay = time.Second
					cmd.Env = append(os.Environ(), "TEST_ROOT="+dir, "TEST_STEP="+step,
						"TEST_BEHAVIOR="+tc.behavior, "TEST_DIAGNOSTIC="+map[bool]string{true: location, false: "public acquisition"}[mirror])
					out, err := cmd.CombinedOutput()
					status := 0
					if err != nil {
						exit, ok := err.(*exec.ExitError)
						if !ok {
							t.Fatalf("process error: %v: %s", err, out)
						}
						status = exit.ExitCode()
					}
					if ctx.Err() != nil {
						t.Fatalf("APT wrapper did not terminate: %s", out)
					}
					text := string(out)
					if status != tc.status {
						t.Fatalf("exit=%d want=%d: %s", status, tc.status, out)
					}
					start := "APT step=" + step + " event=start elapsed_seconds=0 exit_status=pending"
					end := regexp.MustCompile(`APT step=` + step + ` event=end elapsed_seconds=[0-9]+ exit_status=` + strconv.Itoa(tc.status) + `(?:\n|$)`)
					if !strings.Contains(text, start) || !end.MatchString(text) {
						t.Fatalf("missing step observations: %s", out)
					}
					if strings.Contains(text, "Connection timed out") != (tc.status == 100 && !mirror) {
						t.Fatalf("APT stall diagnostic mismatch: %s", out)
					}
					if strings.Contains(text, "synthetic-secret") || strings.Contains(text, "https://") {
						t.Fatalf("mirror disclosure: %s", out)
					}
					for _, stream := range []string{"APT stdout", "APT stderr"} {
						if strings.Contains(text, stream) == mirror {
							t.Fatalf("mirror=%t output mismatch: %s", mirror, out)
						}
					}
					calls, err := os.ReadFile(filepath.Join(dir, "calls"))
					if err != nil {
						t.Fatal(err)
					}
					if strings.Count(string(calls), step+"\n") != tc.attempts {
						t.Fatalf("attempts: %s", calls)
					}
					backoffs, _ := os.ReadFile(filepath.Join(dir, "backoffs"))
					want := ""
					if tc.attempts == 3 {
						want = "15\n30\n"
					}
					if string(backoffs) != want {
						t.Fatalf("backoffs=%q want=%q", backoffs, want)
					}
					if _, err := os.Stat(filepath.Join(filepath.Dir(helper), "apt.log")); !os.IsNotExist(err) {
						t.Fatalf("APT log retained: %v", err)
					}
				})
			}
		}
	}

	t.Run("unsupported step", func(t *testing.T) {
		private := "https://mirror.example/synthetic-secret"
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		// Keep a broken allowlist from invoking the host's package manager.
		body := `. "$1"
apt_get() { echo 'unexpected APT invocation' >&2; return 93; }
nvkr_ubuntu_apt "$2"
`
		cmd := exec.CommandContext(ctx, "sh", "-ec", body, "test", ubuntuHelperFrom(t, patched, nil), private)
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 || string(out) != "unsupported APT step\n" {
			t.Fatalf("unsupported APT step was not refused before logging or APT: %v: %s", err, out)
		}
	})
}
