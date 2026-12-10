// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packer_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func ubuntuHelper(t *testing.T, secret *string) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := os.ReadFile("ubuntu-sources.sh")
	if err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(dir, "secret")
	if secret != nil {
		if err := os.WriteFile(secretPath, []byte(*secret), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Redirect only mounted and temporary paths; execute the shipped functions.
	// Quote the root as shell data, including any spaces or single quotes.
	root := "'" + strings.ReplaceAll(filepath.ToSlash(dir), "'", "'\"'\"'") + "'"
	body := strings.NewReplacer(
		"/run/secrets/nvkr_ubuntu_snapshot_base", root+"/secret",
		"/tmp/nvkr-ubuntu-apt.log", root+"/apt.log",
	).Replace(string(raw))
	path := filepath.Join(dir, "helper.sh")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUbuntuSnapshotBaseAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		valid       bool
	}{
		{"default", "https://snapshot.ubuntu.com/ubuntu", true},
		{"mirror", "https://mirror.example:443/ubuntu/", true},
		{"length boundary", "https://mirror.example/" + strings.Repeat("a", 2025), true},
		{"too long", "https://mirror.example/" + strings.Repeat("a", 2026), false},
		{"accented host", "https://hé/x", false},
		{"accented path", "https://h/é", false},
		{"full width path", "https://h/ａ", false},
		{"empty", "", false}, {"http", "http://mirror.example/ubuntu", false},
		{"missing host", "https:///ubuntu", false},
		{"credentials", "https://user:synthetic@mirror.example/ubuntu", false},
		{"space", "https://mirror.example/a b", false},
		{"tab", "https://mirror.example/a\tb", false},
		{"newline", "https://mirror.example/ubuntu\n", false},
		{"single quote", "https://mirror.example/a'b", false},
		{"double quote", "https://mirror.example/a\"b", false},
		{"query", "https://mirror.example/ubuntu?token=synthetic", false},
		{"fragment", "https://mirror.example/ubuntu#fragment", false},
		{"escape", "https://mirror.example/a%0ab", false},
		{"backslash", "https://mirror.example/a\\b", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, shell := range []string{"sh", "/bin/bash"} {
				cmd := exec.CommandContext(t.Context(), shell, "-ec", `. "$1"; nvkr_validate_ubuntu_snapshot_base "$2"`, "test", ubuntuHelper(t, nil), tc.value)
				cmd.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8")
				out, err := cmd.CombinedOutput()
				if (err == nil) != tc.valid || (len(tc.value) > 0 && strings.Contains(string(out), tc.value)) {
					t.Fatalf("shell=%s admission valid=%t, error=%v, output=%s", shell, tc.valid, err, out)
				}
			}
		})
	}
}

func TestUbuntuBuildAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, mode, mirror, message string
		flags                       []string
	}{
		{"HTTP mirror", "snapshot", "http://mirror.example/ubuntu", "invalid Ubuntu snapshot base URL", nil},
		{"credential mirror", "snapshot", "https://user:synthetic@mirror.example/ubuntu", "invalid Ubuntu snapshot base URL", nil},
		{"archive default", "archive", "", "requires --diagnostic-local", nil},
		{"archive nightly", "archive", "", "requires --diagnostic-local", []string{"--arch", "amd64", "--nightly", "--diagnostic-local"}},
		{"archive mirror", "archive", "https://mirror.example/ubuntu", "requires --diagnostic-local", []string{"--diagnostic-local"}},
		{"unknown source", "other", "", "unsupported Ubuntu source mode", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", append([]string{"build.sh", "--check"}, tc.flags...)...)
			cmd.Env = append(os.Environ(), "NVKR_UBUNTU_SOURCE="+tc.mode, "NVKR_UBUNTU_SNAPSHOT_BASE_URL="+tc.mirror)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.message) || strings.Contains(string(out), "synthetic") {
				t.Fatalf("error=%v, output=%s", err, out)
			}
		})
	}
}

