// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"reflect"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestSourceRevisionReadFilesReadsExactAuthenticatedTree(t *testing.T) {
	repo, pin, _ := pinTreeFixture(t, map[string][]byte{"a/one.yaml": []byte("one\n"), "two.yaml": []byte("two\n")})
	revision := &SourceRevision{repository: repo, pin: pin, issued: true}
	files, err := revision.ReadFiles(t.Context(), []string{"a/one.yaml", "two.yaml"})
	if err != nil || !reflect.DeepEqual(files, map[string][]byte{"a/one.yaml": []byte("one\n"), "two.yaml": []byte("two\n")}) {
		t.Fatalf("ReadFiles = %q, %v", files, err)
	}
	for _, tc := range []struct {
		name     string
		revision *SourceRevision
		files    []string
		code     e.Code
	}{
		{"missing file", revision, []string{"a/one.yaml", "absent.yaml"}, e.CodeInvalidCatalog},
		{"escaping path", revision, []string{"../two.yaml"}, e.CodeInvalidCatalog},
		{"no files", revision, nil, e.CodeEngineCapability},
		{"unissued", &SourceRevision{repository: repo, pin: pin}, []string{"two.yaml"}, e.CodeEngineCapability},
		{"wrong tree", &SourceRevision{repository: repo, pin: Pin{Commit: pin.Commit, TreeHash: strings.Repeat("a", 40), SourceDateEpoch: pin.SourceDateEpoch}, issued: true}, []string{"two.yaml"}, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if files, err := tc.revision.ReadFiles(t.Context(), tc.files); catalogErrorCode(err) != tc.code || files != nil {
				t.Fatalf("ReadFiles = %q, %v; want %s", files, err, tc.code)
			}
		})
	}
}

func TestAcquireSourceImageResolvesSelectedIndexInReviewedRepository(t *testing.T) {
	amd := imagePinFixture(t, "amd64", types.OCIManifestSchema1)
	arm := imagePinFixture(t, "arm64", types.OCIManifestSchema1)
	amdDigest, _ := amd.Digest()
	armDigest, _ := arm.Digest()
	amdAdd := mutate.IndexAddendum{Add: amd, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}}}
	armAdd := mutate.IndexAddendum{Add: arm, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}}}
	index := pinIndexFixture(types.OCIImageIndex, amdAdd, armAdd)
	indexDigest, _ := index.Digest()
	amdOnly := pinIndexFixture(types.OCIImageIndex, amdAdd)
	amdOnlyDigest, _ := amdOnly.Digest()
	old := "sha256:" + strings.Repeat("b", 64)
	reviewed := Component{OutputType: "oci-image", Platforms: []string{"linux/amd64", "linux/arm64"}, Tag: "v0.23.0",
		Prebuilt: &Prebuilt{Image: "docker.io/library/alpine@" + old, ImageParentDigest: old,
			Digests: map[string]string{"amd64": "sha256:" + strings.Repeat("c", 64), "arm64": "sha256:" + strings.Repeat("d", 64)}, Evidence: &ExternalEvidence{None: true}}}
	snapshot := reviewed
	snapshotPrebuilt := *reviewed.Prebuilt
	read := func(source pinImageSource) pinImageReader {
		return func(_ context.Context, ref name.Reference) (pinImageSource, error) {
			if ref.Context().Name() != "index.docker.io/library/alpine" {
				t.Fatalf("read outside reviewed repository: %s", ref)
			}
			return source, nil
		}
	}
	// NVKE overlays use the short tag-and-digest form; only the digest is taken.
	got, err := acquireSourceImageWith(t.Context(), "init", reviewed, "alpine:3.24.4@"+indexDigest.String(), read(pinImageSource{index: index}))
	if err != nil {
		t.Fatal(err)
	}
	want := snapshot
	want.Prebuilt = &Prebuilt{Image: "docker.io/library/alpine@" + indexDigest.String(), ImageParentDigest: indexDigest.String(),
		Digests: map[string]string{"amd64": amdDigest.String(), "arm64": armDigest.String()}, Evidence: &ExternalEvidence{None: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("acquired %+v %+v, want %+v %+v", got, got.Prebuilt, want, want.Prebuilt)
	}
	if !reflect.DeepEqual(*reviewed.Prebuilt, snapshotPrebuilt) {
		t.Fatal("source image selection mutated the reviewed acquisition")
	}
	fromSource := reviewed
	fromSource.FromSource = true
	chart := reviewed
	chart.OutputType = "helm-chart"
	for _, tc := range []struct {
		name      string
		acquired  Component
		reference string
		source    pinImageSource
		code      e.Code
		reason    string
	}{
		{"other repository", reviewed, "docker.io/library/busybox@" + indexDigest.String(), pinImageSource{index: index}, e.CodeUnverifiedRef, ""},
		{"other registry", reviewed, "ghcr.io/library/alpine@" + indexDigest.String(), pinImageSource{index: index}, e.CodeUnverifiedRef, ""},
		{"tag only", reviewed, "alpine:3.24.4", pinImageSource{index: index}, e.CodeUnverifiedRef, ""},
		{"substituted index", reviewed, "alpine@sha256:" + strings.Repeat("a", 64), pinImageSource{index: index}, e.CodeFetchFailed, ""},
		{"missing platform", reviewed, "alpine@" + amdOnlyDigest.String(), pinImageSource{index: amdOnly}, e.CodeFetchFailed, "no linux/arm64 native manifest"},
		{"from source", fromSource, "alpine@" + indexDigest.String(), pinImageSource{index: index}, e.CodeInvalidCatalog, ""},
		{"not an image", chart, "alpine@" + indexDigest.String(), pinImageSource{index: index}, e.CodeInvalidCatalog, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := acquireSourceImageWith(t.Context(), "init", tc.acquired, tc.reference, read(tc.source))
			if catalogErrorCode(err) != tc.code || got.Prebuilt != nil || err != nil && !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("acquireSourceImageWith = %+v, %v; want %s", got, err, tc.code)
			}
		})
	}
}
