// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestAcquisitionCLIExitCodes(t *testing.T) {
	if os.Getenv("NVKR_977_CLI_HELPER") == "1" {
		if certificate := os.Getenv("NVKR_977_CERT"); certificate != "" {
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM([]byte(certificate)) {
				t.Fatal("invalid fixture certificate")
			}
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.TLSClientConfig.RootCAs = pool
			http.DefaultTransport = transport
		}
		os.Args = append([]string{"nvkr"}, strings.Split(os.Getenv("NVKR_977_ARGS"), "\n")...)
		main()
		return
	}
	for _, tc := range []struct {
		name, diagnostic string
		code             e.Code
		exit             int
	}{
		{"503", "fatal: HTTP 503", e.CodeUnavailable, 30},
		{"429", "fatal: HTTP 429", e.CodeUnavailable, 30},
		{"EOF", "fatal: early EOF", e.CodeUnavailable, 30},
		{"deadline", "block", e.CodeTimeout, 31},
		{"404", "fatal: HTTP 404", e.CodeFetchFailed, 20},
		{"auth mixed", "fatal: Authentication failed\nfatal: early EOF", e.CodeFetchFailed, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, tools := t.TempDir(), t.TempDir()
			registry := "apiVersion: nvkr.dev/catalog/v3\nkind: SourceBuildRegistry\nsources:\n  source: {repo: https://fixture.invalid/source, constraint: 1.x}\ncomponents:\n  excluded: {platforms: [linux/amd64], fromSource: false, exclusionReason: fixture}\n"
			if err := os.WriteFile(filepath.Join(root, catalog.RegistryFile), []byte(registry), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte("#!/bin/sh\nprintf '%s\\n' \"$NVKR_TEST_GIT_DIAGNOSTIC\" >&2\nexit 128\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("NVKR_TEST_GIT_DIAGNOSTIC", tc.diagnostic)
			args := []string{"catalog", "pin", "--catalog", root, "--tag", "v1.0.0", "source"}
			if tc.diagnostic == "block" {
				script := "#!/bin/sh\nexec sleep 60\n"
				if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				args = append(args[:len(args)-1], "--timeout", "100ms", "source")
			}
			app := newApp()
			app.Writer, app.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
			err := app.RunContext(t.Context(), append([]string{"nvkr"}, args...))
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != tc.code || factory.GitHubStepExitCode(err) != tc.exit {
				t.Errorf("err=%v exit=%d want %s/%d", err, factory.GitHubStepExitCode(err), tc.code, tc.exit)
			}
			child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAcquisitionCLIExitCodes$")
			child.Env = append(os.Environ(), "NVKR_977_CLI_HELPER=1", "NVKR_977_ARGS="+strings.Join(args, "\n"))
			out, err := child.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.exit {
				t.Errorf("process err=%v output=%s want exit %d", err, out, tc.exit)
			}
			if _, err := os.Stat(filepath.Join(root, catalog.LockFile)); !os.IsNotExist(err) {
				t.Fatalf("failed pin wrote a lock: %v", err)
			}
		})
	}
}

func TestAcquisitionCLIArtifactExitCodes(t *testing.T) {
	for _, tc := range []struct {
		name                string
		status              int
		truncated, deadline bool
		code                e.Code
		exit                int
	}{
		{"503", 503, false, false, e.CodeUnavailable, 30},
		{"429", 429, false, false, e.CodeUnavailable, 30},
		{"404", 404, false, false, e.CodeFetchFailed, 20},
		{"auth", 403, false, false, e.CodeFetchFailed, 20},
		{"truncated", 200, true, false, e.CodeUnavailable, 30},
		{"deadline", 200, false, true, e.CodeTimeout, 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.deadline {
					<-r.Context().Done()
					return
				}
				if tc.truncated {
					w.Header().Set("Content-Length", "99")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "part")
			}))
			defer server.Close()
			previous := http.DefaultTransport
			http.DefaultTransport = server.Client().Transport
			defer func() { http.DefaultTransport = previous }()
			root := t.TempDir()
			registry := fmt.Sprintf("apiVersion: nvkr.dev/catalog/v3\nkind: SourceBuildRegistry\nsources:\n  source: {repo: https://fixture.invalid/source}\ncomponents:\n  tool:\n    platforms: [linux/amd64]\n    source: source\n    outputType: raw\n    prebuilt:\n      url: %s/tool\n      evidence: {none: true}\n", server.URL)
			lock := fmt.Sprintf("apiVersion: nvkr.dev/lock/v1\nkind: PinLock\npins:\n  source: {tag: v1.2.3, commit: %s, treeHash: %s, sourceDateEpoch: 1733939955}\nartifacts:\n  tool: {tag: v1.2.3, digests: {amd64: 'sha256:%s'}}\n", strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 64))
			for name, raw := range map[string]string{catalog.RegistryFile: registry, catalog.LockFile: lock} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(raw), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"catalog", "pin-artifacts", "--catalog", root, "--all"}
			if tc.deadline {
				args = append(args, "--timeout", (100 * time.Millisecond).String())
			}
			app := newApp()
			app.Writer, app.ErrWriter = io.Discard, io.Discard
			err := app.RunContext(t.Context(), append([]string{"nvkr"}, args...))
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != tc.code || factory.GitHubStepExitCode(err) != tc.exit {
				t.Errorf("err=%v exit=%d want %s/%d", err, factory.GitHubStepExitCode(err), tc.code, tc.exit)
			}
			child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAcquisitionCLIExitCodes$")
			certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			child.Env = append(os.Environ(), "NVKR_977_CLI_HELPER=1", "NVKR_977_ARGS="+strings.Join(args, "\n"), "NVKR_977_CERT="+string(certificate))
			out, err := child.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.exit {
				t.Errorf("process err=%v output=%s want exit %d", err, out, tc.exit)
			}
			after, err := os.ReadFile(filepath.Join(root, catalog.LockFile))
			if err != nil || string(after) != lock {
				t.Fatalf("failed acquisition changed lock: %v", err)
			}
		})
	}
}
