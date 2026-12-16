// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/google/go-containerregistry/pkg/v1/layout"
)

func executableRequest(t *testing.T) ExecutableIndexRequest {
	t.Helper()
	request := ExecutableIndexRequest{Identity: ExecutableIndexIdentity{Purpose: "cli", SourcePolicy: ExecutableSourceIncluded,
		Sources: []ExecutableSourceIdentity{{Repository: "https://example.com/project", Tag: "v1.2.3", Commit: strings.Repeat("a", 40), SourceDateEpoch: 456}}},
		RequiredPlatforms: []string{"linux/amd64", "linux/arm64"}, Epoch: 123}
	for _, platform := range request.RequiredPlatforms {
		dir := t.TempDir()
		child := ExecutableIndexChildInput{Platform: platform, Executables: []string{"cli"}}
		for _, name := range []string{"cli", "cli.sigstore.json"} {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(platform+":"+name), 0o600); err != nil {
				t.Fatal(err)
			}
			mode := uint32(0o644)
			if name == "cli" {
				mode = 0o755
			}
			child.Files = append(child.Files, BinaryFileInput{Name: name, Path: path, InstallPath: "/usr/local/bin/" + name, Mode: mode})
		}
		request.Children = append(request.Children, child)
	}
	return request
}

func builtExecutableIndex(t *testing.T, request ExecutableIndexRequest) (*ExecutableIndex, ExecutableIndexDescription) {
	t.Helper()
	index, err := BuildExecutableIndex(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	description, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	return index, description
}

func requireExecutableCode(t *testing.T, err error, code e.Code) {
	t.Helper()
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestExecutableIndexStandardImagesAndHeldRoundTrip(t *testing.T) {
	// Freeze the epoch-123, root-file fixture independently of consecutive
	// builds, which can accidentally share a wall-clock gzip timestamp.
	golden := map[string]struct{ diffID, manifest string }{
		"amd64": {
			"sha256:2d9b6a79fdb39f358b16c76c359024c0e5308b519b076308e54d4bc4492dde26",
			"sha256:cfc32df675e4e41fb8a30e2e4f327e90e93059007f89ac88e934ebcf2845b04d",
		},
		"arm64": {
			"sha256:ce9b49bf610ac7281209351cd7b4ba23354c03a8c5900221b5dee78d61a7de07",
			"sha256:270f781a4e00c65718c33fd6f13708f6a9a7277c0f3fcf1604880eae4210f591",
		},
	}
	for _, count := range []int{1, 2} {
		t.Run(string(rune('0'+count)), func(t *testing.T) {
			request := executableRequest(t)
			request.RequiredPlatforms = request.RequiredPlatforms[:count]
			request.Children = request.Children[:count]
			index, description := builtExecutableIndex(t, request)
			other, again := builtExecutableIndex(t, request)
			if !reflect.DeepEqual(description, again) {
				t.Fatal("same inputs changed index bytes or records")
			}
			_ = other.Close()
			out := filepath.Join(t.TempDir(), "layout")
			if err := index.WriteLayout(context.Background(), out); err != nil {
				t.Fatal(err)
			}
			standard, err := layout.FromPath(out)
			if err != nil {
				t.Fatal(err)
			}
			images, err := standard.ImageIndex()
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := images.IndexManifest()
			if err != nil {
				t.Fatal(err)
			}
			if len(manifest.Manifests) != count || manifest.Annotations[executableTypeAnnotation] != "binary" {
				t.Fatal("wrong standard index")
			}
			for i, d := range manifest.Manifests {
				img, err := images.Image(d.Digest)
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := img.ConfigFile()
				if err != nil {
					t.Fatal(err)
				}
				if cfg.OS != "linux" || cfg.Architecture != description.Children[i].Record.Arch || len(cfg.Config.Entrypoint) != 0 || len(cfg.Config.Cmd) != 0 || len(cfg.RootFS.DiffIDs) != 1 {
					t.Fatal("not a minimal native config")
				}
				layers, err := img.Layers()
				if err != nil {
					t.Fatal(err)
				}
				compressed, err := layers[0].Compressed()
				if err != nil {
					t.Fatal(err)
				}
				gz, err := gzip.NewReader(compressed)
				if err != nil {
					_ = compressed.Close()
					t.Fatal(err)
				}
				if !gz.ModTime.IsZero() || gz.OS != 255 || gz.Name != "" || gz.Comment != "" || len(gz.Extra) != 0 {
					t.Errorf("noncanonical gzip header: %+v", gz.Header)
				}
				_ = gz.Close()
				_ = compressed.Close()
				want := golden[cfg.Architecture]
				if cfg.RootFS.DiffIDs[0].String() != want.diffID || d.Digest.String() != want.manifest {
					t.Fatalf("%s fixture changed: diffID=%s manifest=%s", cfg.Architecture, cfg.RootFS.DiffIDs[0], d.Digest)
				}
				reader, err := layers[0].Uncompressed()
				if err != nil {
					t.Fatal(err)
				}
				tr := tar.NewReader(reader)
				for _, entry := range description.Children[i].Record.Entries {
					header, err := tr.Next()
					if err != nil {
						t.Fatal(err)
					}
					payload, err := io.ReadAll(tr)
					if err != nil {
						t.Fatal(err)
					}
					if header.Name != entry.Name || header.Mode != int64(entry.Mode) || header.Uid != 0 || header.Gid != 0 || header.ModTime.Unix() != 123 || digestBytes(payload) != entry.SHA256 {
						t.Fatal("layer differs from semantic file record")
					}
				}
				if _, err := tr.Next(); err != io.EOF {
					t.Fatalf("extra layer content: %v", err)
				}
				_ = reader.Close()
			}
			reopened, err := OpenExecutableIndex(context.Background(), out, description)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			// Source paths and mutable layout files cannot affect either held owner.
			if err := os.WriteFile(request.Children[0].Files[0].Path, []byte("changed"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(out, "index.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			fresh := filepath.Join(t.TempDir(), "held")
			if err := reopened.WriteLayout(context.Background(), fresh); err != nil {
				t.Fatal(err)
			}
			checked, err := OpenExecutableIndex(context.Background(), fresh, description)
			if err != nil {
				t.Fatal(err)
			}
			_ = checked.Close()
			requireExecutableCode(t, reopened.WriteLayout(context.Background(), fresh), e.CodeImmutableViolation)
		})
	}
}

func TestExecutableIndexAnnotations(t *testing.T) {
	for _, test := range []struct {
		name                                        string
		omit, multiple, sources, untagged, unpinned bool
	}{
		{name: "single with companion"}, {name: "untagged shared source", untagged: true}, {name: "independent GHCR", omit: true}, {name: "operator tools", multiple: true, sources: true}, {name: "unpinned file companion", unpinned: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := executableRequest(t)
			if test.untagged {
				request.Identity.Sources[0].Tag = ""
			}
			if test.omit {
				request.Identity.SourcePolicy = ExecutableSourceOmitted
			}
			request.Identity.UnpinnedProducers = test.unpinned
			mixed := test.sources || test.unpinned
			if test.sources {
				source := request.Identity.Sources[0]
				source.Repository = "https://example.com/other"
				request.Identity.Sources = append(request.Identity.Sources, source)
			}
			if test.multiple {
				for i := range request.Children {
					request.Children[i].Executables = []string{"cli", "cli.sigstore.json"}
					request.Children[i].Files[1].Mode = 0o755
				}
			}
			index, description := builtExecutableIndex(t, request)
			var wire runnableIndex
			raw, err := index.storage.closure.index.ReadAllContext(context.Background(), 8<<20)
			if err != nil {
				t.Fatal(err)
			}
			if err := canonical.UnmarshalExact(raw, &wire); err != nil {
				t.Fatal(err)
			}
			annotations := wire.Annotations
			if annotations[ociIdentityPrefix+"title"] != "cli" || annotations[executableTypeAnnotation] != "binary" {
				t.Fatal("missing common annotations")
			}
			_, hasSource := annotations[ociIdentityPrefix+"source"]
			if hasSource == (test.omit || mixed) {
				t.Fatal("incorrect source omission")
			}
			if hasSource && annotations[ociIdentityPrefix+"source"] != "https://example.com/project" {
				t.Fatal("source differs from pinned repository")
			}
			_, hasVersion := annotations[ociIdentityPrefix+"version"]
			if hasVersion == (mixed || test.untagged) {
				t.Fatal("incorrect source identity selection")
			}
			if hasVersion && annotations[ociIdentityPrefix+"version"] != "v1.2.3" {
				t.Fatal("version differs from pinned tag")
			}
			if !mixed && (annotations[ociIdentityPrefix+"revision"] != strings.Repeat("a", 40) || annotations[ociIdentityPrefix+"created"] != "1970-01-01T00:07:36Z") {
				t.Fatal("pinned identity changed")
			}
			for _, key := range []string{"revision", "created"} {
				if _, present := annotations[ociIdentityPrefix+key]; present == mixed {
					t.Fatalf("%s presence = %t with mixed sources = %t", key, present, mixed)
				}
			}
			if _, present := wire.Annotations[executablePathAnnotation]; present {
				t.Fatal("index carries a binary path annotation")
			}
			for i, d := range wire.Manifests {
				var manifest ociManifest
				if err := decodeExecutableBlob(context.Background(), index.storage.closure, d.Descriptor, &manifest); err != nil {
					t.Fatal(err)
				}
				path := "/cli"
				if test.multiple {
					path = ""
				}
				if d.Annotations[executablePathAnnotation] != path || manifest.Annotations[executablePathAnnotation] != path || wire.Annotations[executablePathAnnotation] != "" {
					t.Fatal("wrong binary path rule")
				}
				for _, got := range []map[string]string{d.Annotations, manifest.Annotations} {
					if _, present := got[executablePathAnnotation]; present != (path != "") {
						t.Fatal("binary path key presence differs from the single-executable rule")
					}
				}
				wantAnnotations := maps.Clone(annotations)
				if path != "" {
					wantAnnotations[executablePathAnnotation] = path
				}
				if !maps.Equal(manifest.Annotations, wantAnnotations) {
					t.Fatal("child identity differs from index")
				}
				semantic, _ := description.Children[i].Record.Digest()
				if d.Annotations["dev.nvkr.semantic.digest"] != semantic {
					t.Fatal("missing semantic binding")
				}
			}
		})
	}
	request := executableRequest(t)
	_, included := builtExecutableIndex(t, request)
	request.Identity.SourcePolicy = ExecutableSourceOmitted
	_, omitted := builtExecutableIndex(t, request)
	if included.Digest == omitted.Digest {
		t.Fatal("source omission must change OCI bytes")
	}
	if !reflect.DeepEqual(included.Children[0].Record, omitted.Children[0].Record) {
		t.Fatal("source omission changed file record")
	}
}

func TestExecutableIndexRejectsBeforeIO(t *testing.T) {
	baseline := func(t *testing.T) ExecutableIndexRequest {
		t.Helper()
		r := executableRequest(t)
		// A mode failure must not mask duplicate names or executable ordering.
		r.Children[1].Files[1].Mode = 0o755
		return r
	}
	// Rename the unselected file and preserve sort order so "cli" stays selected.
	renameCompanion := func(name string) func(*ExecutableIndexRequest) {
		return func(r *ExecutableIndexRequest) {
			files := r.Children[1].Files
			files[1].Name = name
			if name < files[0].Name {
				files[0], files[1] = files[1], files[0]
			}
		}
	}
	const (
		unsafeName = "exceeds bounds or has an unsafe name"
		selection  = "selected executables must be sorted, unique executable files"
	)
	tests := []testutil.GuardCase[ExecutableIndexRequest]{
		{Name: "darwin", Change: func(r *ExecutableIndexRequest) {
			r.RequiredPlatforms[0], r.Children[0].Platform = "darwin/arm64", "darwin/arm64"
		}, Code: e.CodeInvalidCatalog, Detail: `target platform "darwin/arm64" must be linux/amd64 or linux/arm64`},
		{Name: "both children absent", Change: func(r *ExecutableIndexRequest) { r.Children = nil },
			Code: e.CodeInvalidCatalog, Detail: "exact platform membership"},
		{Name: "wrong platform", Change: func(r *ExecutableIndexRequest) { r.Children[1].Platform = "linux/amd64" },
			Code: e.CodeInvalidCatalog, Detail: "child requires its exact platform"},
		{Name: "source policy", Change: func(r *ExecutableIndexRequest) { r.Identity.SourcePolicy = "unknown" },
			Code: e.CodeInvalidCatalog, Detail: "explicit source-annotation policy"},
		{Name: "negative epoch", Change: func(r *ExecutableIndexRequest) { r.Epoch = -1 },
			Code: e.CodeInvalidCatalog, Detail: "requires a bounded epoch"},
		{Name: "source credentials", Change: func(r *ExecutableIndexRequest) {
			r.Identity.Sources[0].Repository = "https://synthetic:placeholder@example.com/repo"
		}, Code: e.CodeInvalidCatalog, Detail: "source must have an HTTPS repository"},
		{Name: "missing source", Change: func(r *ExecutableIndexRequest) { r.Identity.Sources = nil },
			Code: e.CodeInvalidCatalog, Detail: "requires a purpose, pinned sources"},
		{Name: "invalid title encoding", Change: func(r *ExecutableIndexRequest) { r.Identity.Purpose = "\xff" },
			Code: e.CodeInvalidCatalog, Detail: "executable index requires a purpose"},
		{Name: "invalid filename encoding", Change: renameCompanion("cli.\xff"), Code: e.CodeVerifyFailed, Detail: unsafeName},
		{Name: "invalid install path encoding", Change: func(r *ExecutableIndexRequest) { r.Children[1].Files[1].InstallPath = "/usr/local/bin/\xff" },
			Code: e.CodeVerifyFailed, Detail: unsafeName},
		{Name: "epoch beyond year 9999", Change: func(r *ExecutableIndexRequest) { r.Epoch = 253402300800 },
			Code: e.CodeInvalidCatalog, Detail: "requires a bounded epoch"},
		{Name: "unsorted executables", Change: func(r *ExecutableIndexRequest) { r.Children[1].Executables = []string{"cli.sigstore.json", "cli"} },
			Code: e.CodeVerifyFailed, Detail: selection},
		{Name: "duplicate executable", Change: func(r *ExecutableIndexRequest) { r.Children[1].Executables = []string{"cli", "cli"} },
			Code: e.CodeVerifyFailed, Detail: selection},
		{Name: "whiteout file", Change: renameCompanion(".wh.cli.sigstore.json"), Code: e.CodeVerifyFailed, Detail: unsafeName},
		{Name: "duplicate file", Change: renameCompanion("cli"), Code: e.CodeVerifyFailed,
			Detail: "invalid executable file record", CauseDetail: "binary bundle entries must be sorted, unique"},
		{Name: "parent file", Change: renameCompanion(".."), Code: e.CodeVerifyFailed, Detail: unsafeName},
		{Name: "missing executable", Change: func(r *ExecutableIndexRequest) { r.Children[1].Executables = []string{"absent"} },
			Code: e.CodeVerifyFailed, Detail: selection},
		{Name: "non executable mode", Change: func(r *ExecutableIndexRequest) { r.Children[1].Files[0].Mode = 0o644 },
			Code: e.CodeVerifyFailed, Detail: selection},
	}
	build := func(r ExecutableIndexRequest) error {
		index, err := BuildExecutableIndex(t.Context(), r)
		if index != nil {
			_ = index.Close()
			if err != nil {
				t.Fatal("invalid request issued a capability")
			}
		} else if err == nil {
			t.Fatal("successful build returned no capability")
		}
		return err
	}
	if err := testutil.CheckGuards(func() ExecutableIndexRequest { return baseline(t) }, build, tests); err != nil {
		t.Fatal(err)
	}

	// Repeat each case with the first child's first file missing. Admission
	// must reject the request before opening that file.
	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			request := baseline(t)
			request.Children[0].Files[0].Path = filepath.Join(t.TempDir(), "missing")
			test.Change(&request)
			index, err := BuildExecutableIndex(t.Context(), request)
			if index != nil {
				_ = index.Close()
				t.Fatal("invalid request issued a capability")
			}
			requireExecutableCode(t, err, test.Code)
			if strings.Contains(err.Error(), "capturing") {
				t.Fatal("opened source before complete admission")
			}
		})
	}
}

func TestExecutableIndexOpeningRequiresExactClosure(t *testing.T) {
	for _, kind := range []string{"index digest", "record", "extra blob", "missing blob", "unknown config field"} {
		t.Run(kind, func(t *testing.T) {
			index, expected := builtExecutableIndex(t, executableRequest(t))
			if kind == "unknown config field" {
				// An empty command field is still outside the minimal config contract.
				closure := index.storage.closure
				raw, err := closure.index.ReadAllContext(context.Background(), 8<<20)
				if err != nil {
					t.Fatal(err)
				}
				var wire runnableIndex
				if err := canonical.UnmarshalExact(raw, &wire); err != nil {
					t.Fatal(err)
				}
				var manifest ociManifest
				if err := decodeExecutableBlob(context.Background(), closure, wire.Manifests[0].Descriptor, &manifest); err != nil {
					t.Fatal(err)
				}
				cf, _, err := closure.open(context.Background(), manifest.Config, 8<<20)
				if err != nil {
					t.Fatal(err)
				}
				configRaw, err := cf.ReadAllContext(context.Background(), 8<<20)
				if err != nil {
					t.Fatal(err)
				}
				var config map[string]any
				if err := canonical.UnmarshalExact(configRaw, &config); err != nil {
					t.Fatal(err)
				}
				config["config"] = map[string]any{"Cmd": []string{}}
				file, err := holdExecutableJSON(context.Background(), config)
				if err != nil {
					t.Fatal(err)
				}
				old := manifest.Config.Digest
				manifest.Config, err = addExecutableBlob(closure, file, MediaImageConfig)
				if err != nil {
					t.Fatal(err)
				}
				_ = closure.blobs[old].Close()
				delete(closure.blobs, old)
				file, err = holdExecutableJSON(context.Background(), manifest)
				if err != nil {
					t.Fatal(err)
				}
				md, err := addExecutableBlob(closure, file, MediaOCIManifest)
				if err != nil {
					t.Fatal(err)
				}
				old = wire.Manifests[0].Digest
				wire.Manifests[0].Digest, wire.Manifests[0].Size = md.Digest, md.Size
				expected.Children[0].ManifestDigest, expected.Children[0].Size = md.Digest, md.Size
				_ = closure.blobs[old].Close()
				delete(closure.blobs, old)
				file, err = holdExecutableJSON(context.Background(), wire)
				if err != nil {
					t.Fatal(err)
				}
				_ = closure.index.Close()
				closure.index = file
				expected.Digest, expected.Size = file.Digest(), file.Size()
			}
			out := filepath.Join(t.TempDir(), "layout")
			if err := index.WriteLayout(context.Background(), out); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "index digest":
				expected.Digest = "sha256:" + strings.Repeat("0", 64)
			case "record":
				expected.Children[0].Record.Entries[0].InstallPath = "/another/cli"
			case "extra blob":
				raw := []byte("unreachable")
				if err := os.WriteFile(filepath.Join(out, "blobs", "sha256", strings.TrimPrefix(digestBytes(raw), "sha256:")), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			case "missing blob":
				path := filepath.Join(out, "blobs", "sha256", strings.TrimPrefix(expected.Children[0].ManifestDigest, "sha256:"))
				if err := os.Rename(path, filepath.Join(t.TempDir(), "removed")); err != nil {
					t.Fatal(err)
				}
			}
			opened, err := OpenExecutableIndex(context.Background(), out, expected)
			if opened != nil {
				_ = opened.Close()
				t.Fatal("malformed layout issued a capability")
			}
			requireExecutableCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func TestExecutableIndexOwnershipAndCancellation(t *testing.T) {
	index, description := builtExecutableIndex(t, executableRequest(t))
	description.Children[0].Record.Entries[0].Name = "changed"
	description.Identity.Sources[0].Repository = "https://example.com/changed"
	fresh, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Children[0].Record.Entries[0].Name != "cli" || fresh.Identity.Sources[0].Repository != "https://example.com/project" {
		t.Fatal("description leaked mutable state")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := filepath.Join(t.TempDir(), "canceled")
	requireExecutableCode(t, index.WriteLayout(ctx, out), e.CodeTimeout)
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("cancellation left output")
	}
	copyOfIndex := *index
	var wg sync.WaitGroup
	results := make(chan error, 3)
	for i := 0; i < 3; i++ {
		out := filepath.Join(t.TempDir(), "concurrent")
		wg.Go(func() { results <- index.WriteLayout(context.Background(), out) })
	}
	wg.Go(func() { _ = copyOfIndex.Close() })
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			requireExecutableCode(t, err, e.CodeVerifyFailed)
		}
	}
	_, err = index.Description()
	requireExecutableCode(t, err, e.CodeVerifyFailed)
	var forged ExecutableIndex
	_, err = forged.Description()
	requireExecutableCode(t, err, e.CodeVerifyFailed)
	_, err = BuildExecutableIndex(ctx, executableRequest(t))
	requireExecutableCode(t, err, e.CodeTimeout)
}

func holdExecutableTestBytes(ctx context.Context, raw []byte) (*heldfile.File, error) {
	return heldfile.FromBytesContext(ctx, raw, heldfile.Options{Label: "executable-test", MaxBytes: 8 << 20})
}

func TestExecutableIndexRejectsChangedImageSemantics(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*runnableIndex, *ociManifest, *executableImageConfig) []byte
	}{
		{"missing child", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.Manifests = i.Manifests[:1]
			return nil
		}},
		{"extra child", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.Manifests = append(i.Manifests, i.Manifests[0])
			return nil
		}},
		{"descriptor artifact type", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.Manifests[0].ArtifactType = MediaBinaryBundle
			return nil
		}},
		{"manifest subject", func(_ *runnableIndex, m *ociManifest, _ *executableImageConfig) []byte {
			m.Subject = &m.Config
			return nil
		}},
		{"extra layer", func(_ *runnableIndex, m *ociManifest, _ *executableImageConfig) []byte {
			m.Layers = append(m.Layers, m.Layers[0])
			return nil
		}},
		{"wrong layer title", func(_ *runnableIndex, m *ociManifest, _ *executableImageConfig) []byte {
			m.Layers[0].Annotations[ociIdentityPrefix+"title"] = "other.tar.gz"
			return nil
		}},
		{"index artifact type", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.ArtifactType = MediaBinaryBundle
			return nil
		}},
		{"manifest artifact type", func(_ *runnableIndex, m *ociManifest, _ *executableImageConfig) []byte {
			m.ArtifactType = MediaBinaryBundle
			return nil
		}},
		{"custom config", func(_ *runnableIndex, m *ociManifest, _ *executableImageConfig) []byte {
			m.Config.MediaType = MediaBinaryBundleConfig
			return nil
		}},
		{"custom layer", func(_ *runnableIndex, m *ociManifest, _ *executableImageConfig) []byte {
			m.Layers[0].MediaType = MediaBinaryBundleLayer
			return nil
		}},
		{"config platform", func(_ *runnableIndex, _ *ociManifest, c *executableImageConfig) []byte {
			c.Architecture = "arm64"
			return nil
		}},
		{"descriptor platform", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.Manifests[0].Platform.Architecture = "arm64"
			return nil
		}},
		{"variant", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.Manifests[0].Platform.Variant = "v8"
			return nil
		}},
		{"diff id", func(_ *runnableIndex, _ *ociManifest, c *executableImageConfig) []byte {
			c.RootFS.DiffIDs[0] = "sha256:" + strings.Repeat("0", 64)
			return nil
		}},
		{"wrong semantic digest", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.Manifests[0].Annotations["dev.nvkr.semantic.digest"] = "sha256:" + strings.Repeat("0", 64)
			return nil
		}},
		{"index media type", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			i.MediaType = MediaOCIManifest
			return nil
		}},
		{"index schema version", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			i.SchemaVersion = 1
			return nil
		}},
		{"child descriptor media type", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			i.Manifests[0].MediaType = MediaDockerManifest
			return nil
		}},
		{"manifest media type", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			m.MediaType = MediaDockerManifest
			return nil
		}},
		{"manifest schema version", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			m.SchemaVersion = 1
			return nil
		}},
		{"config artifact type", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			m.Config.ArtifactType = MediaBinaryBundle
			return nil
		}},
		{"layer artifact type", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			m.Layers[0].ArtifactType = MediaBinaryBundle
			return nil
		}},
		{"config os", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte { c.OS = "windows"; return nil }},
		{"rootfs type", func(i *runnableIndex, m *ociManifest, c *executableImageConfig) []byte {
			c.RootFS.Type = "other"
			return nil
		}},
		{"wrong binary path", func(_ *runnableIndex, m *ociManifest, _ *executableImageConfig) []byte {
			m.Annotations[executablePathAnnotation] = "/usr/local/bin/cli"
			return nil
		}},
		{"source identity", func(i *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
			i.Annotations[ociIdentityPrefix+"revision"] = strings.Repeat("b", 40)
			return nil
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			index, expected := builtExecutableIndex(t, executableRequest(t))
			// Remove the omitted child's blobs too: refusal must come from required
			// membership, not merely from the unreachable-blob inventory check.
			if test.name == "missing child" {
				closure := index.storage.closure
				child := expected.Children[1]
				var manifest ociManifest
				if err := decodeExecutableBlob(context.Background(), closure, Descriptor{Digest: child.ManifestDigest, Size: child.Size}, &manifest); err != nil {
					t.Fatal(err)
				}
				for _, digest := range []string{child.ManifestDigest, manifest.Config.Digest, manifest.Layers[0].Digest} {
					_ = closure.blobs[digest].Close()
					delete(closure.blobs, digest)
				}
			}
			expected = corruptExecutableChild(t, index, expected, test.change)
			requireExecutableCode(t, verifyExecutableIndex(context.Background(), index.storage.closure, expected), e.CodeVerifyFailed)
		})
	}
}

