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

// Alter a single field before hashing its enclosing descriptor, so each
// rejection exercises that field and not an unrelated checksum failure.
func runnerFixtureField(t *testing.T, raw, old, replacement string) string {
	t.Helper()
	if !strings.Contains(raw, old) {
		t.Fatalf("fixture no longer contains %q", old)
	}
	return strings.Replace(raw, old, replacement, 1)
}

// Use real TAR, JSON and SHA-256 with synthetic HTTP replies and retry delays.
func TestGitHubRunnerDigestHandoff(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		platform, runtime, ok bool
	}{
		{"dedicated", false, false, true},
		{"platform retry", true, true, true},
		{"transient HTTP", false, false, true},
		{"retry date", false, false, true},
		{"retry obsolete dates", false, false, true},
		{"invalid retry date", false, false, false},
		{"invalid retry date with Date", false, false, false},
		{"repeated retry", false, false, false},
		{"retry date too late", false, false, false},
		{"unspaced retry", false, false, false},
		{"retry leading zeros", false, false, true},
		{"retry budget", false, false, false},
		{"retry exhausted", false, false, false},
		{"retry too late", false, false, false},
		{"forbidden", false, false, false},
		{"timeout", false, false, false},
		{"record wrong registry", false, false, false},
		{"record malformed digest", false, false, false},
		{"record wrong repository", false, false, false},
		{"record wrong run", false, false, false},
		{"record wrong name", false, false, false},
		{"record wrong attempt", false, false, false},
		{"record missing binary", false, false, false},
		{"record empty binary", false, false, false},
		{"record symlink", false, false, false},
		{"record no locator", false, false, false},
		{"record no output", false, false, false},
		{"record oversized archive", false, false, false},
		{"missing curl", false, false, false},
		{"missing jq", false, false, false},
		{"missing sha256sum", false, false, false},
		{"missing tar", false, false, false},
		{"missing base64", false, false, false},
		{"missing token", false, false, false},
		{"missing context", false, false, false},
		{"wrong server", false, false, false},
		{"missing temp", false, false, false},
		{"missing repository token", false, false, false},
		{"invalid run", false, false, false},
		{"missing name", false, false, false},
		{"token mismatch", true, false, false},
		{"bad username", false, false, false},
		{"bad credential", false, false, false},
		{"missing pin", false, false, false},
		{"malformed pin", false, false, false},
		{"bad binary hash", false, false, false},
		{"corrupt copy", false, false, false},
		{"empty binary", false, false, false},
		{"missing binary", false, false, false},
		{"missing runtime input", false, true, false},
		{"wrong paths", false, true, false},
		{"wrong config size", false, false, false},
		{"invalid config digest", false, false, false},
		{"manifest schema", false, false, false},
		{"manifest type", false, false, false},
		{"config type", false, false, false},
		{"layer type", false, false, false},
		{"extra layer", false, false, false},
		{"oversized layer", false, false, false},
		{"layer length", false, false, false},
		{"invalid bearer", false, false, false},
		{"binding schema", false, false, false},
		{"binding digest", false, false, false},
		{"binding size", false, false, false},
		{"binding repository", false, false, false},
		{"binding attempt", false, false, false},
		{"bad manifest", false, false, false},
		{"bad config", false, false, false},
		{"bad layer", false, false, false},
		{"changed runtime input", false, true, false},
		{"source id", false, false, false},
		{"source name", false, false, false},
		{"source owner", false, false, false},
		{"source kind", false, false, false},
		{"package name", false, false, false},
		{"package type", false, false, false},
		{"package owner", false, false, false},
		{"other run", false, false, false},
		{"other runner", false, false, false},
		{"future attempt", false, false, false},
		{"public package", false, false, false},
		{"missing package", false, false, false},
		{"missing package after retry", true, false, false},
		{"wrong destination", false, false, false},
		{"missing layer", false, false, false},
		{"linked package", false, false, false},
		{"public source", true, false, false},
		{"public link", true, false, false},
		{"invalid link id", true, false, false},
		{"invalid link name", true, false, false},
		{"public link visibility", true, false, false},
		{"runtime symlink", false, true, false},
		{"stale file", false, false, false},
		{"stale symlink", false, false, false},
		{"concurrent create", false, false, false},
		{"stale runtime", false, true, false},
		{"corrupt runtime copy", false, true, false},
		{"interrupted", false, false, false},
		{"interrupted runtime", false, true, false},
		{"concurrent runtime create", false, true, false},
		{"concurrent directory", false, false, false},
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
			if tc.name == "empty binary" {
				payload["nvkr-exec"] = ""
			}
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
			layerSize := archive.Len()
			switch tc.name {
			case "oversized layer":
				layerSize = 1<<30 + 1
			case "layer length":
				layerSize++
			}
			binding := fmt.Sprintf(`{"schemaVersion":%q,"request":%s,"archiveDigest":"sha256:%s","archiveSize":%d,"paths":["%s"]}`, cistore.SchemaVersion, request, layer, layerSize, paths)
			switch tc.name {
			case "binding schema":
				binding = runnerFixtureField(t, binding, cistore.SchemaVersion, "unknown")
			case "binding digest":
				binding = runnerFixtureField(t, binding, layer, strings.Repeat("0", 64))
			case "binding size":
				binding = runnerFixtureField(t, binding, `"archiveSize":`, `"archiveSize":1`)
			case "binding repository":
				binding = runnerFixtureField(t, binding, "Org/Repo", "Org/Other")
			case "binding attempt":
				binding = runnerFixtureField(t, binding, `"attempt":"1"`, `"attempt":"01"`)
			}
			configJSON := fmt.Sprintf(`{"config": {"Labels":{%q:%q}}}`, cistore.BindingLabel, binding)
			config := write("config", configJSON)
			size := len(configJSON)
			if tc.name == "wrong config size" {
				size++
			}
			if tc.name == "invalid config digest" {
				config = "invalid"
			}
			manifestJSON := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",
				"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:%s","size":%d},
				"layers":[{"mediaType":"application/vnd.nvkr.ci-carrier.chunk.v1+octet-stream","digest":"sha256:%s","size":%d}]}`, config, size, layer, layerSize)
			switch tc.name {
			case "manifest schema":
				manifestJSON = runnerFixtureField(t, manifestJSON, `"schemaVersion":2`, `"schemaVersion":1`)
			case "manifest type":
				manifestJSON = runnerFixtureField(t, manifestJSON, "manifest.v1", "manifest.v2")
			case "config type":
				manifestJSON = runnerFixtureField(t, manifestJSON, "config.v1", "config.v2")
			case "layer type":
				manifestJSON = runnerFixtureField(t, manifestJSON, "chunk.v1", "chunk.v2")
			case "extra layer":
				manifestJSON = runnerFixtureField(t, manifestJSON, `]}`, `,{}]}`)
			}
			manifest := write("manifest", manifestJSON)
			ref := "ghcr.io/org/repo/ci-artifacts@sha256:" + manifest
			switch tc.name {
			case "record wrong registry":
				ref = "elsewhere/" + ref
			case "record malformed digest":
				ref = strings.TrimSuffix(ref, manifest) + "invalid"
			case "record empty binary":
				write("nvkr-exec", "")
			case "record missing binary":
				if err := os.Rename(filepath.Join(dir, "nvkr-exec"), filepath.Join(dir, "missing")); err != nil {
					t.Fatal(err)
				}
			case "record symlink":
				if err := os.Rename(filepath.Join(dir, "nvkr-exec"), filepath.Join(dir, "target")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("target", filepath.Join(dir, "nvkr-exec")); err != nil {
					t.Fatal(err)
				}
			case "record wrong repository":
				request = runnerFixtureField(t, request, "Org/Repo", "Org/Other")
			case "record wrong run":
				request = runnerFixtureField(t, request, "123", "456")
			case "record wrong name":
				request = runnerFixtureField(t, request, "nvkr-exec-test", "nvkr-exec-other")
			}
			locatorSize := int64(archive.Len())
			if tc.name == "record oversized archive" {
				locatorSize = cistore.MaxChunkBytes + 1
			}
			write("locator", fmt.Sprintf(`{"request":%s,"reference":%q,"archiveSize":%d}`, request, ref, locatorSize))
			write("sleep", "#!/bin/sh\necho \"$1\" >> delays\n")
			write("curl", `#!/usr/bin/env bash
