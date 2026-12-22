// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"archive/zip"
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func commitModuleFixture(t *testing.T, root string) {
	t.Helper()
	putFixture(t, filepath.Join(root, "ci-retry-fetch.sh"), string(readFile(t, "../../scripts/ci-retry-fetch.sh")), 0o600)
	runIn(t, root, "git", "init", "-q")
	runIn(t, root, "git", "add", "--", "go.mod", "go.sum")
	runIn(t, root, "git", "-c", "user.name=Module Fixture", "-c", "user.email=fixture@example.invalid",
		"commit", "-qm", "test: pin fixture module inputs")
}

func TestDownloadModulesBeforeBuild(t *testing.T) {
	for _, tc := range []struct{ workflow, job, build string }{
		{"e2e-quick.yml", "quick", "make e2e-quick"},
		{"nvke-os-validation.yaml", "fetch-nvke-source", "CGO_ENABLED=0 go build -trimpath -o nvkr-exec ./cmd/nvkr"},
	} {
		steps := readPrivateStorageWorkflow(t, tc.workflow).Jobs[tc.job].Steps
		i := slices.IndexFunc(steps, func(step storageWorkflowStep) bool { return step.Run == tc.build })
		if i < 1 || steps[i-1].Run != "bash scripts/ci-download-modules.sh" || steps[i-1].Env["GOTOOLCHAIN"] != "local" ||
			steps[i-1].If != "" || steps[i-1].ContinueOnError != nil {
			t.Errorf("%s: download and verify modules before %s", tc.workflow, tc.build)
		}
	}
}

func TestMergeGateModuleProxyEnvironment(t *testing.T) {
	workflow := readPrivateStorageWorkflow(t, "merge-gate.yaml")
	check := func(scope string, env map[string]string) {
		t.Helper()
		for _, key := range []string{"GOSUMDB", "GONOSUMDB", "GONOSUMCHECK", "GOPRIVATE", "GOINSECURE", "GONOPROXY", "GOFLAGS", "GOMODCACHE", "GOPROXY"} {
			if _, set := env[key]; set {
				t.Errorf("%s must not override %s", scope, key)
			}
		}
	}
	check("workflow", workflow.Env)
	fetchEnv := map[string]string{
		"GOTOOLCHAIN": "local", "GOPROXY": "https://proxy.golang.org", "GOMODCACHE": "${{ runner.temp }}/go-proxy",
	}
	verifyEnv := map[string]string{
		"GOTOOLCHAIN": "local",
		"GOPROXY":     "${{ steps.modules.outputs.cache-hit == 'true' && format('file://{0}/go-proxy/cache/download', runner.temp) || 'https://proxy.golang.org' }}",
	}
	for name, job := range workflow.Jobs {
		check(name, job.Env)
		for _, step := range job.Steps {
			switch {
			case name == "check-paths" && step.ID == "fetch-modules":
				if !maps.Equal(step.Env, fetchEnv) {
					t.Errorf("unexpected public download environment: %v", step.Env)
				}
			case step.ID == "verify-modules":
				if !maps.Equal(step.Env, verifyEnv) {
					t.Errorf("%s: unexpected verification environment: %v", name, step.Env)
				}
			default:
				check(name+"/"+step.Name, step.Env)
			}
		}
	}
}