func TestExecutableIndexRejectsPublicationAndBootRecords(t *testing.T) {
	_, expected := builtExecutableIndex(t, executableRequest(t))
	for _, test := range []struct {
		name   string
		change func(*BinaryBundle)
	}{
		{"boot record", func(record *BinaryBundle) {
			record.SchemaVersion = BinaryBootSchemaVersion
			record.Boot = &BinaryBootBinding{Member: "cli", Profile: "test-profile-v1"}
		}},
		{"release and inventory record", func(record *BinaryBundle) {
			record.ReleaseSetDigest = "sha256:" + strings.Repeat("a", 64)
			record.InventoryDigest = "sha256:" + strings.Repeat("b", 64)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			child := expected.clone().Children[0]
			test.change(&child.Record)
			if err := child.Record.Validate(); err != nil {
				t.Fatalf("fixture must remain a valid Binary Bundle: %v", err)
			}
			requireExecutableCode(t, validateExecutableRecord(child.Record, child.Executables, child.Platform, expected.Identity.Purpose), e.CodeVerifyFailed)
		})
	}
}

func TestExecutableIndexRejectsChangedFileMembership(t *testing.T) {
	for _, kind := range []string{"missing", "extra", "duplicate", "symlink", "directory", "parent", "mode", "content", "legacy prefix", "trailing tar", "truncated header", "truncated body", "uid", "gid", "user name", "group name", "xattr", "fractional mtime", "GNU atime", "GNU ctime"} {
		t.Run(kind, func(t *testing.T) {
			request := executableRequest(t)
			index, expected := builtExecutableIndex(t, request)
			expected = corruptExecutableChild(t, index, expected, func(_ *runnableIndex, _ *ociManifest, _ *executableImageConfig) []byte {
				var raw bytes.Buffer
				tw := tar.NewWriter(&raw)
				for j, entry := range expected.Children[0].Record.Entries {
					if kind == "missing" && j == 0 {
						continue
					}
					payload, err := os.ReadFile(request.Children[0].Files[j].Path)
					if err != nil {
						t.Fatal(err)
					}
					h := &tar.Header{Name: entry.Name, Mode: int64(entry.Mode), Typeflag: tar.TypeReg, Size: int64(len(payload))}
					if j == 0 {
						switch kind {
						case "symlink":
							h.Typeflag = tar.TypeSymlink
							h.Linkname = "outside"
							h.Size = 0
							payload = nil
						case "directory":
							h.Typeflag = tar.TypeDir
							h.Size = 0
							payload = nil
						case "parent":
							h.Name = "../cli"
						case "legacy prefix":
							h.Name = "files/cli"
						case "mode":
							h.Mode = 0o644
						case "uid":
							h.Uid = 1000
						case "gid":
							h.Gid = 1000
						case "user name":
							h.Uname = "root"
						case "group name":
							h.Gname = "root"
						case "GNU atime":
							h.Format, h.AccessTime = tar.FormatGNU, time.Unix(123, 0)
						case "GNU ctime":
							h.Format, h.ChangeTime = tar.FormatGNU, time.Unix(123, 0)
						case "fractional mtime":
							h.Format, h.ModTime = tar.FormatPAX, time.Unix(123, 1)
						case "xattr":
							h.Format, h.PAXRecords = tar.FormatPAX, map[string]string{"SCHILY.xattr.security.capability": "x"}
						case "content":
							payload[0] ^= 1
						}
					}
					if err := tw.WriteHeader(h); err != nil {
						t.Fatal(err)
					}
					if _, err := tw.Write(payload); err != nil {
						t.Fatal(err)
					}
					if j == 0 && kind == "duplicate" {
						if err := tw.WriteHeader(h); err != nil {
							t.Fatal(err)
						}
						if _, err := tw.Write(payload); err != nil {
							t.Fatal(err)
						}
					}
				}
				if kind == "extra" {
					if err := tw.WriteHeader(&tar.Header{Name: "extra", Mode: 0o644, Typeflag: tar.TypeReg}); err != nil {
						t.Fatal(err)
					}
				}
				if err := tw.Close(); err != nil {
					t.Fatal(err)
				}
				if kind == "trailing tar" {
					raw.WriteString("hidden")
				}
				if kind == "truncated header" {
					// Entry 1's header starts after entry 0's 1024-byte padded record.
					return raw.Bytes()[:1200]
				}
				if kind == "truncated body" {
					return raw.Bytes()[:512+int(expected.Children[0].Record.Entries[0].Size)/2]
				}
				return raw.Bytes()
			})
			err := verifyExecutableIndex(context.Background(), index.storage.closure, expected)
			requireExecutableCode(t, err, e.CodeVerifyFailed)
			if kind == "truncated header" && !strings.Contains(err.Error(), "reading binary-bundle tar layer: unexpected EOF") {
				t.Fatalf("header truncation was refused for another reason: %v", err)
			}
		})
	}
}

