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
	// Run the preparation script with its own ERR trap. Supply only enough
	// catalog and tool data to reach the network calls without a Linux host.
	const fixtures = `
set -- "$PWD/out" "$PWD"
sha=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
fixture_digest=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
uname() { if [[ $1 == -s ]]; then echo Linux; else echo aarch64; fi; }
curl() { :; }
patch() { :; }
sha256sum() {
  # Only the fake downloads use inline checksums. Check the chart files for real.
  if [[ $1 == -c && $2 == - ]]; then cat >/dev/null; else LC_ALL=C command sha256sum "$@"; fi
}
tar() { touch "$5/tool"; }
yq() {
  case "$*" in
    *'.tools '*) echo "[{\"url\":\"https://example.invalid/tool\",\"format\":\"tar-gzip\",\"executablePath\":\"tool\",\"archiveDigest\":\"$fixture_digest\",\"executableDigest\":\"$fixture_digest\"}]" ;;
    *'.artifacts['*) echo "{\"tag\":\"1\",\"digests\":{\"amd64\":\"$fixture_digest\",\"arm64\":\"$fixture_digest\"},\"chart\":{\"repository\":\"oci://example.invalid\",\"name\":\"test\"}}" ;;
    *'.repo '*) echo https://github.com/example/fixture ;;
    *'.commitVersion '*|*'.version '*) echo 1.0.0 ;;
    *'.commit '*|*'.treeHash '*) echo "$sha" ;;
    *'.tag '*) if [[ $SOURCE == nvke-provisioned-provider ]]; then echo "$sha"; else echo v1.0.0; fi ;;
    *'.tagPrefix '*) : ;;
    *'.dependencies '*) echo 0 ;;
    *'.name '*postgresql*) echo postgresql ;;
    *'.name '*provider*) echo cluster-api-provider-provisioned ;;
    *'.name '*) echo test ;;
    *Chart.lock*) echo '{"dependencies":[{"repository":"https://example.invalid"}]}' ;;
    *) echo '{"components":{"nvke-controller-chart":{"patches":[{"name":"test","sha256":"'"$fixture_digest"'"}]}}}' ;;
  esac
}
git() {
  if [[ $1 == -C ]]; then
    [[ -d $2 ]] || return 99
    if [[ -f $2/complete ]]; then echo recovered; else echo "$sha"; fi
  fi
}
sleep() { printf %s "$1" >> "$RUNNER_TEMP/delays"; }
timeout() {
  [[ $1 == --kill-after=10s && $2 == *s && ${2%s} -gt 0 && ${2%s} -le 180 ]] || return 99
  local budget=${2%s}
  shift 2
  if [[ $1 == git ]]; then echo "Git output must not become part of the path"; fi
  local operation
  case "$*" in
    "git fetch -q --filter=blob:none --depth 1 origin $sha")
      # Advance Bash's clock without sleeping. Checkout must share this deadline.
      fetch_budget=$budget
      SECONDS=$((SECONDS + 7))
      operation=fetch ;;
    "git sparse-checkout set --cone "*) return 0 ;;
    "git -c core.hooksPath=/dev/null checkout -q --detach FETCH_HEAD")
      (( budget <= fetch_budget - 7 )) || return 99
      mkdir -p nktp nvcb/chart
      echo 'name: nktp' > nktp/Chart.yaml
      echo 'dependencies: []' > nktp/Chart.lock
      operation=checkout ;;
    "helm dependency build nktp --skip-refresh")
      [[ -d nktp && -d nvcb/chart ]] || return 99
      echo "Saving charts"; operation=dependencies ;;
    "helm pull "*)
      # This call runs outside the substitutions that clear ERR themselves.
      [[ -z $(trap -p ERR) ]] || return 99
      touch "$out/downloads/test-1.tgz"; operation=pull ;;
    "helm repo add "*) operation=repo ;;
    "helm package "*) touch "$out/downloads/test-1.0.0.tgz" "$out/downloads/postgresql-1.0.0.tgz"; return 0 ;;
    "bash "*/hack/package-chart.sh*) touch "$out/downloads/cluster-api-provider-provisioned-1.0.0.tgz"; return 0 ;;
    *) return 99 ;;
  esac
  [[ $operation == "$FAIL_AT" ]] || return 0
  [[ ! -f partial ]] || return 99
  echo attempt >> "$RUNNER_TEMP/calls"
  if [[ $RECOVER == true && -s $RUNNER_TEMP/delays ]]; then
    if [[ $operation == dependencies ]]; then echo changed >> nktp/Chart.lock; else touch complete; fi
    return 0
  fi
  touch partial
  printf '%s' "$DIAGNOSTIC" >&2
  return "$STATUS"
}
`
	script := string(readFile(t, "../../scripts/prepare-management-check-inputs.sh"))
	const connection = "fatal: unable to access 'https://github.com/example/fixture': Failed to connect to github.com port 443 after 23 ms: Couldn't connect to server"
	const promisor = "fatal: could not fetch abc from promisor remote"
	const header = `could not download https://example.invalid/chart.tgz: Get "https://example.invalid/chart.tgz": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`
	for _, tc := range []struct {
		name, stage, diagnostic string
		status, wantExit        int
		wantMessage, delays     string
	}{
		{"silent checkout timeout", "checkout", "", 124, 31, "NVKR-E-TIMEOUT: timed out fetching capnico (attempt 3/3)", "12"},
		{"forced kill", "checkout", "", 137, 31, "timed out fetching capnico (attempt 3/3)", "12"},
		{"silent failure", "checkout", "", 1, 20, "NVKR-E-FETCH-FAILED", ""},
		{"missing object", "checkout", promisor, 128, 20, "NVKR-E-FETCH-FAILED", ""},
		{"mixed errors", "fetch", connection + "\nfatal: authentication failed", 128, 20, "NVKR-E-FETCH-FAILED", ""},
		{"permanent refusal", "fetch", "fatal: unable to access 'https://github.com/example/fixture': Failed to connect to github.com port 443: Permission denied", 128, 20, "NVKR-E-FETCH-FAILED", ""},
		{"pack truncated", "fetch", "error: RPC failed; curl 18 transfer closed with 219 bytes remaining to read\nerror: 209 bytes of body are still expected\nfetch-pack: unexpected disconnect while reading sideband packet\nfatal: protocol error: bad pack header", 128, 30, "connection failed fetching capnico (attempt 3/3)", "12"},
		{"connection exhaustion", "fetch", connection, 128, 30, "NVKR-E-UNAVAILABLE: connection failed fetching capnico (attempt 3/3)", "12"},
		// Recovery must reach the real tree comparison, which rejects the deliberately wrong tree once.
		{"connection recovers", "checkout", connection + "\n\n" + promisor, 128, 16, "source tree differs from lock", "1"},
		{"header timeout", "dependencies", "Save error occurred:  " + header + "\nError: " + header, 1, 31, "timed out fetching management-nktp dependencies (attempt 3/3)", "12"},
		{"Helm recovers with changed lock", "dependencies", "Error: " + header, 1, 16, "nktp/Chart.lock: FAILED", "1"},
		{"bad lock", "dependencies", "Error: the lock file is out of sync with Chart.yaml", 1, 20, "NVKR-E-FETCH-FAILED", ""},
		{"pull timeout", "pull", "", 124, 31, "timed out fetching postgresql-chart (attempt 1/1)", ""},
		{"repository timeout", "repo", "", 137, 31, "timed out fetching https://example.invalid (attempt 1/1)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			putFixture(t, filepath.Join(root, "ci-retry-fetch.sh"), string(readFile(t, "../../scripts/ci-retry-fetch.sh")), 0o600)
			putFixture(t, filepath.Join(root, "delays"), "", 0o600)
			putFixture(t, filepath.Join(root, "calls"), "", 0o600)
			writeFile(t, filepath.Join(root, "nvke/test"))
			out, code := runMergeGateStep(t, mergeGateStep{Run: fixtures + script}, root, []string{
				"FAIL_AT=" + tc.stage, "DIAGNOSTIC=" + tc.diagnostic, fmt.Sprintf("STATUS=%d", tc.status), fmt.Sprintf("RECOVER=%t", tc.wantExit == 16),
			})
			calls := string(readFile(t, filepath.Join(root, "calls")))
			delays := string(readFile(t, filepath.Join(root, "delays")))
			if code != tc.wantExit || !strings.Contains(out, tc.wantMessage) ||
				(tc.wantExit != 16 && strings.Contains(out, "management catalog check failed")) ||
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
			for _, name := range []string{"check-management-arm64-diagnostic.sh", "prepare-management-check-inputs.sh", "ci-retry-fetch.sh", "check-management-catalog.sh"} {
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
