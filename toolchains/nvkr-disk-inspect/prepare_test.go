// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package diskinspect_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativePreparationUsesForegroundInspectorLog(t *testing.T) {
	script, err := os.ReadFile("../../scripts/prepare-native-toolchains.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(script)
	if strings.Contains(text, "2> >(") {
		t.Fatal("inspector log writes must not escape the joined build/load pipeline")
	}
	if !strings.Contains(text, `2>"${output}/inspector-build.log" | timeout`) {
		t.Fatal("inspector build must retain its foreground failure log")
	}
}

func TestNativePreparationRejectsUnsupportedHostBeforeBuild(t *testing.T) {
	script, err := filepath.Abs("../../scripts/prepare-native-toolchains.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, arch, system, machine, message string }{
		{"unknown architecture", "riscv64", "Linux", "x86_64", "usage:"},
		{"macOS host", "arm64", "Darwin", "arm64", "native Linux"},
		{"ARM on AMD", "arm64", "Linux", "x86_64", "cross-architecture"},
		{"AMD on ARM", "amd64", "Linux", "aarch64", "cross-architecture"},
		{"unknown host machine", "amd64", "Linux", "riscv64", "unsupported native host architecture"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bin := t.TempDir()
			uname := "#!/bin/sh\ncase \"$1\" in -s) echo " + test.system + ";; -m) echo " + test.machine + ";; *) exit 1;; esac\n"
			if err := os.WriteFile(filepath.Join(bin, "uname"), []byte(uname), 0700); err != nil {
				t.Fatal(err)
			}
			command := exec.CommandContext(t.Context(), "bash", script, test.arch)
			command.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
			out, err := command.CombinedOutput()
			if err == nil || !strings.Contains(string(out), test.message) {
				t.Fatalf("got %s, %v", out, err)
			}
		})
	}
}

func TestNativePreparationRejectsSourceAndOptionalInputsBeforeBuild(t *testing.T) {
	script, err := filepath.Abs("../../scripts/prepare-native-toolchains.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, gitStatus, variable, value, message string }{
		{"dirty source", " M file", "", "", "clean source checkout"},
		{"missing CA", "", "NVKR_BUILD_CA_BUNDLE", "/nonexistent/nvkr-build-ca", "CA bundle is not a regular file"},
		{"missing archives", "", "NVKR_BUILD_ARCHIVES", "/nonexistent/nvkr-archives", "archive context is not a directory"},
		{"HTTP mirror", "", "NVKR_UBUNTU_SNAPSHOT_BASE_URL", "http://mirror.example/ubuntu", "invalid Ubuntu snapshot base URL"},
		{"credential mirror", "", "NVKR_UBUNTU_SNAPSHOT_BASE_URL", "https://user:synthetic@mirror.example/ubuntu", "invalid Ubuntu snapshot base URL"},
		{"archive", "", "NVKR_UBUNTU_SOURCE", "archive", "refuses non-snapshot"},
		{"unknown source", "", "NVKR_UBUNTU_SOURCE", "unknown", "refuses non-snapshot"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bin := t.TempDir()
			for name, body := range map[string]string{
				"uname":  "#!/bin/sh\ncase \"$1\" in -s) echo Linux;; -m) echo x86_64;; esac\n",
				"git":    "#!/bin/sh\nprintf '%s' '" + test.gitStatus + "'\n",
				"docker": "#!/bin/sh\necho BUILD-MUST-NOT-START\nexit 99\n",
			} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.CommandContext(t.Context(), "bash", script, "amd64")
			command.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "NVKR_BUILD_CA_BUNDLE=", "NVKR_BUILD_ARCHIVES=", "NVKR_UBUNTU_SOURCE=", "NVKR_UBUNTU_SNAPSHOT_BASE_URL=")
			if test.variable != "" {
				command.Env = append(command.Env, test.variable+"="+test.value)
			}
			out, err := command.CombinedOutput()
			if err == nil || !strings.Contains(string(out), test.message) || strings.Contains(string(out), "BUILD-MUST-NOT-START") {
				t.Fatalf("unsafe preparation admission: %s / %v", out, err)
			}
		})
	}
}