set -eu
read -r auth
# Each endpoint must receive its own credential; fail without printing either value.
case "${!#}" in
  https://api.github.com/repos/*) want="Bearer $NVKR_CI_REPOSITORY_TOKEN" ;;
  https://api.github.com/*) want="Bearer $WANT_STORAGE" ;;
  https://ghcr.io/token*) want="Basic $(printf 'user:%s' "$WANT_STORAGE" | base64 | tr -d '\n')" ;;
  *) want="Bearer registry" ;;
esac
[[ "$auth" == "Authorization: $want" ]] || exit 3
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
    "retry date")
      case $(wc -l < attempts | tr -d ' ') in
        1) printf 'HTTP/1.1 503\r\nDate: Sun, 06 Nov 1994 08:49:37 GMT\r\nRetry-After: Sun, 06 Nov 1994 08:49:47 GMT\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
        2) printf 'HTTP/1.1 503\r\nRetry-After: Sun, 06 Nov 1994 08:49:37 GMT\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
      esac ;;
    "retry obsolete dates")
      case $(wc -l < attempts | tr -d ' ') in
        1) printf 'HTTP/1.1 307\r\nRetry-After: 99\r\n\r\nHTTP/1.1 503\r\nDate: Sunday, 06-Nov-94 08:49:37 GMT\r\nRetry-After: Sunday, 06-Nov-94 08:49:42 GMT\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
        2) printf 'HTTP/1.1 503\r\nDate: Sun Nov  6 08:49:37 1994\r\nRetry-After: Sun Nov  6 08:49:46 1994\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
      esac ;;
    "invalid retry date") printf 'HTTP/1.1 503\r\nRetry-After: soon\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
    "invalid retry date with Date") printf 'HTTP/1.1 503\r\nDate: Sun, 06 Nov 1994 08:49:37 GMT\r\nRetry-After: soon\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
    "repeated retry") printf 'HTTP/1.1 503\r\nRetry-After: 3\r\nRetry-After: 3\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
    "retry date too late") printf 'HTTP/1.1 503\r\nDate: Sun, 06 Nov 1994 08:49:37 GMT\r\nRetry-After: Sun, 06 Nov 1994 08:51:38 GMT\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
    "unspaced retry") printf 'HTTP/1.1 503\r\nRetry-After:121\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
    "retry leading zeros")
      case $(wc -l < attempts | tr -d ' ') in
        1) printf 'HTTP/1.1 503\r\nRetry-After: 0007\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
      esac ;;
    "retry budget") printf 'HTTP/1.1 503\r\nRetry-After: 110\r\n\r\n' > "$headers"; echo 503; exit 22 ;;
    "retry exhausted") echo 502; exit 22 ;;
    "retry too late") echo 'Retry-After: 121' > "$headers"; echo 429; exit 22 ;;
    forbidden) echo 403; exit 22 ;;
    timeout) echo 000; exit 28 ;;
  esac
