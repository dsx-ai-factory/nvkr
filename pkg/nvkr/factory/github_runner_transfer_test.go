// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestGitHubRunnerPinFanout(t *testing.T) {
	for _, fixture := range []struct {
		name string
		plan func(*testing.T) *Plan
	}{
		{"native", func(t *testing.T) *Plan {
			return nativeGitHubTestPlan(t, map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"})
		}},
		{"hosted and ARC", func(t *testing.T) *Plan { return privateImageTestPlan(t, ProductionRegistryWriteCredential) }},
		{"runtime", githubRuntimePlanFixture},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			plan := fixture.plan(t)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			workflow := decodeGitHubWorkflow(t, bundle.Files[bundle.WorkflowPath])
			builds := map[string]string{}
			for id, job := range workflow.Jobs {
				if !strings.HasPrefix(id, "build-runner-") {
					continue
				}
				if builds[job.RunsOn] != "" || job.Outputs["runner-pin"] != githubRunnerPinOutput {
					t.Fatalf("duplicate or unpinned build %s on %s", id, job.RunsOn)
				}
				builds[job.RunsOn] = id
				count := 0
				for _, step := range job.Steps {
					if step.ID == "nvkr-runner" {
						count++
					}
				}
				if count != 1 {
					t.Fatalf("%s has %d pin producers", id, count)
				}
			}
			if len(builds) == 0 || (fixture.name == "native" && len(builds) != 2) {
				t.Fatalf("wrong bootstrap jobs: %v", builds)
			}
			for id, job := range workflow.Jobs {
				if strings.HasPrefix(id, "build-runner-") || strings.HasPrefix(id, "nvkr-results-") {
					continue
				}
				owner := builds[githubBootstrapRunner(job.RunsOn)]
				if owner == "" || !slices.Contains(job.Needs, owner) {
					t.Fatalf("%s cannot read %q", id, owner)
				}
				count := 0
				for _, step := range job.Steps {
					if pin := step.Env[githubRunnerPinEnv]; pin != "" {
						if pin != "${{ needs['"+owner+"'].outputs.runner-pin }}" {
							t.Fatalf("%s reads %s", id, pin)
						}
						count++
					}
				}
				if count != 1 {
					t.Fatalf("%s has %d pin consumers", id, count)
				}
			}
			for path, raw := range bundle.Files {
				if strings.HasSuffix(path, "/action.yml") && !strings.Contains(path, "/actions/bootstrap-") &&
					(bytes.Contains(raw, []byte("actions/setup-go@")) || bytes.Contains(raw, []byte("go build ")) || bytes.Contains(raw, []byte("go install "))) {
					t.Fatalf("consumer %s rebuilds the helper", path)
				}
			}
		})
	}
}

