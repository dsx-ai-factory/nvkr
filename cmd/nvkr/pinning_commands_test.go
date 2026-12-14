// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestCatalogSourcePinEmptyComponentsProjection(t *testing.T) {
	data := filepath.Join("..", "..", "testdata", "catalogs", "kubernetes-layered")
	for _, requested := range []bool{false, true} {
		name := "without components"
		if requested {
			name = "requested empty components"
		}
		t.Run(name, func(t *testing.T) {
			args := []string{"nvkr", "catalog", "source-pin", "--data", data}
			if requested {
				args = append(args, "--components")
			}
			output, err := runCLIWithCapturedStdout(t, newApp(), append(args, "download-artifact")...)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(output, &got); err != nil {
				t.Fatal(err)
			}
			components, exists := got["components"]
			wantFields := 2
			if requested {
				wantFields++
			}
			if exists != requested || (requested && string(components) != "[]") || len(got) != wantFields {
				t.Fatalf("unexpected projection: %s", output)
			}
		})
	}
}

func TestCatalogSourcePinProjection(t *testing.T) {
	data := filepath.Join("..", "..", "testdata", "catalogs", "kubernetes-layered")
	unpinned := t.TempDir()
	registry, err := os.ReadFile(filepath.Join(data, catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpinned, catalog.RegistryFile), registry, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpinned, catalog.LockFile),
		[]byte("apiVersion: nvkr.dev/lock/v1\nkind: PinLock\npins: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		args     []string
		wantCode e.Code
		commit   string
		tree     string
	}{
		{
			name:   "validated source",
			args:   []string{"nvkr", "catalog", "source-pin", "--data", data, "kubernetes"},
			commit: "70d3cc986aa8221cd1dfb1121852688902d3bf53",
			tree:   "195abcc8a74b362b88fc76b0ee676a3354e4937e",
		},
		{
			name:     "unknown source",
			args:     []string{"nvkr", "catalog", "source-pin", "--data", data, "missing"},
			wantCode: e.CodeInvalidCatalog,
		},
		{
			name:     "unvalidated missing pin",
			args:     []string{"nvkr", "catalog", "source-pin", "--data", unpinned, "kubernetes"},
			wantCode: e.CodeUnpinnedSource,
		},
		{
			name:     "missing source argument",
			args:     []string{"nvkr", "catalog", "source-pin", "--data", data},
			wantCode: e.CodeUsage,
		},
		{
			name:     "too many source arguments",
			args:     []string{"nvkr", "catalog", "source-pin", "--data", data, "kubernetes", "extra"},
			wantCode: e.CodeUsage,
		},
		{
			name:     "catalog load failure",
			args:     []string{"nvkr", "catalog", "source-pin", "--data", filepath.Join(t.TempDir(), "missing"), "kubernetes"},
			wantCode: e.CodeInvalidCatalog,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output, err := runCLIWithCapturedStdout(t, newApp(), test.args...)
			if test.wantCode != "" {
				assertLifecycleCommandCode(t, err, test.wantCode)
				if len(output) != 0 {
					t.Fatalf("failed source-pin produced output: %s", output)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Commit   string `json:"commit"`
				TreeHash string `json:"treeHash"`
			}
			if err := json.Unmarshal(output, &got); err != nil {
				t.Fatalf("source-pin output is not JSON: %v: %s", err, output)
			}
			if got.Commit != test.commit || got.TreeHash != test.tree {
				t.Fatalf("source pin = %+v, want commit %q tree %q", got, test.commit, test.tree)
			}
		})
	}
}

