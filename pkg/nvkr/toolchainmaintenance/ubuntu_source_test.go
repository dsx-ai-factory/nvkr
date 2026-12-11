// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package toolchainmaintenance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func TestUbuntuSourcePublicationAdmission(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, kind := range []string{"packer", "inspector"} {
			for _, tc := range []struct {
				source string
				allow  bool
			}{{"<missing>", false}, {"", false}, {"snapshot", true}, {"archive", false}, {"other", false}} {
				t.Run(arch+"/"+kind+"/"+tc.source, func(t *testing.T) {
					root := t.TempDir()
					r := archiveFixture(t, root)
					dir := filepath.Join(root, arch)
					labels := map[string]string{}
					if tc.source != "<missing>" {
						labels["dev.nvkr.toolchain.ubuntu-source"] = tc.source
					}
					im, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{OS: "linux", Architecture: arch, Config: v1.Config{Labels: labels}})
					if err != nil {
						t.Fatal(err)
					}
					ref, err := name.NewTag("example.invalid/" + kind + ":fixture")
					if err != nil {
						t.Fatal(err)
					}
					path := filepath.Join(dir, kind+".tar")
					if err := tarball.WriteToFile(path, ref, im); err != nil {
						t.Fatal(err)
					}
					raw, err := os.ReadFile(filepath.Join(dir, "measurement.json"))
					if err != nil {
						t.Fatal(err)
					}
					var m measurement
					if err := json.Unmarshal(raw, &m); err != nil {
						t.Fatal(err)
					}
					raw, err = os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					m.Archives[kind] = digest(string(raw))
					id, err := im.ConfigName()
					if err != nil {
						t.Fatal(err)
					}
					if kind == "packer" {
						m.PackerImageID = id.String()
					} else {
						m.InspectorImageID = id.String()
					}
					writeJSON(t, filepath.Join(dir, "measurement.json"), m)
					_, err = Describe(t.Context(), dir, arch, r.SourceCommit)
					if tc.allow {
						if err != nil {
							t.Fatal(err)
						}
					} else {
						assertCode(t, err, e.CodeGateUnmet)
						// Exercise the same all-subject admission used by Publish,
						// starting with the changed subject before approval comparison.
						for i, image := range r.Images {
							if image.Arch == arch && image.Kind == kind {
								r.Images[0], r.Images[i] = r.Images[i], r.Images[0]
								break
							}
						}
						images, err := openApprovedImages(t.Context(), root, r)
						closeImages(images)
						assertCode(t, err, e.CodeGateUnmet)
						if len(images) != 0 {
							t.Fatal("rejected source returned admitted images")
						}
					}
				})
			}
		}
	}
}
