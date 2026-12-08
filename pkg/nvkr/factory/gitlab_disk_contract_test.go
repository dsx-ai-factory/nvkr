// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	provider "github.com/dsx-ai-factory/nvkr/pkg/nvkr/gitlab"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	yaml "go.yaml.in/yaml/v3"
)

func TestGitLabDiskAdmissionReasons(t *testing.T) {
	for _, tc := range []struct {
		name, fragment string
		change         func(*Plan)
	}{
		{"missing disk route", "linux/amd64", func(p *Plan) {
			r := p.Environment.GitLab.Runners["linux/amd64"]
			r.Disk = nil
			p.Environment.GitLab.Runners["linux/amd64"] = r
		}},
		{"producer format", "producer or format", func(p *Plan) {
			for i := range p.Builds[0].Graph.Nodes {
				n := &p.Builds[0].Graph.Nodes[i]
				if n.Disk != nil {
					d := *n.Disk
					d.Format = "raw"
					n.Disk = &d
				}
			}
		}},
		{"publication", "publication alongside", func(p *Plan) { p.Environment.Publication = &authored.Publication{} }},
		{"internal tools", "internal tools", func(p *Plan) { p.InternalTools = []InternalToolPlan{{Name: "tool"}} }},
		{"merge request", "merge_request_event", func(p *Plan) { p.Environment.GitLab.PipelineSources = []string{"merge_request_event"} }},
		{"runtime", "Docker runtime", func(p *Plan) { p.Environment.Runtime.Runtime = "podman" }},
		{"evidence", "diskEvidence", func(p *Plan) { p.Environment.DiskEvidence = "build-provenance-v1" }},
		{"inspection", "diskInspectionProfiles", func(p *Plan) {
			p.Environment.DiskInspectionProfiles = map[string]authored.DiskInspectionProfile{"linux/amd64": {}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := gitlabDiskPlan(t, "linux/amd64", false, nil)
			tc.change(p)
			err := admitGitLabDiskRequirements(p)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), tc.fragment) {
				t.Fatalf("missing reason %q: %v", tc.fragment, err)
			}
		})
	}
}

func TestGitLabDiskWorkspaceProbe(t *testing.T) {
	for _, tc := range []struct {
		name      string
		fail      string
		workspace string
	}{{"success", "", "workspace"}, {"comma and quote", "", "workspace,quoted\"path"}, {"bind unavailable", "create", "workspace"}, {"create canceled", "cancel", "workspace"}, {"create no ID", "no-id", "workspace"}, {"removal failed", "rm", "workspace"}} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := filepath.Join(t.TempDir(), tc.workspace)
			if err := os.Mkdir(workspace, 0700); err != nil {
				t.Fatal(err)
			}
			t.Chdir(workspace)
			image := "example.test/packer@sha256:" + strings.Repeat("a", 64)
			t.Setenv("DOCKER_HOST", "tcp://untrusted.example:2375")
			t.Setenv("DOCKER_CONTEXT", "untrusted")
			t.Setenv("DOCKER_CONFIG", "/untrusted")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var commands []string
			var container string
			err := probeGitLabDiskWorkspaceWithRunner(ctx, "docker", "linux/amd64", image, func(commandCtx context.Context, cmd *exec.Cmd) error {
				if !reflect.DeepEqual(cmd.Env, pipeline.PackerDockerEnvironment()) {
					t.Fatalf("inherited Docker environment: %v", cmd.Env)
				}
				args := cmd.Args
				commands = append(commands, args[1])
				if args[0] != "docker" {
					t.Fatalf("runtime: %v", args)
				}
				switch args[1] {
				case "create":
					container = args[3]
					if args[len(args)-1] != image || args[5] != "linux/amd64" {
						t.Fatalf("unpinned/wrong platform: %v", args)
					}
					mount := args[7]
					parts, err := csv.NewReader(strings.NewReader(mount)).Read()
					if err != nil || len(parts) != 4 {
						t.Fatalf("invalid mount %q: %v", mount, err)
					}
					src := strings.TrimPrefix(parts[1], "src=")
					if parts[0] != "type=bind" || parts[2] != "dst="+src || parts[3] != "readonly" || !filepath.IsAbs(src) {
						t.Fatalf("unsafe probe mount: %v", args)
					}
					info, err := os.Stat(src)
					if err != nil || !info.IsDir() {
						t.Fatalf("missing probe source: %v", err)
					}
					const prefix = "nvkr-gitlab-probe-"
					if !strings.HasPrefix(container, prefix) || len(container) != len(prefix)+32 {
						t.Fatalf("invalid Docker container name: %q", container)
					}
					if _, err := hex.DecodeString(strings.TrimPrefix(container, prefix)); err != nil {
						t.Fatalf("invalid Docker container name hex: %v", err)
					}
					if tc.fail == "cancel" {
						cancel()
						return context.Canceled
					}
					if tc.fail != "create" && tc.fail != "no-id" {
						_, _ = cmd.Stdout.Write([]byte("created-container-id\n"))
					}
				case "rm":
					if !reflect.DeepEqual(args[2:], []string{"-v", "--force", container}) {
						t.Fatalf("cleanup did not use unique name: %v", args)
					}
					deadline, ok := commandCtx.Deadline()
					if !ok || time.Until(deadline) > 30*time.Second || commandCtx.Err() != nil {
						t.Fatalf("cleanup context not live and bounded: %v", commandCtx.Err())
					}
				}
				if args[1] == tc.fail {
					return errors.New("synthetic runtime failure")
				}
				return nil
			})
			if tc.fail == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				code := e.CodeEngineCapability
				if tc.fail == "cancel" {
					code = e.CodeTimeout
				}
				assertFactoryErrorCode(t, err, code)
				if tc.fail == "create" && !strings.Contains(err.Error(), "builds path must exist at the same absolute path on the host daemon") {
					t.Fatalf("missing prerequisite: %v", err)
				}
			}
			want := []string{"create", "rm"}
			if !reflect.DeepEqual(commands, want) {
				t.Fatalf("commands=%v", commands)
			}
			entries, err := os.ReadDir(".")
			if err != nil || len(entries) != 0 {
				t.Fatalf("probe workspace remains: %v, %v", entries, err)
			}
		})
	}
}

func TestGitLabDiskProbeDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, fail, stderr, want string
		absent                   []string
	}{
		{"runtime stderr", "create", "mount denied\x1b\n", "mount denied", []string{"\x1b"}},
		{"bounded", "create", "mount denied\n" + strings.Repeat("x", 4096), "mount denied", []string{strings.Repeat("x", 100)}},
		{"credentials", "create", "mount denied\nhttps://user:syntheticpass@example.test/path\nAuthorization: Bearer syntheticvalue\ntoken=synthetictoken\npassword=syntheticpassword\n", "[redacted]", []string{"syntheticpass", "syntheticvalue", "synthetictoken", "syntheticpassword"}},
		{"signed URL", "create", "fetch https://example.test/path?X-Amz-Signature=abc123#fragment\n", "https://example.test/path", []string{"X-Amz-Signature", "abc123", "fragment"}},
		{"short prefixed token", "create", "failed glpat-abcdefghij1234567890\n", "[redacted]", []string{"abcdefghij1234567890"}},
		{"long hex", "create", "failed " + strings.Repeat("a1", 20), "[redacted]", []string{strings.Repeat("a1", 20)}},
		{"long base64", "create", "failed " + strings.Repeat("Ab9/", 10), "[redacted]", []string{strings.Repeat("Ab9/", 10)}},
		{"userinfo URL", "create", "https://user:syntheticpass@example.test/path", "[redacted]", []string{"syntheticpass"}},
		{"actionable", "create", "mount denied: host path does not exist", "mount denied: host path does not exist", nil},
		{"cleanup", "rm", "", "remove GitLab workspace bind probe container", []string{"builds path must exist"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			err := probeGitLabDiskWorkspaceWithRunner(t.Context(), "docker", "linux/amd64", "image", func(_ context.Context, cmd *exec.Cmd) error {
				if cmd.Args[1] == tc.fail {
					if cmd.Stderr != nil {
						_, _ = cmd.Stderr.Write([]byte(tc.stderr))
					}
					return errors.New("runtime failed")
				}
				if cmd.Args[1] == "create" {
					_, _ = cmd.Stdout.Write([]byte("container-id"))
				}
				return nil
			})
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			message := err.Error()
			if !strings.Contains(message, tc.want) || len(message) > gitlabProbeStderrLimit+256 || strings.Count(message, "builds path must exist") > 1 {
				t.Fatalf("unexpected diagnostic: %q", message)
			}
			for _, forbidden := range tc.absent {
				if strings.Contains(message, forbidden) {
					t.Fatalf("diagnostic contains %q: %q", forbidden, message)
				}
			}
		})
	}
}

func TestGitLabDiskProbeRemoval(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic string
		createFails      bool
		wantCode         e.Code
	}{
		{"already removed", "Error response from daemon: No such container: %s\n", false, ""},
		{"never created", "Error response from daemon: No such container: %s\n", true, e.CodeEngineCapability},
		{"different container", "Error response from daemon: No such container: another-container\n", false, e.CodeEngineCapability},
		{"other missing resource", "Error response from daemon: network not found\n", false, e.CodeEngineCapability},
		{"daemon unavailable", "Cannot connect to the Docker daemon\n", false, e.CodeEngineCapability},
		{"additional error", "Error response from daemon: No such container: %s\npermission denied\n", false, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			err := probeGitLabDiskWorkspaceWithRunner(t.Context(), "docker", "linux/amd64", "image", func(_ context.Context, cmd *exec.Cmd) error {
				if cmd.Args[1] == "create" {
					if tc.createFails {
						return errors.New("create failed")
					}
					_, _ = cmd.Stdout.Write([]byte("container-id\n"))
					return nil
				}
				_, _ = cmd.Stderr.Write([]byte(strings.ReplaceAll(tc.diagnostic, "%s", cmd.Args[len(cmd.Args)-1])))
				return errors.New("remove failed")
			})
			if tc.wantCode == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertFactoryErrorCode(t, err, tc.wantCode)
				if tc.createFails && strings.Contains(err.Error(), "remove GitLab workspace bind probe container") {
					t.Fatalf("absence masked the create failure: %v", err)
				}
			}
		})
	}
}

