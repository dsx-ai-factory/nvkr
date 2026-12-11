// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package factory

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	provider "github.com/dsx-ai-factory/nvkr/pkg/nvkr/gitlab"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	yaml "go.yaml.in/yaml/v3"
)

// Real entry point, native Git, HTTPS artifact transport and source receipts.
// The provider is synthetic; no live GitLab or container runtime is exercised.
func TestRunGitLabNodeSeedConsumer(t *testing.T) {
	for _, scenario := range []string{"intact", "missing carrier", "bad carrier", "bad outcome"} {
		t.Run(scenario, func(t *testing.T) {
			var commit, role string
			var names []string
			jobs := map[string]provider.Job{}
			members := map[string][]byte{}
			started := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				jobJSON := func(name string) map[string]any {
					job := jobs[name]
					return map[string]any{"id": job.ID, "name": name, "status": job.Status, "tag": false, "started_at": started, "ref": "main", "commit": map[string]any{"id": commit}, "pipeline": map[string]any{"id": 2, "project_id": 123, "sha": commit, "ref": "main", "source": "push"}}
				}
				switch r.URL.Path {
				case "/api/v4/projects/123":
					_, _ = io.WriteString(w, `{"id":123,"ci_config_path":null,"default_branch":"main"}`)
				case "/api/v4/projects/123/pipelines/2":
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 2, "project_id": 123, "sha": commit, "ref": "main", "source": "push"})
				case "/api/v4/job":
					_ = json.NewEncoder(w).Encode(jobJSON(role))
				case "/api/v4/projects/123/pipelines/2/jobs":
					w.Header().Set("X-Next-Page", "")
					rows := []map[string]any{}
					for _, name := range names {
						rows = append(rows, jobJSON(name))
					}
					_ = json.NewEncoder(w).Encode(rows)
				default:
					if body, ok := members[r.URL.Path]; ok {
						_, _ = w.Write(body)
					} else {
						http.NotFound(w, r)
					}
				}
			}))
			defer server.Close()
			root, definition, environment := snapshotFixture(t)
			t.Chdir(root)
			git := func(ctx context.Context, directory string, args ...string) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				command := exec.CommandContext(ctx, "git", append([]string{"-C", directory}, args...)...)
				command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
				raw, err := command.CombinedOutput()
				if err != nil {
					t.Fatalf("temporary fixture Git: %v: %s", err, raw)
				}
				return strings.TrimSpace(string(raw))
			}
			checkout := t.TempDir()
			git(t.Context(), checkout, "init", "-q")
			if err := os.WriteFile(filepath.Join(checkout, "input"), []byte("pinned source\n"), 0644); err != nil {
				t.Fatal(err)
			}
			git(t.Context(), checkout, "add", "input")
			git(t.Context(), checkout, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--no-gpg-sign", "-qm", "source")
			sourceCommit, tree := git(t.Context(), checkout, "rev-parse", "HEAD"), git(t.Context(), checkout, "rev-parse", "HEAD^{tree}")
			// Compile two exact selections against a deliberately unreachable source.
			// A fetch/clone trap below also detects any attempted network fallback.
			for _, directory := range []string{"catalog", "override"} {
				path := filepath.Join(directory, "registry.yaml")
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var registry map[string]any
				if err := yaml.Unmarshal(raw, &registry); err != nil {
					t.Fatal(err)
				}
				registry["sources"].(map[string]any)["kubernetes"].(map[string]any)["repo"] = "https://example.invalid/never-fetch"
				writeSnapshotFixtureDocument(t, root, path, registry)
				path = filepath.Join(directory, "pins.lock.yaml")
				raw, err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var lock map[string]any
				if err := yaml.Unmarshal(raw, &lock); err != nil {
					t.Fatal(err)
				}
				pin := lock["pins"].(map[string]any)["kubernetes"].(map[string]any)
				pin["commit"], pin["treeHash"] = sourceCommit, tree
				writeSnapshotFixtureDocument(t, root, path, lock)
			}
			definition.Catalog.Overlays = nil
			platform := "linux/" + runtime.GOARCH
			for i := range definition.Outputs {
				definition.Outputs[i].Components = []string{"kubectl"}
				definition.Outputs[i].Platform = platform
			}
			environment.RunsOn, environment.UtilityPlatform = "", platform
			environment.GitLab = &authored.GitLab{APIURL: server.URL + "/api/v4", CertificateAuthority: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), ProjectID: 123, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token", Runners: map[string]authored.GitLabRunner{platform: {Tags: []string{"native"}, BootstrapImage: "registry.example/go@sha256:" + strings.Repeat("a", 64)}}}
			writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
			writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
			plan, _, err := CaptureCompileFiles(t.Context(), ".", snapshotDefinition, snapshotEnvironment, "test (deadbeef)")
			if err != nil {
				t.Fatal(err)
			}
			seeds, err := gitlabSourceSeeds(plan)
			if err != nil || len(seeds) != 1 {
				t.Fatalf("expected exactly one seed consumer: %v, %v", seeds, err)
			}
			var consumer, owner Node
			nodes, artifacts := planIndex(plan)
			for id, seed := range seeds {
				consumer, owner = nodes[id], seed
			}
			_, instruction, err := plan.producerInstruction(owner)
			if err != nil {
				t.Fatal(err)
			}
			sourceRoot, err := sourceRootForNode(plan, owner, instruction)
			if err != nil {
				t.Fatal(err)
			}
			sourcePath := filepath.Join(sourceRoot, instruction.Dest)
			if err := os.MkdirAll(filepath.Dir(sourcePath), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(checkout, sourcePath); err != nil {
				t.Fatal(err)
			}
			if _, err := (pipeline.Local{}).ExecNode(instruction, pipeline.RunOptions{Ctx: t.Context(), SourceRoot: sourceRoot}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, plan.Environment.GitLab.EffectiveCIConfigPath()), []byte(gitlabTestSingleRoot), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := Generate(t.Context(), plan, EngineGitLab, ".", false); err != nil {
				t.Fatal(err)
			}
			writeSnapshotFixtureFile(t, root, ".gitlab-ci.yml", []byte("include:\n  - local: .gitlab/nvkr-run/pipeline.yml\n"))
			names, err = GitLabJobNames(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			role = gitlabNodeJob(consumer.ID)
			for i, name := range names {
				status := "created"
				if name == role {
					status = "running"
				} else if name == gitlabNodeJob(owner.ID) || name == gitlabBootstrapJob(platform) {
					status = "success"
				}
				jobs[name] = provider.Job{ID: uint64(100 + i), Name: name, Status: status}
			}
			digest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			outcome := gitlabOutcome{Schema: "nvkr.dev/gitlab-operation/v1", APIURL: environment.GitLab.APIURL, ProjectID: 123, PipelineID: 2, JobID: jobs[gitlabNodeJob(owner.ID)].ID, Ref: "main", Source: "push", Plan: digest, Node: owner.ID, Status: "success", Inputs: []gitlabInput{}}
			for _, id := range owner.Outputs {
				path := gitlabCarrierPath(owner.ID, id)
				if err := gitlabPackOutput(t.Context(), plan, artifacts[id], path, true); err != nil {
					t.Fatal(err)
				}
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				outcome.Carriers = append(outcome.Carriers, gitlabCarrier{Artifact: id, Digest: pipeline.FileDigest(body), Bytes: int64(len(body))})
				url := fmt.Sprintf("/api/v4/projects/123/jobs/%d/artifacts/%s", outcome.JobID, path)
				if artifacts[id].Kind == "source-closure" {
					if scenario == "missing carrier" {
						continue
					}
					if scenario == "bad carrier" {
						body = []byte("tampered carrier")
					}
				}
				members[url] = body
			}
			// A native consumer starts in a fresh job workspace. Move all
			// producer state away, including its local transport archives.
			if err := os.Rename(".nvkr", filepath.Join(t.TempDir(), "producer-workspace")); err != nil {
				t.Fatal(err)
			}
			git(t.Context(), root, "init", "-q")
			git(t.Context(), root, "add", ".gitlab-ci.yml", ".gitlab", "config", "catalog", "override")
			git(t.Context(), root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--no-gpg-sign", "-qm", "runner inputs")
			commit = git(t.Context(), root, "rev-parse", "HEAD")
			outcome.Commit = commit
			if scenario == "bad outcome" {
				outcome.Plan = "wrong-plan"
			}
			raw, err := canonical.Marshal(outcome)
			if err != nil {
				t.Fatal(err)
			}
			members[fmt.Sprintf("/api/v4/projects/123/jobs/%d/artifacts/%s", outcome.JobID, gitlabOutcomePath(owner.ID))] = raw
			bin := t.TempDir()
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			trap := filepath.Join(bin, "network-fetch")
			// The source environment deliberately excludes runner variables.
			// Quote only these generated fixture paths into the trap script.
			quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'" }
			script := "#!/bin/sh\nfor arg do\ncase \"$arg\" in fetch|clone) echo forbidden >> " + quote(trap) + "; exit 99;; esac\ndone\nexec " + quote(realGit) + " \"$@\"\n"
			writeSnapshotFixtureFile(t, bin, "git", []byte(script))
			writeSnapshotFixtureFile(t, bin, environment.RuntimeBinary(), []byte("#!/bin/sh\necho invoked >> \"$NVKR_TEST_RUNTIME_TRAP\"\nexit 1\n"))
			for _, name := range []string{"git", environment.RuntimeBinary()} {
				if err := os.Chmod(filepath.Join(bin, name), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for key, value := range map[string]string{"PATH": bin + ":" + os.Getenv("PATH"), "HOME": t.TempDir(), "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_COUNT": "0", "FF_GIT_URLS_WITHOUT_TOKENS": "true", "CI_JOB_TOKEN": "synthetic-job", "NVKR_API_READ": "synthetic-read", "NVKR_TEST_RUNTIME_TRAP": filepath.Join(bin, "runtime")} {
				t.Setenv(key, value)
			}
			job := GitLabJobContext{ProjectID: 123, PipelineID: 2, JobID: jobs[role].ID, Commit: commit, Ref: "main", Source: "push"}
			err = RunGitLabNode(t.Context(), plan, consumer.ID, GitLabNodeOptions{Job: job, Stdout: io.Discard, Stderr: io.Discard})
			want := e.CodeVerifyFailed
			if scenario == "intact" {
				want = ""
			}
			if factoryErrorCode(err) != want {
				t.Fatalf("seed consumer: %v, want %s", err, want)
			}
			if _, err := os.Stat(trap); !os.IsNotExist(err) {
				t.Fatalf("consumer attempted a network fetch: %v", err)
			}
			if scenario != "intact" {
				for _, id := range consumer.Outputs {
					if _, err := os.Stat(artifacts[id].Path); !os.IsNotExist(err) {
						t.Fatalf("refused consumer left output %s: %v", id, err)
					}
				}
				return
			}
			var actual gitlabOutcome
			raw, err = os.ReadFile(gitlabOutcomePath(consumer.ID))
			if err != nil {
				t.Fatal(err)
			}
			if err := canonical.UnmarshalExact(raw, &actual); err != nil {
				t.Fatal(err)
			}
			projection, err := projectGitLabGraph(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			wantInputs := gitlabOutcomeInputs(gitlabEffectiveInputs(consumer, seeds), artifacts, jobs, projection.Jobs)
			if !reflect.DeepEqual(actual.Inputs, wantInputs) || actual.Status != "success" || len(actual.Carriers) != len(consumer.Outputs) {
				t.Fatalf("consumer outcome omits exact seed closure/receipt bindings: %+v", actual)
			}
			if _, err := InspectRestoredSource(t.Context(), plan, consumer.ID); err != nil {
				t.Fatalf("consumer did not reconstruct an authenticated checkout: %v", err)
			}
			// The owner's own ordinary build must receive the same source bytes and
			// receipt without the partial Git directory required only by seeds.
			for _, id := range owner.Outputs {
				if err := os.Rename(artifacts[id].Path, filepath.Join(t.TempDir(), "seed-input")); err != nil {
					t.Fatal(err)
				}
			}
			admission, err := admitGitLabJob(t.Context(), plan, job, role)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = admission.Close() }()
			if err := admission.state.restoreInputs(t.Context(), plan, owner.Outputs, artifacts, seeds, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(sourcePath, ".git")); !os.IsNotExist(err) {
				t.Fatalf("ordinary consumer received seed Git metadata: %v", err)
			}
			for _, node := range plan.Graph.Nodes {
				if node.Kind != NodeBuild || !slices.Contains(node.Inputs, "source/"+owner.BuildTarget+"/"+owner.IRNode) {
					continue
				}
				_, build, err := plan.producerInstruction(node)
				if err != nil {
					t.Fatal(err)
				}
				_, err = (pipeline.Local{}).ExecNode(build, pipeline.RunOptions{Ctx: t.Context(), SourceRoot: sourceRoot, Runtime: environment.RuntimeBinary(), Launch: true, Stdout: io.Discard, Stderr: io.Discard})
				// The synthetic runtime refuses execution only after materialization.
				assertFactoryErrorCode(t, err, e.CodeBuildFailed)
				if _, err := os.Stat(filepath.Join(bin, "runtime")); err != nil {
					t.Fatalf("ordinary source failed before reaching the runtime: %v", err)
				}
				return
			}
			t.Fatal("fixture lacks the owner's ordinary source consumer")
		})
	}
}
