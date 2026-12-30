// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func TestOSAgentAcquisitionUsesGoTransportFallback(t *testing.T) {
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skipf("authored module-pin checks require sha256sum: %v", err)
	}
	root := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	sources, err := catalog.ReadSourcesContext(t.Context(), catalog.Dir(filepath.Join(root, "inputs/catalogs/node-images")))
	if err != nil {
		t.Fatal(err)
	}
	command := sources["nvke-os"].VendorCommand
	if len(command) != 3 || command[0] != "bash" || command[1] != "-ec" {
		t.Fatalf("unexpected agent preparation command: %v", command)
	}
	overlay, err := catalog.LoadOverlayContext(t.Context(), filepath.Join(root, "inputs/catalogs/node-images/variants/diagnostic-arm64-kvm.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	producer := overlay.Components["nvke-node-image-diagnostic"].Component
	if producer == nil || !slices.Equal(producer.VendorCommand, command) {
		t.Fatal("ARM64 KVM producer must retain the shared compiler and module-acquisition command")
	}
	// Compare the complete preparation above before isolating module transport.
	// Compiler acquisition is exercised separately by the catalog tests.
	_, modules, found := strings.Cut(command[2], "cd agent\n")
	if !found {
		t.Fatal("agent preparation lost its module-acquisition boundary")
	}
	command = []string{command[0], command[1], "cd agent\n" + modules}
	// Go recognizes GitHub's VCS route without a vanity-domain network lookup.
	// GOVCS denies that route before any direct repository command can run.
	const module = "github.com/nvkr-fixture/material"
	const version = "v1.0.0"
	const mod = "module " + module + "\n\ngo 1.27.0\n"
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for _, file := range []struct{ name, body string }{
		{"go.mod", mod}, {"material.go", "package material\nconst Value = 1\n"},
	} {
		f, err := w.Create(module + "@" + version + "/" + file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(file.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var failures, requests, faultStatus int
	var faultExtension, offlineMarker string
	var interruptBody, corruptArchive bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Proxy URL variants have distinct cache identities, but Go's path.Join
		// sends the same canonical request path for each variant.
		if strings.Contains(r.URL.Path, "//") {
			t.Errorf("Go proxy request path contains repeated slashes: %q", r.URL.Path)
			http.Error(w, "non-canonical fixture request", http.StatusBadRequest)
			return
		}
		path := r.URL.Path
		mu.Lock()
		if strings.HasSuffix(path, faultExtension) {
			requests++
		}
		fail := strings.HasSuffix(path, faultExtension) && requests <= failures
		interrupt, corrupt, marker, status := interruptBody, corruptArchive, offlineMarker, faultStatus
		mu.Unlock()
		if marker != "" {
			if _, err := os.Stat(marker); err == nil {
				t.Error("verification or vendoring made a network request after acquisition")
				http.Error(w, "fixture proxy is offline", http.StatusServiceUnavailable)
				return
			}
		}
		if fail {
			if interrupt {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", archive.Len())
				_, _ = conn.Write(archive.Bytes()[:archive.Len()/2])
				return
			}
			http.Error(w, http.StatusText(status), status)
			return
		}
		switch path {
		case "/" + module + "/@v/" + version + ".info":
			_, _ = fmt.Fprint(w, `{"Version":"v1.0.0","Time":"2026-01-01T00:00:00Z"}`)
		case "/" + module + "/@v/" + version + ".mod":
			_, _ = fmt.Fprint(w, mod)
		case "/" + module + "/@v/" + version + ".zip":
			if corrupt {
				_, _ = w.Write(archive.Bytes()[:archive.Len()/2])
				return
			}
			_, _ = w.Write(archive.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	// Only the fixture disables sumdb: Go computes the known fixture's hashes,
	// and every subsequent download must match those pinned go.sum entries.
	baseEnv := append(os.Environ(), "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local",
		"GOFLAGS=-mod=readonly", "GOPROXY="+server.URL, "GOSUMDB=off",
		"GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOVCS=*:off")
	cacheEnv := func(t *testing.T, dir string) []string {
		t.Helper()
		env := append(slices.Clone(baseEnv), "GOMODCACHE="+filepath.Join(dir, "cache"), "GOCACHE="+filepath.Join(dir, "build-cache"))
		// Go's module cache has read-only directories. Let its own cleaner
		// release this exact fixture cache before TempDir cleanup.
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "go", "clean", "-modcache")
			cmd.Dir, cmd.Env = dir, env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("clean fixture cache: %v: %s", err, out)
			}
		})
		return env
	}
	bootstrap := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "go", "mod", "download", "-json", module+"@"+version)
	cmd.Dir = bootstrap
	cmd.Env = cacheEnv(t, bootstrap)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bootstrap known module checksums: %v: %s", err, out)
	}
	var sums struct{ Sum, GoModSum string }
	if err := json.Unmarshal(out, &sums); err != nil || sums.Sum == "" || sums.GoModSum == "" {
		t.Fatalf("known fixture checksum output: %v: %s", err, out)
	}
	for _, test := range []struct {
		name, extension, driftPhase, driftTarget, timeoutPhase string
		publisher                                              bool
		failures, faultStatus, wantRequests                    int
		wrongSum, interrupt, corrupt, wantDirect               bool
		wantError                                              string
	}{
		{name: "initial success", extension: ".zip", wantRequests: 1},
		{name: "zip retries recover", extension: ".zip", failures: 2, wantRequests: 3},
		{name: "info retries recover", extension: ".info", failures: 2, wantRequests: 3},
		{name: "mod retries recover", extension: ".mod", failures: 2, wantRequests: 3},
		{name: "interrupted zip retries recover", extension: ".zip", failures: 2, interrupt: true, wantRequests: 3},
		{name: "transport retries exhaust", extension: ".zip", failures: 3, wantRequests: 3, wantError: "agent module download failed"},
		{name: "proxy 404 permits direct", extension: ".zip", failures: 3, faultStatus: http.StatusNotFound, wantRequests: 3, wantDirect: true, wantError: "GOVCS disallows using git"},
		{name: "proxy 410 permits direct", extension: ".zip", failures: 3, faultStatus: http.StatusGone, wantRequests: 3, wantDirect: true, wantError: "GOVCS disallows using git"},
		{name: "checksum failure is not retried", extension: ".zip", wrongSum: true, wantRequests: 1, wantError: "checksum mismatch"},
		{name: "corrupt archive is not retried", extension: ".zip", corrupt: true, wantRequests: 1, wantError: "zip: not a valid zip file"},
		{name: "download go.sum drift fails", extension: ".zip", driftPhase: "download", driftTarget: "go.sum", wantRequests: 1, wantError: "pins changed during download"},
		{name: "download go.mod drift fails", extension: ".zip", driftPhase: "download", driftTarget: "go.mod", wantRequests: 1, wantError: "pins changed during download"},
		{name: "vendor go.sum drift fails", extension: ".zip", driftPhase: "vendor", driftTarget: "go.sum", wantRequests: 1, wantError: "pins changed during vendoring"},
		{name: "vendor go.mod drift fails", extension: ".zip", driftPhase: "vendor", driftTarget: "go.mod", wantRequests: 1, wantError: "pins changed during vendoring"},
		{name: "publisher download go.sum drift fails", extension: ".zip", publisher: true, driftPhase: "download", driftTarget: "go.sum", wantRequests: 1, wantError: "os-image module pins changed during download"},
		{name: "publisher download ../agent/go.mod drift fails", extension: ".zip", publisher: true, driftPhase: "download", driftTarget: "../agent/go.mod", wantRequests: 1, wantError: "os-image module pins changed during download"},
		{name: "publisher vendor go.sum drift fails", extension: ".zip", publisher: true, driftPhase: "vendor", driftTarget: "go.sum", wantRequests: 1, wantError: "os-image module pins changed during vendoring"},
		{name: "publisher vendor ../agent/go.mod drift fails", extension: ".zip", publisher: true, driftPhase: "vendor", driftTarget: "../agent/go.mod", wantRequests: 1, wantError: "os-image module pins changed during vendoring"},
		{name: "publisher vendor timeout retains exit code", extension: ".zip", publisher: true, timeoutPhase: "vendor", wantRequests: 1, wantError: "os-image offline vendoring failed or exceeded 180s"},
		{name: "download timeout retains exit code", extension: ".zip", timeoutPhase: "download", wantError: "download failed or exceeded 540s"},
		{name: "verify timeout retains exit code", extension: ".zip", timeoutPhase: "verify", wantRequests: 1, wantError: "cache verification failed or exceeded 60s"},
		{name: "vendor timeout retains exit code", extension: ".zip", timeoutPhase: "vendor", wantRequests: 1, wantError: "offline vendoring failed or exceeded 180s"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			mu.Lock()
			failures, requests, faultExtension = test.failures, 0, test.extension
			faultStatus = test.faultStatus
			if faultStatus == 0 {
				faultStatus = http.StatusServiceUnavailable
			}
			interruptBody, offlineMarker = test.interrupt, filepath.Join(dir, "offline")
			corruptArchive = test.corrupt
			mu.Unlock()
			sum := sums.Sum
			if test.wrongSum {
				sum = "h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
			}
			pinned := fmt.Sprintf("%s %s %s\n%s %s/go.mod %s\n", module, version, sum, module, version, sums.GoModSum)
			pinnedMod := "module example.com/agent\n\ngo 1.27.0\n\nrequire " + module + " " + version + "\n"
			// rc.6 prepares the publisher after the agent. Model its local
			// replacement and transitive dependency, reusing the acquired cache.
			publisherMod := "module example.com/os-image\n\ngo 1.27.0\n\nrequire example.com/agent v0.0.0\n\nrequire " + module + " " + version + " // indirect\n\nreplace example.com/agent => ../agent\n"
			for name, body := range map[string]string{
				"agent/go.mod":     pinnedMod,
				"agent/go.sum":     pinned,
				"agent/main.go":    "package agent\nimport \"" + module + "\"\nvar Value = material.Value\n",
				"os-image/go.mod":  publisherMod,
				"os-image/go.sum":  pinned,
				"os-image/main.go": "package publisher\nimport \"example.com/agent\"\nvar Value = agent.Value\n",
				// Empty process GOPRIVATE falls through to this file unless the
				// authored GOENV=off prevents Go from bypassing the fixture proxy.
				"go-env": "GOPRIVATE=github.com/nvkr-fixture\n",
				// Pin checks must not depend on Git's checkout ownership rules.
				"bin/git": "#!/bin/sh\necho 'unexpected Git call during acquisition' >&2\nexit 94\n",
				// The host may not have timeout (macOS). Assert its exact argv
				// here; bound all real fixture Go commands with the test context.
				"bin/timeout": `#!/bin/sh
printf '%s\n' "$*" >>"$TIMEOUT_CALLS"
test "$GOWORK" = off && test "$GOTOOLCHAIN" = local && test -z "$GOFLAGS" || exit 99
shift 2
phase=$3
if test "$phase" != download; then test "$GOPROXY" = off || exit 98; fi
if test "${PWD##*/}" = "$FAULT_MODULE" && test "$phase" = "$TIMEOUT_PHASE"; then exit 124; fi
"$@"
status=$?
if test "$status" != 0; then exit "$status"; fi
if test "$phase" = download; then : >"$OFFLINE_MARKER"; fi
if test "${PWD##*/}" = "$FAULT_MODULE" && test "$phase" = "$PIN_DRIFT"; then printf '\n' >>"$PIN_DRIFT_TARGET"; fi
`,
			} {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			env := append(cacheEnv(t, dir),
				"PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "TIMEOUT_CALLS="+filepath.Join(dir, "timeouts"))
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			// Substitute only the public proxy URL with the fixture, retaining
			// the exact authored fallback syntax, verification and vendoring.
			cmd := exec.CommandContext(ctx, command[0], command[1], strings.ReplaceAll(command[2], "https://proxy.golang.org", server.URL))
			cmd.Dir = dir
			// Conflicting host settings apply only to acquisition, not to Go's
			// own cache cleaner. The PATH fixture rejects any Git invocation.
			faultModule := "agent"
			if test.publisher {
				faultModule = "os-image"
			}
			cmd.Env = append(env, "FAULT_MODULE="+faultModule, "GOWORK=auto", "GOTOOLCHAIN=unavailable",
				"GOENV="+filepath.Join(dir, "go-env"), "GOFLAGS=-mod=bogus",
				"PIN_DRIFT="+test.driftPhase, "PIN_DRIFT_TARGET="+test.driftTarget, "TIMEOUT_PHASE="+test.timeoutPhase,
				"OFFLINE_MARKER="+filepath.Join(dir, "offline"))
			out, err := cmd.CombinedOutput()
			if (err != nil) != (test.wantError != "") || (test.wantError != "" && !strings.Contains(string(out), test.wantError)) {
				t.Fatalf("preparation error=%v, want %q: %s", err, test.wantError, out)
			}
			direct := strings.Contains(string(out), "GOVCS disallows using git")
			if direct != test.wantDirect {
				t.Fatalf("direct fallback=%t, want %t: %s", direct, test.wantDirect, out)
			}
			if test.timeoutPhase != "" {
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 124 {
					t.Fatalf("timeout exit=%v, want 124: %s", err, out)
				}
			}
			mu.Lock()
			gotRequests := requests
			mu.Unlock()
			if gotRequests != test.wantRequests {
				t.Fatalf("%s requests=%d, want %d", test.extension, gotRequests, test.wantRequests)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "timeouts"))
			if err != nil {
				t.Fatal(err)
			}
			want := "--kill-after=10s 540s go mod download\n"
			if test.wantError == "" || test.publisher || test.driftPhase == "vendor" || test.timeoutPhase == "verify" || test.timeoutPhase == "vendor" {
				want += "--kill-after=10s 60s go mod verify\n"
			}
			if test.wantError == "" || test.publisher || test.driftPhase == "vendor" || test.timeoutPhase == "vendor" {
				want += "--kill-after=10s 180s go mod vendor\n"
			}
			if test.wantError == "" || test.publisher {
				want += "--kill-after=10s 540s go mod download\n"
				if test.wantError == "" || test.driftPhase == "vendor" || test.timeoutPhase == "vendor" {
					want += "--kill-after=10s 60s go mod verify\n--kill-after=10s 180s go mod vendor\n"
				}
			}
			if test.wantError == "" {
				for _, path := range []string{
					"agent/vendor/" + module + "/material.go",
					"os-image/vendor/" + module + "/material.go",
					"os-image/vendor/example.com/agent/main.go",
				} {
					if _, err := os.Stat(filepath.Join(dir, path)); err != nil {
						t.Fatalf("offline vendoring did not produce %s: %v", path, err)
					}
				}
			}
			if string(calls) != want {
				t.Fatalf("unexpected execution/retry boundaries: %s", calls)
			}
			for name, want := range map[string]string{
				"agent/go.mod": pinnedMod, "agent/go.sum": pinned,
				"os-image/go.mod": publisherMod, "os-image/go.sum": pinned,
			} {
				actual, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || (name != filepath.ToSlash(filepath.Clean(filepath.Join(faultModule, test.driftTarget))) && string(actual) != want) {
					t.Fatalf("pinned %s changed: %v: %s", name, err, actual)
				}
			}
		})
	}
}
