// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDockerImageIndexConsumers(t *testing.T) {
	root, result, index := registryImageIndexWithInputs(t, "", nativeImageIndexInputs(t, []bool{true, true}))
	publication, err := OpenPublication(t.Context(), root, result.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer publication.Close()
	for _, child := range index.Children {
		for _, route := range []string{"path export", "held export", "held files"} {
			t.Run(child.Platform+"/"+route, func(t *testing.T) {
				out := filepath.Join(t.TempDir(), "result")
				if route == "held files" {
					if err := publication.ExtractImageFiles(t.Context(), "nvke-controller", child.Platform, []string{"usr"}, out); err != nil {
						t.Fatal(err)
					}
					raw, err := os.ReadFile(filepath.Join(out, "usr/local/bin/worker"))
					if err != nil || string(raw) != "shared fixture worker" {
						t.Fatalf("extracted bytes changed: %q, %v", raw, err)
					}
					return
				}
				ref := "registry.example.test/worker@" + child.ManifestDigest
				var exported PublishedImageExport
				var err error
				if route == "path export" {
					exported, err = ExportPublishedImage(t.Context(), root, "nvke-controller", ref, child.Platform, out)
				} else {
					exported, err = publication.ExportImage(t.Context(), "nvke-controller", ref, child.Platform, out)
				}
				if err != nil {
					t.Fatal(err)
				}
				if exported.ManifestDigest != child.ManifestDigest || exported.Platform != child.Platform {
					t.Fatalf("export identity changed: %+v", exported)
				}
				archive, err := os.Open(out)
				if err != nil {
					t.Fatal(err)
				}
				defer archive.Close()
				extracted := t.TempDir()
				if err := extractImageArchive(t.Context(), archive, extracted); err != nil {
					t.Fatal(err)
				}
				image, err := InspectContainerImage(t.Context(), extracted, child.Platform)
				if err != nil || image.ManifestDigest != child.ManifestDigest {
					t.Fatalf("exported native bytes changed: %+v, %v", image, err)
				}
			})
		}
	}
}
