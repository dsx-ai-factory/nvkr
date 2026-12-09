// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestImageIndexPreservesNativeMediaTypes(t *testing.T) {
	for _, dockerPlatforms := range [][]bool{{false, false}, {true, true}, {true, false}, {false, true}} {
		t.Run(fmtNativeMedia(dockerPlatforms), func(t *testing.T) {
			inputs := nativeImageIndexInputs(t, dockerPlatforms)
			index := assembledImageIndex(t, inputs)
			description, err := index.Description()
			if err != nil {
				t.Fatal(err)
			}
			root := writeIndexFixture(t, index)
			reopened, err := OpenImageIndex(t.Context(), root, description.Digest, imageIndexPlatforms)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			reader, err := layout.Path(root).ImageIndex()
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := reader.IndexManifest()
			if err != nil {
				t.Fatal(err)
			}
			binding := &ImageIndexBinding{RequiredPlatforms: imageIndexPlatforms}
			var builds []ir.ImageIndexBuildChild
			for i, child := range description.Children {
				want := types.OCIManifestSchema1
				if dockerPlatforms[i] {
					want = types.DockerManifestSchema2
				}
				if manifest.Manifests[i].MediaType != want || child.ManifestDigest != inputs[i].ManifestDigest {
					t.Fatalf("native child changed: %+v", manifest.Manifests[i])
				}
				build := digestBytes([]byte(child.Platform))
				builds = append(builds, ir.ImageIndexBuildChild{Platform: child.Platform, BuildDigest: build, Component: "worker"})
				binding.Children = append(binding.Children, ImageIndexChildBinding{Platform: child.Platform, BuildDigest: build,
					Component: "worker", ManifestDigest: child.ManifestDigest, Size: child.Size, BuildSubject: child.ManifestDigest})
			}
			build, err := ir.ImageIndexBuildDigest(imageIndexPlatforms, builds)
			if err != nil {
				t.Fatal(err)
			}
			object := PublishedObject{Kind: "container-image", ArtifactType: MediaOCIIndex, DescriptorDigest: description.Digest,
				SemanticDigest: description.Digest, BlobDigest: description.Digest, Size: description.Size,
				Output: &OutputBinding{Format: "oci", BuildDigest: build, Components: []string{"worker"}, ImageIndex: binding}}
			publication := t.TempDir()
			if _, _, err := (layoutWriter{root: publication}).importHeldImageIndex(t.Context(), object, index); err != nil {
				t.Fatal(err)
			}
			published, err := openPublishedImageIndex(t.Context(), publication, object)
			if err != nil {
				t.Fatal(err)
			}
			defer published.Close()
			if _, _, err := imageIndexMetadata(t.Context(), publication, object); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(registry.New())
			defer server.Close()
			ref, err := name.NewDigest(server.Listener.Addr().String()+"/native@"+description.Digest, name.Insecure)
			if err != nil {
				t.Fatal(err)
			}
			opts := []remote.Option{remote.WithContext(t.Context())}
			if err := remote.WriteIndex(ref, reader, opts...); err != nil {
				t.Fatal(err)
			}
			fetched, err := fetchRegistryImageIndex(t.Context(), ref, description.Size, imageIndexPlatforms, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer fetched.Close()
			got, err := fetched.Description()
			if err != nil || !reflect.DeepEqual(got, description) {
				t.Fatalf("readback changed: %+v, %v", got, err)
			}
		})
	}
}

func nativeImageIndexInputs(t *testing.T, dockerPlatforms []bool) []ImageIndexInput {
	t.Helper()
	inputs := imageIndexInputs(t)
	for i, useDocker := range dockerPlatforms {
		if !useDocker {
			continue
		}
		source, err := layout.Path(inputs[i].LayoutPath).ImageIndex()
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := source.IndexManifest()
		if err != nil {
			t.Fatal(err)
		}
		image, err := source.Image(manifest.Manifests[0].Digest)
		if err != nil {
			t.Fatal(err)
		}
		image = mutate.ConfigMediaType(mutate.MediaType(image, types.DockerManifestSchema2), types.DockerConfigJSON)
		root := filepath.Join(t.TempDir(), "docker")
		writer, err := layout.Write(root, empty.Index)
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.AppendImage(image); err != nil {
			t.Fatal(err)
		}
		digest, err := image.Digest()
		if err != nil {
			t.Fatal(err)
		}
		imported := filepath.Join(t.TempDir(), "acquired")
		if _, err := ImportAcquiredContainerImage(t.Context(), root, digest.String(), inputs[i].Platform, imported); err != nil {
			t.Fatal(err)
		}
		inputs[i].LayoutPath, inputs[i].ManifestDigest = imported, digest.String()
	}
	return inputs
}

func fmtNativeMedia(docker []bool) string {
	result := ""
	for _, value := range docker {
		if value {
			result += "docker-"
		} else {
			result += "oci-"
		}
	}
	return result
}
