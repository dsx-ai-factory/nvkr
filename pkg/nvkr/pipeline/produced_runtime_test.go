// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/assemble"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/ociclosure"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func runtimeArchiveFixture(t *testing.T, arch string) []byte {
	t.Helper()
	root := t.TempDir()
	binary := filepath.Join(root, "fixture")
	if err := os.WriteFile(binary, []byte("synthetic runtime payload"), 0600); err != nil {
		t.Fatal(err)
	}
	layout := filepath.Join(root, "layout")
	if _, err := assemble.OCIImage(binary, "fixture", 1, arch, layout); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	if err := filepath.WalkDir(layout, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(layout, p)
		if err != nil {
			return err
		}
		if err := w.WriteHeader(&tar.Header{Name: filepath.ToSlash(name), Mode: 0644, Size: int64(len(raw)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err = w.Write(raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func TestProducedRuntimeNativeArchive(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, change := range []string{"exact", "foreign architecture", "corrupt archive", "trailing data"} {
			t.Run(arch+"/"+change, func(t *testing.T) {
				raw := runtimeArchiveFixture(t, arch)
				platform := "linux/" + arch
				switch change {
				case "foreign architecture":
					if arch == "amd64" {
						platform = "linux/arm64"
					} else {
						platform = "linux/amd64"
					}
				case "corrupt archive":
					raw[600] ^= 1
				case "trailing data":
					raw = append(raw, []byte("hidden")...)
				}
				image, err := ociclosure.InspectRuntimeArchive(t.Context(), bytes.NewReader(raw), platform)
				if change == "exact" {
					if err != nil || image.Manifest == "" || image.Config == "" {
						t.Fatalf("image=%+v error=%v", image, err)
					}
				} else if code(err) != e.CodeVerifyFailed {
					t.Fatalf("error=%v", err)
				}
			})
		}
	}
}

func TestProducedRuntimeLoadTransport(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, scenario := range []string{"exact", "corrupt", "foreign", "canceled"} {
			t.Run(arch+"/"+scenario, func(t *testing.T) {
				raw := runtimeArchiveFixture(t, arch)
				platform := "linux/" + arch
				original, err := ociclosure.InspectRuntimeArchive(t.Context(), bytes.NewReader(raw), platform)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				want := e.CodeVerifyFailed
				switch scenario {
				case "corrupt":
					raw[600] ^= 1
				case "foreign":
					platform = "linux/amd64"
					if arch == "amd64" {
						platform = "linux/arm64"
					}
				case "canceled":
					cancel()
					want = e.CodeTimeout
				}
				transport, image, err := ociclosure.DockerRuntimeArchive(ctx, bytes.NewReader(raw), platform)
				if scenario != "exact" {
					if code(err) != want || len(transport) != 0 || image != (ociclosure.RuntimeArchive{}) {
						t.Fatalf("invalid runtime yielded load transport: %v, %v", image, err)
					}
					return
				}
				if err != nil || image != original {
					t.Fatalf("conversion changed original OCI identity: %v, %v", image, err)
				}
				assertRuntimeDockerTransport(t, transport, ProducedRuntimeBinding{Platform: platform, ConfigDigest: original.Config})
			})
		}
	}
}

func TestProducedRuntimeAdmission(t *testing.T) {
	for _, change := range []string{"exact", "absent", "changed recipe", "changed input", "prebuilt", "no launch"} {
		t.Run(change, func(t *testing.T) {
			graph := sampleGraph()
			graph.Nodes[0].OutputType = "oci-image"
			digest := mustGraphDigest(t, graph)
			component := "kubectl"
			want := e.CodeEngineCapability
			switch change {
			case "absent":
				component = "missing"
			case "changed recipe":
				graph.Nodes[0].Command = []string{"changed"}
				want = e.CodeVerifyFailed
			case "changed input":
				graph.Nodes[0].Toolchain = "compiler@sha256:" + strings.Repeat("e", 64)
				want = e.CodeVerifyFailed
			case "prebuilt":
				graph = producedExecutableGraph("linux/amd64", "sha256:"+strings.Repeat("a", 64))
				graph.Nodes[0].OutputType = "oci-image"
				component = "helper"
			}
			if change == "exact" {
				if err := ValidateProducedRuntimeProducer(graph, digest, component); err != nil {
					t.Fatal(err)
				}
				return
			}
			if change == "prebuilt" { // A valid executable acquisition is still not source production.
				graph.Nodes[0].OutputType = "host-package"
				digest = mustGraphDigest(t, graph)
			}
			_, receipt, err := (Local{}).ExecuteProducedRuntime(graph, digest, component, RunOptions{Ctx: t.Context()})
			if receipt != nil || code(err) != want {
				t.Fatalf("receipt=%v error=%v, want %s", receipt, err, want)
			}
		})
	}
}

func TestProducedRuntimeReceiptRevocation(t *testing.T) {
	for _, change := range []string{"exact", "changed archive", "replaced inode", "grown archive", "replaced oversized", "closed copy", "zero receipt", "canceled", "deadline"} {
		t.Run(change, func(t *testing.T) {
			opts := RunOptions{SourceRoot: filepath.Join(t.TempDir(), "src")}
			graph := sampleGraph()
			node := graph.Nodes[0]
			node.OutputType = "oci-image"
			raw := runtimeArchiveFixture(t, "amd64")
			payload := artifactHostPath(opts, node)
			if err := os.MkdirAll(filepath.Dir(payload), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(payload, raw, 0600); err != nil {
				t.Fatal(err)
			}
			result := ArtifactResult{Component: node.Component, OutputType: node.OutputType, Qualification: ArtifactUnqualified,
				Toolchain: node.Toolchain, BuilderType: node.BuilderType, EngineClass: node.BuilderType, Path: node.ArtifactPath,
				AbsPath: payload, SHA256: FileDigest(raw), Size: int64(len(raw)), InputDigest: FileDigest([]byte("source"))}
			ctx := t.Context()
			switch change {
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "deadline":
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Unix(0, 0))
				defer cancel()
			}
			receipt, err := captureProducedRuntime(ctx, mustGraphDigest(t, graph), node, result, opts)
			if change == "canceled" || change == "deadline" {
				if receipt != nil || code(err) != e.CodeTimeout || !errors.Is(err, ctx.Err()) {
					t.Fatalf("canceled capture lost its code or cause: receipt=%v error=%v", receipt, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer receipt.Close()
			switch change {
			case "exact":
				if err := receipt.AuthenticateResultContext(t.Context(), result); err != nil {
					t.Fatalf("original result: %v", err)
				}
				for _, field := range []string{"bytes", "source", "qualification", "path", "engine"} {
					changed := result
					switch field {
					case "bytes":
						changed.SHA256 = FileDigest([]byte("substituted"))
					case "source":
						changed.InputDigest = FileDigest([]byte("substituted"))
					case "qualification":
						changed.Qualification = "qualified"
					case "path":
						changed.Path += "-other"
					case "engine":
						changed.EngineClass = "other"
					}
					if err := receipt.AuthenticateResultContext(t.Context(), changed); code(err) != e.CodeVerifyFailed {
						t.Fatalf("substituted %s: %v", field, err)
					}
				}
			case "changed archive":
				if err := os.WriteFile(payload, []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			case "replaced inode":
				if err := os.Rename(payload, payload+"-old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(payload, raw, 0600); err != nil {
					t.Fatal(err)
				}
			case "closed copy":
				copied := *receipt
				if err := copied.Close(); err != nil {
					t.Fatal(err)
				}
			case "zero receipt":
				receipt = &ProducedRuntime{}
			case "grown archive", "replaced oversized":
				if change == "replaced oversized" {
					if err := os.Rename(payload, payload+"-original"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(payload, raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Truncate(payload, ociclosure.MaxRuntimeArchiveBytes+1); err != nil {
					t.Fatal(err)
				}
				_, err := captureBoundedProducedExecutableReceipt(t.Context(), mustGraphDigest(t, graph), node, result, opts, ociclosure.MaxRuntimeArchiveBytes)
				if code(err) != e.CodeVerifyFailed || !strings.Contains(err.Error(), "file size 67108865 bytes exceeds 67108864-byte limit") {
					t.Fatalf("receipt capture did not enforce live size: %v", err)
				}
			}
			binding, err := receipt.BindingContext(t.Context())
			if change == "exact" {
				if err != nil || binding.ArchiveDigest != result.SHA256 || binding.ConfigDigest == "" {
					t.Fatalf("binding=%+v error=%v", binding, err)
				}
			} else if code(err) != e.CodeVerifyFailed {
				t.Fatalf("error=%v", err)
			}
			if (change == "grown archive" || change == "replaced oversized") && !strings.Contains(err.Error(), "file size 67108865 bytes exceeds 67108864-byte limit") {
				t.Fatalf("receipt revalidation did not enforce live size: %v", err)
			}
		})
	}
}

func TestProducedRuntimeArchiveLimit(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, scenario := range []string{"at limit", "oversized", "stale recorded size"} {
			t.Run(arch+"/"+scenario, func(t *testing.T) {
				opts := RunOptions{SourceRoot: filepath.Join(t.TempDir(), "src")}
				graph := sampleGraph()
				node := graph.Nodes[0]
				node.OutputType = "oci-image"
				node.Platform = "linux/" + arch
				raw := runtimeArchiveFixture(t, arch)
				payload := artifactHostPath(opts, node)
				if err := os.MkdirAll(filepath.Dir(payload), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(payload, raw, 0600); err != nil {
					t.Fatal(err)
				}
				// Sparse zero padding reaches the exact encoded limit without a large fixture.
				size := ociclosure.MaxRuntimeArchiveBytes
				if scenario != "at limit" {
					size++
				}
				if err := os.Truncate(payload, size); err != nil {
					t.Fatal(err)
				}
				digest := FileDigest([]byte("intentionally incorrect digest"))
				if scenario == "at limit" {
					var err error
					digest, _, _, err = hashRegularBeneathContext(t.Context(), filepath.Dir(payload), filepath.Base(payload))
					if err != nil {
						t.Fatal(err)
					}
				}
				result := ArtifactResult{Component: node.Component, OutputType: node.OutputType, Qualification: ArtifactUnqualified,
					Toolchain: node.Toolchain, BuilderType: node.BuilderType, EngineClass: node.BuilderType, Path: node.ArtifactPath,
					AbsPath: payload, SHA256: digest, Size: size, InputDigest: FileDigest([]byte("source"))}
				if scenario == "stale recorded size" {
					result.Size = int64(len(raw))
				}
				receipt, err := captureProducedRuntime(t.Context(), mustGraphDigest(t, graph), node, result, opts)
				if scenario == "at limit" {
					if err != nil {
						t.Fatal(err)
					}
					if err := receipt.Close(); err != nil {
						t.Fatal(err)
					}
					return
				}
				// The actual file size must win over the deliberately wrong digest.
				if receipt != nil || code(err) != e.CodeVerifyFailed || !errors.Is(err, heldfile.ErrTooLarge) ||
					!strings.Contains(err.Error(), "size 67108865 bytes exceeds its 67108864-byte bound") {
					t.Fatalf("oversized runtime was not refused before hashing: receipt=%v error=%v", receipt, err)
				}
			})
		}
	}
}

// This process test uses a controlled runtime executable. It exercises receipt
// continuity and loading exact bytes, not a container daemon or customer AICR.
func TestProducedRuntimeProcessContinuity(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runtime consumption requires native Linux")
	}
	for _, change := range []string{"exact", "manifest", "classic", "classic manifest", "load failure", "fallback canceled", "oversized stderr", "nonprintable stderr", "daemon", "image", "archive", "closed", "wrong build", "unsupported runtime"} {
		t.Run(change, func(t *testing.T) {
			opts := RunOptions{SourceRoot: filepath.Join(t.TempDir(), "src")}
			graph := sampleGraph()
			graph.Platform = "linux/" + runtime.GOARCH
			graph.Nodes[0].Env = testBuildEnv(runtime.GOARCH)
			for i := range graph.Nodes {
				if graph.Nodes[i].Platform != "" {
					graph.Nodes[i].Platform = graph.Platform
				}
				if graph.Nodes[i].ToolchainPlatform != "" {
					graph.Nodes[i].ToolchainPlatform = graph.Platform
				}
			}
			graph.Nodes[0].OutputType = "oci-image"
			node := graph.Nodes[0]
			raw := runtimeArchiveFixture(t, runtime.GOARCH)
			payload := artifactHostPath(opts, node)
			if err := os.MkdirAll(filepath.Dir(payload), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(payload, raw, 0600); err != nil {
				t.Fatal(err)
			}
			digest := mustGraphDigest(t, graph)
			result := ArtifactResult{Component: node.Component, OutputType: node.OutputType, Qualification: ArtifactUnqualified,
				Toolchain: node.Toolchain, BuilderType: node.BuilderType, EngineClass: node.BuilderType, Path: node.ArtifactPath,
				AbsPath: payload, SHA256: FileDigest(raw), Size: int64(len(raw)), InputDigest: FileDigest([]byte("source"))}
			receipt, err := captureProducedRuntime(t.Context(), digest, node, result, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer receipt.Close()
			binding, err := receipt.BindingContext(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			write := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("daemon", fmt.Sprintf(`{"ID":"original","OSType":"linux","Architecture":%q}`, runtime.GOARCH))
			imageID := binding.ConfigDigest
			if change == "manifest" || change == "classic manifest" {
				imageID = binding.ManifestDigest
			}
			write("image", fmt.Sprintf(`{"Id":%q,"Os":"linux","Architecture":%q}`, imageID, runtime.GOARCH))
			loadFailure := ":"
			if change == "classic" || change == "classic manifest" {
				loadFailure = fmt.Sprintf("tar -tf %q | grep -qx manifest.json || { printf 'OCI import unsupported\\n' >&2; exit 17; }", filepath.Join(dir, "loaded"))
			}
			if change == "load failure" {
				loadFailure = fmt.Sprintf("if tar -tf %q | grep -qx manifest.json; then printf 'DOCKER-FALLBACK-STDERR\\n' >&2; else printf 'OCI-LOAD-STDERR\\n' >&2; fi; exit 17", filepath.Join(dir, "loaded"))
			}
			if change == "fallback canceled" {
				loadFailure = fmt.Sprintf("if tar -tf %q | grep -qx manifest.json; then : > %q; exec /bin/sleep 30; fi; printf 'OCI-LOAD-STDERR\\n' >&2; exit 17", filepath.Join(dir, "loaded"), filepath.Join(dir, "fallback-started"))
			}
			if change == "oversized stderr" {
				loadFailure = "head -c 1048577 /dev/zero | tr '\\000' x >&2; exit 17"
			}
			if change == "nonprintable stderr" {
				loadFailure = "head -c 1048577 /dev/zero >&2; exit 17"
			}
			write("docker", fmt.Sprintf(`#!/bin/sh
case "$1" in
load) cat > %q; printf 'load\n' >> %q; %s;;
info) cat %q;;
version) printf '{}';;
image) [ "$5" = %q ] || exit 1; cat %q;;
run|create) exit 0;;
*) exit 99;;
esac
`, filepath.Join(dir, "loaded"), filepath.Join(dir, "loads"), loadFailure, filepath.Join(dir, "daemon"), imageID, filepath.Join(dir, "image")))
			binary := filepath.Join(dir, "docker")
			if change == "fallback canceled" {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				done := make(chan struct{})
				var prepared *PreparedImage
				var prepareErr error
				go func() {
					defer close(done)
					prepared, prepareErr = receipt.prepare(ctx, binary, digest, node.Component, node.Platform)
				}()
				defer func() { cancel(); <-done }()
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for {
					if _, err := os.Stat(filepath.Join(dir, "fallback-started")); err == nil {
						break
					} else if !os.IsNotExist(err) {
						t.Fatal(err)
					}
					select {
					case <-done:
						t.Fatalf("load returned before fallback started: %v", prepareErr)
					case <-ctx.Done():
						t.Fatal("fallback did not start before the test deadline")
					case <-ticker.C:
					}
				}
				cancel()
				<-done
				if prepared != nil || code(prepareErr) != e.CodeTimeout || !errors.Is(prepareErr, context.Canceled) {
					t.Fatalf("canceled fallback issued a receipt or lost cancellation: %v, %v", prepared, prepareErr)
				}
				return
			}
			if change == "unsupported runtime" {
				unsupported := filepath.Join(dir, "unsupported")
				if err := os.Rename(binary, unsupported); err != nil {
					t.Fatal(err)
				}
				_, err := receipt.prepare(t.Context(), unsupported, digest, node.Component, node.Platform)
				if code(err) != e.CodeEngineCapability {
					t.Fatalf("unsupported runtime: %v", err)
				}
				if _, err := os.Stat(filepath.Join(dir, "loads")); !os.IsNotExist(err) {
					t.Fatal("unsupported runtime executed before admission")
				}
				return
			}
			if change == "load failure" || change == "oversized stderr" || change == "nonprintable stderr" || change == "classic manifest" {
				prepared, err := receipt.prepare(t.Context(), binary, digest, node.Component, node.Platform)
				if prepared != nil || code(err) != e.CodeEngineCapability {
					t.Fatalf("invalid import issued a receipt: %v, %v", prepared, err)
				}
				if change == "load failure" && (!strings.Contains(err.Error(), "OCI-LOAD-STDERR") || !strings.Contains(err.Error(), "DOCKER-FALLBACK-STDERR")) {
					t.Fatalf("load failure lost stderr: %v", err)
				}
				if change == "oversized stderr" && (strings.Count(err.Error(), "truncated=true") != 2 || len(err.Error()) > 18<<10) {
					t.Fatalf("load stderr exceeded its diagnostic bound: %d bytes", len(err.Error()))
				}
				if change == "nonprintable stderr" && (strings.Count(err.Error(), "truncated=true") != 2 ||
					strings.Count(err.Error(), "\\x00") != 2*(8<<10) || len(err.Error()) > 66<<10) {
					t.Fatalf("raw stderr bound or escaped diagnostic changed: %d bytes", len(err.Error()))
				}
				return
			}
			if _, err := receipt.prepare(t.Context(), binary, digest, node.Component, node.Platform); err != nil {
				t.Fatal(err)
			}
			loaded, err := os.ReadFile(filepath.Join(dir, "loaded"))
			if err != nil {
				t.Fatal(err)
			}
			if change == "classic" {
				assertRuntimeDockerTransport(t, loaded, binding)
			} else if !bytes.Equal(loaded, raw) {
				t.Fatal("OCI-capable runtime did not load the original held archive")
			}
			want := e.CodePreflightFailed
			processOptions := RunOptions{Ctx: t.Context(), Runtime: binary, RuntimeTool: receipt}
			for _, operation := range []string{"run", "create"} {
				if err := runContainerRuntime(processOptions, operation); err != nil {
					t.Fatalf("live receipt at %s: %v", operation, err)
				}
			}
			switch change {
			case "exact", "manifest", "classic":
				want = ""
			case "daemon":
				write("daemon", fmt.Sprintf(`{"ID":"substituted","OSType":"linux","Architecture":%q}`, runtime.GOARCH))
			case "image":
				write("image", fmt.Sprintf(`{"Id":%q,"Os":"linux","Architecture":%q}`, FileDigest([]byte("other")), runtime.GOARCH))
			case "archive":
				writePayloadErr := os.WriteFile(payload, []byte("changed"), 0600)
				if writePayloadErr != nil {
					t.Fatal(writePayloadErr)
				}
				want = e.CodeVerifyFailed
			case "closed":
				if err := receipt.Close(); err != nil {
					t.Fatal(err)
				}
				want = e.CodeVerifyFailed
			case "wrong build":
				digest = FileDigest([]byte("foreign"))
				want = e.CodeVerifyFailed
			}
			_, err = receipt.prepare(t.Context(), binary, digest, node.Component, node.Platform)
			if change == "archive" || change == "closed" {
				for _, operation := range []string{"run", "create"} {
					if err := runContainerRuntime(processOptions, operation); code(err) != e.CodeVerifyFailed {
						t.Fatalf("revoked receipt at %s: %v", operation, err)
					}
				}
			}
			if code(err) != want {
				t.Fatalf("got %v, want %s", err, want)
			}
			loads, err := os.ReadFile(filepath.Join(dir, "loads"))
			wantLoads := "load\n"
			if change == "classic" {
				wantLoads += "load\n"
			}
			if err != nil || string(loads) != wantLoads {
				t.Fatal("subsequent consumption reloaded runtime", err)
			}
		})
	}
}

func assertRuntimeDockerTransport(t *testing.T, raw []byte, binding ProducedRuntimeBinding) {
	t.Helper()
	image, err := tarball.Image(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}, nil)
	if err != nil {
		t.Fatalf("runtime load input is not a Docker archive: %v", err)
	}
	config, err := image.RawConfigFile()
	if err != nil || FileDigest(config) != binding.ConfigDigest {
		t.Fatalf("runtime import changed config identity: %v", err)
	}
	parsed, err := image.ConfigFile()
	if err != nil || parsed.OS+"/"+parsed.Architecture != binding.Platform {
		t.Fatalf("runtime import changed native platform: %v", err)
	}
	layers, err := image.Layers()
	if err != nil || len(layers) != len(parsed.RootFS.DiffIDs) {
		t.Fatalf("runtime import changed layer membership: %v", err)
	}
	for i, layer := range layers {
		stream, err := layer.Uncompressed()
		if err != nil {
			t.Fatal(err)
		}
		payload, readErr := io.ReadAll(stream)
		closeErr := stream.Close()
		if readErr != nil || closeErr != nil || FileDigest(payload) != parsed.RootFS.DiffIDs[i].String() {
			t.Fatalf("runtime import changed layer %d: %v, %v", i, readErr, closeErr)
		}
	}
}

func TestProducedRuntimeConsumerRequiresOriginalReceipt(t *testing.T) {
	for _, builder := range []string{ir.BuilderPinnedTool, ir.BuilderOCIHermetic} {
		for _, override := range []ImageAccess{"", ImageAnonymous, ImageMeasuredLocal} {
			t.Run(builder+"/"+string(override), func(t *testing.T) {
				node := pinnedToolNode([]byte("synthetic executable"))
				if builder == ir.BuilderOCIHermetic {
					node = sampleGraph().Nodes[0]
					node.Env = testBuildEnv(runtime.GOARCH)
				}
				node.Platform = "linux/" + runtime.GOARCH
				node.Toolchain = ""
				node.ToolchainProducer = &ir.RuntimeProducer{Name: "runtime", BuildDigest: FileDigest([]byte("build")), Component: "runtime", Platform: node.Platform}
				root := filepath.Join(t.TempDir(), "absent")
				result, err := (Local{}).ExecNode(node, RunOptions{Ctx: t.Context(), Launch: true, RuntimeTool: &ProducedRuntime{}, ImageAccess: override, SourceRoot: root, ToolExecutable: "absent"})
				want := e.CodeEngineCapability
				if override == "" {
					want = e.CodeVerifyFailed
				}
				if result != nil || code(err) != want {
					t.Fatalf("result=%v error=%v, want %s", result, err, want)
				}
				if _, err := os.Stat(root); !os.IsNotExist(err) {
					t.Fatal("failed admission wrote outputs")
				}
			})
		}
	}
}
