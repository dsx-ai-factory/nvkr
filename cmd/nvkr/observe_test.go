// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/observation"
	"github.com/opencontainers/go-digest"
)

const observeSnapshotFixture = "../../pkg/nvkr/observation/testdata/aicr-collector-snapshot.yaml"

func runObserveTest(t *testing.T, auth observeAuthenticate, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	app := newApp()
	if auth != nil {
		for i, cmd := range app.Commands {
			if cmd.Name == "observe" {
				app.Commands[i] = cmdObserveWithOperations(observeOperations{authenticate: auth})
				configureCommandUsage(app.Commands[i])
			}
		}
	}
	app.Writer, app.ErrWriter = &out, io.Discard
	err := app.RunContext(t.Context(), append([]string{"nvkr", "observe"}, args...))
	return out.String(), err
}

func TestObserveLocalAdmissionBeforeRemoteWork(t *testing.T) {
	for _, tc := range []struct {
		name   string
		input  string
		change func(*testing.T, []string) []string
		code   e.Code
	}{
		{name: "profile", input: "snapshot", code: e.CodeUsage, change: func(t *testing.T, flags []string) []string {
			path := filepath.Join(t.TempDir(), "invalid.json")
			if err := os.WriteFile(path, []byte(`{"unknown":true}`), 0600); err != nil {
				t.Fatal(err)
			}
			return append(flags, "--profile", path)
		}},
		{name: "snapshot", input: "missing", code: e.CodeUsage},
		{name: "digest syntax", code: e.CodeUsage, change: func(_ *testing.T, flags []string) []string { flags[3] = "not-a-digest"; return flags }},
		{name: "kubeconfig pin", code: e.CodeUnpinnedInput, change: func(_ *testing.T, flags []string) []string {
			flags[3] = "sha256:" + strings.Repeat("0", 64)
			return flags
		}},
		{name: "kubeconfig permission", code: e.CodeUnpinnedInput, change: func(t *testing.T, flags []string) []string {
			if err := os.Chmod(flags[1], 0644); err != nil {
				t.Fatal(err)
			}
			return flags
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags, hits := observeTLSAPI(t, nil)
			if tc.input != "" {
				flags = []string{"--snapshot", observeSnapshotFixture}
			}
			if tc.input == "missing" {
				flags[1] = "/must-not-exist"
			}
			profile := filepath.Join(t.TempDir(), "profile.json")
			if err := os.WriteFile(profile, []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
			flags = append(flags, "--release", authenticityCLIReference, "--profile", profile, "--identity-regexp", "^builder$", "--issuer", "issuer")
			if tc.change != nil {
				flags = tc.change(t, flags)
			}
			var out bytes.Buffer
			app := newApp()
			for i, cmd := range app.Commands {
				if cmd.Name == "observe" {
					app.Commands[i] = cmdObserveWithOperations(observeOperations{
						preflight: func(context.Context, lifecycle.ConsumerOptions) error {
							t.Fatal("preflight before local admission")
							return nil
						},
						authenticate: func(context.Context, string, lifecycle.VerificationPolicy, lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
							t.Fatal("authentication before local admission")
							return nil, nil
						},
					})
					configureCommandUsage(app.Commands[i])
				}
			}
			app.Writer, app.ErrWriter = &out, io.Discard
			err := app.RunContext(t.Context(), append([]string{"nvkr", "observe"}, flags...))
			if cliErrorCode(err) != tc.code || out.Len() != 0 || hits.Load() != 0 {
				t.Fatalf("admission: %v output=%q requests=%d", err, out.String(), hits.Load())
			}
		})
	}
}

func TestObserveOutputAdmissionBeforeRemoteWork(t *testing.T) {
	for _, mode := range []string{"relative", "existing", "symlink", "shared parent", "missing parents"} {
		t.Run(mode, func(t *testing.T) {
			flags, hits := observeTLSAPI(t, nil)
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, "output")
			want := e.CodeUsage
			switch mode {
			case "relative":
				dir = "relative-output"
			case "existing":
				dir = parent
				want = e.CodeWriteConflict
			case "symlink":
				link := filepath.Join(parent, "alias")
				if err := os.Symlink(parent, link); err != nil {
					t.Fatal(err)
				}
				dir = filepath.Join(link, "output")
			case "shared parent":
				if err := os.Chmod(parent, 0777); err != nil {
					t.Fatal(err)
				}
				want = e.CodeImmutableViolation
			case "missing parents":
				dir = filepath.Join(parent, "missing", "output")
				want = e.CodeUnverifiedRef
			}
			profile := filepath.Join(t.TempDir(), "profile.json")
			if err := os.WriteFile(profile, []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
			flags = append(flags, "--release", authenticityCLIReference, "--profile", profile, "--identity-regexp", "^builder$", "--issuer", "issuer", "--out-dir", dir)
			called := false
			out, err := runObserveTest(t, func(context.Context, string, lifecycle.VerificationPolicy, lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
				called = true
				return nil, e.New(e.CodeUnverifiedRef, "controlled refusal")
			}, flags...)
			if cliErrorCode(err) != want || called != (mode == "missing parents") || out != "" || hits.Load() != 0 {
				t.Fatalf("admission: %v called=%t output=%q requests=%d", err, called, out, hits.Load())
			}
			if mode == "missing parents" {
				if _, err := os.Stat(filepath.Join(parent, "missing")); !os.IsNotExist(err) {
					t.Fatal("check created parents")
				}
			}
		})
	}
}

func TestObserveEmptyVerificationFlags(t *testing.T) {
	for _, flag := range []string{"cosign", "cosign-digest", "workspace", "identity-regexp", "issuer"} {
		t.Run(flag, func(t *testing.T) {
			profile := filepath.Join(t.TempDir(), "profile.json")
			if err := os.WriteFile(profile, []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
			out, err := runObserveTest(t, func(context.Context, string, lifecycle.VerificationPolicy, lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
				t.Fatal("authentication before empty flag refusal")
				return nil, nil
			}, "--snapshot", observeSnapshotFixture, "--release", authenticityCLIReference, "--profile", profile, "--identity-regexp", "^builder$", "--issuer", "issuer", "--"+flag, "")
			if cliErrorCode(err) != e.CodeUsage || out != "" {
				t.Fatalf("empty flag: %v %q", err, out)
			}
		})
	}
}

func TestObserveAdmission(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{"no input", nil},
		{"release without profile", []string{"--snapshot", observeSnapshotFixture, "--release", "ref"}},
		{"profile without release", []string{"--snapshot", observeSnapshotFixture, "--profile", "missing"}},
		{"empty release", []string{"--snapshot", observeSnapshotFixture, "--release", "", "--profile", "missing"}},
		{"empty snapshot", []string{"--snapshot", ""}},
		{"mixed input", []string{"--snapshot", observeSnapshotFixture, "--kubeconfig", "missing"}},
		{"snapshot selector", []string{"--snapshot", observeSnapshotFixture, "--selector", ""}},
		{"snapshot budget", []string{"--snapshot", observeSnapshotFixture, "--max-requests", "1"}},
		{"live incomplete", []string{"--kubeconfig", "missing"}},
		{"unknown format", []string{"--snapshot", observeSnapshotFixture, "--format", "yaml"}},
		{"timeout", []string{"--snapshot", observeSnapshotFixture, "--timeout", "0s"}},
		{"positionals", []string{"--snapshot", observeSnapshotFixture, "unexpected"}},
		{"empty destination", []string{"--snapshot", observeSnapshotFixture, "--out-dir", ""}},
		{"orphan trust", []string{"--snapshot", observeSnapshotFixture, "--issuer", "issuer"}},
		{"tui", []string{"--snapshot", observeSnapshotFixture, "--ui", "tui"}},
		{"unknown flag", []string{"--snapshot", observeSnapshotFixture, "--agent"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runObserveTest(t, func(context.Context, string, lifecycle.VerificationPolicy, lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
				t.Fatal("authentication before admission")
				return nil, nil
			}, tc.flags...)
			if cliErrorCode(err) != e.CodeUsage || factory.GitHubStepExitCode(err) != 2 || out != "" {
				t.Fatalf("error=%v output=%q", err, out)
			}
		})
	}
}

func TestObserveSnapshotAndPrivateOutput(t *testing.T) {
	expected, err := observation.LoadSnapshotFile(t.Context(), observeSnapshotFixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json"} {
		for _, disk := range []bool{false, true} {
			t.Run(format+map[bool]string{false: " stdout", true: " directory"}[disk], func(t *testing.T) {
				flags := []string{"--snapshot", observeSnapshotFixture, "--format", format}
				parent, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(parent, "observation")
				if disk {
					flags = append(flags, "--out-dir", dir)
				}
				out, err := runObserveTest(t, nil, flags...)
				if err != nil {
					t.Fatal(err)
				}
				var want bytes.Buffer
				if err := observation.FormatDiagnosticContext(t.Context(), &want, expected, nil, format); err != nil {
					t.Fatal(err)
				}
				if disk {
					if out != "" {
						t.Fatal("file output also emitted stdout")
					}
					ext := ".json"
					if format == "text" {
						ext = ".txt"
					}
					raw, err := os.ReadFile(filepath.Join(dir, "observation"+ext))
					if err != nil {
						t.Fatal(err)
					}
					out = string(raw)
					for path, mode := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, "observation"+ext): 0600} {
						info, err := os.Stat(path)
						if err != nil || info.Mode().Perm() != mode {
							t.Fatalf("mode %s: %v %v", path, info, err)
						}
					}
					_, err = runObserveTest(t, nil, flags...)
					if cliErrorCode(err) != e.CodeWriteConflict {
						t.Fatalf("overwrite allowed: %v", err)
					}
				}
				if out != want.String() {
					t.Fatalf("output differs from projected owner output: %s", out)
				}
				if format == "json" {
					var got observation.Snapshot
					if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Containers) != len(expected.Containers) {
						t.Fatalf("JSON: %v %+v", err, got)
					}
				}
			})
		}
	}
}

