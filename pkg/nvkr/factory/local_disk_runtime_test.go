// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestLocalDiskRuntimeObservations(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			_, plan := internalRuntimePlanFixture(t, platform)
			tool := plan.InternalTools[0]
			binding := pipeline.ProducedImageBinding{BuildDigest: tool.BuildDigest, Component: tool.Component, Platform: platform,
				ArchiveDigest: "sha256:" + strings.Repeat("a", 64), ManifestDigest: "sha256:" + strings.Repeat("b", 64),
				ConfigDigest: "sha256:" + strings.Repeat("c", 64), LocalImageDigest: "sha256:" + strings.Repeat("c", 64)}
			for _, test := range []struct {
				name string
				code e.Code
			}{
				{"original completion", ""},
				{"missing completion", e.CodeReleaseIncomplete},
				{"foreign runtime", e.CodeVerifyFailed},
				{"closed owner", e.CodeGateUnmet},
				{"serialized description", e.CodeReleaseIncomplete},
			} {
				t.Run(test.name, func(t *testing.T) {
					owner := githubDiskBuildOwner(t, plan)
					observed := binding
					owner.diskCompletions[0].Result.RuntimeImage = &observed
					switch test.name {
					case "missing completion":
						owner.diskCompletions = nil
					case "foreign runtime":
						observed.BuildDigest = "sha256:" + strings.Repeat("f", 64)
					case "closed owner":
						if err := owner.Close(); err != nil {
							t.Fatal(err)
						}
					case "serialized description":
						owner.DiskRuntimeImages = map[string]pipeline.ProducedImageBinding{plan.LifecycleOutputs[0].Name: binding}
						raw, err := canonical.Marshal(owner)
						if err != nil {
							t.Fatal(err)
						}
						var restored LocalRunResult
						if err := canonical.UnmarshalExact(raw, &restored); err != nil {
							t.Fatal(err)
						}
						owner = &restored
					}
					bindings, err := owner.diskRuntimeObservations(t.Context(), plan)
					if test.code != "" {
						assertFactoryErrorCode(t, err, test.code)
						if len(bindings) != 0 {
							t.Fatal("rejected owner returned runtime observations")
						}
						return
					}
					name := plan.LifecycleOutputs[0].Name
					if err != nil || len(bindings) != 1 || bindings[name] != binding {
						t.Fatalf("runtime readback = %+v, error=%v", bindings, err)
					}
					bindings[name] = pipeline.ProducedImageBinding{}
					fresh, err := owner.diskRuntimeObservations(t.Context(), plan)
					if err != nil || fresh[name] != binding {
						t.Fatalf("caller mutated retained runtime observation: %+v, %v", fresh, err)
					}
				})
			}
		})
	}
}