func TestMergeGateModuleProxy(t *testing.T) {
	job := readMergeGateJobs(t)["check-paths"]
	all := job.Steps
	start := slices.IndexFunc(all, func(step mergeGateStep) bool { return step.ID == "modules" })
	if start < 0 || start+2 >= len(all) {
		t.Fatal("missing module proxy lookup, fetch or save")
	}
	lookup, fetch, save := all[start], all[start+1], all[start+2]
	// Non-PR events always fill; a PR fills only when it changes code.
	if lookup.If != "github.event_name != 'pull_request' || steps.changes.outputs.code == 'true'" {
		t.Fatalf("module proxy lookup condition = %q", lookup.If)
	}
	// The optional cache steps must not consume the original five-minute budget.
	if budget := 5 + lookup.TimeoutMinutes + fetch.TimeoutMinutes + save.TimeoutMinutes; job.TimeoutMinutes <= budget {
		t.Fatalf("check-paths timeout %d must exceed its original and module cache budgets %d", job.TimeoutMinutes, budget)
	}
	if lookup.With["lookup-only"] != true || !strings.HasPrefix(lookup.Uses, "actions/cache/restore@") ||
		fetch.ID != "fetch-modules" || save.ID != "save-modules" ||
		fetch.If != "steps.modules.outcome == 'success' && steps.modules.outputs.cache-hit != 'true'" ||
		!strings.HasPrefix(save.Uses, "actions/cache/save@") ||
		save.If != "steps.fetch-modules.outputs.complete == 'true'" ||
		fetch.ContinueOnError != nil || fetch.TimeoutMinutes != 1 {
		t.Fatal("check-paths must populate an isolated public module proxy on a miss")
	}
	for _, tc := range []struct {
		name, status, change, output string
		exit                         int
	}{
		{"complete", "0", "", "complete=true\n", 0},
		{"defer slow fill", "124", "", "", 0},
		{"propagate failure", "1", "", "", 1},
		{"modified sum", "0", "go.sum", "", 1},
		{"modified sum before timeout", "124", "go.sum", "", 1},
		{"modified mod before timeout", "124", "go.mod", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			output := filepath.Join(root, "outputs")
			for name, text := range map[string]string{
				"outputs": "",
				"go.mod":  "module example.com/test\n",
				"go.sum":  "",
				"timeout": `#!/bin/sh
[ "$*" = '45s bash scripts/ci-download-modules.sh' ] || exit 99
if [ -n "$CHANGE" ]; then echo changed >> "$CHANGE"; fi
exit "$STATUS"
`,
			} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			commitModuleFixture(t, root)
			log, code := runMergeGateStep(t, fetch, root, []string{"GITHUB_OUTPUT=" + output, "STATUS=" + tc.status, "CHANGE=" + tc.change})
			if code != tc.exit || string(readFile(t, output)) != tc.output {
				t.Fatalf("unexpected cache fill result: exit %d, %s", code, log)
			}
		})
	}
}

func TestMergeGateModuleProxyConsumers(t *testing.T) {
	var consumers []string
	for name, job := range readMergeGateJobs(t) {
		for i, step := range job.Steps {
			if !strings.HasPrefix(step.Uses, "actions/cache") {
				continue
			}
			if !allowedModuleCache("merge-gate.yaml", name, step.storageWorkflowStep) || step.ContinueOnError != nil || step.TimeoutMinutes != 1 {
				t.Fatalf("%s must use only the bounded module cache, with no report-only step", name)
			}
			if name == "check-paths" {
				if step.ID != "modules" && step.ID != "save-modules" {
					t.Fatalf("unexpected producer cache step %s", step.Name)
				}
				continue
			}
			consumers = append(consumers, name)
			if step.ID != "modules" || step.If != "" || step.With["lookup-only"] != nil || i+1 >= len(job.Steps) {
				t.Fatalf("%s must restore the module proxy before verification", name)
			}
			verify := job.Steps[i+1]
			if verify.ID != "verify-modules" || verify.Run != "bash scripts/ci-download-modules.sh" ||
				verify.If != "" || verify.ContinueOnError != nil || verify.TimeoutMinutes != 2 {
				t.Fatalf("%s must recheck proxy downloads in the runner's own cache", name)
			}
		}
	}
	slices.Sort(consumers)
	want := []string{"analyze", "boot-s3", "check", "file-sbom", "hello", "lint", "notices-regen", "tests", "upstream-pins", "vulnerabilities", "workflows-regen"}
	if !slices.Equal(consumers, want) {
		t.Fatalf("module proxy consumers = %v, want %v", consumers, want)
	}
}