func TestGitLabDiskProbeStdout(t *testing.T) {
	for _, tc := range []struct {
		name, stdout string
		createFails  bool
	}{
		{"at bound", "container-id\n" + strings.Repeat("x", gitlabProbeStderrLimit-len("container-id\n")), false},
		{"above bound", "container-id\n" + strings.Repeat("x", 2*gitlabProbeStderrLimit), false},
		{"redacted", "container-id\ntoken=synthetic-stdout-secret\n", false},
		{"failed create", "token=synthetic-stdout-secret\n" + strings.Repeat("x", 2*gitlabProbeStderrLimit), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			err := probeGitLabDiskWorkspaceWithRunner(t.Context(), "docker", "linux/amd64", "image", func(_ context.Context, cmd *exec.Cmd) error {
				if cmd.Args[1] != "create" {
					return nil
				}
				n, err := cmd.Stdout.Write([]byte(tc.stdout))
				if err != nil || n != len(tc.stdout) {
					t.Fatalf("stdout write = %d, %v", n, err)
				}
				capture, ok := cmd.Stdout.(*gitlabProbeStderr)
				if !ok || capture.buf.Len() > gitlabProbeStderrLimit {
					t.Fatal("stdout was not bounded")
				}
				if strings.Contains(capture.detail(), "synthetic-stdout-secret") {
					t.Fatal("stdout detail was not redacted")
				}
				if tc.createFails {
					return errors.New("create failed")
				}
				return nil
			})
			if tc.createFails {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if strings.Contains(err.Error(), "synthetic-stdout-secret") {
					t.Fatal("stdout secret leaked into error")
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

type gitlabDiskProviderFixture struct {
	plan          *Plan
	op            gitlabOperation
	job           GitLabJobContext
	branchHits    atomic.Int64
	artifactHits  atomic.Int64
	bootstrap     string
	retry         atomic.Bool
	failOperation atomic.Bool
	failOrdinary  atomic.Bool
	reads         atomic.Int64
	jobs          map[string]provider.Job
	members       map[string][]byte
}

// Like the native provider/finalizer fixtures, this serves authenticated HTTPS
// metadata through the production client. Only checkout verification is omitted:
// these tests must not invoke Git or need a real repository/daemon.
func newGitLabDiskProviderFixture(t *testing.T, finalizer, protected bool, bootstrap string) *gitlabDiskProviderFixture {
	t.Helper()
	f := &gitlabDiskProviderFixture{bootstrap: bootstrap, jobs: map[string]provider.Job{}, members: map[string][]byte{}}
	var jobs []provider.Job
	var self provider.Job
	started := time.Now().UTC().Format(time.RFC3339Nano)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pipeline := map[string]any{"id": 2, "project_id": 123, "sha": strings.Repeat("a", 40), "ref": "main", "source": "push"}
		jobJSON := func(job provider.Job) map[string]any {
			return map[string]any{"id": job.ID, "name": job.Name, "status": job.Status, "tag": false, "ref": "main", "started_at": started, "commit": map[string]any{"id": strings.Repeat("a", 40)}, "pipeline": pipeline}
		}
		switch r.URL.Path {
		case "/api/v4/projects/123":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 123, "ci_config_path": nil, "default_branch": "main"})
		case "/api/v4/projects/123/pipelines/2":
			_ = json.NewEncoder(w).Encode(pipeline)
		case "/api/v4/job":
			_ = json.NewEncoder(w).Encode(jobJSON(self))
		case "/api/v4/projects/123/repository/branches/main":
			f.branchHits.Add(1)
			if r.Header.Get("PRIVATE-TOKEN") != "synthetic-reader" {
				t.Error("branch lookup did not use API reader")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "main", "protected": protected})
		case "/api/v4/projects/123/pipelines/2/jobs":
			f.reads.Add(1)
			w.Header().Set("X-Next-Page", "")
			var rows []map[string]any
			for _, job := range jobs {
				if f.failOrdinary.Load() && job.Name == gitlabBootstrapJob(f.op.Platform) {
					job.Status = "failed"
				}
				if f.failOperation.Load() && job.Name == f.op.Job {
					job.Status = "failed"
				}
				if f.retry.Load() && job.Name == gitlabDiskBootstrapJob(f.op.Platform) {
					job.ID += 10000
				}
				rows = append(rows, jobJSON(job))
			}
			_ = json.NewEncoder(w).Encode(rows)
		default:
			f.artifactHits.Add(1)
			if raw, ok := f.members[r.URL.Path]; ok {
				if raw == nil {
					http.NotFound(w, r)
				} else {
					_, _ = w.Write(raw)
				}
				return
			}
			t.Errorf("unexpected provider work: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	f.plan = gitlabDiskPlan(t, "linux/amd64", false, func(env *authored.Environment, _ *catalog.Catalog) {
		env.GitLab.APIURL = server.URL + "/api/v4"
		env.GitLab.CertificateAuthority = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	})
	projection, err := projectGitLabGraph(t.Context(), f.plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range projection.Operations {
		if op.DiskOutput != "" {
			f.op = op
		}
	}
	names, err := GitLabJobNames(t.Context(), f.plan)
	if err != nil {
		t.Fatal(err)
	}
	role := f.op.Job
	if finalizer {
		role = gitlabFinalizerJob
	}
	for i, name := range names {
		job := provider.Job{ID: uint64(i + 10), Name: name, Status: "success"}
		if name == gitlabDiskBootstrapJob(f.op.Platform) {
			job.Status = bootstrap
		}
		if name == role {
			job.Status = "running"
			self = job
		}
		if name != gitlabDiskBootstrapJob(f.op.Platform) || bootstrap != "absent" {
			jobs = append(jobs, job)
			f.jobs[name] = job
		}
	}
	f.job = GitLabJobContext{ProjectID: 123, PipelineID: 2, JobID: self.ID, Commit: strings.Repeat("a", 40), Ref: "main", Source: "push"}
	t.Chdir(t.TempDir())
	if _, err := Generate(t.Context(), f.plan, EngineGitLab, ".", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".gitlab-ci.yml", []byte("include:\n  - local: .gitlab/nvkr-run/pipeline.yml\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FF_GIT_URLS_WITHOUT_TOKENS", "true")
	t.Setenv("CI_JOB_TOKEN", "synthetic-job")
	t.Setenv("NVKR_API_READ", "synthetic-reader")
	return f
}

func gitlabDiskTestAdmission(ctx context.Context, plan *Plan, job GitLabJobContext, role string) (*GitLabFinalizer, error) {
	return admitGitLabJobWithCheckout(ctx, plan, job, role, func(context.Context, GitLabJobContext, provider.Config) error { return nil })
}

func TestGitLabDiskAuthenticatedProtectedBranch(t *testing.T) {
	for _, finalizer := range []bool{false, true} {
		name := "disk job"
		if finalizer {
			name = "finalizer"
		}
		t.Run(name, func(t *testing.T) {
			f := newGitLabDiskProviderFixture(t, finalizer, false, "success")
			var prepared bool
			var err error
			if finalizer {
				var owner *GitLabFinalizer
				owner, err = gitlabDiskTestAdmission(t.Context(), f.plan, f.job, gitlabFinalizerJob)
				if owner != nil {
					_ = owner.Close()
					t.Fatal("unprotected finalizer admitted")
				}
			} else {
				err = runGitLabDisk(t.Context(), f.plan, f.op.DiskOutput, GitLabDiskOptions{Job: f.job}, gitlabDiskRuntime{admit: gitlabDiskTestAdmission,
					capture: func(context.Context, *Plan, GitLabJobContext) (*Plan, error) {
						prepared = true
						return nil, e.New(e.CodeInternal, "unexpected capture")
					},
				})
			}
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if f.branchHits.Load() != 1 || f.artifactHits.Load() != 0 || prepared {
				t.Fatalf("branch=%d artifacts=%d prepared=%v", f.branchHits.Load(), f.artifactHits.Load(), prepared)
			}
		})
	}
}

func TestRunGitLabDiskContract(t *testing.T) {
	for _, tc := range []struct {
		name         string
		code         e.Code
		outcome, ran bool
	}{
		{"success", "", true, true},
		{"ordinary bootstrap failed", "", true, true},
		{"bootstrap failed", e.CodeProvenanceMissing, false, false},
		{"bootstrap running", e.CodeProvenanceMissing, false, false},
		{"bootstrap missing", e.CodeVerifyFailed, false, false},
		{"plan drift", e.CodePipelineDrift, false, false},
		{"probe failure", e.CodeEngineCapability, false, false},
		{"build failure", e.CodeBuildFailed, true, true},
		{"carrier root failure", e.CodeEngineCapability, true, true},
		{"build and carrier root failure", e.CodeBuildFailed, true, true},
		{"pack failure", e.CodeReleaseIncomplete, true, true},
		{"late retry", e.CodeProvenanceMissing, true, true},
		{"bootstrap retry during build", e.CodeProvenanceMissing, true, true},
		{"output cleanup failure", e.CodeInternal, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bootstrap := "success"
			if tc.name == "bootstrap failed" {
				bootstrap = "failed"
			}
			if tc.name == "bootstrap running" {
				bootstrap = "running"
			}
			if tc.name == "bootstrap missing" {
				bootstrap = "absent"
			}
			f := newGitLabDiskProviderFixture(t, false, true, bootstrap)
			if tc.name == "ordinary bootstrap failed" {
				f.failOrdinary.Store(true)
			}
			var steps []string
			var carrierPaths []string
			native := gitlabDiskRuntime{
				admit: gitlabDiskTestAdmission,
				capture: func(context.Context, *Plan, GitLabJobContext) (*Plan, error) {
					steps = append(steps, "capture")
					if tc.name == "plan drift" {
						p := *f.plan
						p.GeneratorVersion = "different"
						return &p, nil
					}
					return f.plan, nil
				},
				prepare: func(ctx context.Context, p *Plan, op gitlabOperation, state *gitlabAdmission, _ GitLabDiskOptions) (*gitlabDiskExecution, error) {
					steps = append(steps, "restore")
					_, artifacts := planIndex(p)
					for _, input := range op.Inputs {
						producer := state.projection.Jobs[artifacts[input.ID].Producer]
						job, ok := state.receipt.Job(producer)
						if !ok || job.Status != "success" {
							t.Fatalf("missing synthetic restored producer %s", producer)
						}
						state.acquired[producer] = job
					}
					cleanup, err := gitlabDiskOutputCleanup(ctx, p, op)
					if err != nil {
						return nil, err
					}
					return &gitlabDiskExecution{
						run: func(context.Context) error {
							steps = append(steps, "packer")
							if tc.name == "build failure" || tc.name == "build and carrier root failure" {
								return e.New(e.CodeBuildFailed, "synthetic Packer failure")
							}
							_, artifacts := planIndex(p)
							for _, node := range op.Nodes {
								for _, id := range gitlabTransportedNodeOutputs(p, node, artifacts) {
									path := artifacts[id].Path
									if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
										t.Fatal(err)
									}
									if err := os.WriteFile(path, []byte("synthetic disk/result"), 0600); err != nil {
										t.Fatal(err)
									}
									carrierPaths = append(carrierPaths, gitlabCarrierPath(node.ID, id))
								}
							}
							if tc.name == "pack failure" {
								// The second carrier source disappears after the first can be packed.
								count := 0
								for _, node := range op.Nodes {
									for _, id := range gitlabTransportedNodeOutputs(p, node, artifacts) {
										count++
										if count == 2 {
											if err := os.Remove(artifacts[id].Path); err != nil {
												t.Fatal(err)
											}
										}
									}
								}
								if count < 2 {
									t.Fatal("fixture lacks two carrier sources")
								}
							}
							if tc.name == "bootstrap retry during build" {
								f.retry.Store(true)
							}
							return nil
						},
						close: func() error {
							steps = append(steps, "cleanup")
							if tc.code == "" || tc.name == "late retry" || tc.name == "output cleanup failure" {
								for _, path := range carrierPaths {
									if _, err := os.Stat(path); err != nil {
										t.Fatalf("cleanup preceded carrier packing: %v", err)
									}
								}
							}
							err := cleanup()
							if tc.name == "output cleanup failure" {
								return e.New(e.CodeInternal, "synthetic cleanup failure")
							}
							return err
						},
					}, nil
				},
				pull: func(context.Context, *Plan, gitlabOperation, ir.Node, GitLabDiskOptions) error {
					steps = append(steps, "pull")
					return nil
				},
				probe: func(context.Context, string, string, string) error {
					steps = append(steps, "probe")
					if tc.name == "probe failure" {
						return e.New(e.CodeEngineCapability, "GitLab disk builds path must exist at the same absolute path on the host daemon: synthetic failed bind probe")
					}
					return nil
				},
				carriers: func() (*gitlabDiskCarriers, error) {
					if tc.name == "carrier root failure" || tc.name == "build and carrier root failure" {
						return nil, e.New(e.CodeEngineCapability, "synthetic carrier root failure")
					}
					c, err := newGitLabDiskCarriers()
					if tc.name == "late retry" {
						f.retry.Store(true)
					}
					return c, err
				},
			}
			err := runGitLabDisk(t.Context(), f.plan, f.op.DiskOutput, GitLabDiskOptions{Job: f.job}, native)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertFactoryErrorCode(t, err, tc.code)
			}
			ran := false
			for _, step := range steps {
				if step == "packer" {
					ran = true
				}
			}
			if ran != tc.ran {
				t.Fatalf("steps=%v", steps)
			}
			if tc.name == "probe failure" && strings.Count(err.Error(), "builds path must exist at the same absolute path on the host daemon") != 1 {
				t.Fatalf("missing or repeated bind prerequisite: %v", err)
			}
			if tc.ran && !reflect.DeepEqual(steps, []string{"capture", "restore", "pull", "probe", "packer", "cleanup"}) {
				t.Fatalf("ordering=%v", steps)
			}
			for _, node := range f.op.Nodes {
				raw, readErr := os.ReadFile(gitlabOutcomePath(node.ID))
				if !tc.outcome {
					if !os.IsNotExist(readErr) {
						t.Fatalf("unexpected outcome: %v", readErr)
					}
					continue
				}
				if readErr != nil {
					t.Fatal(readErr)
				}
				var o gitlabOutcome
				if err := json.Unmarshal(raw, &o); err != nil {
					t.Fatal(err)
				}
				status := "success"
				if tc.code != "" {
					status = "failed"
				}
				if o.Status != status || o.ExitCode != e.ExitCode(err) {
					t.Fatalf("outcome=%+v error=%v", o, err)
				}
				if want := f.jobs[gitlabDiskBootstrapJob(f.op.Platform)].ID; o.DiskBootstrapJobID != want {
					t.Fatalf("consumed disk bootstrap ID=%d, want original %d", o.DiskBootstrapJobID, want)
				}
				if tc.code != "" && len(o.Carriers) != 0 {
					t.Fatal("failed outcome retained carrier claims")
				}
			}
			for _, path := range carrierPaths {
				_, statErr := os.Stat(path)
				if tc.code == "" {
					if statErr != nil {
						t.Fatalf("missing carrier: %v", statErr)
					}
				} else if !os.IsNotExist(statErr) {
					t.Fatalf("failed carrier remains: %s: %v", path, statErr)
				}
			}
			if _, err := os.Stat(".nvkr/factory/" + f.op.DiskOutput); !os.IsNotExist(err) {
				t.Fatalf("raw output survives: %v", err)
			}
			if f.artifactHits.Load() != 0 {
				t.Fatal("unexpected restore request")
			}
		})
	}
}

func TestGitLabDiskInspectionProfilesBeforeCompileOrOutput(t *testing.T) {
	base := gitlabDiskPlan(t, "linux/amd64", false, nil)
	env := base.Environment.Clone()
	env.DiskInspectionProfiles = diskPublicationPlanFixture(t, "linux/amd64").Environment.DiskInspectionProfiles
	stack, err := catalog.ApplyStack(base.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Compile(t.Context(), base.Definition, env, stack, base.GeneratorVersion)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "diskInspectionProfiles") {
		t.Fatal(err)
	}
	base.Environment = env
	dest := filepath.Join(t.TempDir(), "absent")
	_, err = Generate(t.Context(), base, EngineGitLab, dest, false)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("generated root exists after inspection-profile refusal: %v", err)
	}
}

