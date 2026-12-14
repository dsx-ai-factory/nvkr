// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func guestInventoryPatchScript(t *testing.T) (string, string) {
	t.Helper()
	raw, err := os.ReadFile("../../../inputs/catalogs/node-images/patches/guest-syft.patch")
	if err != nil {
		t.Fatal(err)
	}
	patch := string(raw)
	_, added, ok := strings.Cut(patch, "+++ b/os-image/packer/scripts/guest-inventory.sh\n")
	if !ok {
		t.Fatal("missing shared guest script")
	}
	var script strings.Builder
	for _, line := range strings.Split(added, "\n") {
		if strings.HasPrefix(line, "+") {
			script.WriteString(line[1:] + "\n")
		}
	}
	return patch, script.String()
}

// Controlled commands exercise staging, configuration and the pre-download
// boundary. They do not establish actual guest isolation or native Syft behavior.
func TestGuestInventoryProvisionerBoundaries(t *testing.T) {
	patch, source := guestInventoryPatchScript(t)
	if strings.Count(patch, `+      "NVKR_GUEST_ACTION=scan"`) != 2 || strings.Count(patch, `+      "NVKR_GUEST_ACTION=cleanup"`) != 2 || strings.Count(patch, `+    source      = "/var/tmp/nvkr-guest-scan/guest.cdx.json"`) != 2 {
		t.Fatal("both disk templates must use the shared scan before downloading its report")
	}
	for _, tc := range []struct {
		name    string
		size    int64
		fault   string
		success bool
	}{
		{"small", 1, "", true}, {"exact cap", 32 << 20, "", true}, {"one byte over", (32 << 20) + 1, "", false},
		{"empty", 0, "", false}, {"changed installed scanner", 1, "digest", false}, {"preexisting staging", 1, "existing", false},
		{"symlink report", 1, "report-symlink", false}, {"nonnumeric size", 1, "stat", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			stage, upload := filepath.Join(root, "nvkr-guest-scan"), filepath.Join(root, "nvkr-syft")
			write := func(name, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0755); err != nil {
					t.Fatal(err)
				}
			}
			// The explicit -c path and cleared environment defeat ambient config.
			scanner := fmt.Sprintf(`#!/bin/sh
set -eu
test "$1" = -c
test "$(cat "$2")" = '{}'
test -z "${SYFT_CONFIG:-}"
test "$SYFT_CACHE_DIR" = '%s/cache'
test "$HOME" = '%s'
test "$SYFT_CHECK_FOR_APP_UPDATE" = false
test "$SYFT_JAVA_USE_NETWORK" = false
test "$SYFT_GOLANG_SEARCH_REMOTE_LICENSES" = false
for arg do report=${arg#cyclonedx-json@1.5=}; done
dd if=/dev/null of="$report" bs=1 seek=%d 2>/dev/null
`, stage, stage, tc.size)
			write("nvkr-syft", scanner)
			if tc.fault == "report-symlink" {
				scanner += "mv \"$report\" \"$report.target\"\nln -s \"$report.target\" \"$report\"\n"
				write("nvkr-syft", scanner)
			}
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(scanner)))
			if tc.fault == "digest" {
				digest = strings.Repeat("0", 64)
			}
			write("sudo", `#!/bin/sh
set -eu
case "$1" in
  unshare) shift; test "$1" = --net; shift; exec "$@" ;;
  stat) shift; test "$1 $2" = '-c %s'; if [ "${NVKR_TEST_FAULT:-}" = stat ]; then echo invalid; else wc -c < "$3" | tr -d '[:space:]'; fi ;;
  sha256sum) shift; exec shasum -a 256 "$@" ;;
  fstrim) exit 0 ;;
  *) exec "$@" ;;
esac
`)
			write("provision.sh", strings.NewReplacer("/var/tmp/nvkr-guest-scan", stage, "/var/tmp/nvkr-syft", upload).Replace(source))
			if tc.fault == "existing" {
				if err := os.Mkdir(stage, 0755); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.CommandContext(t.Context(), "sh", filepath.Join(root, "provision.sh"))
			command.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "SYFT_CONFIG=ambient.yaml", "NVKR_GUEST_ACTION=scan", "NVKR_GUEST_SCANNER_SHA256="+digest, "NVKR_TEST_FAULT="+tc.fault)
			raw, err := command.CombinedOutput()
			if (err == nil) != tc.success {
				t.Fatalf("scan: %v: %s", err, raw)
			}
			if !tc.success {
				return
			}
			info, err := os.Stat(filepath.Join(stage, "guest.cdx.json"))
			if err != nil || info.Size() != tc.size {
				t.Fatalf("report boundary: %v", err)
			}
			// Cleanup must preserve unrelated cache bytes, including a symlink target.
			if info, err := os.Stat(filepath.Join(stage, "cache")); err != nil || info.Mode().Perm() != 0700 {
				t.Fatalf("cache must be private: %v, %v", info, err)
			}
			cache := filepath.Join(root, "existing-cache")
			write("existing-cache", "untouched")
			if err := os.Symlink(cache, filepath.Join(stage, "cache", "external")); err != nil {
				t.Fatal(err)
			}
			command = exec.CommandContext(t.Context(), "sh", filepath.Join(root, "provision.sh"))
			command.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "NVKR_GUEST_ACTION=cleanup")
			if raw, err := command.CombinedOutput(); err != nil {
				t.Fatalf("cleanup: %v: %s", err, raw)
			}
			for _, path := range []string{stage, upload} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("cleanup retained %s: %v", path, err)
				}
			}
			if raw, err := os.ReadFile(cache); err != nil || string(raw) != "untouched" {
				t.Fatal("cleanup changed unrelated cache")
			}
		})
	}
}