func TestFetchDiagnostics(t *testing.T) {
	const git = "fatal: unable to access 'https://github.com/example/fixture': "
	const rpc = "error: RPC failed; "
	const pack = "\nfatal: expected 'packfile'"
	const truncated = "fetch-pack: unexpected disconnect while reading sideband packet\nfatal: early EOF\n"
	for _, tc := range []struct{ tool, diagnostic, want string }{
		{"git", truncated + "fatal: fetch-pack: invalid index-pack output", "connection"},
		{"git", truncated + "fatal: index-pack failed", "connection"},
		{"git", truncated + "fatal: unpack-objects failed", "connection"},
		{"git", "fatal: fetch-pack: invalid index-pack output", ""},
		{"git", "fatal: index-pack failed", ""},
		{"git", "fatal: unpack-objects failed", ""},
		{"git", git + "Could not resolve host: github.com", "connection"},
		{"git", git + "Recv failure: Connection reset by peer", "connection"},
		{"git", git + "Send failure: Broken pipe", "connection"},
		{"git", git + "OpenSSL SSL_connect: Connection reset by peer in connection to github.com:443", "connection"},
		{"git", git + "OpenSSL SSL_read: Connection reset by peer, errno 54", "connection"},
		{"git", git + "Failed to connect to objects.githubusercontent.com port 443", "connection"},
		{"git", git + "The requested URL returned error: 502", "connection"},
		{"git", rpc + "HTTP 502 curl 22 The requested URL returned error: 502\nfatal: expected flush after ref listing", "connection"},
		{"git", rpc + "HTTP 503 curl 22 The requested URL returned error: 503" + pack, "connection"},
		{"git", rpc + "curl 56 Recv failure: Connection reset by peer" + pack, "connection"},
		{"git", rpc + "curl 6 Could not resolve host: github.com" + pack, "connection"},
		{"git", rpc + "curl 7 Failed to connect to github.com port 443" + pack, "connection"},
		{"git", rpc + "curl 7 Failed to connect to github.com port 443: Connection timed out" + pack, "timeout"},
		{"git", rpc + "curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated." + pack, "connection"},
		{"git", rpc + "curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0" + pack, "connection"},
		{"git", rpc + "curl 28 Operation timed out\nfatal: the remote end hung up unexpectedly", "timeout"},
		{"git", rpc + "curl 92 HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR (err 2)\nfatal: fetch-pack: invalid index-pack output", "connection"},
		{"git", rpc + "curl 92 HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR_EXTRA" + pack, ""},
		{"git", rpc + "curl 7 early EOF" + pack, ""},
		{"git", rpc + "curl 35 OpenSSL SSL_connect: handshake failure" + pack, ""},
		{"git", rpc + "HTTP 429 curl 22 The requested URL returned error: 401" + pack, ""},
		{"git", "fatal: expected 'packfile'", ""},
		{"git", "remote: fatal: denied\nfatal: early EOF", ""},
		{"git", "remote: The requested URL returned error: 502", ""},
		{"git", git + "The requested URL returned error: 404", ""},
		{"git", git + "SSL certificate problem: unable to get local issuer certificate", ""},
		{"git", "fatal: remote error: upload-pack: not our ref abc", ""},
		{"helm", "Error: failed to fetch https://example.invalid/chart : 504 Gateway Timeout", "connection"},
		{"helm", "Error: Get \"https://example.invalid/chart\": net/http: TLS handshake timeout", "timeout"},
		{"helm", "Error: parsing Chart.lock: unexpected EOF", ""},
		{"helm", "Error: checksum mismatch: unexpected EOF", ""},
	} {
		t.Run(tc.diagnostic, func(t *testing.T) {
			step := mergeGateStep{Run: string(readFile(t, "../../scripts/ci-retry-fetch.sh")) + "\n" + `fetch_failure "$TOOL" <<< "$DIAGNOSTIC"`}
			out, code := runMergeGateStep(t, step, t.TempDir(), []string{"TOOL=" + tc.tool, "DIAGNOSTIC=" + tc.diagnostic})
			if code != 0 || strings.TrimSpace(out) != tc.want {
				t.Fatalf("exit %d, got %q, want %q", code, out, tc.want)
			}
		})
	}
}