func TestGitLabDiskBootstrapNeedsUpstreamProducer(t *testing.T) {
	plan := gitlabDiskPlan(t, "linux/amd64", false, nil)
	projection, err := projectGitLabGraph(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := RenderGitLab(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(bundle.Files[GitLabWorkflowPath], &document); err != nil {
		t.Fatal(err)
	}
	for _, op := range projection.Operations {
		if op.DiskOutput == "" || len(op.Inputs) == 0 {
			continue
		}
		producer := projection.Jobs[op.Inputs[0].Producer]
		if !slices.Contains(op.Needs, producer) {
			t.Fatalf("fixture producer %q missing from projected needs %v", producer, op.Needs)
		}
		needs := document[op.Job].(map[string]any)["needs"].([]any)
		want := []any{map[string]any{"job": gitlabDiskBootstrapJob(op.Platform), "artifacts": true}}
		for _, parent := range op.Needs {
			want = append(want, map[string]any{"job": parent, "artifacts": false})
		}
		if !reflect.DeepEqual(needs, want) {
			t.Fatalf("disk needs = %v, want %v", needs, want)
		}
		return
	}
	t.Fatal("fixture has no disk operation with an upstream input producer")
}

func TestGitLabDiskBootstrapWorkflowSize(t *testing.T) {
	projection := &gitlabGraph{DiskPlatforms: []string{"linux/amd64"}}
	oversized := bytes.Repeat([]byte("!"), (4<<20)+1)
	if err := validateGitLabDiskBootstrap(projection, oversized, oversized); err != nil {
		t.Fatalf("identical workflow rejected: %v", err)
	}
	err := validateGitLabDiskBootstrap(projection, oversized, []byte("expected"))
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "4 MiB") {
		t.Fatalf("oversized input was not rejected before parsing: %v", err)
	}
}

func TestGitLabDiskWorkflowReadAdmissionBound(t *testing.T) {
	for _, size := range []int{maxGitLabWorkflowBytes, maxGitLabWorkflowBytes + 1} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			f := newGitLabDiskProviderFixture(t, false, true, "success")
			raw, err := os.ReadFile(GitLabWorkflowPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("generated disk workflow: %d bytes; read limit: %d bytes", len(raw), maxGitLabWorkflowBytes)
			if len(raw) >= maxGitLabWorkflowBytes/2 {
				t.Fatal("disk workflow no longer has at least 2x read-bound margin")
			}
			// A comment preserves the disk route but must still fail complete
			// generated-byte verification after the bounded read admits it.
			raw = append(raw, '\n', '#')
			raw = append(raw, bytes.Repeat([]byte(" "), size-len(raw))...)
			if err := os.WriteFile(GitLabWorkflowPath, raw, 0644); err != nil {
				t.Fatal(err)
			}
			owner, err := gitlabDiskTestAdmission(t.Context(), f.plan, f.job, f.op.Job)
			if owner != nil {
				_ = owner.Close()
				t.Fatal("changed workflow admitted")
			}
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			readFailure := strings.Contains(err.Error(), "opening GitLab disk bootstrap route")
			if size > maxGitLabWorkflowBytes {
				if !readFailure {
					t.Fatalf("oversized workflow passed the read boundary: %v", err)
				}
			} else if !strings.Contains(err.Error(), "generated Run member "+GitLabWorkflowPath+" differs") {
				t.Fatalf("workflow at read limit did not reach generated-byte verification: %v", err)
			}
			if f.branchHits.Load() != 0 || f.artifactHits.Load() != 0 {
				t.Fatal("changed workflow reached provider work")
			}
		})
	}
}