// Mirrors observation.newTestLiveAPI's admitted static TLS target and safe
// response fixtures. No Kubernetes client, kubeconfig fallback or transport seam
// is substituted: tests enter through the normal CLI and bounded live owner.
func observeTLSAPI(t *testing.T, override func(http.ResponseWriter, *http.Request) bool) ([]string, *atomic.Int64) {
	t.Helper()
	// These names are the refusal cases exercised by TestLiveEnvironmentAdmission.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		if strings.Contains(upper, "PROXY") || strings.HasPrefix(upper, "KUBE_") || strings.HasPrefix(upper, "COSIGN_") || strings.HasPrefix(upper, "SIGSTORE_") || strings.HasPrefix(upper, "TUF_") || strings.HasPrefix(upper, "NVKR_") || strings.HasPrefix(upper, "ACTIONS_ID_TOKEN_") || upper == "GITHUB_TOKEN" || upper == "GH_TOKEN" || upper == "DOCKER_CONFIG" || upper == "REGISTRY_AUTH_FILE" {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	hits := new(atomic.Int64)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer synthetic-observe-token" {
			t.Error("unexpected request or credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Warning", `299 fake "private-warning-sentinel"`)
		if override != nil && override(w, r) {
			return
		}
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"cluster-uid"}}`)
		case "/api/v1/nodes":
			io.WriteString(w, `{"apiVersion":"v1","kind":"NodeList","metadata":{"resourceVersion":"n1"},"items":[{"metadata":{"name":"node-1","uid":"nuid-1"},"status":{"nodeInfo":{"operatingSystem":"linux","architecture":"arm64"}}}]}`)
		case "/api/v1/namespaces/ns-a/pods":
			io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"p1"},"items":[{"metadata":{"name":"pod-1","namespace":"ns-a","uid":"puid-1","annotations":{"private":"pod-private-sentinel"}},"spec":{"nodeName":"node-1","containers":[{"name":"main","image":"registry.example/app:v1","env":[{"name":"PRIVATE","value":"env-private-sentinel"}]}]},"status":{"containerStatuses":[{"name":"main","imageID":"docker-pullable://registry.example/app@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}}]}`)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"kind":"Status","code":404}`)
		}
	}))
	t.Cleanup(srv.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	config := map[string]any{"apiVersion": "v1", "kind": "Config", "current-context": "target", "clusters": []any{map[string]any{"name": "cluster", "cluster": map[string]any{"server": srv.URL, "certificate-authority-data": base64.StdEncoding.EncodeToString(ca)}}}, "users": []any{map[string]any{"name": "user", "user": map[string]string{"token": "synthetic-observe-token"}}}, "contexts": []any{map[string]any{"name": "target", "context": map[string]string{"cluster": "cluster", "user": "user"}}}}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return []string{"--kubeconfig", path, "--kubeconfig-digest", digest.FromBytes(raw).String(), "--context", "target", "--namespace", "ns-a"}, hits
}

// Keep the demo's nativeE2EObserveCluster flag contract covered by the real CLI,
// admission and live collector. The API is synthetic; no live NVKE is exercised.
func TestObserveNativeE2EInvocation(t *testing.T) {
	for _, count := range []int{2, 62, 64, 65} {
		t.Run(strconv.Itoa(count)+" namespaces", func(t *testing.T) {
			flags, hits := observeTLSAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
				if strings.HasSuffix(r.URL.Path, "/pods") {
					io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"p1"},"items":[]}`)
					return true
				}
				return false
			})
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(parent, 0700); err != nil {
				t.Fatal(err)
			}
			destination := filepath.Join(parent, "capture")
			namespaces := []string{"apps", "nvke-controller"}
			for i := len(namespaces); i < count; i++ {
				namespaces = append(namespaces, "ns-"+strconv.Itoa(i))
			}
			args := observation.NativeE2EObserveArgs(flags[1], flags[3], "target", "cluster-uid", destination, namespaces)
			var output bytes.Buffer
			app := newApp()
			app.Writer, app.ErrWriter = &output, io.Discard
			err = app.RunContext(t.Context(), append([]string{"nvkr"}, args...))
			out := output.String()
			if count > 64 {
				if cliErrorCode(err) != e.CodeUsage || hits.Load() != 0 || out != "" {
					t.Fatalf("namespace admission: err=%v requests=%d output=%q", err, hits.Load(), out)
				}
				if _, err := os.Stat(destination); !os.IsNotExist(err) {
					t.Fatal("namespace refusal created output", err)
				}
				return
			}
			if err != nil || out != "" || hits.Load() != int64(count+3) {
				t.Fatalf("native E2E invocation: err=%v requests=%d output=%q", err, hits.Load(), out)
			}
			raw, err := os.ReadFile(filepath.Join(destination, "observation.json"))
			if err != nil {
				t.Fatal(err)
			}
			var snapshot observation.Snapshot
			if err := json.Unmarshal(raw, &snapshot); err != nil {
				t.Fatal(err)
			}
			if snapshot.Coverage != observation.CoverageComplete || snapshot.Live == nil || len(snapshot.Live.Lists) != count+2 {
				t.Fatal("native E2E invocation did not produce complete Node/Pod lists")
			}
		})
	}
}