func TestDownloadModulesDiagnostics(t *testing.T) {
	const reset = `go: example.com/dep@v1.0.0: read "https://proxy.golang.org/example.com/dep/@v/v1.0.0.zip": stream error: stream ID 277; INTERNAL_ERROR; received from peer`
	const module = "github.com/googleapis/enterprise-certificate-proxy"
	script := string(readFile(t, "../../scripts/ci-download-modules.sh"))
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"))
	writeFile(t, filepath.Join(root, "go.sum"))
	commitModuleFixture(t, root)
	for _, tc := range []struct {
		name, diagnostic string
		retries          int
	}{
		{"HTTP2", reset, 2},
		{"no cause", strings.TrimSuffix(reset, "; received from peer"), 2},
		{"lost connection", "go: Get: http2: client connection lost", 2},
		{"GOAWAY", "go: Get: http2: server sent GOAWAY and closed the connection; LastStreamID=1", 2},
		{"header timeout", "go: Get: context deadline exceeded (Client.Timeout exceeded while awaiting headers)", 2},
		{"dial timeout", "go: dial tcp: connect: connection timed out", 2},
		{"DNS", "go: dial tcp: lookup proxy.golang.org: no such host", 2},
		{"temporary DNS", "go: dial tcp: lookup proxy.golang.org: Temporary failure in name resolution", 2},
		{"read timeout", "go: read: operation timed out", 2},
		{"certificate in module path", "go: " + module + "@v0.3.26: reading https://proxy.golang.org/" + module + "/@v/v0.3.26.zip: 503 Service Unavailable", 2},
		{"certificate at end of path", "go: example.com/certificate: reading https://proxy.golang.org/example.com/certificate/@v/list: 503 Service Unavailable", 2},
		{"certificate at start of host", "go: certificate.example.com/dep@v1.0.0: reading https://proxy.golang.org/certificate.example.com/dep/@v/v1.0.0.zip: 503 Service Unavailable", 2},
		{"certificate", "go: certificate verification failed: EOF", 0},
		{"reset", "go: read tcp: read: connection reset by peer", 2},
		{"mixed", reset + "\ngo: example.com/other@v1.0.0: 404 Not Found", 0},
		{"unknown", "go: invalid module version", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := mergeGateStep{}
			step.Run = "go() { echo \"$DIAGNOSTIC\" >&2; return 23; }\nsleep() { :; }\n" + script
			out, code := runMergeGateStep(t, step, root, []string{"DIAGNOSTIC=" + tc.diagnostic})
			if code != 23 || strings.Count(out, "retrying in") != tc.retries || !strings.Contains(out, tc.diagnostic) {
				t.Fatalf("download failed with exit %d: %s", code, out)
			}
		})
	}
}

func TestDownloadModulesRejectsManifestRepair(t *testing.T) {
	script := string(readFile(t, "../../scripts/ci-download-modules.sh"))
	for _, status := range []string{"0", "1"} {
		t.Run("download exit "+status, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "go.mod"))
			writeFile(t, filepath.Join(root, "go.sum"))
			commitModuleFixture(t, root)
			step := mergeGateStep{}
			step.Run = `go() {
  echo 'example.com/dep v1.0.0/go.mod h1:added' >> go.sum
  echo 'go: read tcp: read: connection reset by peer' >&2
  return "$STATUS"
}
` + script
			out, code := runMergeGateStep(t, step, root, []string{"STATUS=" + status})
			if code != 1 || !strings.Contains(out, "committed go.mod or go.sum") || strings.Contains(out, "retrying") {
				t.Fatalf("manifest repair must stop even a retryable download: exit %d, %s", code, out)
			}
		})
	}
}