func TestGitLabDiskBootstrapSubstitutionRefused(t *testing.T) {
	for _, finalizer := range []bool{false, true} {
		for _, tc := range []string{"ordinary job", "ordinary runner bootstrap", "ordinary executable", "ordinary checksum", "ordinary artifact directory", "ordinary tags", "unprotected bootstrap", "extra ordinary download", "missing parent", "parent artifact download"} {
			t.Run(fmt.Sprintf("finalizer=%t/%s", finalizer, tc), func(t *testing.T) {
				f := newGitLabDiskProviderFixture(t, finalizer, true, "success")
				bundle, err := RenderGitLab(t.Context(), f.plan)
				if err != nil {
					t.Fatal(err)
				}
				var document map[string]any
				if err := yaml.Unmarshal(bundle.Files[GitLabWorkflowPath], &document); err != nil {
					t.Fatal(err)
				}
				job := document[f.op.Job].(map[string]any)
				bootstrap := document[gitlabDiskBootstrapJob(f.op.Platform)].(map[string]any)
				diskDir, ordinaryDir := gitlabDiskBootstrapDirectory(f.op.Platform), gitlabBootstrapDirectory(f.op.Platform)
				switch tc {
				case "ordinary job":
					job["needs"] = []map[string]any{{"job": gitlabBootstrapJob(f.op.Platform), "artifacts": true}}
				case "ordinary runner bootstrap":
					// Substitute the entire helper route, not just one field.
					job["needs"].([]any)[0].(map[string]any)["job"] = gitlabBootstrapJob(f.op.Platform)
					script := job["script"].([]any)[0].(string)
					job["script"] = []string{strings.ReplaceAll(script, diskDir, ordinaryDir)}
				case "ordinary executable":
					script := job["script"].([]any)[0].(string)
					job["script"] = []string{strings.ReplaceAll(script, shellQuote(diskDir+"/nvkr-exec"), shellQuote(ordinaryDir+"/nvkr-exec"))}
				case "ordinary checksum":
					script := job["script"].([]any)[0].(string)
					oldPattern := "(cd " + shellQuote(diskDir) + " && sha256sum"
					newPattern := "(cd " + shellQuote(ordinaryDir) + " && sha256sum"
					if strings.Count(script, oldPattern) != 1 {
						t.Fatal("fixture must have exactly one disk checksum cd")
					}
					changed := strings.Replace(script, oldPattern, newPattern, 1)
					executable := shellQuote(diskDir + "/nvkr-exec")
					if !strings.Contains(script, executable) || strings.Count(changed, executable) != strings.Count(script, executable) || strings.Contains(changed, shellQuote(ordinaryDir+"/nvkr-exec")) {
						t.Fatal("checksum-only mutation changed the executable path")
					}
					job["script"] = []string{changed}
				case "ordinary artifact directory":
					bootstrap["artifacts"].(map[string]any)["paths"] = []string{ordinaryDir}
				case "ordinary tags":
					bootstrap["tags"] = f.plan.Environment.GitLab.Runners[f.op.Platform].Tags
				case "unprotected bootstrap":
					delete(bootstrap, "rules")
				case "extra ordinary download":
					job["needs"] = append(job["needs"].([]any), map[string]any{"job": gitlabBootstrapJob(f.op.Platform), "artifacts": true})
				case "missing parent", "parent artifact download":
					needs := job["needs"].([]any)
					if len(needs) < 2 {
						t.Fatal("fixture has no parent need")
					}
					if tc == "missing parent" {
						job["needs"] = needs[:1]
					} else {
						needs[1].(map[string]any)["artifacts"] = true
					}
				}
				raw, err := yaml.Marshal(document)
				if err != nil {
					t.Fatal(err)
				}
				bundle.Files[GitLabWorkflowPath] = raw
				bundle.WorkflowDigest = pipeline.FileDigest(raw)
				assertFactoryErrorCode(t, ValidateGitLabBundle(t.Context(), f.plan, bundle), e.CodeEngineCapability)
				if err := os.WriteFile(GitLabWorkflowPath, raw, 0644); err != nil {
					t.Fatal(err)
				}
				if finalizer {
					owner, err := gitlabDiskTestAdmission(t.Context(), f.plan, f.job, gitlabFinalizerJob)
					if owner != nil {
						_ = owner.Close()
						t.Fatal("substituted bootstrap admitted")
					}
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				} else {
					err := runGitLabDisk(t.Context(), f.plan, f.op.DiskOutput, GitLabDiskOptions{Job: f.job}, gitlabDiskRuntime{admit: gitlabDiskTestAdmission})
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				}
				if f.branchHits.Load() != 0 || f.artifactHits.Load() != 0 {
					t.Fatal("substitution reached provider work")
				}
			})
		}
	}
}

