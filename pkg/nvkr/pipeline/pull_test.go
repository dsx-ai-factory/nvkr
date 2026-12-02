// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func sha256Of(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// downloadVerify is fail-closed: it accepts a matching artifact, and on a digest
// mismatch it errors (CodeVerifyFailed) without publishing the poisoned temporary
// bytes or disturbing a prior destination. A non-200 response is a fetch failure.
func TestDownloadVerify(t *testing.T) {
	body := []byte("the-real-pinned-artifact-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/missing") {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	defer srv.Close()

	dir := t.TempDir()

	// happy path
	dest := filepath.Join(dir, "ok")
	sum, size, err := downloadVerify(context.Background(), srv.URL+"/tool", dir, "ok", sha256Of(body))
	if err != nil {
		t.Fatalf("matching download must succeed: %v", err)
	}
	if sum != sha256Of(body) || size != int64(len(body)) {
		t.Fatalf("wrong sum/size: %s %d", sum, size)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("verified file must remain: %v", err)
	}

	// digest mismatch -> fail closed + poisoned temp removed + prior file retained
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("previous-good-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = downloadVerify(context.Background(), srv.URL+"/tool", dir, "bad", sha256Of([]byte("something else")))
	if code(err) != nvkrerr.CodeVerifyFailed {
		t.Fatalf("mismatch must fail closed with CodeVerifyFailed, got %v", err)
	}
	if got, err := os.ReadFile(bad); err != nil || string(got) != "previous-good-bytes" {
		t.Fatalf("mismatch disturbed prior destination: %q %v", got, err)
	}

	// non-200 -> fetch failure
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/missing", dir, "x", sha256Of(body)); code(err) != nvkrerr.CodeFetchFailed {
		t.Fatalf("404 must fail with CodeFetchFailed, got %v", err)
	}
}

func TestDownloadVerifyRetries(t *testing.T) {
	body := []byte("the-real-pinned-artifact-bytes")
	for _, tt := range []struct {
		name      string
		statuses  []int
		mismatch  bool
		wantCode  nvkrerr.Code
		wantTries int32
	}{
		{name: "500 then 200", statuses: []int{500, 200}, wantTries: 2},
		{name: "429 then 200", statuses: []int{429, 200}, wantTries: 2},
		{name: "599 then 200", statuses: []int{599, 200}, wantTries: 2},
		{name: "600 then 200", statuses: []int{600, 200}, wantTries: 2},
		{name: "699 then 200", statuses: []int{699, 200}, wantTries: 2},
		{name: "404", statuses: []int{404}, wantCode: nvkrerr.CodeFetchFailed, wantTries: 1},
		{name: "408", statuses: []int{408}, wantCode: nvkrerr.CodeFetchFailed, wantTries: 1},
		{name: "700", statuses: []int{700}, wantCode: nvkrerr.CodeFetchFailed, wantTries: 1},
		{name: "persistent 503", statuses: []int{503}, wantCode: nvkrerr.CodeFetchFailed, wantTries: 4},
		{name: "last attempt succeeds", statuses: []int{503, 503, 503, 200}, wantTries: 4},
		{name: "digest mismatch", statuses: []int{200}, mismatch: true, wantCode: nvkrerr.CodeVerifyFailed, wantTries: 1},
		{name: "digest mismatch after retry", statuses: []int{500, 200}, mismatch: true, wantCode: nvkrerr.CodeVerifyFailed, wantTries: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var tries atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempt := int(tries.Add(1)) - 1
				w.WriteHeader(tt.statuses[min(attempt, len(tt.statuses)-1)])
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			root := t.TempDir()
			want := sha256Of(body)
			if tt.mismatch {
				want = sha256Of([]byte("different bytes"))
			}
			sum, size, err := downloadVerifyWithRetryDelays(context.Background(), srv.URL, root, "artifact", want, [3]time.Duration{})
			if code(err) != tt.wantCode {
				t.Fatalf("error = %v, want code %v", err, tt.wantCode)
			}
			if got := tries.Load(); got != tt.wantTries {
				t.Fatalf("GET attempts = %d, want %d", got, tt.wantTries)
			}
			if tt.wantCode == nvkrerr.CodeFetchFailed && tt.wantTries == 4 && !strings.Contains(err.Error(), "after 4 attempts") {
				t.Fatalf("exhaustion error omits attempt count: %v", err)
			}
			if err != nil {
				entries, readErr := os.ReadDir(root)
				if readErr != nil || len(entries) != 0 {
					t.Fatalf("failed download left output: %v, %v", entries, readErr)
				}
				return
			}
			if sum != want || size != int64(len(body)) {
				t.Fatalf("sum/size = %s/%d, want %s/%d", sum, size, want, len(body))
			}
			if got, err := os.ReadFile(filepath.Join(root, "artifact")); err != nil || string(got) != string(body) {
				t.Fatalf("verified output = %q, %v", got, err)
			}
		})
	}
}

func TestDownloadVerifyRetryWaitCancellation(t *testing.T) {
	var tries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tries.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	root := t.TempDir()
	started := time.Now()
	_, _, err := downloadVerifyWithRetryDelays(ctx, srv.URL, root, "artifact", sha256Of(nil), [3]time.Duration{time.Hour, time.Hour, time.Hour})
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("cancellation did not interrupt the retry wait: %s", elapsed)
	}
	if code(err) != nvkrerr.CodeTimeout {
		t.Fatalf("retry cancellation error = %v, want timeout", err)
	}
	if got := tries.Load(); got != 1 {
		t.Fatalf("GET attempts = %d, want 1", got)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("canceled download left output: %v, %v", entries, err)
	}
}