func TestCatalogSourcePinCommandOutput(t *testing.T) {
	repo, data := t.TempDir(), t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://example.invalid/pin-source")
	t.Setenv("GIT_AUTHOR_DATE", "1733939955 +0000")
	t.Setenv("GIT_COMMITTER_DATE", "1733939955 +0000")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("config", "user.name", "Pin Test")
	git("config", "user.email", "pin@example.invalid")
	git("-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "fixture")
	git("tag", "v1.0.0")
	git("tag", "v1.1.0")
	registry := "apiVersion: nvkr.dev/catalog/v3\nkind: SourceBuildRegistry\nsources:\n  source: {repo: https://example.invalid/pin-source, constraint: 1.x}\ncomponents:\n  excluded: {platforms: [linux/amd64], fromSource: false, exclusionReason: fixture}\n"
	if err := os.WriteFile(filepath.Join(data, catalog.RegistryFile), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	invoke := func(args ...string) ([]byte, error) {
		t.Helper()
		return runCLIWithCapturedStdout(t, newApp(), append([]string{"nvkr", "catalog"}, args...)...)
	}
	readLock := func() []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(data, catalog.LockFile))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := invoke("pin", "--dir", data, "--tag", "v1.0.0", "source"); err != nil {
		t.Fatal(err)
	}
	before := readLock()
	out, err := invoke("pin", "--dir", data, "--commit", git("rev-parse", "HEAD"), "--check", "source")
	assertLifecycleCommandCode(t, err, e.CodeDiff)
	if !bytes.Equal(before, readLock()) || !strings.Contains(string(out), git("rev-parse", "HEAD")) {
		t.Fatal("commit flag did not reach exact revision check or changed lock")
	}
	out, err = invoke("bump", "--dir", data, "--all", "--check")
	assertLifecycleCommandCode(t, err, e.CodeDiff)
	if !bytes.Equal(before, readLock()) || !strings.Contains(string(out), "v1.1.0") {
		t.Fatal("dry run changed lock or failed to report newer tag")
	}
	if _, err := invoke("bump", "--dir", data, "source"); err != nil {
		t.Fatal(err)
	}
	before = readLock()
	out, err = invoke("pin", "--dir", data, "source")
	if err != nil || !strings.Contains(string(out), "no changes") || !bytes.Equal(before, readLock()) {
		t.Fatalf("unchanged pin: %s, %v", out, err)
	}
}

func TestCatalogArtifactPinCommandOutput(t *testing.T) {
	const payload = "new binary payload"
	want := pipeline.FileDigest([]byte(payload))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			_, _ = w.Write([]byte(strings.TrimPrefix(want, "sha256:")))
			return
		}
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()
	original := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = original })
	data := acquisitionCatalogFixture(t, server.URL+"/tool-{{.Arch}}", "sha256:"+strings.Repeat("a", 64))
	for _, selection := range [][]string{{"--all"}, {"tool"}} {
		out, err := runCLIWithCapturedStdout(t, newApp(), append([]string{"nvkr", "catalog", "pin-artifacts", "--dir", data}, selection...)...)
		if err != nil {
			t.Fatal(err)
		}
		if selection[0] == "tool" && !strings.Contains(string(out), "no changes") {
			t.Fatalf("unchanged pin: %s", out)
		}
	}
	_, err := runCLIWithCapturedStdout(t, newApp(), "nvkr", "catalog", "pin-artifacts", "--dir", data)
	assertLifecycleCommandCode(t, err, e.CodeUnsupported)
}