func TestGitLabFinalizerRequiresDiskBootstrap(t *testing.T) {
	for _, tc := range []struct {
		status string
		code   e.Code
	}{
		{"absent", e.CodeVerifyFailed},
		{"failed", e.CodeReleaseIncomplete},
		{"running", e.CodeReleaseIncomplete},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f := newGitLabDiskProviderFixture(t, true, true, tc.status)
			owner, err := gitlabDiskTestAdmission(t.Context(), f.plan, f.job, gitlabFinalizerJob)
			if owner != nil {
				defer func() { _ = owner.Close() }()
				err = ValidateGitLabOutcomes(t.Context(), ".nvkr/factory", f.plan, owner)
			}
			assertFactoryErrorCode(t, err, tc.code)
			if f.artifactHits.Load() != 0 {
				t.Fatal("finalizer consumed artifacts before disk bootstrap success")
			}
		})
	}
}

func TestGitLabFinalizerRetainsDiskBootstrapID(t *testing.T) {
	f := newGitLabDiskProviderFixture(t, true, true, "success")
	owner, err := gitlabDiskTestAdmission(t.Context(), f.plan, f.job, gitlabFinalizerJob)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Close() }()
	// Fail at the later operation, after the finalizer retains bootstrap IDs,
	// before it requests outcomes. Revalidation must still detect a helper retry.
	f.failOperation.Store(true)
	assertFactoryErrorCode(t, ValidateGitLabOutcomes(t.Context(), ".nvkr/factory", f.plan, owner), e.CodeReleaseIncomplete)
	for _, name := range []string{gitlabDiskBootstrapJob(f.op.Platform), gitlabBootstrapJob(f.op.Platform)} {
		job, ok := owner.state.acquired[name]
		if !ok || job.ID == 0 || job.Status != "success" {
			t.Fatalf("bootstrap ID not retained: %s: %+v", name, job)
		}
	}
	f.retry.Store(true)
	assertFactoryErrorCode(t, owner.Revalidate(t.Context()), e.CodeProvenanceMissing)
}

