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

func TestManagementFetch(t *testing.T) {
	const gitFetch = `fetch_git_tree nvke-helm "$PWD/source" https://github.com/example/fixture abc chart`
	const helmFetch = `fetch_nktp_dependencies "$PWD"`
	const connection = "fatal: unable to access 'https://github.com/example/fixture': Failed to connect to github.com port 443 after 23 ms: Couldn't connect to server"
	const promisor = "fatal: could not fetch abc from promisor remote"
	for _, tc := range []struct {
		name, command, diagnostic string
		status, wantExit          int
		wantMessage, delays       string
	}{
		{"silent checkout timeout", gitFetch, "", 124, 31, "NVKR-E-TIMEOUT: timed out fetching nvke-helm (attempt 3/3)", "12"},
		{"missing object", gitFetch, promisor, 128, 20, "NVKR-E-FETCH-FAILED", ""},
		{"mixed errors", gitFetch, connection + "\nfatal: authentication failed", 128, 20, "NVKR-E-FETCH-FAILED", ""},
		{"connection recovers", gitFetch, connection + "\n" + promisor, 128, 0, "NVKR-E-UNAVAILABLE", "1"},
		{"header timeout", helmFetch, `Error: could not download https://example.invalid/chart.tgz: Get "https://example.invalid/chart.tgz": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`, 1, 0, "timed out fetching management-nktp dependencies (attempt 1/3)", "1"},
		{"bad lock", helmFetch, "Error: the lock file is out of sync with Chart.yaml", 1, 20, "NVKR-E-FETCH-FAILED", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			putFixture(t, filepath.Join(root, "management-fetch.sh"), string(readFile(t, "../../scripts/management-fetch.sh")), 0o600)
			putFixture(t, filepath.Join(root, "timeout"), `#!/bin/sh
[ "$1 $2" = "--kill-after=10s 180s" ] || exit 99
shift 2
exec "$@"
`, 0o700)
			putFixture(t, filepath.Join(root, "sleep"), "#!/bin/sh\nprintf %s \"$1\" >> \"$RUNNER_TEMP/delays\"\n", 0o700)
			putFixture(t, filepath.Join(root, "delays"), "", 0o600)
			writeFile(t, filepath.Join(root, "nktp/Chart.lock"))
			writeFile(t, filepath.Join(root, "nvcb/chart/Chart.yaml"))
			const fake = `#!/bin/sh
set -eu
case "$*" in
  "fetch -q --filter=blob:none --depth 1 origin abc") touch fetched; exit 0 ;;
  "-c core.hooksPath=/dev/null checkout -q --detach FETCH_HEAD") test -f fetched ;;
  "dependency build nktp --skip-refresh") test -f nktp/Chart.lock; test -f nvcb/chart/Chart.yaml; echo "Saving charts" ;;
  *) exit 0 ;;
esac
test ! -e partial
echo attempt >> "$RUNNER_TEMP/calls"
if [ "$RECOVER" = true ] && [ -s "$RUNNER_TEMP/delays" ]; then touch complete; exit 0; fi
touch partial
printf '%s' "$DIAGNOSTIC" >&2
exit "$STATUS"
`
			for _, tool := range []string{"git", "helm"} {
				putFixture(t, filepath.Join(root, tool), fake, 0o700)
			}
			step := mergeGateStep{Run: `set -Eeu
trap 'echo "management catalog check failed"; exit 16' ERR
source ./management-fetch.sh
dir=$(` + tc.command + `) || exit $?
test -f "$dir/complete"
`}
			out, code := runMergeGateStep(t, step, root, []string{
				"DIAGNOSTIC=" + tc.diagnostic, fmt.Sprintf("STATUS=%d", tc.status), fmt.Sprintf("RECOVER=%t", tc.wantExit == 0),
			})
			calls := string(readFile(t, filepath.Join(root, "calls")))
			delays := string(readFile(t, filepath.Join(root, "delays")))
			if code != tc.wantExit || !strings.Contains(out, tc.wantMessage) || strings.Contains(out, "management catalog check failed") ||
				delays != tc.delays || calls != strings.Repeat("attempt\n", 1+len(tc.delays)) {
				t.Fatalf("exit %d, attempts %q, delays %q: %s", code, calls, delays, out)
			}
		})
	}
}

// Exercise the real diagnostic's helper arguments with distinguishable pins.
// Shell shims replace host admission, downloads and YAML lookup; this is command
// routing and fixture checksum coverage, not native execution or artifact authentication evidence.
func TestManagementDiagnosticNativePinSelection(t *testing.T) {
	for _, stage := range []string{"acquisition", "version", "digest mismatch"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			scripts := filepath.Join(root, "scripts")
			for _, name := range []string{"check-management-arm64-diagnostic.sh", "prepare-management-check-inputs.sh", "management-fetch.sh", "check-management-catalog.sh"} {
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