func TestObserveLiveFailuresAndRedaction(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		flags  []string
		code   e.Code
		exit   int
	}{
		{name: "complete"},
		{name: "denied", status: 403, code: e.CodeObservationDenied, exit: 57},
		{name: "not found", status: 404, code: e.CodeObservationNotFound, exit: 58},
		{name: "unavailable", status: 500, code: e.CodeUnavailable, exit: 30},
		{name: "budget", flags: []string{"--max-requests", "3"}, code: e.CodeObservationBudgetExceeded, exit: 59},
		{name: "collection timeout", status: 408, flags: []string{"--collection-timeout", "1s"}, code: e.CodeTimeout, exit: 31},
		{name: "invocation timeout", status: 408, flags: []string{"--timeout", "1s"}, code: e.CodeTimeout, exit: 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags, _ := observeTLSAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
				if tc.status == 0 || !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				if tc.status == 408 {
					<-r.Context().Done()
					return true
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, `{"kind":"Status","apiVersion":"v1","message":"api-body-private-sentinel","code":`+strconv.Itoa(tc.status)+`}`)
				return true
			})
			for _, format := range []string{"text", "json"} {
				args := append(append([]string{}, flags...), tc.flags...)
				args = append(args, "--format", format)
				out, err := runObserveTest(t, nil, args...)
				if tc.code == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else if cliErrorCode(err) != tc.code || factory.GitHubStepExitCode(err) != tc.exit {
					t.Fatalf("error=%v exit=%d", err, factory.GitHubStepExitCode(err))
				}
				if !strings.Contains(out, "cluster-uid") || !strings.Contains(out, "live-observed") {
					t.Fatalf("lost partial facts: %s", out)
				}
				assertObservePrivateOutput(t, out, err)
				if tc.code != "" && !strings.Contains(out, "Gap") {
					t.Fatal("lost collection gaps")
				}
			}
		})
	}
}