// Serve a complete successful closure through the production provider and
// carrier clients, including outcomes for grouped nodes that export no bytes.
func gitlabDiskFinalizerMembers(t *testing.T, f *gitlabDiskProviderFixture) {
	t.Helper()
	owner := githubDiskBuildOwner(t, f.plan)
	if err := completeGitLabDiskBuild(t.Context(), f.plan, f.op.DiskOutput, owner); err != nil {
		t.Fatal(err)
	}
	projection, err := projectGitLabGraph(t.Context(), f.plan)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := f.plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	nodes, artifacts := planIndex(f.plan)
	producerRoot := t.TempDir()
	for _, id := range sortedKeys(nodes) {
		node := nodes[id]
		job := f.jobs[projection.Jobs[id]]
		outcome := gitlabOutcome{Schema: "nvkr.dev/gitlab-operation/v1", APIURL: f.plan.Environment.GitLab.APIURL,
			ProjectID: f.job.ProjectID, PipelineID: f.job.PipelineID, JobID: job.ID, Commit: f.job.Commit,
			Ref: f.job.Ref, Source: f.job.Source, Plan: digest, Node: id, Status: "success",
			Inputs: []gitlabInput{}, Carriers: []gitlabCarrier{}}
		if gitlabDiskOutput(f.plan, node) != "" {
			outcome.DiskBootstrapJobID = f.jobs[gitlabDiskBootstrapJob(f.op.Platform)].ID
		}
		for _, input := range node.Inputs {
			outcome.Inputs = append(outcome.Inputs, gitlabInput{Artifact: input, ProducerJobID: f.jobs[projection.Jobs[artifacts[input].Producer]].ID})
		}
		prefix := "/api/v4/projects/123/jobs/" + strconv.FormatUint(job.ID, 10) + "/artifacts/"
		for _, output := range projection.Outputs[id] {
			artifact := artifacts[output]
			var payload []byte
			if gitlabDiskOutput(f.plan, node) != "" {
				payload, err = os.ReadFile(artifact.Path)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				payload = []byte("synthetic source/material bytes for " + output)
			}
			path := filepath.Join(producerRoot, artifact.Path)
			if artifact.Kind == "source-closure" {
				path = filepath.Join(path, "source.txt")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, payload, 0600); err != nil {
				t.Fatal(err)
			}
			carrier := gitlabCarrierPath(id, output)
			if err := transportarchive.Pack(t.Context(), filepath.Join(producerRoot, carrier), producerRoot, []string{artifact.Path}); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(producerRoot, carrier))
			if err != nil {
				t.Fatal(err)
			}
			outcome.Carriers = append(outcome.Carriers, gitlabCarrier{Artifact: output, Digest: pipeline.FileDigest(raw), Bytes: int64(len(raw))})
			f.members[prefix+carrier] = raw
		}
		raw, err := canonical.Marshal(outcome)
		if err != nil {
			t.Fatal(err)
		}
		f.members[prefix+gitlabOutcomePath(id)] = raw
	}
	// Finalization must restore its bytes from the provider, not the producer's
	// workspace used above to create the raw QCOW2 and producer-result records.
	if err := os.Rename(".nvkr/factory", ".nvkr/producer-factory"); err != nil {
		t.Fatal(err)
	}
}

