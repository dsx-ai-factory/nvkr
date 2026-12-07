// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/tekton"
)

func TestPlanCarrierRoundTrip(t *testing.T) {
	plan := githubTestPlan(t)
	before := mustCanonical(t, plan)
	packed, err := marshalPlanCarrier(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"compact": packed, "legacy": before} {
		t.Run(name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "plan.json")
			writeGeneratedFixture(t, filename, raw)
			loaded, blob, identity, err := loadPlanDocumentIdentity(t.Context(), filename, true)
			if err != nil || identity != digest || blob != pipeline.FileDigest(before) ||
				!bytes.Equal(mustCanonical(t, loaded), before) {
				t.Fatal("carrier changed canonical bytes or identity", err)
			}
			again, err := marshalPlanCarrier(t.Context(), loaded)
			if err != nil || !bytes.Equal(again, packed) {
				t.Fatal("carrier encoding is not deterministic", err)
			}
		})
	}
	if !bytes.Equal(mustCanonical(t, plan), before) {
		t.Fatal("packing changed the caller's Plan")
	}
}

func TestPlanCarrierRejectsMalformed(t *testing.T) {
	plan := githubTestPlan(t)
	valid, err := marshalPlanCarrier(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(change func(*packedPlanCarrier, planFields, []planFields)) []byte {
		var carrier packedPlanCarrier
		if err := canonical.UnmarshalExact(valid, &carrier); err != nil {
			t.Fatal(err)
		}
		var builds []planFields
		var root planFields
		if err := json.Unmarshal(carrier.Plan, &root); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(root["builds"], &builds); err != nil {
			t.Fatal(err)
		}
		change(&carrier, root, builds)
		root["builds"] = mustCanonical(t, builds)
		carrier.Plan = mustCanonical(t, root)
		return mustCanonical(t, carrier)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		code e.Code
	}{
		{"unknown version", bytes.Replace(valid, []byte(packedPlanStorage), []byte("nvkr-plan-packed-v9"), 1), e.CodePipelineDrift},
		{"trailing newline", append(bytes.Clone(valid), '\n'), e.CodePipelineDrift},
		{"trailing document", append(bytes.Clone(valid), []byte("{}")...), e.CodePipelineDrift},
		{"duplicate field", bytes.Replace(valid, []byte(`"storage":`), []byte(`"storage":"nvkr-plan-packed-v1","storage":`), 1), e.CodePipelineDrift},
		{"missing catalog", mutate(func(c *packedPlanCarrier, _ planFields, _ []planFields) {
			clear(c.Catalogs)
		}), e.CodePipelineDrift},
		{"unused catalog", mutate(func(c *packedPlanCarrier, _ planFields, _ []planFields) {
			c.Catalogs["sha256:"+strings.Repeat("f", 64)] = mustCanonical(t, plan.Builds[0].CatalogSnapshot)
		}), e.CodePipelineDrift},
		{"embedded catalog", mutate(func(_ *packedPlanCarrier, _ planFields, b []planFields) {
			b[0]["catalogSnapshot"] = json.RawMessage("null")
		}), e.CodePipelineDrift},
		{"unknown Plan field", mutate(func(_ *packedPlanCarrier, root planFields, _ []planFields) {
			root["unknown"] = json.RawMessage("true")
		}), e.CodePipelineDrift},
		{"missing reference", mutate(func(_ *packedPlanCarrier, _ planFields, b []planFields) {
			delete(b[0], "catalogDigest")
		}), e.CodePipelineDrift},
		{"absent referenced catalog", mutate(func(_ *packedPlanCarrier, _ planFields, b []planFields) {
			b[0]["catalogDigest"] = mustCanonical(t, "sha256:"+strings.Repeat("f", 64))
		}), e.CodePipelineDrift},
		{"null catalog", mutate(func(c *packedPlanCarrier, _ planFields, _ []planFields) {
			for digest := range c.Catalogs {
				c.Catalogs[digest] = json.RawMessage("null")
			}
		}), e.CodePipelineDrift},
		{"invalid reference", mutate(func(_ *packedPlanCarrier, _ planFields, b []planFields) {
			b[0]["catalogDigest"] = mustCanonical(t, "../catalog")
		}), e.CodePipelineDrift},
		{"substituted catalog identity", mutate(func(c *packedPlanCarrier, _ planFields, b []planFields) {
			digest := "sha256:" + strings.Repeat("f", 64)
			c.Catalogs = planFields{digest: mustCanonical(t, plan.Builds[0].CatalogSnapshot)}
			for _, build := range b {
				build["catalogDigest"] = mustCanonical(t, digest)
			}
		}), e.CodeUnverifiedRef},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := decodePackedPlan(t.Context(), tc.raw)
			assertFactoryErrorCode(t, err, tc.code)
		})
	}
}

