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
		{"missing pin", false, false, false},
		{"bad binary hash", false, false, false},
		{"missing binary", false, false, false},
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
			var archive bytes.Buffer
			tw := tar.NewWriter(&archive)
			for _, member := range members {
				if tc.name == "missing binary" {
					continue
				}
				if err := tw.WriteHeader(&tar.Header{Name: member, Mode: 0755, Size: int64(len(binary))}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write([]byte(binary)); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			layer := write("layer", archive.String())
			const request = `{"repository":"Org/Repo","runId":"123","attempt":"1","name":"nvkr-exec-test"}`
			binding := fmt.Sprintf(`{"schemaVersion":%q,"request":%s,"archiveDigest":"sha256:%s","archiveSize":%d,"paths":["%s"]}`, cistore.SchemaVersion, request, layer, archive.Len(), strings.Join(members, `","`))
			configJSON := fmt.Sprintf(`{"config":{"Labels":{%q:%q}}}`, cistore.BindingLabel, binding)
			config := write("config", configJSON)
			manifest := write("manifest", fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",
				"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:%s","size":%d},
				"layers":[{"mediaType":"application/vnd.nvkr.ci-carrier.chunk.v1+octet-stream","digest":"sha256:%s","size":%d}]}`, config, len(configJSON), layer, archive.Len()))
			write("locator", fmt.Sprintf(`{"request":%s,"reference":"ghcr.io/org/repo/ci-artifacts@sha256:%s"}`, request, manifest))
			write("curl", `#!/usr/bin/env bash
set -eu
read -r auth
case "${!#}" in
  https://api.github.com/repos/Org/Repo) cat source ;;
  https://api.github.com/orgs/Org/packages/container/repo%2Fci-artifacts) cat package ;;
  "https://ghcr.io/token?service=ghcr.io&scope=repository:org/repo/ci-artifacts:pull") echo '{"token":"fixture"}' ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/manifests/sha256:$MANIFEST") cat manifest ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/blobs/sha256:$CONFIG") cat config ;;
  "https://ghcr.io/v2/org/repo/ci-artifacts/blobs/sha256:$LAYER") cat layer ;;
  *) exit 23 ;;
esac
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
				cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "RUNNER_TEMP=" + dir, "GITHUB_OUTPUT=output",
					"GITHUB_ACTIONS=true", "GITHUB_SERVER_URL=https://github.com",
					"GITHUB_REPOSITORY=Org/Repo", "GITHUB_REPOSITORY_ID=42", "GITHUB_RUN_ID=" + runID, "GITHUB_RUN_ATTEMPT=" + attempt,
					"NVKR_CI_LOCATOR=locator", "NVKR_CI_NAME=" + name, "NVKR_CI_REPOSITORY_TOKEN=fixture", "NVKR_RUNNER_PIN=" + pin,
					"NVKR_CI_CARRIER_USER=user", "NVKR_CI_CARRIER_TOKEN=fixture", "NVKR_CI_STORAGE_USER=user", "NVKR_CI_STORAGE_TOKEN=reader",
					"MANIFEST=" + manifest, "CONFIG=" + config, "LAYER=" + layer}
				return cmd.CombinedOutput()
			}
			runID, attempt, name := "123", "1", "nvkr-exec-test"
			if out, err := run(githubRecordRunnerPin, runID, attempt, name, ""); err != nil {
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
			switch tc.name {
			case "platform retry":
				attempt = "2"
			case "future attempt":
				attempt = "0"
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
			out, err := run(githubPullRunnerCommand(plan), runID, attempt, name, pin)
			if tc.ok {
				if err != nil {
					t.Fatalf("pull: %v: %s", err, out)
				}
				for _, member := range members {
					got, err := os.ReadFile(filepath.Join(dir, githubHelperDownloadPath(plan), member))
					if err != nil || string(got) != binary {
						t.Fatalf("%s not restored: %v", member, err)
					}
				}
			} else if err == nil || !bytes.Contains(out, []byte(e.CodeVerifyFailed)) {
				t.Fatalf("want coded rejection, got %v: %s", err, out)
			}
		})
	}
}
