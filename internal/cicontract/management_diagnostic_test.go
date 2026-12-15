// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
)

// Exercise the real diagnostic's helper arguments with distinguishable pins.
// Shell shims replace host admission, downloads and YAML lookup; this is command
// routing and fixture checksum coverage, not native execution or artifact authentication evidence.
func TestManagementDiagnosticNativePinSelection(t *testing.T) {
	for _, stage := range []string{"acquisition", "version", "digest mismatch"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			scripts := filepath.Join(root, "scripts")
			for _, name := range []string{"check-management-arm64-diagnostic.sh", "prepare-management-check-inputs.sh", "check-management-catalog.sh"} {
				putFixture(t, filepath.Join(scripts, name), string(readFile(t, "../../scripts/"+name)), 0o700)
			}
			const executable = "#!/bin/sh\necho called > \"$VERSION_CALL\"\necho \"aicr version 1.0.0 fixture\"\n"
			fixture := filepath.Join(root, "fixture-aicr")
			contents := executable
			if stage == "digest mismatch" {
				contents += "# changed bytes\n"
			}
			putFixture(t, fixture, contents, 0o700)
			pins := filepath.Join(root, "inputs/catalogs/management-clusters/pins.lock.yaml")
			putFixture(t, pins, fmt.Sprintf(`{"pins":{"helm":{"tag":"v3.0.0"},
"version-control":{"tag":"v1.0.0","tools":[{"platform":"linux/arm64","url":"https://original.invalid/tool.tgz","format":"tar-gzip","executablePath":"aicr","executableDigest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}]},
"management-aicr":{"tag":"v9.0.0","tools":[{"platform":"linux/amd64","url":"https://amd64.invalid/tool.tgz","format":"tar-gzip","executablePath":"aicr","executableDigest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},{"platform":"linux/arm64","url":"https://arm64.invalid/tool.tgz","format":"tar-gzip","executablePath":"aicr","executableDigest":"sha256:%x"}]}
}}`, sha256.Sum256([]byte(executable))), 0o600)
			putFixture(t, filepath.Join(bin, "uname"), "#!/bin/sh\nif [ \"$1\" = -s ]; then echo Linux; else echo aarch64; fi\n", 0o700)
			putFixture(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$EXPECTED_SHA\"\n", 0o700)
			putFixture(t, filepath.Join(bin, "curl"), "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$DOWNLOAD_CALL\"\nexit 23\n", 0o700)
			// Preserve distinct fixture values while keeping this test independent
			// of a local yq installation. Real jq still parses the resulting pin.
			putFixture(t, filepath.Join(bin, "yq"), `#!/bin/sh
# The Helm control gets a real tag; the shimmed executable reports another.
case "$*" in
  *'.pins.helm.tag'*) exec jq -er '.pins.helm.tag' "$FIXTURE_PINS";;
esac
if [ -n "${SOURCE:-}" ]; then
  exec jq -c --arg pin "$SOURCE" --arg platform "$PLATFORM" '.pins[$pin].tools | map(select(.platform == $platform))' "$FIXTURE_PINS"
elif [ -n "${AICR_PIN:-}" ]; then
  exec jq -er --arg pin "$AICR_PIN" '.pins[$pin].tag' "$FIXTURE_PINS"
else
  # These simple lookup expressions are shared by jq and yq. Honor the
  # requested pin instead of silently substituting the ARM64 evidence object.
  while [ "$#" -gt 2 ]; do shift; done
  exec jq -c "$1" "$FIXTURE_PINS"
fi
`, 0o700)
			for _, name := range []string{"timeout", "patch"} {
				putFixture(t, filepath.Join(bin, name), "#!/bin/sh\nexit 0\n", 0o700)
			}
			putFixture(t, filepath.Join(bin, "helm"), "#!/bin/sh\necho helm-version-control\n", 0o700)
			putFixture(t, filepath.Join(root, "runner", "placeholder"), "", 0o600)
			if stage != "acquisition" {
				// Preparation is covered separately above. Here it supplies an
				// executable reporting the control version, not the selected source version.
				putFixture(t, filepath.Join(scripts, "prepare-management-check-inputs.sh"), `#!/bin/sh
mkdir -p "$1/bin" "$1/charts"
cp "$AICR_FIXTURE" "$1/bin/aicr"
chmod 700 "$1/bin/aicr"
`, 0o700)
			}
			sha := strings.Repeat("a", 40)
			env := scratchGitEnv(os.Environ(),
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"EXPECTED_SHA="+sha, "GITHUB_SHA="+sha,
				"RUNNER_TEMP="+filepath.Join(root, "runner"),
				"EVIDENCE_ROOT="+filepath.Join(root, "evidence"),
				"GITHUB_RUN_ID=1", "GITHUB_RUN_ATTEMPT=1",
				"FIXTURE_PINS="+pins, "DOWNLOAD_CALL="+filepath.Join(root, "download"),
				"SOURCE=", "AICR_PIN=", "AICR_FIXTURE="+fixture, "VERSION_CALL="+filepath.Join(root, "version-called"))
			run := func(wantExit int, args ...string) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				command := exec.CommandContext(ctx, "bash", args...)
				command.Dir, command.Env = root, env
				var output bytes.Buffer
				command.Stdout, command.Stderr = &output, &output
				err := ownedcmd.Run(ctx, command)
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != wantExit {
					t.Fatalf("want fixture refusal %d, got %v: %s", wantExit, err, &output)
				}
				return output.String()
			}
			wantExit := 16
			if stage == "digest mismatch" {
				wantExit = 22
			}
			output := run(wantExit, filepath.Join(scripts, "check-management-arm64-diagnostic.sh"))
			if stage == "digest mismatch" {
				if !strings.Contains(output, "NVKR-E-VERIFY-FAILED: native executable digest differs") {
					t.Fatal(output)
				}
				if _, err := os.Stat(filepath.Join(root, "version-called")); !os.IsNotExist(err) {
					t.Fatalf("version check ran after digest mismatch: %v", err)
				}
				return
			}
			if stage == "acquisition" {
				if got := string(readFile(t, filepath.Join(root, "download"))); !strings.Contains(got, "https://arm64.invalid/tool.tgz") {
					t.Fatalf("diagnostic acquired wrong pin: %s", got)
				}
				run(16, filepath.Join(scripts, "prepare-management-check-inputs.sh"), filepath.Join(root, "default"), filepath.Join(root, "inputs/catalogs"), "version-control")
				if got := string(readFile(t, filepath.Join(root, "download"))); !strings.Contains(got, "https://original.invalid/tool.tgz") {
					t.Fatalf("explicit control acquired wrong pin: %s", got)
				}
			} else {
				if got := string(readFile(t, filepath.Join(root, "version-called"))); got != "called\n" {
					t.Fatalf("version marker control: %q", got)
				}
				if !strings.Contains(output, "AICR release differs from the catalog pin") {
					t.Fatalf("shared source version was not checked: %s", output)
				}
				prepared, err := filepath.Glob(filepath.Join(root, "runner", "management-arm64-inputs.*"))
				if err != nil || len(prepared) != 1 {
					t.Fatalf("prepared directory: %v, %v", prepared, err)
				}
				output = run(16, filepath.Join(scripts, "check-management-catalog.sh"),
					filepath.Join(prepared[0], "bin/aicr"), filepath.Join(prepared[0], "charts"), filepath.Join(root, "inputs/catalogs"), "version-control")
				if !strings.Contains(output, "Helm release differs from the catalog pin") || strings.Contains(output, "AICR release differs") {
					t.Fatalf("control pin must pass AICR and reach the Helm control: %s", output)
				}
			}
		})
	}
}