func TestPlanCarrierExpansionBound(t *testing.T) {
	// Repeating records is sufficient for a size test; semantic admission is
	// checked independently by the complete Plan decoder.
	plan := githubTestPlan(t)
	for len(plan.Builds) < 8 {
		plan.Builds = append(plan.Builds, plan.Builds[0])
	}
	before := mustCanonical(t, plan)
	packed, err := marshalPlanCarrier(t.Context(), plan)
	if err != nil || len(packed) >= len(before) {
		t.Fatal("fixture did not intern repeated catalogs", err)
	}
	for _, limit := range []int64{int64(len(before)) - 1, int64(len(before))} {
		t.Run(strconv.FormatInt(limit, 10), func(t *testing.T) {
			expanded, err := expandPlanCarrier(t.Context(), packed, limit)
			if limit < int64(len(before)) {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				if !strings.Contains(err.Error(), "expanded Plan exceeds") {
					t.Fatal("transport bound hid the expanded-size check", err)
				}
			} else if err != nil || !bytes.Equal(expanded, before) {
				t.Fatal("exact expanded limit was not admitted", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err = decodePackedPlan(ctx, packed)
	assertFactoryErrorCode(t, err, e.CodeTimeout)
	_, err = marshalPlanCarrier(ctx, plan)
	assertFactoryErrorCode(t, err, e.CodeTimeout)
}

func TestPlanCarrierWriterRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		edit          func(*testing.T, *Plan)
	}{
		{"expanded bound", "expanded Plan exceeds", func(t *testing.T, plan *Plan) {
			// Exercise the packer's bound independently of semantic Plan validation.
			// Each repeated snapshot counts even though interning would remove it.
			build := plan.Builds[0]
			count := int(MaxPlanBytes)/len(mustCanonical(t, build)) + 1
			plan.Builds = make([]BuildPlan, count)
			for i := range plan.Builds {
				plan.Builds[i] = build
			}
			if int64(len(mustCanonical(t, plan))) <= MaxPlanBytes {
				t.Fatal("fixture does not exceed expanded bound")
			}
		}},
		{"conflicting snapshots", "catalog identity names different snapshots", func(t *testing.T, plan *Plan) {
			first := plan.Builds[0]
			second := first
			// A shallow copy suffices: only the independent metadata value changes.
			snapshot := *first.CatalogSnapshot
			snapshot.Metadata.Name += "-different"
			second.CatalogSnapshot = &snapshot
			plan.Builds = []BuildPlan{first, second}
		}},
		{"no builds", "Plan carrier has no builds", func(_ *testing.T, plan *Plan) {
			plan.Builds = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := githubTestPlan(t)
			tc.edit(t, plan)
			_, err := marshalPlanCarrier(t.Context(), plan)
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if !strings.Contains(err.Error(), tc.message) {
				t.Fatal("another guard masked the writer refusal", err)
			}
		})
	}
}

func TestPlanCarrierMaintained(t *testing.T) {
	for _, bundle := range []string{"nvkr-dev", "nvkr-run-nvke", "nvkr-run-nvke-nightly", "nvkr-run-wli-imds-agent"} {
		t.Run(bundle, func(t *testing.T) {
			root := filepath.Join("..", "..", "..", ".github", bundle, "plan.json")
			plan, err := LoadPlanContext(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			before := mustCanonical(t, plan)
			packed, err := marshalPlanCarrier(t.Context(), plan)
			if err != nil || len(packed) >= len(before) {
				t.Fatal("maintained carrier did not shrink", err)
			}
			loaded, expanded, err := decodePackedPlan(t.Context(), packed)
			if err != nil || !bytes.Equal(expanded, before) || !bytes.Equal(mustCanonical(t, loaded), before) {
				t.Fatal("maintained carrier changed canonical Plan", err)
			}
			// Equality includes every named Build Digest and both architectures.
			platforms := map[string]bool{}
			for _, build := range loaded.Builds {
				platforms[build.Platform] = true
			}
			if bundle != "nvkr-run-wli-imds-agent" && (!platforms["linux/amd64"] || !platforms["linux/arm64"]) {
				t.Fatal("maintained carrier lost an architecture")
			}
			t.Logf("canonical=%d carrier=%d saved=%d", len(before), len(packed), len(before)-len(packed))
			filename := filepath.Join(t.TempDir(), "plan.json")
			if err := os.WriteFile(filename, packed, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadPlanContext(t.Context(), filename); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTektonPlanCarrierPreservesIdentity(t *testing.T) {
	plan := tektonTestPlan(t)
	before := mustCanonical(t, plan)
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := renderTekton(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	var resources struct {
		Items []struct {
			Kind     string
			Metadata struct {
				Name        string
				Annotations map[string]string
			}
			BinaryData map[string]string
		}
	}
	if err := json.Unmarshal(bundle.Files[tektonResourcePath], &resources); err != nil {
		t.Fatal(err)
	}
	legacyPrefix := "nvkr-" + strings.TrimPrefix(digest, "sha256:")[:20]
	var transported []byte
	for _, item := range resources.Items {
		if item.Kind != "ConfigMap" {
			continue
		}
		if item.Metadata.Annotations[tekton.PlanAnnotation] != digest {
			t.Fatal("carrier resource changed its logical Plan identity")
		}
		if item.Metadata.Name == legacyPrefix+"-execution" || strings.HasPrefix(item.Metadata.Name, legacyPrefix+"-plan-") {
			t.Fatal("compact carrier reuses an immutable legacy resource name")
		}
		for _, value := range item.BinaryData {
			part, err := base64.StdEncoding.DecodeString(value)
			if err != nil {
				t.Fatal(err)
			}
			transported = append(transported, part...)
		}
	}
	if !bytes.Equal(transported, bundle.Files[tektonPlanPath]) {
		t.Fatal("ConfigMaps do not carry the complete compact Plan")
	}
	loaded, expanded, err := decodePackedPlan(t.Context(), transported)
	if err != nil || !bytes.Equal(expanded, before) {
		t.Fatal("Tekton carrier changed canonical bytes", err)
	}
	after, err := loaded.Digest()
	if err != nil || after != digest || bundle.PlanDigest != digest {
		t.Fatal("Tekton carrier changed Plan identity", err)
	}
}

func TestTektonPlanCarrierPreservesValidationCode(t *testing.T) {
	plan := tektonTestPlan(t)
	plan.CatalogDigest = "sha256:" + strings.Repeat("f", 64)
	packed, err := marshalPlanCarrier(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"compact": packed, "legacy": mustCanonical(t, plan)} {
		t.Run(name, func(t *testing.T) {
			parts := t.TempDir()
			for offset, index := 0, 0; offset < len(raw); offset, index = offset+tektonChunkBytes, index+1 {
				writeGeneratedFixture(t, filepath.Join(parts, fmt.Sprintf("%03d", index)), raw[offset:min(offset+tektonChunkBytes, len(raw))])
			}
			_, err := openTektonRuntime(t.Context(), TektonTaskOptions{PlanParts: parts})
			assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
		})
	}
}
