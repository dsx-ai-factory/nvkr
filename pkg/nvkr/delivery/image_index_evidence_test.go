// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestImageIndexEvidenceInputSubject(t *testing.T) {
	root, _, _ := registryImageIndexFixture(t)
	for _, acquired := range []bool{false, true} {
		for _, platform := range imageIndexPlatforms {
			for _, input := range []string{"exact", "omitted", "redundant", "substituted"} {
				t.Run(platform+"/"+input+map[bool]string{true: "/acquired", false: "/built"}[acquired], func(t *testing.T) {
					inspection, err := Inspect(t.Context(), root)
					if err != nil {
						t.Fatal(err)
					}
					publication := inspection.Root
					subject, buildSubject := "", ""
					for _, object := range publication.Objects {
						if object.Output == nil {
							continue
						}
						for i := range object.Output.ImageIndex.Children {
							child := &object.Output.ImageIndex.Children[i]
							if child.Platform != platform {
								continue
							}
							if acquired {
								child.BuildSubject = child.ManifestDigest
							}
							subject, buildSubject = child.ManifestDigest, child.BuildSubject
						}
					}
					for _, object := range publication.Objects {
						binding := object.Evidence
						if binding == nil || binding.Platform != platform {
							continue
						}
						switch input {
						case "exact":
							binding.InspectionInputDigest = buildSubject
							if acquired {
								binding.InspectionInputDigest = ""
							}
						case "omitted":
							binding.InspectionInputDigest = ""
						case "redundant":
							binding.InspectionInputDigest = subject
						case "substituted":
							binding.InspectionInputDigest = digestBytes([]byte("substituted"))
						}
					}
					// Check complete logical evidence membership without reading
					// unselected payloads. Full document checking is covered by
					// the factory's retained-publication regression.
					err = verifySelectedReleaseEvidenceSources(t.Context(), root, publication, nil, metadataSelection{})
					var want e.Code
					if input != "exact" && !(acquired && input == "omitted") {
						want = e.CodeVerifyFailed
					}
					if want != "" {
						assertRegistryCode(t, err, want)
					} else if err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}