func assertObservePrivateOutput(t *testing.T, out string, err error) {
	t.Helper()
	for _, secret := range []string{"synthetic-observe-token", "private-warning-sentinel", "pod-private-sentinel", "env-private-sentinel", "api-body-private-sentinel", "certificate-authority-data"} {
		if strings.Contains(out, secret) || err != nil && strings.Contains(err.Error(), secret) {
			t.Fatalf("leaked %s", secret)
		}
	}
}

func TestObserveLiveDoesNotRequestPrivateResources(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	flags, hits := observeTLSAPI(t, func(_ http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		return false
	})
	out, err := runObserveTest(t, nil, flags...)
	if err != nil {
		t.Fatal(err)
	}
	assertObservePrivateOutput(t, out, err)
	mu.Lock()
	defer mu.Unlock()
	if len(paths) == 0 || int64(len(paths)) != hits.Load() {
		t.Fatalf("request recording incomplete: recorded=%d hits=%d", len(paths), hits.Load())
	}
	for _, path := range paths {
		for _, segment := range strings.Split(path, "/") {
			if segment == "secrets" || segment == "configmaps" || segment == "argoproj.io" {
				t.Errorf("forbidden request path: %s", path)
			}
		}
	}
}

func TestObserveLiveCapabilityBeforeAnyInputOrOutput(t *testing.T) {
	flags, hits := observeTLSAPI(t, nil)
	t.Setenv("HTTPS_PROXY", "synthetic-private-proxy")
	dir := filepath.Join(t.TempDir(), "must-not-exist")
	flags = append(flags, "--release", authenticityCLIReference, "--profile", "/must-not-read", "--out-dir", dir)
	out, err := runObserveTest(t, func(context.Context, string, lifecycle.VerificationPolicy, lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
		t.Fatal("authentication before capability admission")
		return nil, nil
	}, flags...)
	if cliErrorCode(err) != e.CodeEngineCapability || factory.GitHubStepExitCode(err) != 29 || out != "" || hits.Load() != 0 {
		t.Fatalf("admission: %v %q", err, out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("capability failure created output")
	}
}

func TestObserveComparisonRequiresLifecycleReceipt(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(profile, []byte(`{"Placements":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		receipt *lifecycle.AuthenticatedRelease
		failure error
		code    e.Code
		exit    int
	}{
		{name: "nil receipt", code: e.CodeUnverifiedRef, exit: 43},
		{name: "caller constructed receipt", receipt: &lifecycle.AuthenticatedRelease{}, code: e.CodeUnverifiedRef, exit: 43},
		{name: "signature failure", failure: e.New(e.CodeSignatureInvalid, "controlled refusal"), code: e.CodeSignatureInvalid, exit: 19},
		{name: "capability", failure: e.New(e.CodeEngineCapability, "controlled refusal"), code: e.CodeEngineCapability, exit: 29},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			out, err := runObserveTest(t, func(ctx context.Context, ref string, p lifecycle.VerificationPolicy, o lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
				called = true
				if _, ok := ctx.Deadline(); !ok || ref != authenticityCLIReference || p.Scope != lifecycle.ScopeAuthenticity || p.Lane != lifecycle.LanePipeline || p.IdentityRegexp != "^builder$" || p.Issuer != "issuer" || o.Registry != (delivery.RegistryOptions{Anonymous: true}) {
					t.Fatal("incorrect authentication delegation")
				}
				return tc.receipt, tc.failure
			}, "--snapshot", observeSnapshotFixture, "--release", authenticityCLIReference, "--profile", profile, "--identity-regexp", "^builder$", "--issuer", "issuer", "--anonymous")
			if !called || out != "" || cliErrorCode(err) != tc.code {
				t.Fatalf("error=%v output=%q called=%t", err, out, called)
			}
			if factory.GitHubStepExitCode(err) != tc.exit {
				t.Fatalf("exit %d want %d", factory.GitHubStepExitCode(err), tc.exit)
			}
		})
	}
}

func TestObserveProfileAdmission(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `{}`, `{"Unknown":"private-profile-sentinel"}`, `{"Placements":[],"Placements":[]}`, `{} {}`, `{"Placements":"bad"}`} {
		t.Run(raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "profile.json")
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := loadObserveProfile(t.Context(), path)
			if raw == "{}" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if cliErrorCode(err) != e.CodeUsage || strings.Contains(err.Error(), "private-profile-sentinel") {
				t.Fatalf("profile error: %v", err)
			}
		})
	}
}

func TestObserveProfileCaseFoldedFields(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		code      e.Code
	}{
		{"canonical fields", `{"Placements":[{"ExpectedCount":2}]}`, ""},
		{"single alternate spelling", `{"placements":[{"expectedcount":2}]}`, ""},
		{"top-level duplicate", `{"Placements":[],"placements":[]}`, e.CodeUsage},
		{"nested duplicate", `{"Placements":[{"ExpectedCount":2,"expectedcount":1}]}`, e.CodeUsage},
		{"nested duplicate reversed", `{"Placements":[{"expectedcount":1,"ExpectedCount":2}]}`, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "profile.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			called := false
			out, err := runObserveTest(t, func(context.Context, string, lifecycle.VerificationPolicy, lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
				called = true
				return nil, e.New(e.CodeUnverifiedRef, "controlled authentication refusal")
			}, "--snapshot", observeSnapshotFixture, "--release", authenticityCLIReference, "--profile", path, "--identity-regexp", "^builder$", "--issuer", "issuer")
			want := tc.code
			if want == "" {
				want = e.CodeUnverifiedRef
			}
			if cliErrorCode(err) != want || called != (tc.code == "") || out != "" {
				t.Fatalf("error=%v authentication=%t output=%q", err, called, out)
			}
		})
	}
}

func TestObserveMalformedSnapshotRedaction(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
	}{
		{"yaml measurements", "apiVersion: aicr.run/v1\nkind: Snapshot\nmeasurements: token123\n"},
		{"yaml subtype", "apiVersion: aicr.run/v1\nkind: Snapshot\nmeasurements:\n- type: K8s\n  subtypes:\n  - subtype: workload-images\n    items: token123\n"},
		{"json measurements", `{"apiVersion":"aicr.run/v1","kind":"Snapshot","measurements":"token123"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "capture.yaml")
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			out, err := runObserveTest(t, nil, "--snapshot", path)
			if cliErrorCode(err) != e.CodeUnsupported {
				t.Fatalf("snapshot error: %v", err)
			}
			// main prints this error text to stderr after the command returns.
			if strings.Contains(err.Error(), "token123") || out != "" {
				t.Fatalf("malformed snapshot leaked content: error=%v output=%q", err, out)
			}
		})
	}
}