fi
if [[ "$1" == https://api.github.com/orgs/* ]]; then
  echo attempt >> package-attempts
  case "$SCENARIO" in
    "missing package") echo 404; exit 22 ;;
    "missing package after retry")
      case $(wc -l < package-attempts | tr -d ' ') in
        1|2|3) echo 503; exit 22 ;;
        *) echo 404; exit 22 ;;
      esac ;;
  esac
fi
# Only the package lookup maps a 404 to an access refusal.
if [[ "$SCENARIO" == "missing layer" && "$1" == */blobs/sha256:$LAYER ]]; then echo 404; exit 22; fi
case "${!#}" in
  https://api.github.com/repos/Org/Repo) cat source ;;
  https://api.github.com/orgs/Org/packages/container/repo%2Fci-artifacts) cat package ;;
  "https://ghcr.io/token?service=ghcr.io&scope=repository:org/repo/ci-artifacts:pull")
    if [[ "$SCENARIO" == "invalid bearer" ]]; then echo '{"token":"bad\nvalue"}'; else : > fetched-token; echo '{"token":"registry"}'; fi ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/manifests/sha256:$MANIFEST") cat manifest ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/blobs/sha256:$CONFIG") : > fetched-config; cat config ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/blobs/sha256:$LAYER") : > fetched-layer; cat layer ;;
  *) exit 23 ;;