// Only HTTP is stubbed. The emitted commands record the uploader's pin, read
// real JSON and TAR, and verify every digest with the runner's shell tools.
func TestGitHubRunnerDigestHandoff(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		platform, runtime, ok bool
	}{
		{"dedicated", false, false, true},
		{"platform retry", true, true, true},
		{"transient HTTP", false, false, true},
		{"retry exhausted", false, false, false},
		{"retry too late", false, false, false},
		{"forbidden", false, false, false},
		{"timeout", false, false, false},
		{"record wrong registry", false, false, false},
		{"record malformed digest", false, false, false},
		{"record wrong attempt", false, false, false},
		{"record empty binary", false, false, false},
		{"missing token", false, false, false},
		{"missing context", false, false, false},
		{"token mismatch", true, false, false},
		{"bad username", false, false, false},
		{"bad credential", false, false, false},
		{"missing pin", false, false, false},
		{"bad binary hash", false, false, false},
		{"missing binary", false, false, false},
		{"missing runtime input", false, true, false},
		{"wrong paths", false, true, false},
		{"wrong config size", false, false, false},
		{"invalid config digest", false, false, false},
		{"bad manifest", false, false, false},
		{"bad config", false, false, false},
		{"bad layer", false, false, false},
		{"other run", false, false, false},
		{"other runner", false, false, false},
		{"future attempt", false, false, false},
		{"public package", false, false, false},
		{"linked package", false, false, false},
		{"public source", true, false, false},
		{"public link", true, false, false},
		{"stale file", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := &Plan{}
			plan.Environment.GitHubRuntimePlan = tc.runtime
			if tc.platform {
				plan.Environment.GitHubCarrier = "platform-token-v1"
			}
			dir := t.TempDir()
			write := func(name, data string) string {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0700); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
			}
			const binary = "#!/bin/sh\nexit 44\n"
			sum := write("nvkr-exec", binary)
			members := []string{"nvkr-exec"}
			if tc.runtime {
				members = append(members, githubRuntimeInputPaths()...)
			}
			slices.Sort(members)
			payload := map[string]string{"nvkr-exec": binary}
			var archive bytes.Buffer
			tw := tar.NewWriter(&archive)
			for _, member := range members {
				if tc.name == "missing binary" || (tc.name == "missing runtime input" && strings.HasSuffix(member, "manifest.json")) {
					continue
				}
				if member != "nvkr-exec" {
					payload[member] = `{"member":"` + member + `"}`
				}
				if err := tw.WriteHeader(&tar.Header{Name: member, Mode: 0755, Size: int64(len(payload[member]))}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write([]byte(payload[member])); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			layer := write("layer", archive.String())
			runID, attempt, name := "123", "1", "nvkr-exec-test"
			if tc.name == "future attempt" {
				attempt = "2"
			}
			request := fmt.Sprintf(`{"repository":"Org/Repo","runId":"123","attempt":%q,"name":"nvkr-exec-test"}`, attempt)
			paths := strings.Join(members, `","`)
			if tc.name == "wrong paths" {
				paths = "nvkr-exec"
			}
			binding := fmt.Sprintf(`{"schemaVersion":%q,"request":%s,"archiveDigest":"sha256:%s","archiveSize":%d,"paths":["%s"]}`, cistore.SchemaVersion, request, layer, archive.Len(), paths)
			configJSON := fmt.Sprintf(`{"config":{"Labels":{%q:%q}}}`, cistore.BindingLabel, binding)
			config := write("config", configJSON)
			size := len(configJSON)
			if tc.name == "wrong config size" {
				size++
			}
			if tc.name == "invalid config digest" {
				config = "invalid"
			}
			manifest := write("manifest", fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",
				"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:%s","size":%d},
				"layers":[{"mediaType":"application/vnd.nvkr.ci-carrier.chunk.v1+octet-stream","digest":"sha256:%s","size":%d}]}`, config, size, layer, archive.Len()))
			ref := "ghcr.io/org/repo/ci-artifacts@sha256:" + manifest
			switch tc.name {
			case "record wrong registry":
				ref = "elsewhere/" + ref
			case "record malformed digest":
				ref = strings.TrimSuffix(ref, manifest) + "invalid"
			case "record empty binary":
				write("nvkr-exec", "")
			}
			write("locator", fmt.Sprintf(`{"request":%s,"reference":%q}`, request, ref))
			write("sleep", "#!/bin/sh\necho \"$1\" >> delays\n")
			write("curl", `#!/usr/bin/env bash
set -eu
read -r auth
case "${!#}" in
  https://api.github.com/*)
    [[ "$*" == *'Accept: application/vnd.github+json'* && "$*" == *'X-GitHub-Api-Version: 2022-11-28'* ]] || exit 2 ;;
esac
while (( $# > 1 )); do
  case "$1" in
    --output) output=$2 ;;
    --dump-header) headers=$2 ;;
  esac
  shift
done
: > "$headers"
if [[ "$1" == https://api.github.com/repos/* ]]; then
  echo attempt >> attempts
  case "$SCENARIO" in
    "transient HTTP")
      case $(wc -l < attempts | tr -d ' ') in
        1) echo 429; exit 22 ;;
        2) echo 'Retry-After: 7' > "$headers"; echo 503; exit 22 ;;
      esac ;;
    "retry exhausted") echo 502; exit 22 ;;
    "retry too late") echo 'Retry-After: 121' > "$headers"; echo 429; exit 22 ;;
    forbidden) echo 403; exit 22 ;;
    timeout) echo 000; exit 28 ;;
  esac
fi
case "${!#}" in
  https://api.github.com/repos/Org/Repo) cat source ;;
  https://api.github.com/orgs/Org/packages/container/repo%2Fci-artifacts) cat package ;;
  "https://ghcr.io/token?service=ghcr.io&scope=repository:org/repo/ci-artifacts:pull") echo '{"token":"fixture"}' ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/manifests/sha256:$MANIFEST") cat manifest ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/blobs/sha256:$CONFIG") cat config ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/blobs/sha256:$LAYER") cat layer ;;
  *) exit 23 ;;
