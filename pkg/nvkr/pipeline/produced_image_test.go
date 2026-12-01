// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func producedImageArchive(t *testing.T, platform, fault string) (*heldfile.File, string, string) {
	t.Helper()
	root := t.TempDir()
	imageRoot := filepath.Join(root, "image")
	config := &v1.ConfigFile{OS: "linux", Architecture: strings.TrimPrefix(platform, "linux/")}
	if fault == "foreign config" {
		config.Architecture = "foreign"
	}
	if fault == "ambient env" {
		config.Config.Env = []string{"TOKEN=synthetic"}
	}
	if fault == "volume" {
		config.Config.Volumes = map[string]struct{}{"/work": {}}
	}
	image, err := mutate.ConfigFile(empty.Image, config)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := image.Digest()
	if err != nil {
		t.Fatal(err)
	}
	id, err := image.ConfigName()
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.Write(imageRoot, empty.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.AppendImage(image); err != nil {
		t.Fatal(err)
	}
	if fault == "multiple images" {
		if err := l.AppendImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if fault == "extra blob" {
		if err := os.WriteFile(filepath.Join(imageRoot, "blobs", "sha256", strings.Repeat("a", 64)), []byte("unexpected"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if fault == "corrupt config" {
		if err := os.WriteFile(filepath.Join(imageRoot, "blobs", "sha256", id.Hex), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	archivePath := filepath.Join(imageRoot, "image.tar")
	if err := transportarchive.Pack(t.Context(), archivePath, imageRoot, []string{"oci-layout", "index.json", "blobs"}); err != nil {
		t.Fatal(err)
	}
	archive, err := heldfile.OpenContext(t.Context(), archivePath, heldfile.Options{Label: "runtime-fixture", MaxBytes: maxProducedImageBytes})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = archive.Close() })
	return archive, manifest.String(), id.String()
}

func TestProducedImageClosureAdmission(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, fault := range []string{"exact", "foreign config", "multiple images", "extra blob", "corrupt config", "ambient env", "volume", "canceled"} {
			t.Run(platform+"/"+fault, func(t *testing.T) {
				archive, manifest, config := producedImageArchive(t, platform, fault)
				ctx := t.Context()
				if fault == "canceled" {
					var stop context.CancelFunc
					ctx, stop = context.WithCancel(ctx)
					stop()
				}
				used := false
				err := withProducedImage(ctx, archive, platform, func(_ v1.Image, gotManifest, gotConfig string) error {
					used = true
					if gotManifest != manifest || gotConfig != config || manifest == config || archive.Digest() == config {
						t.Fatal("archive, manifest and config identities were conflated")
					}
					return nil
				})
				if fault == "exact" {
					if err != nil || !used {
						t.Fatalf("exact image refused: %v", err)
					}
					return
				}
				want := e.CodeVerifyFailed
				if fault == "ambient env" || fault == "volume" {
					want = e.CodePreflightFailed
				}
				if fault == "canceled" {
					want = e.CodeTimeout
				}
				if used || code(err) != want {
					t.Fatalf("used=%t error=%v, want %s", used, err, want)
				}
			})
		}
	}
}

func TestProducedImageRejectsUnsupportedRuntimeBeforeWork(t *testing.T) {
	for _, binary := range []string{"podman", "/missing/podman"} {
		t.Run(binary, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "uncreated")
			result, image, err := (Local{}).ExecuteProducedImage(nil, "", "", RunOptions{
				Ctx: t.Context(), Runtime: binary, SourceRoot: root, Launch: true,
			})
			if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "Docker") || result != nil || image != nil {
				t.Fatalf("unsupported runtime reached production: %v", err)
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("unsupported runtime touched its source root: %v", err)
			}
		})
	}
}