func TestObserveOutputPipe(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	if err := writeObserveOutput(t.Context(), writer, []byte("diagnostic")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("diagnostic"))
	if _, err := io.ReadFull(reader, buf); err != nil || string(buf) != "diagnostic" {
		t.Fatalf("pipe output: %q %v", buf, err)
	}
}

func TestObserveSnapshotRedaction(t *testing.T) {
	original, err := os.ReadFile(observeSnapshotFixture)
	if err != nil {
		t.Fatal(err)
	}
	// Synthetic values in the exact ClusterPolicy fields excluded by ADR-29.
	extra := `      - subtype: cluster-policy
        data:
          env: [{name: PRIVATE, value: policy-env-sentinel}]
          proxy: policy-proxy-sentinel
          repository: policy-repository-sentinel
          secret: secret-payload-sentinel
`
	raw := strings.Replace(string(original), "    type: K8s\n", extra+"    type: K8s\n", 1) + "unknownPrivate: raw-snapshot-sentinel\n"
	path := filepath.Join(t.TempDir(), "capture.yaml")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, "observation")
			_, err = runObserveTest(t, nil, "--snapshot", path, "--format", format, "--out-dir", dir)
			if err != nil {
				t.Fatal(err)
			}
			ext := ".json"
			if format == "text" {
				ext = ".txt"
			}
			onDisk, err := os.ReadFile(filepath.Join(dir, "observation"+ext))
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := runObserveTest(t, nil, "--snapshot", path, "--format", format)
			if err != nil {
				t.Fatal(err)
			}
			for _, sentinel := range []string{"policy-env-sentinel", "policy-proxy-sentinel", "policy-repository-sentinel", "secret-payload-sentinel", "raw-snapshot-sentinel"} {
				if strings.Contains(stdout+string(onDisk), sentinel) {
					t.Fatalf("leaked %s", sentinel)
				}
			}
		})
	}
}