func TestGuestInventoryShutdownRemovesExactBuildKey(t *testing.T) {
	patch, _ := guestInventoryPatchScript(t)
	var commands []string
	for _, line := range strings.Split(patch, "\n") {
		if !strings.HasPrefix(line, "+  shutdown_command = ") {
			continue
		}
		var command string
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "+  shutdown_command = ")), &command); err != nil {
			t.Fatal(err)
		}
		commands = append(commands, command)
	}
	if len(commands) != 2 || commands[0] != commands[1] {
		t.Fatal("plain and FDE shutdown cleanup differ")
	}
	for _, scenario := range []string{"regular", "directory symlink", "key symlink", "absent", "unlink failure"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			ssh := filepath.Join(root, ".ssh")
			key := filepath.Join(ssh, "authorized_keys")
			target := filepath.Join(root, "target")
			if err := os.Mkdir(target, 0755); err != nil {
				t.Fatal(err)
			}
			if scenario == "directory symlink" {
				if err := os.Symlink(target, ssh); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(ssh, 0755); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "key symlink":
				if err := os.WriteFile(filepath.Join(target, "key"), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(target, "key"), key); err != nil {
					t.Fatal(err)
				}
			case "unlink failure":
				if err := os.Mkdir(key, 0755); err != nil {
					t.Fatal(err)
				}
			case "absent":
			default:
				if err := os.WriteFile(key, []byte("build-key"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for name, script := range map[string]string{"sudo": "#!/bin/sh\nexec \"$@\"\n", "shutdown": "#!/bin/sh\ntouch \"$SHUTDOWN_MARKER\"\n"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(script), 0755); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(root, "shutdown-called")
			command := exec.CommandContext(t.Context(), "sh", "-c", strings.ReplaceAll(commands[0], "/home/ubuntu/.ssh/authorized_keys", key))
			command.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "SHUTDOWN_MARKER="+marker)
			raw, err := command.CombinedOutput()
			if scenario == "unlink failure" {
				if err == nil {
					t.Fatal("cleanup failure permitted shutdown")
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatal("failed cleanup reached shutdown")
				}
				return
			}
			if err != nil {
				t.Fatalf("shutdown cleanup: %v: %s", err, raw)
			}
			if _, err := os.Lstat(key); !os.IsNotExist(err) {
				t.Fatalf("key retained: %v", err)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatal("successful cleanup did not reach shutdown", err)
			}
			if scenario == "key symlink" {
				if raw, err := os.ReadFile(filepath.Join(target, "key")); err != nil || string(raw) != "keep" {
					t.Fatal("key symlink target was changed")
				}
			}
		})
	}
}