func TestNativePreparationSnapshotWiring(t *testing.T) {
	for _, tc := range []struct {
		name, snapshot, mirror string
		valid                  bool
	}{
		{"locked default", "20261109T000000Z", "", true},
		{"changed lock with mirror", "20261201T000000Z", "https://mirror.example/synthetic-token", true},
		{"invalid snapshot", "latest", "", false},
		{"empty snapshot", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(path, body string) {
				t.Helper()
				full := filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, path := range []string{"scripts/prepare-native-toolchains.sh", "toolchains/nvkr-packer/ubuntu-sources.sh", ".go-version"} {
				raw, err := os.ReadFile(filepath.Join("../..", path))
				if err != nil {
					t.Fatal(err)
				}
				write(path, string(raw))
			}
			write("toolchains/nvkr-disk-inspect/toolchain.lock.json", `{"ubuntuSnapshot":"`+tc.snapshot+`"}`)
			write("toolchains/nvkr-packer/build.sh", "#!/bin/sh\nprintf '%s' \"${NVKR_UBUNTU_SNAPSHOT_BASE_URL:-}\" > packer-env\n")
			for name, body := range map[string]string{
				"uname":   "case \"$1\" in -s) echo Linux;; -m) echo x86_64;; esac",
				"git":     "exit 0",
				"go":      `case "$1" in env) printf 'go%s\n' "$(cat .go-version)";; build) echo helper > bin/nvkr-disk-inspect-amd64;; *) exit 99;; esac`,
				"timeout": `shift 3; exec "$@"`,
				"docker": `case "$1 $2" in
  'info --format') echo linux/amd64;;
  'buildx build')
    printf '%s\n' "$*" > inspector-args
    cmp toolchains/nvkr-packer/ubuntu-sources.sh .nvkr/native-toolchains/amd64/context/toolchains/nvkr-packer/ubuntu-sources.sh || exit 98
    echo 'context copied' > context-checked
    exit 73;;
  'load ') cat >/dev/null;;
  *) exit 99;; esac`,
			} {
				write("stubs/"+name, "#!/bin/sh\n"+body+"\n")
			}
			cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "scripts/prepare-native-toolchains.sh"), "amd64")
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(root, "stubs")+":"+os.Getenv("PATH"),
				"NVKR_BUILD_ARCHIVES=", "NVKR_BUILD_CA_BUNDLE=", "NVKR_UBUNTU_SOURCE=snapshot", "NVKR_UBUNTU_SNAPSHOT_BASE_URL="+tc.mirror)
			out, err := cmd.CombinedOutput()
			if err == nil || strings.Contains(string(out), "synthetic-token") {
				t.Fatalf("expected stopped build, error=%v output=%s", err, out)
			}
			args, readErr := os.ReadFile(filepath.Join(root, "inspector-args"))
			if !tc.valid {
				if !os.IsNotExist(readErr) {
					t.Fatal("invalid timestamp reached build", string(args), readErr)
				}
				return
			}
			if readErr != nil {
				t.Fatal("inspector did not reach build", readErr, string(out))
			}
			for _, required := range []string{"--build-arg UBUNTU_SNAPSHOT=" + tc.snapshot, "--build-arg UBUNTU_SOURCE=snapshot"} {
				if !strings.Contains(string(args), required) {
					t.Fatal("build lost lock selection", string(args))
				}
			}
			sourceLog, err := os.ReadFile(filepath.Join(root, ".nvkr/native-toolchains/amd64/ubuntu-source.log"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(sourceLog), "Ubuntu source mode: snapshot") ||
				strings.Contains(string(sourceLog), "snapshot mirror override in use") != (tc.mirror != "") ||
				strings.Contains(string(sourceLog), "synthetic-token") {
				t.Fatalf("source log lost mode or disclosed mirror: %s", sourceLog)
			}
			secret := "--secret id=nvkr_ubuntu_snapshot_base,env=NVKR_UBUNTU_SNAPSHOT_BASE_URL"
			if strings.Contains(string(args), secret) != (tc.mirror != "") || strings.Contains(string(args), "synthetic-token") {
				t.Fatal("secret binding lost or disclosed", string(args))
			}
			forwarded, err := os.ReadFile(filepath.Join(root, "packer-env"))
			if err != nil || string(forwarded) != tc.mirror {
				t.Fatal("Packer did not inherit mirror input", err)
			}
			if _, err := os.Stat(filepath.Join(root, "context-checked")); err != nil {
				t.Fatal("source helper missing from inspector context", err)
			}
		})
	}
}

func TestNativePreparationMissingJQ(t *testing.T) {
	script, err := filepath.Abs("../../scripts/prepare-native-toolchains.sh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	dirname, err := exec.LookPath("dirname")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirname, filepath.Join(bin, "dirname")); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"uname": "case \"$1\" in -s) echo Linux;; -m) echo x86_64;; esac",
		"git":   "exit 0", "docker": "exit 99",
		"go": "echo COMPILER-MUST-NOT-START; exit 99",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "/bin/bash", script, "amd64")
	cmd.Env = append(os.Environ(), "PATH="+bin, "NVKR_UBUNTU_SOURCE=snapshot", "NVKR_UBUNTU_SNAPSHOT_BASE_URL=", "NVKR_BUILD_CA_BUNDLE=", "NVKR_BUILD_ARCHIVES=")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "required preparation tool is missing: jq") || strings.Contains(string(out), "COMPILER-MUST-NOT-START") {
		t.Fatalf("error=%v output=%s", err, out)
	}
}