func TestDownloadModulesRejectsDirtyManifestsBeforeDownload(t *testing.T) {
	script := string(readFile(t, "../../scripts/ci-download-modules.sh"))
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"))
	writeFile(t, filepath.Join(root, "go.sum"))
	commitModuleFixture(t, root)
	if err := os.WriteFile(filepath.Join(root, "go.sum"), []byte("example.com/dep v1.0.0/go.mod h1:edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	step := mergeGateStep{}
	step.Run = "go() { touch downloaded; }\n" + script
	out, code := runMergeGateStep(t, step, root, nil)
	if _, err := os.Stat(filepath.Join(root, "downloaded")); code != 1 || !os.IsNotExist(err) || !strings.Contains(out, "committed go.mod or go.sum") {
		t.Fatalf("dirty manifests must stop before any download: exit %d, %v, %s", code, err, out)
	}
}

func TestDownloadModules(t *testing.T) {
	const mod = "module example.com/dep\n\ngo 1.23\n"
	// The zip contains only go.mod. Pin both sums so the real Go command
	// verifies the fixture without contacting an external checksum server.
	const sums = `example.com/dep v1.0.0 h1:7Igf3YulNEe9gQtpYP9Dul10W1uHu3tJgbBcVTkJOKI=
example.com/dep v1.0.0/go.mod h1:L8zt7gT8yK3idf8rUKTb+LBrADR39oY0GsQxR7gNe/E=
`
	for _, tc := range []struct {
		name                   string
		status, failures, hits int
		backoff, wantError     string
	}{
		{"recovers", 503, 2, 3, "12", ""},
		{"rate limited", 429, 2, 3, "12", ""},
		{"exhausted", 502, 4, 3, "12", "502 Bad Gateway"},
		{"missing", 404, 1, 1, "", "404 Not Found"},
		{"gone", 410, 1, 1, "", "410 Gone"},
		{"bad checksum", 200, 0, 1, "", "checksum mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/example.com/dep/@v/v1.0.0.mod":
					io.WriteString(w, mod)
				case "/example.com/dep/@v/v1.0.0.info":
					io.WriteString(w, `{"Version":"v1.0.0","Time":"2026-01-01T00:00:00Z"}`)
				case "/example.com/dep/@v/v1.0.0.zip":
					if int(hits.Add(1)) <= tc.failures {
						http.Error(w, "injected failure", tc.status)
						return
					}
					z := zip.NewWriter(w)
					f, err := z.Create("example.com/dep@v1.0.0/go.mod")
					if err != nil {
						t.Error(err)
						return
					}
					io.WriteString(f, mod)
					if tc.status == 200 {
						io.WriteString(f, "// unexpected content\n")
					}
					if err := z.Close(); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected proxy request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			root := t.TempDir()
			for name, text := range map[string]string{
				"go.mod": "module example.com/test\n\ngo 1.23\n\nrequire example.com/dep v1.0.0\n",
				"go.sum": sums,
				"sleep":  "#!/bin/sh\nprintf %s \"$1\" >> delays\n",
				"delays": "",
			} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			commitModuleFixture(t, root)
			download := func(proxy, cache string) (string, error) {
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				script, err := filepath.Abs("../../scripts/ci-download-modules.sh")
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(ctx, "bash", script)
				cmd.Dir = root
				cmd.Env = []string{"PATH=" + root + string(os.PathListSeparator) + os.Getenv("PATH"),
					"HOME=" + root, "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=-modcacherw",
					"GOMODCACHE=" + filepath.Join(root, cache), "GOPROXY=" + proxy}
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			out, err := download(server.URL, "producer")
			if (err != nil) != (tc.wantError != "") || !strings.Contains(out, tc.wantError) ||
				int(hits.Load()) != tc.hits || string(readFile(t, filepath.Join(root, "delays"))) != tc.backoff {
				t.Fatalf("zip requests=%d, download: %v\n%s", hits.Load(), err, out)
			}
			if err == nil {
				proxy := "file://" + filepath.Join(root, "producer/cache/download")
				if out, err := download(proxy, "shard"); err != nil {
					t.Fatalf("replay in empty shard cache: %v\n%s", err, out)
				}
				cachedMod := filepath.Join(root, "producer/cache/download/example.com/dep/@v/v1.0.0.mod")
				if err := os.Chmod(cachedMod, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cachedMod, []byte(mod+"// modified\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if out, err := download(proxy, "another-shard"); err == nil || !strings.Contains(out, "checksum mismatch") || strings.Contains(out, "retrying") {
					t.Fatalf("tampered file proxy: %v\n%s", err, out)
				}
			}
		})
	}
}