func TestUbuntuSources(t *testing.T) {
	mirror, empty, bad := "https://mirror.example/synthetic-path/", "", "https://user:synthetic@mirror.example/ubuntu"
	newline := mirror + "\n"
	for _, tc := range []struct {
		name, mode, arch, suite, stamp string
		secret                         *string
		want                           []string
		invalid                        bool
	}{
		{"snapshot AMD", "snapshot", "amd64", "resolute", "20261109T000000Z", nil, []string{"URIs: https://snapshot.ubuntu.com/ubuntu/20261109T000000Z", "Suites: resolute resolute-updates resolute-security"}, false},
		{"snapshot ARM", "snapshot", "arm64", "noble", "20261201T000000Z", nil, []string{"URIs: https://snapshot.ubuntu.com/ubuntu/20261201T000000Z", "Suites: noble noble-updates noble-security"}, false},
		{"secret mirror", "snapshot", "arm64", "noble", "20261201T000000Z", &mirror, []string{"URIs: https://mirror.example/synthetic-path/20261201T000000Z"}, false},
		{"archive AMD", "archive", "amd64", "resolute", "", nil, []string{"URIs: https://archive.ubuntu.com/ubuntu\nSuites: resolute resolute-updates", "URIs: https://security.ubuntu.com/ubuntu\nSuites: resolute-security"}, false},
		{"archive ARM", "archive", "arm64", "noble", "", nil, []string{"URIs: https://ports.ubuntu.com/ubuntu-ports\nSuites: noble noble-updates", "URIs: https://ports.ubuntu.com/ubuntu-ports\nSuites: noble-security"}, false},
		{"unknown mode", "other", "amd64", "noble", "", nil, nil, true},
		{"unknown arch", "archive", "riscv64", "noble", "", nil, nil, true},
		{"unknown suite", "archive", "amd64", "unknown", "", nil, nil, true},
		{"missing timestamp", "snapshot", "amd64", "noble", "", nil, nil, true},
		{"prefixed timestamp", "snapshot", "amd64", "noble", "x20261109T000000Z", nil, nil, true},
		{"short timestamp", "snapshot", "amd64", "noble", "2026110T000000Z", nil, nil, true},
		{"invalid timestamp", "snapshot", "amd64", "noble", "latest", nil, nil, true},
		{"empty secret", "snapshot", "amd64", "noble", "20261109T000000Z", &empty, nil, true},
		{"invalid secret", "snapshot", "amd64", "noble", "20261109T000000Z", &bad, nil, true},
		{"secret newline", "snapshot", "amd64", "noble", "20261109T000000Z", &newline, nil, true},
		{"archive with secret", "archive", "amd64", "noble", "", &mirror, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "sh", "-ec", `. "$1"; nvkr_ubuntu_sources "$2" "$3" "$4" "$5"`, "test", ubuntuHelper(t, tc.secret), tc.mode, tc.arch, tc.suite, tc.stamp)
			out, err := cmd.CombinedOutput()
			if (err != nil) != tc.invalid {
				t.Fatalf("error=%v output=%s", err, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(out), want) {
					t.Fatalf("sources lack %q: %s", want, out)
				}
			}
			if tc.invalid && (strings.Contains(string(out), "Types: deb") || strings.Contains(string(out), "synthetic")) {
				t.Fatalf("rejected input produced sources or disclosed a secret: %s", out)
			}
			if !tc.invalid && (!strings.Contains(string(out), "Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg") || strings.Contains(string(out), "Trusted:")) {
				t.Fatal("source lost signature enforcement", string(out))
			}
		})
	}
}

func TestUbuntuAPTDiagnostics(t *testing.T) {
	mirror := "https://mirror.example/synthetic-token"
	for _, secret := range []*string{nil, &mirror} {
		for _, status := range []int{0, 42} {
			t.Run(strconv.FormatBool(secret != nil)+"/"+strconv.Itoa(status), func(t *testing.T) {
				helper := ubuntuHelper(t, secret)
				cmd := exec.CommandContext(t.Context(), "sh", "-ec", `. "$1"; apt_get() { echo 'APT stdout'; echo 'APT stderr' >&2; return "$2"; }; nvkr_ubuntu_apt update "$2"`, "test", helper, strconv.Itoa(status))
				out, err := cmd.CombinedOutput()
				got := 0
				if err != nil {
					exit, ok := err.(*exec.ExitError)
					if !ok {
						t.Fatal(err)
					}
					got = exit.ExitCode()
				}
				if got != status {
					t.Fatalf("status=%d want=%d: %s", got, status, out)
				}
				for _, stream := range []string{"APT stdout", "APT stderr"} {
					if strings.Contains(string(out), stream) != (secret == nil) {
						t.Fatalf("secret=%t output=%s", secret != nil, out)
					}
				}
				if secret != nil && status != 0 && !strings.Contains(string(out), "Ubuntu package acquisition failed") {
					t.Fatalf("missing redacted error: %s", out)
				}
				if _, err := os.Stat(filepath.Join(filepath.Dir(helper), "apt.log")); !os.IsNotExist(err) {
					t.Fatalf("APT log retained: %v", err)
				}
			})
		}
	}
}