func TestProducedImageCaptureAndRevocation(t *testing.T) {
	for _, fault := range []string{"exact", "changed archive", "wrong path", "wrong size", "wrong component", "closed"} {
		t.Run(fault, func(t *testing.T) {
			archive, manifest, config := producedImageArchive(t, "linux/arm64", "exact")
			opts := withDefaults(RunOptions{SourceRoot: filepath.Join(t.TempDir(), "sources")})
			node := ir.Node{ID: "build-runtime", Kind: ir.KindBuild, Component: "runtime", OutputType: "oci-image", BuilderType: ir.BuilderBuildKit,
				Toolchain: "example.test/buildkit@sha256:" + strings.Repeat("b", 64), Platform: "linux/arm64", SourceDest: "source", ArtifactPath: "out/image.tar", WriteDir: "out"}
			path := artifactHostPath(opts, node)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = archive.WriteToContext(t.Context(), file)
			if closeErr := file.Close(); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			result := ArtifactResult{Component: node.Component, OutputType: node.OutputType, BuilderType: node.BuilderType, EngineClass: node.BuilderType, Toolchain: node.Toolchain,
				InputDigest: "sha256:" + strings.Repeat("c", 64), Qualification: ArtifactUnqualified, Path: node.ArtifactPath, AbsPath: path, Size: archive.Size(), SHA256: archive.Digest()}
			switch fault {
			case "changed archive":
				if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			case "wrong path":
				result.AbsPath += "-other"
			case "wrong size":
				result.Size++
			case "wrong component":
				result.Component = "sibling"
			}
			image, err := captureProducedImage(t.Context(), "sha256:"+strings.Repeat("d", 64), node, result, opts)
			if fault != "exact" && fault != "closed" {
				if code(err) != e.CodeVerifyFailed || image != nil {
					t.Fatalf("image=%v err=%v", image, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer image.Close()
			alias := *image
			if fault == "closed" {
				if err := image.Close(); err != nil {
					t.Fatal(err)
				}
			}
			binding, err := alias.BindingContext(t.Context())
			if fault == "closed" {
				if code(err) != e.CodeVerifyFailed {
					t.Fatalf("closed alias: %v", err)
				}
				return
			}
			if err != nil || binding.ManifestDigest != manifest || binding.ConfigDigest != config || binding.ArchiveDigest != archive.Digest() {
				t.Fatalf("binding=%+v err=%v", binding, err)
			}
		})
	}
}

func TestProducedImageProjectionBound(t *testing.T) {
	w := &producedImageWriter{ctx: t.Context(), destination: io.Discard, remaining: 3}
	if _, err := w.Write([]byte("1234")); code(err) != e.CodeEngineCapability {
		t.Fatalf("unbounded projection: %v", err)
	}
}

func TestProducedImageLoadChecksConfigAndDaemon(t *testing.T) {
	for _, fault := range []string{"exact", "wrong config", "daemon changed", "load failed"} {
		t.Run(fault, func(t *testing.T) {
			archive, manifest, config := producedImageArchive(t, "linux/amd64", "exact")
			image := &ProducedImage{state: &producedImageState{archive: archive, build: "sha256:" + strings.Repeat("d", 64), component: "runtime", platform: "linux/amd64", manifest: manifest, config: config}}
			defer image.Close()
			dir := t.TempDir()
			loaded := filepath.Join(dir, "loaded.tar")
			observed := config
			if fault == "wrong config" {
				observed = "sha256:" + strings.Repeat("e", 64)
			}
			script := fmt.Sprintf(`#!/bin/sh
set -eu
case "$1 $2" in
'info --format')
  daemon=original
  if [ %q = 'daemon changed' ] && [ -f %q ]; then daemon=other; fi
  printf '{"ID":"%%s","OSType":"linux","Architecture":"amd64"}\n' "$daemon"
  ;;
'version --format') printf '%%s\n' '{}';;
'image load')
  cat > %q
  if [ %q = 'load failed' ]; then exit 1; fi
  ;;
'image inspect')
  test -f %q
  printf '%%s\n' %q
  ;;
*) exit 93;;
esac
`, fault, loaded, loaded, fault, loaded, fmt.Sprintf(`{"Id":%q,"Os":"linux","Architecture":"amd64"}`, observed))
			binary := filepath.Join(dir, "docker")
			if err := os.WriteFile(binary, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			receipt, err := image.Load(t.Context(), binary)
			if fault != "exact" {
				want := e.CodePreflightFailed
				if fault == "daemon changed" {
					want = e.CodeVerifyFailed
				}
				if fault == "load failed" {
					want = e.CodeBuildFailed
				}
				if receipt != nil || code(err) != want {
					t.Fatalf("receipt=%v error=%v, want %s", receipt, err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if receipt.subject != config || receipt.configID != config {
				t.Fatal("load trusted stdout or manifest instead of config ID")
			}
			projected, err := tarball.ImageFromPath(loaded, nil)
			if err != nil {
				t.Fatal(err)
			}
			got, err := projected.ConfigName()
			if err != nil || got.String() != config {
				t.Fatalf("loaded projection=%s error=%v", got, err)
			}
		})
	}
}