func TestCatalogArtifactPinCommandRejectsArchitectureSubset(t *testing.T) {
	data := acquisitionCatalogFixture(t, "https://must-not-be-contacted.invalid/tool-{{.Arch}}", "sha256:"+strings.Repeat("a", 64))
	before, err := os.ReadFile(filepath.Join(data, catalog.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	output, err := runCLIWithCapturedStdout(t, newApp(), "nvkr", "catalog", "pin-artifacts", "--dir", data, "--arch", "amd64", "tool")
	assertLifecycleCommandCode(t, err, e.CodeUsage)
	after, err := os.ReadFile(filepath.Join(data, catalog.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	if len(output) != 0 || !bytes.Equal(before, after) {
		t.Fatal("invalid command produced output or changed lock")
	}
}

func TestCatalogPinCommandsRejectNondefaultLegacyRuntime(t *testing.T) {
	for _, args := range [][]string{
		{"pin", "--runtime", "podman", "source"},
		{"bump", "--runtime", "podman", "--all"},
		{"pin-artifacts", "--runtime", "podman", "--all"},
		{"pin-artifacts", "--docker", "podman", "--all"},
	} {
		t.Run(strings.Join(args, "-"), func(t *testing.T) {
			command := append([]string{"nvkr", "catalog", args[0], "--dir", "must-not-be-read"}, args[1:]...)
			_, err := runCLIWithCapturedStdout(t, newApp(), command...)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
		})
	}
}

func TestCatalogDerivedImageRegistryAndNoOpOutput(t *testing.T) {
	// Keep the real CLI-to-owner fixture's transport configuration in an isolated
	// process, never in the parent test process shared by other command tests.
	if os.Getenv("NVKR_TEST_ISOLATED_IMAGE_PIN") != "1" {
		command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCatalogDerivedImageRegistryAndNoOpOutput$")
		command.Env = append(os.Environ(), "NVKR_TEST_ISOLATED_IMAGE_PIN=1")
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("isolated command fixture: %v\n%s", err, output)
		}
		return
	}
	// Exercise the real registry codec/transport without an external service or
	// daemon. Only this sequential command fixture trusts its private TLS server.
	server := httptest.NewTLSServer(registry.New())
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host != "example.invalid" && request.URL.Host != serverURL.Host {
			t.Fatalf("unexpected fixture registry %q", request.URL.Host)
		}
		clone := request.Clone(request.Context())
		clone.URL.Host = serverURL.Host
		return server.Client().Transport.RoundTrip(clone)
	})
	previousTransport := remote.DefaultTransport
	remote.DefaultTransport = transport
	t.Cleanup(func() { remote.DefaultTransport = previousTransport })
	image, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	imageReference, err := name.NewTag("example.invalid/tool:1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(imageReference, image, remote.WithContext(t.Context()), remote.WithAuth(authn.Anonymous), remote.WithTransport(transport)); err != nil {
		t.Fatal(err)
	}
	repo, data := t.TempDir(), t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://example.invalid/pin-runtime")
	if err := os.WriteFile(filepath.Join(repo, "versions.yaml"), []byte("tool: 1.2.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Pin Test", "-c", "user.email=pin@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"}, {"tag", "v1.0.0"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s: %v", out, err)
		}
	}
	registry := `apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
sources:
  umbrella:
    repo: https://example.invalid/pin-runtime
    constraint: 1.x
    pinSet:
      file: versions.yaml
      members:
        tool: {artifact: tool, path: tool}
components:
  tool:
    platforms: [linux/amd64]
    pinnedBy: umbrella
    outputType: oci-image
    prebuilt:
      image: example.invalid/tool:{{.Version}}
      evidence: {none: true}
`
	if err := os.WriteFile(filepath.Join(data, catalog.RegistryFile), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	runtime := "docker"
	for _, tc := range []struct {
		command string
		check   bool
		changed bool
	}{{"pin", false, true}, {"pin", false, false}, {"pin", true, false}, {"bump", false, false}, {"bump", true, false}} {
		args := []string{"nvkr", "catalog", tc.command, "--dir", data, "--runtime", runtime}
		if tc.check {
			args = append(args, "--check")
		}
		out, err := runCLIWithCapturedStdout(t, newApp(), append(args, "umbrella")...)
		if err != nil {
			t.Fatal(err)
		}
		if tc.changed {
			if !strings.Contains(string(out), "artifact tool: (none) -> 1.2.3") {
				t.Fatalf("missing initial change: %s", out)
			}
		} else if !strings.Contains(string(out), "artifact tool: already at 1.2.3") || strings.Contains(string(out), " -> ") || !strings.Contains(string(out), "no changes") {
			t.Fatalf("misleading no-op output: %s", out)
		}
	}
}