// Rebind all transport digests after a mutation so semantic rejection cannot
// succeed merely because a stale parent digest catches the changed bytes.
func corruptExecutableChild(t *testing.T, index *ExecutableIndex, expected ExecutableIndexDescription,
	change func(*runnableIndex, *ociManifest, *executableImageConfig) []byte) ExecutableIndexDescription {
	t.Helper()
	ctx := context.Background()
	closure := index.storage.closure
	raw, err := closure.index.ReadAllContext(ctx, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	var wire runnableIndex
	if err := canonical.UnmarshalExact(raw, &wire); err != nil {
		t.Fatal(err)
	}
	d := wire.Manifests[0]
	var manifest ociManifest
	if err := decodeExecutableBlob(ctx, closure, d.Descriptor, &manifest); err != nil {
		t.Fatal(err)
	}
	var config executableImageConfig
	if err := decodeExecutableBlob(ctx, closure, manifest.Config, &config); err != nil {
		t.Fatal(err)
	}
	oldConfig, oldLayer := manifest.Config.Digest, manifest.Layers[0].Digest
	layerRaw := change(&wire, &manifest, &config)
	if layerRaw != nil {
		var compressed bytes.Buffer
		gz := gzip.NewWriter(&compressed)
		if _, err := gz.Write(layerRaw); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		file, err := holdExecutableTestBytes(ctx, compressed.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		layer, err := addExecutableBlob(closure, file, MediaImageLayerGzip)
		if err != nil {
			t.Fatal(err)
		}
		layer.Annotations = maps.Clone(manifest.Layers[0].Annotations)
		manifest.Layers[0] = layer
		config.RootFS.DiffIDs = []string{digestBytes(layerRaw)}
		_ = closure.blobs[oldLayer].Close()
		delete(closure.blobs, oldLayer)
	}
	cf, err := holdExecutableJSON(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	configDescriptor, err := addExecutableBlob(closure, cf, manifest.Config.MediaType)
	if err != nil {
		t.Fatal(err)
	}
	configDescriptor.ArtifactType = manifest.Config.ArtifactType
	manifest.Config = configDescriptor
	if oldConfig != configDescriptor.Digest {
		_ = closure.blobs[oldConfig].Close()
		delete(closure.blobs, oldConfig)
	}
	mf, err := holdExecutableJSON(ctx, manifest)
	if err != nil {
		t.Fatal(err)
	}
	md, err := addExecutableBlob(closure, mf, MediaOCIManifest)
	if err != nil {
		t.Fatal(err)
	}
	if d.Digest != md.Digest {
		_ = closure.blobs[d.Digest].Close()
		delete(closure.blobs, d.Digest)
	}
	wire.Manifests[0].Digest, wire.Manifests[0].Size = md.Digest, md.Size
	expected.Children[0].ManifestDigest, expected.Children[0].Size = md.Digest, md.Size
	newIndex, err := holdExecutableJSON(ctx, wire)
	if err != nil {
		t.Fatal(err)
	}
	_ = closure.index.Close()
	closure.index = newIndex
	expected.Digest, expected.Size = newIndex.Digest(), newIndex.Size()
	return expected
}

func TestExecutableIndexEncodingBounds(t *testing.T) {
	for _, test := range []struct {
		name     string
		epoch    int64
		filename string
	}{
		{"long path", 123, strings.Repeat("a", 200)},
		{"maximum epoch", 253402300799, "cli"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := executableRequest(t)
			request.Epoch = test.epoch
			for i := range request.Children {
				request.Children[i].Files = request.Children[i].Files[:1]
				request.Children[i].Files[0].Name = test.filename
				request.Children[i].Executables = []string{test.filename}
			}
			index, description := builtExecutableIndex(t, request)
			if err := verifyExecutableIndex(t.Context(), index.storage.closure, description); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExecutableIndexLargeSizeHeader(t *testing.T) {
	for _, test := range []struct {
		name string
		size int64
		pax  bool
	}{
		{"last octal size", 8589934591, false},
		{"first PAX size", 8589934592, true},
		{"maximum member size", maxDeliveryFileBytes, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var raw bytes.Buffer
			writer := tar.NewWriter(&raw)
			header := &tar.Header{Name: "cli", Mode: 0o755, Size: test.size,
				ModTime: time.Unix(123, 0).UTC(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
			if err := writer.WriteHeader(header); err != nil {
				t.Fatal(err)
			}
			// Read only the encoded header. No multi-GiB body is allocated or written.
			got, err := tar.NewReader(&raw).Next()
			if err != nil {
				t.Fatal(err)
			}
			_, hasSize := got.PAXRecords["size"]
			if got.Size != test.size || hasSize != test.pax {
				t.Fatalf("wrong encoded size: %+v", got)
			}
			if !plainImageHeader(got) {
				t.Fatal("verifier rejected the encoder's size header")
			}
		})
	}
}

func TestExecutableIndexRejectsNoncanonicalPAXNumbers(t *testing.T) {
	for _, test := range []struct {
		name   string
		header tar.Header
	}{
		{"octal size ceiling", tar.Header{Size: 8589934591, PAXRecords: map[string]string{"size": "8589934591"}}},
		{"octal mtime ceiling", tar.Header{ModTime: time.Unix(8589934591, 0), PAXRecords: map[string]string{"mtime": "8589934591"}}},
		{"noncanonical size", tar.Header{Size: 8589934592, PAXRecords: map[string]string{"size": "08589934592"}}},
		{"mismatched size", tar.Header{Size: 8589934592, PAXRecords: map[string]string{"size": "8589934593"}}},
		{"fractional large mtime", tar.Header{ModTime: time.Unix(8589934592, 1), PAXRecords: map[string]string{"mtime": "8589934592.000000001"}}},
		{"mtime beyond year 9999", tar.Header{ModTime: time.Unix(253402300800, 0), PAXRecords: map[string]string{"mtime": "253402300800"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if plainImageHeader(&test.header) {
				t.Fatal("accepted an extended numeric field the encoder cannot emit")
			}
		})
	}
}

// Marking unpinned producers never replaces the pinned source of the selected executable.
func TestExecutableIndexUnpinnedProducersRequireAPinnedSource(t *testing.T) {
	request := executableRequest(t)
	request.Identity.Sources, request.Identity.UnpinnedProducers = nil, true
	index, err := BuildExecutableIndex(t.Context(), request)
	if index != nil {
		_ = index.Close()
	}
	requireExecutableCode(t, err, e.CodeInvalidCatalog)
}
