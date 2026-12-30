// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubeprofile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const fixture = `apiVersion: v1
kind: Config
current-context: exact
clusters:
- name: private-cluster
  cluster:
    server: https://private.invalid
    certificate-authority-data: Y2E=
users:
- name: private-user
  user:
    token: private-token
contexts:
- name: exact
  context:
    cluster: private-cluster
    user: private-user
preferences: {}
`

const certAuth = "client-certificate-data: Y2VydA==\n    client-key-data: a2V5"

func edit(old, replacement string) string { return strings.Replace(fixture, old, replacement, 1) }

func TestAdmitProfile(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	for _, tc := range []struct {
		name, raw, context string
		want               error
	}{
		{"embedded token", fixture, "exact", nil},
		{"embedded client certificate", edit("token: private-token", certAuth), "exact", nil},
		{"wrong context", fixture, "other", ErrContext},
		{"wrong cluster reference", edit("cluster: private-cluster", "cluster: other-cluster"), "exact", ErrTarget},
		{"wrong user reference", edit("user: private-user", "user: other-user"), "exact", ErrTarget},
		{"two contexts", edit("    user: private-user\n", "    user: private-user\n- name: second\n  context:\n    cluster: private-cluster\n    user: private-user\n"), "exact", ErrContext},
		{"external CA", edit("certificate-authority-data: Y2E=", "certificate-authority: /private/ca.pem"), "exact", ErrExternalReferences},
		{"exec plugin", edit("token: private-token", "exec: {command: unpinned}"), "exact", ErrExternalReferences},
		{"auth provider", edit("token: private-token", "auth-provider: {name: gcp}"), "exact", ErrExternalReferences},
		{"proxy url", edit("server: https://private.invalid", "server: https://private.invalid\n    proxy-url: http://proxy.invalid"), "exact", ErrExternalReferences},
		{"token file", edit("token: private-token", "tokenFile: /private/token"), "exact", ErrExternalReferences},
		{"client certificate file", edit("token: private-token", "client-certificate: /private/cert"), "exact", ErrExternalReferences},
		{"duplicate target", edit("current-context: exact", "current-context: exact\ncurrent-context: other"), "exact", ErrInvalidYAML},
		{"TLS bypass", edit("certificate-authority-data: Y2E=", "insecure-skip-tls-verify: true"), "exact", ErrExternalReferences},
		{"plaintext server", edit("https://private.invalid", "http://private.invalid"), "exact", ErrTarget},
		{"missing CA", edit("certificate-authority-data: Y2E=", `certificate-authority-data: ""`), "exact", ErrTarget},
		{"token and certificate", edit("token: private-token", "token: private-token\n    "+certAuth), "exact", ErrTarget},
		{"token and partial certificate", edit("token: private-token", "token: private-token\n    client-certificate-data: Y2VydA=="), "exact", ErrMultipleAuth},
		{"no authentication", edit("token: private-token", `token: ""`), "exact", ErrTarget},
		{"missing client key", edit("token: private-token", "client-certificate-data: Y2VydA=="), "exact", ErrTarget},
		{"nonempty preferences", edit("preferences: {}", "preferences: {colors: true}"), "exact", ErrPreferences},
		{"not YAML", "a: [", "exact", ErrInvalidYAML},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, digest := write(t, 0o600, tc.raw)
			a, err := Admit(t.Context(), path, digest, tc.context)
			if a != nil {
				defer a.Close()
			}
			if tc.want == nil {
				if err != nil || a == nil || string(a.Bytes()) != tc.raw {
					t.Fatalf("admission=%v err=%v", a != nil, err)
				}
				return
			}
			var staged *AdmissionError
			if a != nil || !errors.As(err, &staged) || staged.Stage != StageProfile {
				t.Fatalf("admission=%v err=%v; want profile refusal", a != nil, err)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v want=%v", err, tc.want)
			}
		})
	}
}

func write(t *testing.T, mode os.FileMode, body string) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return path, "sha256:" + hex.EncodeToString(sum[:])
}

func TestAdmitOpen(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) (string, string)
		want  error
		any   bool
	}{
		{"owner only", func(t *testing.T) (string, string) { return write(t, 0o600, fixture) }, nil, false},
		{"read only", func(t *testing.T) (string, string) { return write(t, 0o400, fixture) }, nil, false},
		{"no pin", func(t *testing.T) (string, string) { p, _ := write(t, 0o600, fixture); return p, "" }, ErrUnpinned, false},
		{"malformed pin", func(t *testing.T) (string, string) { return "/not-opened", "sha256:abc" }, ErrUnpinned, false},
		{"uppercase pin", func(t *testing.T) (string, string) { return "/not-opened", "sha256:" + strings.Repeat("A", 64) }, ErrUnpinned, false},
		{"group readable", func(t *testing.T) (string, string) { return write(t, 0o640, fixture) }, ErrNotPrivate, false},
		{"world readable", func(t *testing.T) (string, string) { return write(t, 0o644, fixture) }, ErrNotPrivate, false},
		{"symlink", func(t *testing.T) (string, string) {
			p, d := write(t, 0o600, fixture)
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(p, link); err != nil {
				t.Fatal(err)
			}
			return link, d
		}, nil, true},
		{"directory", func(t *testing.T) (string, string) { return t.TempDir(), "sha256:" + strings.Repeat("0", 64) }, ErrNotPrivate, false},
		{"oversize", func(t *testing.T) (string, string) { return write(t, 0o600, strings.Repeat("a", MaxBytes+1)) }, ErrByteBudget, false},
		{"digest mismatch", func(t *testing.T) (string, string) {
			p, _ := write(t, 0o600, fixture)
			return p, "sha256:" + strings.Repeat("0", 64)
		}, nil, true},
		{"missing", func(t *testing.T) (string, string) {
			return filepath.Join(t.TempDir(), "absent"), "sha256:" + strings.Repeat("0", 64)
		}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, digest := tc.setup(t)
			f, err := Admit(t.Context(), path, digest, "exact")
			if tc.want == nil && !tc.any {
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if string(f.Bytes()) != fixture {
					t.Fatal("admitted bytes differ")
				}
				return
			}
			if err == nil {
				_ = f.Close()
				t.Fatal("unsafe kubeconfig opened")
			}
			var staged *AdmissionError
			if f != nil || !errors.As(err, &staged) || staged.Stage != StageOpen {
				t.Fatalf("admission=%v err=%v; want open refusal", f != nil, err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err=%v want=%v", err, tc.want)
			}
		})
	}
	t.Run("canceled", func(t *testing.T) {
		path, digest := write(t, 0o600, fixture)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := Admit(ctx, path, digest, "exact"); !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestRead(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	for _, tc := range []struct {
		name     string
		body     string
		closed   bool
		canceled bool
		want     string
	}{
		{name: "success", body: fixture},
		{name: "exactly MaxBytes", body: strings.Repeat("a", MaxBytes)},
		{name: "closed file", body: fixture, closed: true, want: "held file is closed"},
		{name: "canceled context", body: fixture, canceled: true, want: context.Canceled.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, digest := write(t, 0o600, tc.body)
			f, err := open(t.Context(), path, digest)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if tc.closed {
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			raw, err := read(ctx, f)
			if tc.want == "" {
				if err != nil || len(raw) != len(tc.body) || string(raw) != tc.body {
					t.Fatalf("read length=%d want=%d bytes match=%t err=%v", len(raw), len(tc.body), string(raw) == tc.body, err)
				}
				return
			}
			if err == nil || err.Error() != tc.want || raw != nil {
				t.Fatalf("read bytes=%q err=%v want=%q", raw, err, tc.want)
			}
			if tc.canceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation cause lost: %v", err)
			}
		})
	}
}

func TestAdmitHeldFailureClosesFile(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	for _, tc := range []struct {
		name     string
		closed   bool
		canceled bool
		context  string
		stage    Stage
		cause    error
	}{
		{name: "closed read", closed: true, context: "exact", stage: StageRead},
		{name: "canceled read", canceled: true, context: "exact", stage: StageRead, cause: context.Canceled},
		{name: "profile refusal", context: "other", stage: StageProfile, cause: ErrContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, digest := write(t, 0o600, fixture)
			f, err := open(t.Context(), path, digest)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if tc.closed {
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			a, err := admitHeld(ctx, f, tc.context)
			var staged *AdmissionError
			if a != nil || !errors.As(err, &staged) || staged.Stage != tc.stage {
				t.Fatalf("admission=%v err=%v; want stage %s", a != nil, err, tc.stage)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatalf("cause lost: %v", err)
			}
			if _, err := f.ReadAllContext(t.Context(), MaxBytes); err == nil || err.Error() != "held file is closed" {
				t.Fatalf("refusal did not close held file: %v", err)
			}
		})
	}
}

func TestAdmissionOwnsSnapshot(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	// Admit a valid profile at the boundary, rather than merely reading MaxBytes.
	body := fixture + "#" + strings.Repeat(" ", MaxBytes-len(fixture)-2) + "\n"
	path, digest := write(t, 0o600, body)
	a, err := Admit(t.Context(), path, digest, "exact")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := os.WriteFile(path, []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := a.Bytes()
	if len(raw) != MaxBytes || string(raw) != body || a.file.Digest() != digest {
		t.Fatal("admission lost its pinned bytes")
	}
	raw[0] ^= 1
	held, err := a.file.ReadAllContext(t.Context(), MaxBytes)
	if err != nil || string(held) != body || string(a.Bytes()) != body {
		t.Fatalf("caller or source mutation changed admitted bytes: %v", err)
	}
	for range 2 {
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.file.ReadAllContext(t.Context(), MaxBytes); err == nil || err.Error() != "held file is closed" {
		t.Fatalf("close did not release held file: %v", err)
	}
}

func TestOpenPinMismatchClosesSource(t *testing.T) {
	var descriptors string
	switch runtime.GOOS {
	case "linux":
		descriptors = "/proc/self/fd"
	case "darwin":
		descriptors = "/dev/fd"
	default:
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	path, _ := write(t, 0o600, fixture)
	source, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	sourceIsOpen := func() bool {
		t.Helper()
		entries, err := os.ReadDir(descriptors)
		if err != nil {
			t.Skipf("cannot inspect open descriptors: %v", err)
		}
		for _, entry := range entries {
			info, err := os.Stat(filepath.Join(descriptors, entry.Name()))
			if err == nil && os.SameFile(source, info) {
				return true
			}
		}
		return false
	}
	probe, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	visible := sourceIsOpen()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	if !visible {
		t.Skip("open source descriptors cannot be identified on this host")
	}
	f, err := Admit(t.Context(), path, "sha256:"+strings.Repeat("0", 64), "exact")
	if f != nil {
		_ = f.Close()
		t.Fatal("pin mismatch returned a held file")
	}
	if err == nil || !strings.Contains(err.Error(), "does not match pinned") {
		t.Fatalf("expected pin mismatch: %v", err)
	}
	if sourceIsOpen() {
		t.Fatal("pin mismatch left the source file open")
	}
}

func TestAdmissionConnection(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	for _, tc := range []struct {
		name, raw  string
		unadmitted bool
	}{
		{"nil", "", true},
		{"zero", "", true},
		{"token", fixture, false},
		{"certificate", edit("token: private-token", certAuth), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a *Admission
			if tc.name == "zero" {
				a = &Admission{}
			}
			if !tc.unadmitted {
				path, digest := write(t, 0600, tc.raw)
				var err error
				a, err = Admit(t.Context(), path, digest, "exact")
				if err != nil {
					t.Fatal(err)
				}
				defer a.Close()
				// Projection uses the held bytes after caller and path mutations.
				if err = os.WriteFile(path, []byte("replaced"), 0600); err != nil {
					t.Fatal(err)
				}
				bytes := a.Bytes()
				bytes[0] ^= 1
			}
			c, err := a.Connection()
			if tc.unadmitted {
				if !errors.Is(err, ErrUnadmitted) || c != (Connection{}) {
					t.Fatalf("unadmitted connection = %v, empty = %t", err, c == (Connection{}))
				}
				return
			}
			want := Connection{Server: "https://private.invalid", CA: "Y2E="}
			if tc.name == "token" {
				want.Token = "private-token"
			} else {
				want.Certificate, want.Key = "Y2VydA==", "a2V5"
			}
			if err != nil || c != want {
				t.Fatalf("connection differs from admitted projection; error = %v", err)
			}
		})
	}
}