func TestUbuntuDockerfileAcquisition(t *testing.T) {
	for _, image := range []string{"nvkr-packer", "nvkr-disk-inspect"} {
		raw, err := os.ReadFile(filepath.Join("..", image, "Dockerfile"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "ARG UBUNTU_SOURCE=snapshot\n") || !strings.Contains(string(raw), "LABEL dev.nvkr.toolchain.ubuntu-source=${UBUNTU_SOURCE}") {
			t.Fatal("missing default or image source marker", image)
		}
		stages := 0
		for _, block := range strings.Split(string(raw), "\n\n") {
			if !strings.Contains(block, "nvkr_ubuntu_snapshot_base,mode=0444") {
				continue
			}
			stages++
			for _, tc := range []struct {
				name, mode, arch, failure string
				failures                  int
			}{
				{"snapshot AMD", "snapshot", "amd64", "", 0}, {"snapshot ARM", "snapshot", "arm64", "", 0},
				{"archive AMD", "archive", "amd64", "", 0}, {"archive ARM", "archive", "arm64", "", 0},
				{"update exhausted", "snapshot", "amd64", "update", 3}, {"install exhausted", "snapshot", "arm64", "install", 3},
				{"update recovered", "snapshot", "amd64", "update", 2}, {"install recovered", "snapshot", "arm64", "install", 2},
				{"archive update recovered", "archive", "arm64", "update", 2}, {"archive install exhausted", "archive", "amd64", "install", 3},
				{"unknown mode", "unknown", "amd64", "", 0},
			} {
				t.Run(image+"/"+string(rune('0'+stages))+"/"+tc.name, func(t *testing.T) {
					// Exercise overlapping prefixes and spaces even with a plain /tmp root.
					dir := filepath.Join(t.TempDir(), "var", "folders", "with spaces")
					for _, path := range []string{"etc/apt/apt.conf.d", "etc/apt/sources.list.d"} {
						if err := os.MkdirAll(filepath.Join(dir, path), 0700); err != nil {
							t.Fatal(err)
						}
					}
					mirror := "https://mirror.example/synthetic-token"
					var secret *string
					if tc.mode == "snapshot" {
						secret = &mirror
					}
					body := block[strings.Index(block, " set -eu;")+1:]
					body = strings.ReplaceAll(body, ". /tmp/nvkr-ubuntu-sources.sh", `. "$TEST_HELPER"`)
					// Replace once, and let the shell expand the quoted root as data.
					// Later replacements must not rewrite an already inserted root.
					body = strings.NewReplacer(
						"/usr/bin/apt-get", `"$TEST_ROOT"/apt-get`,
						"/etc/", `"$TEST_ROOT"/etc/`,
						"/var/", `"$TEST_ROOT"/var/`,
						"/usr/", `"$TEST_ROOT"/usr/`,
						"/boot/", `"$TEST_ROOT"/boot/`,
					).Replace(body)
					aptStub := `#!/bin/sh
[ "$DEBIAN_FRONTEND" = noninteractive ] || exit 90
[ "$1 $2 $3 $4 $5 $6" = '-o Acquire::Retries=3 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30' ] || exit 91
shift 6
printf '%s\n' "$*" >>"$TEST_ROOT/calls"
cat "$TEST_ROOT/etc/apt/sources.list.d/ubuntu.sources" >>"$TEST_ROOT/sources"
echo "$TEST_DIAGNOSTIC"
echo "$TEST_DIAGNOSTIC" >&2
n=$(cat "$TEST_ROOT/$1.count" 2>/dev/null || echo 0)
n=$((n+1)); printf '%s\n' "$n" >"$TEST_ROOT/$1.count"
if [ "$1" = "$TEST_FAILURE" ] && [ "$n" -le "$TEST_FAILURES" ]; then exit 100; fi
`
					for name, source := range map[string]string{"apt-get": aptStub, "dpkg-query": "#!/bin/sh\nexit 0\n"} {
						if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0700); err != nil {
							t.Fatal(err)
						}
					}
					prelude := `dpkg() { echo "$TARGETARCH"; }
chmod() { :; }
sha256sum() { :; }
sleep() { :; }
`

					helper := ubuntuHelper(t, secret)
					cmd := exec.CommandContext(t.Context(), "sh", "-ec", prelude+body)
					cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "UBUNTU_SOURCE="+tc.mode, "TARGETARCH="+tc.arch,
						"UBUNTU_SNAPSHOT=20261201T000000Z", "TEST_ROOT="+dir, "TEST_HELPER="+helper, "TEST_FAILURE="+tc.failure,
						"TEST_FAILURES="+strconv.Itoa(tc.failures), "TEST_DIAGNOSTIC="+map[bool]string{true: mirror, false: "public APT diagnostic"}[secret != nil])
					out, err := cmd.CombinedOutput()
					exhausted := tc.failure != "" && tc.failures == 3
					if (err != nil) != (exhausted || tc.mode == "unknown") || strings.Contains(string(out), "synthetic-token") {
						t.Fatalf("error=%v, output=%s", err, out)
					}
					if strings.Contains(string(out), "snapshot mirror override in use") != (secret != nil) {
						t.Fatalf("mirror notice mismatch: %s", out)
					}
					if tc.mode == "archive" && !strings.Contains(string(out), "public APT diagnostic") {
						t.Fatalf("missing public diagnostics: %s", out)
					}
					if exhausted && secret != nil && !strings.Contains(string(out), "Ubuntu package acquisition failed") {
						t.Fatalf("missing redacted failure: %s", out)
					}
					if _, err := os.Stat(filepath.Join(filepath.Dir(helper), "apt.log")); !os.IsNotExist(err) {
						t.Fatalf("APT log retained: %v", err)
					}
					calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
					sources, _ := os.ReadFile(filepath.Join(dir, "sources"))
					if tc.mode == "unknown" {
						if len(calls) != 0 {
							t.Fatal("unsupported mode reached APT")
						}
						return
					}
					if !strings.HasPrefix(string(calls), "update --error-on=any\n") {
						t.Fatal("update lost strict fetch admission", string(calls))
					}
					for _, command := range []string{"update", "install"} {
						want := 1
						if command == tc.failure {
							want = min(tc.failures+1, 3)
						}
						if command == "install" && exhausted && tc.failure == "update" {
							want = 0
							if strings.Contains(string(calls), "install") {
								t.Fatal("install continued after failed update")
							}
						}
						if got := strings.Count(string(calls), command+" "); got != want {
							t.Fatalf("%s attempts=%d want=%d: %s", command, got, want, calls)
						}
					}
					if tc.mode == "snapshot" && !strings.Contains(string(sources), mirror+"/20261201T000000Z") {
						t.Fatal("stage lost mirror or timestamp", string(sources))
					}
					if tc.mode == "archive" && (strings.Contains(string(sources), "snapshot.ubuntu.com") || strings.Contains(string(sources), "20261201")) {
						t.Fatal("archive stage retained snapshot sources", string(sources))
					}
					if image == "nvkr-disk-inspect" && !(exhausted && tc.failure == "update") {
						pinned := strings.Contains(string(calls), "guestfs-tools=1.52.0-2ubuntu5")
						if pinned != (tc.mode == "snapshot") || !strings.Contains(string(calls), "qemu-system-") {
							t.Fatal("package pin mode or architecture selection lost", string(calls))
						}
					}
					if !exhausted {
						if _, err := os.Stat(filepath.Join(dir, "etc/apt/sources.list.d/ubuntu.sources")); !os.IsNotExist(err) {
							t.Fatal("mirror source persisted in successful layer", err)
						}
					}
				})
			}
		}
		want := 1
		if image == "nvkr-packer" {
			want = 2
		}
		if stages != want {
			t.Fatalf("%s secret-mounted APT stages=%d, want %d", image, stages, want)
		}
	}
}

func TestUbuntuInspectorMissingSnapshot(t *testing.T) {
	raw, err := os.ReadFile("../nvkr-disk-inspect/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	var command string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "nvkr_ubuntu_sources ") {
			command = strings.TrimSuffix(strings.TrimSpace(line), `; \`)
		}
	}
	if command == "" {
		t.Fatal("missing source acquisition command")
	}
	for _, mode := range []string{"snapshot", "archive"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sources")
			body := strings.ReplaceAll(command, "/etc/apt/sources.list.d/ubuntu.sources", `"$3"`)
			cmd := exec.CommandContext(t.Context(), "sh", "-euc", `. "$1"; unset UBUNTU_SNAPSHOT; UBUNTU_SOURCE="$2"; TARGETARCH=amd64; `+body, "test", ubuntuHelper(t, nil), mode, path)
			out, err := cmd.CombinedOutput()
			if mode == "snapshot" {
				if err == nil || !strings.Contains(string(out), "invalid Ubuntu snapshot timestamp") {
					t.Fatalf("error=%v output=%s", err, out)
				}
			} else if err != nil {
				t.Fatalf("error=%v output=%s", err, out)
			}
		})
	}
}
