// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// This is a transport-only diagnostic fixture. Its descriptive build fields do
// not stand for native nvke-controller production, signed SBOMs or authenticated release use.
func registryImageIndexFixture(t *testing.T) (string, Result, ImageIndexDescription) {
	t.Helper()
	return registryImageIndexWithRepresentation(t, "")
}

func registryImageIndexWithRepresentation(t *testing.T, representation OCIRepresentation) (string, Result, ImageIndexDescription) {
	t.Helper()
	return registryImageIndexWithInputs(t, representation, imageIndexInputs(t))
}

func registryImageIndexWithInputs(t *testing.T, representation OCIRepresentation, inputs []ImageIndexInput) (string, Result, ImageIndexDescription) {
	t.Helper()
	index := assembledImageIndex(t, inputs)
	description, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	path := writeIndexFixture(t, index)
	binding := &ImageIndexBinding{RequiredPlatforms: append([]string(nil), imageIndexPlatforms...)}
	var builds []ir.ImageIndexBuildChild
	for _, child := range description.Children {
		build := digestBytes([]byte("build " + child.Platform))
		binding.Children = append(binding.Children, ImageIndexChildBinding{Platform: child.Platform,
			ManifestDigest: child.ManifestDigest, Size: child.Size, BuildDigest: build,
			Component: "controller", BuildSubject: digestBytes([]byte("export " + child.Platform))})
		builds = append(builds, ir.ImageIndexBuildChild{Platform: child.Platform, BuildDigest: build, Component: "controller"})
	}
	build, err := ir.ImageIndexBuildDigest(imageIndexPlatforms, builds)
	if err != nil {
		t.Fatal(err)
	}
	objects := []ObjectInput{{
		Name: "nvke-controller", Kind: "container-image", ArtifactType: MediaOCIIndex, Path: path, Layout: true,
		SemanticDigest: description.Digest, BlobDigest: description.Digest,
		Output: &OutputBinding{Repository: "nvke-controller", Format: "oci", BuildDigest: build, Components: []string{"controller"}, ImageIndex: binding},
	}}
	for _, child := range binding.Children {
		bom, err := sbom.NewSubject(child.BuildDigest, child.Component, child.ManifestDigest)
		if err != nil {
			t.Fatal(err)
		}
		bom, err = sbom.ForSubject(bom, child.ManifestDigest, "build-output", child.BuildSubject)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := bom.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		semantic, err := bom.Digest()
		if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, ObjectInput{
			Name: "sbom-" + strings.TrimPrefix(semantic, "sha256:"), Kind: "sbom",
			ArtifactType: "application/vnd.cyclonedx+json", LayerMediaType: "application/vnd.cyclonedx+json",
			SemanticDigest: semantic, Bytes: raw,
			Evidence: &EvidenceBinding{Outputs: []string{"nvke-controller"}, Platform: child.Platform, Component: child.Component,
				Stage: "build-output", SubjectKind: "oci-manifest", SubjectDigest: child.ManifestDigest,
				InspectionInputDigest: child.BuildSubject},
		})
	}
	content, err := ContentDigest([]Output{{Name: "nvke-controller", Kind: "oci", Digest: description.Digest,
		BuildDigest: build, Components: []string{"controller"}, ImageIndex: binding}})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "publication")
	result, err := BuildPublicationRoot(t.Context(), out, PublicationRequest{
		OCIRepresentation: representation,
		Release:           &ReleaseMetadata{DefinitionDigest: build, EnvironmentDigest: build, PlanDigest: build, ContentSubject: content}, Objects: objects,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out, result, description
}

func TestRegistryImageIndexRoundTripPreservesEveryChild(t *testing.T) {
	for _, representation := range []OCIRepresentation{"", OCINVKRCompatibleV1} {
		t.Run(string(representation), func(t *testing.T) {
			registryImageIndexRoundTrip(t, representation)
		})
	}
}

func registryImageIndexRoundTrip(t *testing.T, representation OCIRepresentation) {
	t.Helper()
	publication, result, expected := registryImageIndexWithRepresentation(t, representation)
	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	var mu sync.Mutex
	var writes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/manifests/") {
			mu.Lock()
			writes = append(writes, r.URL.Path)
			mu.Unlock()
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	options := RegistryOptions{PlainHTTP: true, Anonymous: true}
	repository := strings.TrimPrefix(server.URL, "http://") + "/product/release"
	ref, err := Push(t.Context(), publication, repository, options)
	if err != nil || ref != repository+"@"+result.RootDigest {
		t.Fatalf("push=%s/%v", ref, err)
	}
	childRef, err := name.NewDigest(strings.TrimPrefix(server.URL, "http://")+"/product/nvke-controller@"+expected.Digest, name.StrictValidation, name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	standard, err := remote.Index(childRef, registryOptions(t.Context(), options)...)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := standard.IndexManifest()
	if err != nil || len(manifest.Manifests) != len(expected.Children) {
		t.Fatalf("standard index=%+v/%v", manifest, err)
	}
	captured, err := fetchRegistryImageIndex(t.Context(), childRef, expected.Size, imageIndexPlatforms, registryOptions(t.Context(), options))
	if err != nil {
		t.Fatal(err)
	}
	defer captured.Close()
	got, err := captured.Description()
	if err != nil || !reflect.DeepEqual(got, expected) {
		t.Fatalf("captured=%+v/%v, want %+v", got, err, expected)
	}
	out := filepath.Join(t.TempDir(), "pulled")
	inspection, err := Pull(t.Context(), ref, out, options)
	if err != nil || inspection.RootDigest != result.RootDigest {
		t.Fatalf("pull=%+v/%v", inspection, err)
	}
	for _, object := range inspection.Root.Objects {
		if object.Name != "nvke-controller" {
			continue
		}
		held, err := openPublishedImageIndex(t.Context(), out, object)
		if err != nil {
			t.Fatal(err)
		}
		got, err := held.Description()
		_ = held.Close()
		if err != nil || !reflect.DeepEqual(got, expected) {
			t.Fatalf("pulled index=%+v/%v", got, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(publication, "blobs", "sha256"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		original := mustReadImageFile(t, filepath.Join(publication, "blobs", "sha256", entry.Name()))
		pulled := mustReadImageFile(t, filepath.Join(out, "blobs", "sha256", entry.Name()))
		if !bytes.Equal(original, pulled) {
			t.Fatalf("roundtrip changed %s", entry.Name())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) == 0 || !strings.HasSuffix(writes[len(writes)-1], "/manifests/"+result.RootDigest) {
		t.Fatalf("root was not last: %v", writes)
	}
	// The registry fixture lacks OCI's Referrers API. The pinned client keeps
	// SBOM attachments in its subject-digest fallback index; this is distinct
	// from giving the runnable image an operator-selected discovery alias.
	fallback := "/v2/product/nvke-controller/manifests/" + strings.Replace(expected.Digest, ":", "-", 1)
	for _, path := range writes {
		if !strings.Contains(path, "/manifests/sha256:") && path != fallback {
			t.Fatalf("unexpected image/root discovery tag write %s", path)
		}
	}
	referrers, err := remote.Referrers(childRef, registryOptions(t.Context(), options)...)
	if err != nil {
		t.Fatal(err)
	}
	attachments, err := referrers.IndexManifest()
	if err != nil {
		t.Fatal(err)
	}
	expectedEvidence := map[string]bool{}
	for _, object := range inspection.Root.Objects {
		if object.Evidence != nil {
			expectedEvidence[object.DescriptorDigest] = true
		}
	}
	if len(attachments.Manifests) != len(expectedEvidence) {
		t.Fatalf("referrer fallback has unexpected membership: %+v", attachments)
	}
	for _, descriptor := range attachments.Manifests {
		wantType := "application/vnd.cyclonedx+json"
		if representation == OCINVKRCompatibleV1 {
			wantType = MediaArtifactConfig
			if descriptor.Annotations[artifactTypeAnnotation] != "application/vnd.cyclonedx+json" {
				t.Fatalf("compatible referrer lost its logical type: %+v", descriptor)
			}
		}
		if !expectedEvidence[descriptor.Digest.String()] || descriptor.ArtifactType != wantType {
			t.Fatalf("referrer fallback does not exclusively contain exact SBOM attachments: %+v", descriptor)
		}
	}
}

func TestRegistryImageIndexRejectsUnreadableChildBeforeRoot(t *testing.T) {
	for _, mode := range []string{"missing-manifest", "missing-layer", "corrupt-layer"} {
		t.Run(mode, func(t *testing.T) {
			publication, result, description := registryImageIndexFixture(t)
			child := description.Children[0]
			manifest, err := flatManifest(t.Context(), publication, PublishedObject{DescriptorDigest: child.ManifestDigest, Size: child.Size})
			if err != nil {
				t.Fatal(err)
			}
			target := "/v2/product/nvke-controller/manifests/" + child.ManifestDigest
			wantCode := e.CodeUnavailable
			if mode != "missing-manifest" {
				target = "/v2/product/nvke-controller/blobs/" + manifest.Layers[0].Digest
			}
			if mode == "corrupt-layer" {
				wantCode = e.CodeVerifyFailed
			}
			handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
			var rootWrites atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v2/product/release/manifests/") {
					rootWrites.Add(1)
				}
				if r.Method == http.MethodGet && r.URL.Path == target {
					if mode == "corrupt-layer" {
						_, _ = io.WriteString(w, "substituted layer")
					} else {
						http.NotFound(w, r)
					}
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			options := RegistryOptions{PlainHTTP: true, Anonymous: true}
			repository := strings.TrimPrefix(server.URL, "http://") + "/product/release"
			ref, err := Push(t.Context(), publication, repository+":candidate", options)
			assertRegistryCode(t, err, wantCode)
			if ref != "" || rootWrites.Load() != 0 {
				t.Fatalf("failed closure exposed root %s (%d writes)", ref, rootWrites.Load())
			}
			_, err = ResolveDigest(t.Context(), repository+"@"+result.RootDigest, options)
			assertRegistryCode(t, err, e.CodeUnavailable)
		})
	}
}

func TestRegistryImageIndexPullFailureDoesNotExposePartialLayout(t *testing.T) {
	publication, _, description := registryImageIndexFixture(t)
	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	var broken atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() && r.Method == http.MethodGet && r.URL.Path == "/v2/product/nvke-controller/manifests/"+description.Children[1].ManifestDigest {
			http.NotFound(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	options := RegistryOptions{PlainHTTP: true, Anonymous: true}
	ref, err := Push(t.Context(), publication, strings.TrimPrefix(server.URL, "http://")+"/product/release", options)
	if err != nil {
		t.Fatal(err)
	}
	broken.Store(true)
	out := filepath.Join(t.TempDir(), "must-not-exist")
	_, err = Pull(t.Context(), ref, out, options)
	assertRegistryCode(t, err, e.CodeUnavailable)
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed pull exposed a partial layout: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(out))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed pull leaked staging: %v/%v", entries, err)
	}
}

func TestRegistryImageIndexHeldCaptureUsesExistingImageOwner(t *testing.T) {
	index := assembledImageIndex(t, imageIndexInputs(t))
	want, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	standard, cleanup, err := registryIndexLayout(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	ref, err := name.NewDigest(strings.TrimPrefix(server.URL, "http://")+"/image@"+want.Digest, name.StrictValidation, name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	options := registryOptions(t.Context(), RegistryOptions{PlainHTTP: true, Anonymous: true})
	if err := remote.WriteIndex(ref, standard, options...); err != nil {
		t.Fatal(err)
	}
	got, err := fetchRegistryImageIndex(t.Context(), ref, want.Size, imageIndexPlatforms, options)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	description, err := got.Description()
	if err != nil || !reflect.DeepEqual(description, want) {
		t.Fatalf("captured=%+v/%v, want %+v", description, err, want)
	}
	_, err = fetchRegistryImageIndex(t.Context(), ref, want.Size, []string{"linux/amd64"}, options)
	assertRegistryCode(t, err, e.CodeVerifyFailed)
	_, err = fetchRegistryImageIndex(t.Context(), ref, want.Size+1, imageIndexPlatforms, options)
	assertRegistryCode(t, err, e.CodeVerifyFailed)
}

func TestPushRegistryImageIndexReleasesLocalClosureBeforeReadback(t *testing.T) {
	publication, _, expected := registryImageIndexFixture(t)
	inspection, err := Inspect(t.Context(), publication)
	if err != nil {
		t.Fatal(err)
	}
	var imageObject PublishedObject
	for _, object := range inspection.Root.Objects {
		if object.Name == "nvke-controller" {
			imageObject = object
			break
		}
	}
	if imageObject.Name == "" {
		t.Fatal("fixture missing nvke-controller image index object")
	}

	indexPath := "/v2/product/nvke-controller/manifests/" + expected.Digest
	options := registryOptions(t.Context(), RegistryOptions{PlainHTTP: true, Anonymous: true})

	captureHold := func(t *testing.T) *atomic.Pointer[ImageIndex] {
		t.Helper()
		var localHeld atomic.Pointer[ImageIndex]
		prev := openLocalRegistryImageIndex
		openLocalRegistryImageIndex = func(ctx context.Context, root string, object PublishedObject) (*ImageIndex, error) {
			held, err := prev(ctx, root, object)
			if err == nil {
				localHeld.Store(held)
			}
			return held, err
		}
		t.Cleanup(func() { openLocalRegistryImageIndex = prev })
		return &localHeld
	}

	assertReleased := func(t *testing.T, tmpDir string, localHeld *ImageIndex) {
		t.Helper()
		entries, err := os.ReadDir(tmpDir)
		if err != nil || len(entries) != 0 {
			t.Errorf("temporary layout workspace not cleaned: entries=%v err=%v", entries, err)
		}
		if localHeld == nil {
			t.Error("expected local held image index to be recorded")
		} else if _, err := localHeld.Description(); err == nil {
			t.Error("local held image index was not closed")
		}
	}

	t.Run("releases local hold and layout before readback begins", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("TMPDIR", tmpDir)
		localHeld := captureHold(t)

		handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
		var indexPut, readbackSeen atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == indexPath {
				indexPut.Store(true)
			}
			if r.Method == http.MethodGet && r.URL.Path == indexPath && indexPut.Load() && readbackSeen.CompareAndSwap(false, true) {
				assertReleased(t, tmpDir, localHeld.Load())
			}
			handler.ServeHTTP(w, r)
		}))
		defer server.Close()

		ref, err := name.NewDigest(strings.TrimPrefix(server.URL, "http://")+"/product/nvke-controller@"+expected.Digest, name.StrictValidation, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}
		if err := pushRegistryImageIndex(t.Context(), publication, imageObject, ref, options); err != nil {
			t.Fatalf("pushRegistryImageIndex failed: %v", err)
		}
		if !readbackSeen.Load() {
			t.Fatal("readback GET was not observed after index PUT")
		}
	})

	t.Run("releases local hold and layout when write fails without running readback", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("TMPDIR", tmpDir)
		localHeld := captureHold(t)

		handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
		var indexPut atomic.Bool
		var readbackGets atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == indexPath {
				indexPut.Store(true)
				http.Error(w, "injected write error", http.StatusInternalServerError)
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == indexPath && indexPut.Load() {
				readbackGets.Add(1)
			}
			handler.ServeHTTP(w, r)
		}))
		defer server.Close()

		ref, err := name.NewDigest(strings.TrimPrefix(server.URL, "http://")+"/product/nvke-controller@"+expected.Digest, name.StrictValidation, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}
		err = pushRegistryImageIndex(t.Context(), publication, imageObject, ref, options)
		assertRegistryCode(t, err, e.CodeUnavailable)
		if !indexPut.Load() {
			t.Fatal("index PUT was not attempted")
		}
		if readbackGets.Load() != 0 {
			t.Fatalf("readback ran %d times after write failure", readbackGets.Load())
		}
		assertReleased(t, tmpDir, localHeld.Load())
	})
}