func TestDownloadVerifyNeverFollowsDestinationSymlinksOrPublishesPartialBytes(t *testing.T) {
	body := []byte("the-real-pinned-artifact-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/partial") {
			w.Header().Set("Content-Length", "4096")
			_, _ = w.Write(body[:4])
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	root := t.TempDir()
	canaryDir := t.TempDir()
	canary := filepath.Join(canaryDir, "host-canary")
	if err := os.WriteFile(canary, []byte("do-not-overwrite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, filepath.Join(root, "artifact")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/tool", root, "artifact", sha256Of(body)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(canary); err != nil || string(got) != "do-not-overwrite" {
		t.Fatalf("download followed destination symlink and changed host target: %q %v", got, err)
	}
	if info, err := os.Lstat(filepath.Join(root, "artifact")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("verified bytes did not replace the symlink itself: %v %v", info, err)
	}

	previous := filepath.Join(root, "partial")
	if err := os.WriteFile(previous, []byte("previous-good-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/partial", root, "partial", sha256Of(body)); code(err) != nvkrerr.CodeFetchFailed {
		t.Fatalf("partial response must fail without publishing bytes: %v", err)
	}
	if got, err := os.ReadFile(previous); err != nil || string(got) != "previous-good-bytes" {
		t.Fatalf("partial response changed the prior destination: %q %v", got, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".nvkr-download-") {
			t.Fatalf("failed download left private temporary file %q", entry.Name())
		}
	}

	external := t.TempDir()
	if err := os.Symlink(external, filepath.Join(root, "redirect")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/tool", root, "redirect/artifact", sha256Of(body)); code(err) != nvkrerr.CodeFetchFailed {
		t.Fatalf("symlinked parent was not rejected: %v", err)
	}
	if _, err := os.Stat(filepath.Join(external, "artifact")); !os.IsNotExist(err) {
		t.Fatalf("download escaped through a symlinked parent: %v", err)
	}
}

func TestDownloadVerifyCancellationNeverPublishes(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "missing-root")
	if _, _, err := downloadVerify(nil, "https://example.invalid/artifact", missingRoot, "artifact", sha256Of(nil)); code(err) != nvkrerr.CodeUsage { //nolint:staticcheck // Nil admission is the behavior under test.
		t.Fatalf("nil download context error = %v, want usage", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := downloadVerify(ctx, "https://example.invalid/artifact", missingRoot, "artifact", sha256Of(nil)); code(err) != nvkrerr.CodeTimeout || !nvkrerr.Retryable(err) {
		t.Fatalf("pre-canceled download error = %v, want retryable timeout", err)
	}
	if _, err := os.Stat(missingRoot); !os.IsNotExist(err) {
		t.Fatalf("pre-canceled download touched its missing root: %v", err)
	}

	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		_, _ = w.Write([]byte("first-chunk"))
		if flush, ok := w.(http.Flusher); ok {
			flush.Flush()
		}
		close(started)
		<-request.Context().Done()
	}))
	defer server.Close()
	root := t.TempDir()
	destination := filepath.Join(root, "artifact")
	if err := os.WriteFile(destination, []byte("previous-good"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, _, err := downloadVerify(ctx, server.URL, root, "artifact", sha256Of([]byte("never-completes")))
		result <- err
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("download did not begin")
	}
	select {
	case err := <-result:
		if code(err) != nvkrerr.CodeTimeout || !nvkrerr.Retryable(err) {
			t.Fatalf("mid-download cancellation error = %v, want retryable timeout", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled download did not return")
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "previous-good" {
		t.Fatalf("canceled download changed prior destination: %q %v", got, err)
	}
}

// The node executor verifies downloaded bytes against the pin. A tampered pin fails closed.
func TestExecNodePullRawBinary(t *testing.T) {
	body := []byte("kubectl-like-binary")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()

	mk := func(digest string) *ir.Graph {
		return &ir.Graph{SchemaVersion: ir.SchemaVersion, Platform: "linux/amd64", Nodes: []ir.Node{
			{ID: "pull-tool", Kind: ir.KindPull, Component: "tool", OutputType: "raw",
				Network: ir.NetworkDefault, Platform: "linux/amd64", Artifact: srv.URL + "/tool",
				Digest: digest, ArtifactPath: "tool", Version: "1.0.0"},
			{ID: "verify", Kind: ir.KindVerify, Needs: []string{"pull-tool"}},
		}}
	}
	root := filepath.Join(t.TempDir(), "src")

	// correct pin: acquire + verify pass, and the artifact digest equals the pin.
	validGraph := mk(sha256Of(body))
	rep, err := Local{}.ExecNode(validGraph.Nodes[0], RunOptions{Ctx: context.Background(), SourceRoot: root})
	if err != nil {
		t.Fatalf("valid pull must succeed: %v", err)
	}
	if rep == nil || rep.SHA256 != sha256Of(body) {
		t.Fatalf("artifact digest not recorded: %+v", rep)
	}

	// tampered pin: the served bytes no longer match -> fail closed.
	tamperedGraph := mk(sha256Of([]byte("tampered")))
	_, err = Local{}.ExecNode(tamperedGraph.Nodes[0], RunOptions{Ctx: context.Background(), SourceRoot: filepath.Join(t.TempDir(), "src")})
	if code(err) != nvkrerr.CodeVerifyFailed {
		t.Fatalf("tampered pin must fail closed, got %v", err)
	}
}