esac > "$output"
printf 200
`)
			source := fmt.Sprintf(`{"id":42,"full_name":"Org/Repo","owner":{"type":"Organization","login":"Org"},"private":%t}`, tc.name != "public source")
			switch tc.name {
			case "source id":
				source = runnerFixtureField(t, source, "42", "43")
			case "source name":
				source = runnerFixtureField(t, source, "Org/Repo", "Org/Other")
			case "source owner":
				source = runnerFixtureField(t, source, `"Org"`, `"Other"`)
			case "source kind":
				source = runnerFixtureField(t, source, "Organization", "Unknown")
			}
			write("source", source)
			link := "null"
			if tc.platform || tc.name == "linked package" {
				link = fmt.Sprintf(`{"id":42,"full_name":"Org/Repo","private":%t}`, tc.name != "public link")
			}
			switch tc.name {
			case "invalid link id":
				link = runnerFixtureField(t, link, "42", "0")
			case "invalid link name":
				link = runnerFixtureField(t, link, "Org/Repo", "Repo")
			case "public link visibility":
				link = runnerFixtureField(t, link, "}", `,"visibility":"public"}`)
			}
			visibility := "private"
			if tc.name == "public package" {
				visibility = "public"
			}
			pkg := fmt.Sprintf(`{"name":"repo/ci-artifacts","package_type":"container","owner":{"login":"Org"},"visibility":%q,"repository":%s}`, visibility, link)
			switch tc.name {
			case "package name":
				pkg = runnerFixtureField(t, pkg, "repo/ci-artifacts", "other/ci-artifacts")
			case "package type":
				pkg = runnerFixtureField(t, pkg, "container", "other")
			case "package owner":
				pkg = runnerFixtureField(t, pkg, "Org", "Other")
			}
			write("package", pkg)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			storage := "reader"
			if tc.platform {
				storage = "fixture"
			}
			run := func(script, runID, attempt, name, pin string) ([]byte, error) {
				cmd := exec.CommandContext(ctx, "bash", "-c", script)
				cmd.Dir = dir
				cmd.Env = []string{"SCENARIO=" + tc.name, "PATH=" + dir + ":" + os.Getenv("PATH"), "RUNNER_TEMP=" + dir, "GITHUB_OUTPUT=output",
					"GITHUB_ACTIONS=true", "GITHUB_SERVER_URL=https://github.com",
					"GITHUB_REPOSITORY=Org/Repo", "GITHUB_REPOSITORY_ID=42", "GITHUB_RUN_ID=" + runID, "GITHUB_RUN_ATTEMPT=" + attempt,
					"NVKR_CI_LOCATOR=locator", "NVKR_CI_NAME=" + name, "NVKR_CI_REPOSITORY_TOKEN=fixture", "NVKR_RUNNER_PIN=" + pin,
					"NVKR_CI_CARRIER_USER=user", "NVKR_CI_CARRIER_TOKEN=fixture", "NVKR_CI_STORAGE_USER=user", "NVKR_CI_STORAGE_TOKEN=reader",
					"WANT_STORAGE=" + storage, "NVKR_CI_PATH=" + githubHelperDownloadPath(plan),
					"MANIFEST=" + manifest, "CONFIG=" + config, "LAYER=" + layer}
				return cmd.CombinedOutput()
			}
			record := githubRecordRunnerPin
			switch tc.name {
			case "record wrong attempt":
				attempt = "2"
			case "record no locator":
				record = "unset NVKR_CI_LOCATOR\n" + record
			case "record no output":
				record = "unset GITHUB_OUTPUT\n" + record
			}
			out, err := run(record, runID, attempt, name, "")
			if strings.HasPrefix(tc.name, "record ") {
				code := e.CodeVerifyFailed
				if tc.name == "record oversized archive" {
					code = e.CodeEngineCapability
					if !bytes.Contains(out, []byte("single-layer pull limit")) {
						t.Fatalf("oversized runner not identified: %s", out)
					}
				}
				assertRunnerFailure(t, err, out, code)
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
			case "missing curl", "missing jq", "missing sha256sum", "missing tar", "missing base64":
				tool := strings.TrimPrefix(tc.name, "missing ")
				pull = fmt.Sprintf("command() { if [[ $2 == %s ]]; then return 1; fi; builtin command \"$@\"; }\n", tool) + pull
			case "missing token":
				pull = "unset NVKR_CI_STORAGE_TOKEN\n" + pull
			case "wrong destination":
				pull = "NVKR_CI_PATH=elsewhere\n" + pull
			case "missing context":
				pull = "unset GITHUB_ACTIONS\n" + pull
			case "wrong server":
				pull = "GITHUB_SERVER_URL=https://example.invalid\n" + pull
			case "missing temp":
				pull = "unset RUNNER_TEMP\n" + pull
			case "missing repository token":
				pull = "unset NVKR_CI_REPOSITORY_TOKEN\n" + pull
			case "invalid run":
				runID = "0123"
			case "missing name":
				name = ""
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
			case "malformed pin":
				pin += ":extra"
			case "bad binary hash":
				pin = manifest + ":" + strings.Repeat("0", 64)
			case "empty binary":
				pin = fmt.Sprintf("%s:%x", manifest, sha256.Sum256(nil))
			case "corrupt copy", "corrupt runtime copy":
				pull = "cat() { printf corrupt; }\n" + pull
			// Keep JSON, TAR and member lengths valid. Only checking the pinned
			// digest can reject these changes to otherwise acceptable bytes.
			case "bad manifest":
				write("manifest", manifestJSON+"\n")
			case "bad config":
				write("config", runnerFixtureField(t, configJSON, ": ", ":\t"))
			case "bad layer":
				archive.Bytes()[512+len(binary)] ^= 1 // unused member padding
				write("layer", archive.String())
			case "changed runtime input":
				write("layer", runnerFixtureField(t, archive.String(), `"member":`, `"Member":`))
			case "stale file":
				write("nvkr-exec", "stale")
			case "stale symlink":
				if err := os.Symlink("absent", filepath.Join(dir, "nvkr-exec")); err != nil {
					t.Fatal(err)
				}
			case "runtime symlink":
				if err := os.Symlink(".", filepath.Join(dir, ".nvkr")); err != nil {
					t.Fatal(err)
				}
			case "stale runtime":
				if err := os.MkdirAll(filepath.Join(dir, githubHelperDownloadPath(plan)), 0700); err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(githubHelperDownloadPath(plan), "nvkr-exec"), "stale")
			case "concurrent create":
				pull = runnerFixtureField(t, pull, "ln -n -- ", "printf stale > nvkr-exec\nln -n -- ")
			// Stop at the last moment before publication, as a cancelled step would.
			case "interrupted":
				pull = runnerFixtureField(t, pull, "ln -n -- ", "kill -TERM $$\nln -n -- ")
			case "interrupted runtime":
				pull = runnerFixtureField(t, pull, `mv -- "$stage"`, "kill -TERM $$\n"+`mv -- "$stage"`)
			// A directory appearing after the existence check must not absorb the runner.
			case "concurrent runtime create":
				pull = runnerFixtureField(t, pull, `mv -- "$stage"`, "mkdir .nvkr/runtime-runner\n"+`mv -- "$stage"`)
			case "concurrent directory":
				pull = runnerFixtureField(t, pull, "ln -n -- ", "mkdir nvkr-exec\nln -n -- ")
			}
			out, err = run(pull, runID, attempt, name, pin)
			stages, _ := filepath.Glob(filepath.Join(dir, ".nvkr-runner.*"))
			nested, _ := filepath.Glob(filepath.Join(dir, ".nvkr", ".nvkr-runner.*"))
			if stages = append(stages, nested...); len(stages) != 0 {
				t.Fatalf("staged runner left behind: %v", stages)
			}
			if strings.HasPrefix(tc.name, "interrupted") {
				if err == nil || !strings.Contains(err.Error(), "signal: terminated") {
					t.Fatalf("want SIGTERM termination, got %v: %s", err, out)
				}
				assertRunnerAbsent(t, filepath.Join(dir, "nvkr-exec"))
				assertRunnerAbsent(t, filepath.Join(dir, ".nvkr", "runtime-runner"))
				return
			}
			code := e.CodeVerifyFailed
			switch tc.name {
			case "wrong destination":
				if !bytes.Contains(out, []byte("runner destination must be")) {
					t.Fatalf("wrong destination not identified: %s", out)
				}
				code = e.CodeEngineCapability
				assertRunnerAbsent(t, filepath.Join(dir, "attempts"))
			case "missing curl", "missing jq", "missing sha256sum", "missing tar", "missing base64":
				if !bytes.Contains(out, []byte("missing runner tool: "+strings.TrimPrefix(tc.name, "missing "))) {
					t.Fatalf("missing capability not identified: %s", out)
				}
				fallthrough
			case "missing context", "wrong server", "missing temp", "invalid run", "missing name":
				code = e.CodeEngineCapability
				assertRunnerAbsent(t, filepath.Join(dir, "attempts"))
			case "missing token", "missing repository token", "token mismatch", "bad username", "bad credential",
				"source id", "source name", "source owner", "source kind", "package name", "package type", "package owner",
				"public source", "public link", "public package", "linked package", "invalid link id", "invalid link name", "public link visibility":
				code = e.CodeTrustPolicyMissing
			case "missing layer":
				code = e.CodeFetchFailed
			case "missing package", "missing package after retry":
				code = e.CodeTrustPolicyMissing
				assertRunnerAbsent(t, filepath.Join(dir, "fetched-token"))
				if delays, _ := os.ReadFile(filepath.Join(dir, "delays")); tc.name == "missing package after retry" && string(delays) != "2\n4\n8\n" {
					t.Fatalf("unexpected package retry sequence: %q", delays)
				}
			case "invalid config digest", "bad manifest":
				assertRunnerAbsent(t, filepath.Join(dir, "fetched-config"))
			case "oversized layer", "bad config", "wrong config size":
				assertRunnerAbsent(t, filepath.Join(dir, "fetched-layer"))
			case "transient HTTP", "retry date", "retry obsolete dates", "invalid retry date", "invalid retry date with Date", "repeated retry", "retry date too late", "unspaced retry", "retry leading zeros", "retry budget", "retry exhausted", "retry too late", "forbidden", "timeout":
				code = e.CodeFetchFailed
				want := map[string]string{"transient HTTP": "60\n7\n", "retry date": "10\n4\n", "retry obsolete dates": "5\n9\n",
					"retry exhausted": "2\n4\n8\n", "retry leading zeros": "7\n", "retry budget": "110\n110\n"}[tc.name]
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
			switch tc.name {
			case "stale file", "concurrent create":
				if got, err := os.ReadFile(filepath.Join(dir, "nvkr-exec")); err != nil || string(got) != "stale" {
					t.Fatalf("existing runner changed: %q, %v", got, err)
				}
			case "stale symlink":
				assertRunnerAbsent(t, filepath.Join(dir, "absent"))
			case "stale runtime":
				entries, err := os.ReadDir(filepath.Join(dir, githubHelperDownloadPath(plan)))
				if err != nil || len(entries) != 1 || entries[0].Name() != "nvkr-exec" {
					t.Fatalf("existing runtime runner changed: %v, %v", entries, err)
				}
				return
			// The competing directory stays, without anything the pull wrote into it.
			case "concurrent runtime create":
				if entries, err := os.ReadDir(filepath.Join(dir, githubHelperDownloadPath(plan))); err != nil || len(entries) != 0 {
					t.Fatalf("runtime runner left in the concurrent directory: %v, %v", entries, err)
				}
				return
			case "concurrent directory":
				if entries, err := os.ReadDir(filepath.Join(dir, "nvkr-exec")); err != nil || len(entries) != 0 {
					t.Fatalf("runner left in the concurrent directory: %v, %v", entries, err)
				}
			default:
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
