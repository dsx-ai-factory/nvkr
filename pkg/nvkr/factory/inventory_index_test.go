// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestInventoryProducerProjectsExactNativeIndex(t *testing.T) {
	plan, node, artifacts := indexObservationFixture(t)
	if err := executePackage(t.Context(), plan, node, artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	required := plan.LifecycleOutputs[0]
	if required.ImageIndex == nil || len(required.ImageIndex.Children) != 2 || required.ImageIndex.Children[0].Platform != "linux/amd64" || required.ImageIndex.Children[1].Platform != "linux/arm64" {
		t.Fatal("fixture lacks exactly both native children")
	}
	binding := &derivedoutput.ProducerBinding{Schema: derivedoutput.InventoryV1, RepositoryPrefix: plan.Environment.Publication.RepositoryPrefix, Inputs: []derivedoutput.ProducerInput{{Name: "controller", Output: required.Name, Kind: required.Kind, BuildDigest: required.BuildDigest}}}
	raw, _, err := projectInventoryProducer(t.Context(), plan, binding, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := ObserveLifecyclePayload(t.Context(), plan, required, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), observed.Digest) || strings.Contains(string(raw), `"platform"`) || !strings.Contains(string(raw), `"name": "controller"`) {
		t.Fatalf("projection must identify the complete index without a single-platform claim: %s", raw)
	}
	for _, child := range required.ImageIndex.Children {
		t.Run(child.Platform, func(t *testing.T) {
			missing := make(map[string]Artifact, len(artifacts))
			for id, a := range artifacts {
				if id != child.ResultArtifactID {
					missing[id] = a
				}
			}
			_, _, err := projectInventoryProducer(t.Context(), plan, binding, missing)
			assertFactoryErrorCode(t, err, e.CodeReleaseIncomplete)
		})
	}
}