func TestGitLabDiskFinalizerCompleteClosure(t *testing.T) {
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"unchanged", ""},
		{"bootstrap retried before finalizer admission", e.CodeProvenanceMissing},
		{"missing grouped terminal outcome", e.CodeFetchFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGitLabDiskProviderFixture(t, true, true, "success")
			gitlabDiskFinalizerMembers(t, f)
			switch tc.name {
			case "bootstrap retried before finalizer admission":
				// The disk job and every outcome/carrier remain unchanged; only
				// the already-successful disk bootstrap is replaced by a retry.
				f.retry.Store(true)
			case "missing grouped terminal outcome":
				found := false
				for _, node := range f.op.Nodes {
					if node.Kind == NodeVerify {
						_, artifacts := planIndex(f.plan)
						if len(gitlabTransportedNodeOutputs(f.plan, node, artifacts)) != 0 {
							t.Fatal("terminal node unexpectedly exports a carrier")
						}
						path := "/api/v4/projects/123/jobs/" + strconv.FormatUint(f.jobs[f.op.Job].ID, 10) + "/artifacts/" + gitlabOutcomePath(node.ID)
						f.members[path] = nil
						found = true
					}
				}
				if !found {
					t.Fatal("fixture lacks a grouped terminal outcome")
				}
			}
			owner, err := gitlabDiskTestAdmission(t.Context(), f.plan, f.job, gitlabFinalizerJob)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = owner.Close() }()
			err = ValidateGitLabOutcomes(t.Context(), ".nvkr/factory", f.plan, owner)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, artifacts := planIndex(f.plan)
			for _, expected := range f.plan.LifecycleOutputs {
				observed, err := ObserveGitLabDisk(t.Context(), f.plan, expected, artifacts)
				if err != nil || observed.Digest != pipeline.FileDigest(testQCOW2HeaderPayload()) {
					t.Fatalf("restored disk observation=%+v: %v", observed, err)
				}
			}
		})
	}
}

func TestGitLabDiskPullUsesPackerDockerEnvironment(t *testing.T) {
	plan := gitlabDiskPlan(t, "linux/amd64", false, nil)
	t.Setenv("DOCKER_HOST", "tcp://untrusted.example:2375")
	t.Setenv("DOCKER_CONTEXT", "untrusted")
	t.Setenv("DOCKER_CONFIG", "/untrusted")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nprintf '%s|%s|%s' \"$DOCKER_HOST\" \"$DOCKER_CONFIG\" \"${DOCKER_CONTEXT-unset}\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	var stdout bytes.Buffer
	err := pullGitLabDiskToolchain(t.Context(), plan, gitlabOperation{Platform: "linux/amd64"}, ir.Node{Toolchain: "example.test/packer@sha256:" + strings.Repeat("a", 64)}, GitLabDiskOptions{Stdout: &stdout})
	if err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "unix:///var/run/docker.sock|/proc/self/fd|unset" {
		t.Fatalf("pull environment: %q", stdout.String())
	}
}

func TestGitLabDiskDiagnosticsPreserveCheckout(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			plan := gitlabDiskPlan(t, "linux/amd64", false, nil)
			t.Chdir(t.TempDir())
			if existing {
				if err := os.Mkdir("diagnostics", 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile("diagnostics/README.md", []byte("checkout"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// No producer is selected, so admission refuses after the private
			// sink is created. Its cleanup must preserve checkout-owned paths.
			observed := false
			ctx := gitlabDiagnosticTestContext{Context: t.Context(), observe: func() {
				attempts, err := filepath.Glob(".nvkr-gitlab-diagnostics-*")
				if err != nil {
					t.Fatal(err)
				}
				if len(attempts) == 1 {
					info, err := os.Stat(attempts[0])
					if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
						t.Fatalf("attempt is not private: %v: %v", info, err)
					}
					observed = true
				}
			}}
			err := executeAdmittedGitLabDisk(ctx, plan, gitlabOperation{}, Node{ID: "absent"}, nil, nil, GitLabDiskOptions{})
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !observed {
				t.Fatal("diagnostic sink did not use a private attempt directory")
			}
			entries, err := filepath.Glob(".nvkr-gitlab-diagnostics-*")
			if err != nil || len(entries) != 0 {
				t.Fatalf("private attempt remains: %v: %v", entries, err)
			}
			if existing {
				raw, err := os.ReadFile("diagnostics/README.md")
				if err != nil || string(raw) != "checkout" {
					t.Fatalf("checkout diagnostics changed: %q: %v", raw, err)
				}
			} else if _, err := os.Lstat("diagnostics"); !os.IsNotExist(err) {
				t.Fatalf("checkout diagnostics created: %v", err)
			}
		})
	}
}

// Observe synchronous admission checkpoints without racing filesystem cleanup.
type gitlabDiagnosticTestContext struct {
	context.Context
	observe func()
}

func (ctx gitlabDiagnosticTestContext) Err() error {
	ctx.observe()
	return ctx.Context.Err()
}