esac > "$output"
printf 200
`)
			write("source", fmt.Sprintf(`{"id":42,"full_name":"Org/Repo","owner":{"type":"Organization","login":"Org"},"private":%t}`, tc.name != "public source"))
			link := "null"
			if tc.platform || tc.name == "linked package" {
				link = fmt.Sprintf(`{"id":42,"full_name":"Org/Repo","private":%t}`, tc.name != "public link")
			}
			visibility := "private"
			if tc.name == "public package" {
				visibility = "public"
			}
			write("package", fmt.Sprintf(`{"name":"repo/ci-artifacts","package_type":"container","owner":{"login":"Org"},"visibility":%q,"repository":%s}`, visibility, link))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			run := func(script, runID, attempt, name, pin string) ([]byte, error) {
				cmd := exec.CommandContext(ctx, "bash", "-c", script)
				cmd.Dir = dir
				cmd.Env = []string{"SCENARIO=" + tc.name, "PATH=" + dir + ":" + os.Getenv("PATH"), "RUNNER_TEMP=" + dir, "GITHUB_OUTPUT=output",
					"GITHUB_ACTIONS=true", "GITHUB_SERVER_URL=https://github.com",
					"GITHUB_REPOSITORY=Org/Repo", "GITHUB_REPOSITORY_ID=42", "GITHUB_RUN_ID=" + runID, "GITHUB_RUN_ATTEMPT=" + attempt,
					"NVKR_CI_LOCATOR=locator", "NVKR_CI_NAME=" + name, "NVKR_CI_REPOSITORY_TOKEN=fixture", "NVKR_RUNNER_PIN=" + pin,
					"NVKR_CI_CARRIER_USER=user", "NVKR_CI_CARRIER_TOKEN=fixture", "NVKR_CI_STORAGE_USER=user", "NVKR_CI_STORAGE_TOKEN=reader",
					"MANIFEST=" + manifest, "CONFIG=" + config, "LAYER=" + layer}
				return cmd.CombinedOutput()
			}
			if tc.name == "record wrong attempt" {
				attempt = "2"
			}
			out, err := run(githubRecordRunnerPin, runID, attempt, name, "")
			if strings.HasPrefix(tc.name, "record ") {
				assertRunnerFailure(t, err, out, e.CodeVerifyFailed)
				assertRunnerAbsent(t, filepath.Join(dir, "output"))
				return
			}
			if err != nil {
				t.Fatalf("record: %v: %s", err, out)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "output"))
			if err != nil || string(raw) != "runner-pin="+manifest+":"+sum+"\n" {
				t.Fatalf("unexpected pin: %s %v", raw, err)
			}
			pin := strings.TrimSpace(strings.TrimPrefix(string(raw), "runner-pin="))
			if err := os.Rename(filepath.Join(dir, "nvkr-exec"), filepath.Join(dir, "original")); err != nil {
				t.Fatal(err)
			}
			pull := githubPullRunnerCommand(plan)
			switch tc.name {
			case "missing token":
				pull = "unset NVKR_CI_STORAGE_TOKEN\n" + pull
			case "missing context":
				pull = "unset GITHUB_ACTIONS\n" + pull
			case "token mismatch":
				pull = "NVKR_CI_CARRIER_TOKEN=other\n" + pull
			case "bad username":
				pull = "NVKR_CI_STORAGE_USER=user:reader\n" + pull
			case "bad credential":
				pull = "NVKR_CI_STORAGE_TOKEN=$'reader\\n'\n" + pull
			case "platform retry":
				attempt = "2"
			case "future attempt":
				attempt = "1"
			case "other run":
				runID = "456"
			case "other runner":
				name = "nvkr-exec-other"
			case "missing pin":
				pin = ""
			case "bad binary hash":
				pin = manifest + ":" + strings.Repeat("0", 64)
			case "bad manifest", "bad layer", "bad config":
				write(strings.TrimPrefix(tc.name, "bad "), "corrupt")
			case "stale file":
				write("nvkr-exec", "stale")
			}
			out, err = run(pull, runID, attempt, name, pin)
			code := e.CodeVerifyFailed
			switch tc.name {
			case "transient HTTP", "retry exhausted", "retry too late", "forbidden", "timeout":
				code = e.CodeFetchFailed
				want := map[string]string{"transient HTTP": "60\n7\n", "retry exhausted": "2\n4\n8\n"}[tc.name]
				delays, _ := os.ReadFile(filepath.Join(dir, "delays"))
				attempts, _ := os.ReadFile(filepath.Join(dir, "attempts"))
				if string(delays) != want || string(attempts) != strings.Repeat("attempt\n", strings.Count(want, "\n")+1) {
					t.Fatalf("unexpected retry sequence: delays=%q attempts=%q", delays, attempts)
				}
			}
			if tc.ok {
				if err != nil {
					t.Fatalf("pull: %v: %s", err, out)
				}
				for _, member := range members {
					got, err := os.ReadFile(filepath.Join(dir, githubHelperDownloadPath(plan), member))
					if err != nil || string(got) != payload[member] {
						t.Fatalf("%s not restored: %v", member, err)
					}
				}
				return
			}
			assertRunnerFailure(t, err, out, code)
			if tc.name == "stale file" {
				if got, err := os.ReadFile(filepath.Join(dir, "nvkr-exec")); err != nil || string(got) != "stale" {
					t.Fatalf("existing runner changed: %q, %v", got, err)
				}
			} else {
				assertRunnerAbsent(t, filepath.Join(dir, "nvkr-exec"))
			}
			if tc.runtime {
				assertRunnerAbsent(t, filepath.Join(dir, githubHelperDownloadPath(plan)))
			}
		})
	}
}

func assertRunnerFailure(t *testing.T, err error, out []byte, code e.Code) {
	t.Helper()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != e.ExitCode(e.New(code, "")) || !bytes.Contains(out, []byte(code)) {
		t.Fatalf("want %s, got %v: %s", code, err, out)
	}
}

func assertRunnerAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected no output at %s, got %v", path, err)
	}
}
