// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// Use a fixed test catalog, never a maintained product Definition or live pin.
func testInputPlan(t *testing.T) *Plan {
	t.Helper()
	base := cliTestPlan(t, "amd64", "component:sample", 1)
	def := base.Definition.Clone()
	index := def.Outputs[0]
	index.Name, index.Platform = "tools", ""
	index.Platforms = []string{"linux/amd64", "linux/arm64"}
	def.Outputs = append(def.Outputs, index)
	// An image index of the same source lists its native children.
	snapshot := base.Builds[0].CatalogSnapshot
	image := snapshot.Components["sample"]
	image.OutputType = "oci-image"
	snapshot.Components["sample-image"] = image
	images := def.Outputs[0]
	images.Name, images.Platform, images.Format = "images", "", authored.OutputOCI
	images.Platforms, images.Components = []string{"linux/amd64", "linux/arm64"}, []string{"sample-image"}
	def.Outputs = append([]authored.DefinitionOutput{images}, def.Outputs...)
	stack, err := catalog.ApplyStack(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), def, base.Environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestTestInputsContract(t *testing.T) {
	plan := testInputPlan(t)
	before, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	record, err := TestInputs(plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(record.Outputs) != 3 || len(record.Outputs[0].Children) != 2 || len(record.Outputs[1].Producers) != 1 {
		t.Fatalf("unexpected projected outputs: %+v", record.Outputs)
	}
	checkGolden := func(name string) {
		t.Helper()
		got, err := canonical.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		golden, err := os.ReadFile("../validation/testdata/test-inputs/" + name + ".json")
		if err != nil || !bytes.Equal(got, golden) {
			t.Errorf("%s test input contract changed (%v): %s", name, err, got)
			return
		}
		if _, err := testinput.Decode(golden); err != nil {
			t.Fatal(err)
		}
		if name == "complete" {
			var wire map[string]any
			if err := json.Unmarshal(golden, &wire); err != nil {
				t.Fatal(err)
			}
			checkGoldenFields(t, reflect.TypeFor[testinput.Record](), []any{wire})
		}
	}
	checkGolden("planned")
	// Fixed observations exercise every optional wire field. Lifecycle tests
	// separately check the join against an actual captured bundle.
	record.Source.Attempt = "fixture"
	record.Source.ContentSubject = "sha256:" + strings.Repeat("1", 64)
	record.Outputs[0].Digest = "sha256:" + strings.Repeat("5", 64)
	record.Outputs[0].Children[0].Digest = "sha256:" + strings.Repeat("6", 64)
	record.Outputs[0].Children[1].Digest = "sha256:" + strings.Repeat("7", 64)
	record.Outputs[1].Digest = "sha256:" + strings.Repeat("2", 64)
	record.Outputs[1].Producers[0].SubjectDigest = "sha256:" + strings.Repeat("3", 64)
	record.Outputs[2].Digest = "sha256:" + strings.Repeat("4", 64)
	// A toolchain the Environment refuses keeps the access rule's reason;
	// image_uses_test checks the projection records a real one.
	record.Outputs[2].Producers[0].ToolchainLocal = false
	record.Outputs[2].Producers[0].ToolchainRefusal = "execution image has no declared toolchainAccess root"
	checkGolden("complete")
	record.Outputs[1].Producers[0].VersionStamps["NKECTL_VERSION"] = "edited"
	after, err := canonical.Marshal(plan)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("projection changed Plan bytes: %v", err)
	}
}

func TestTestInputsRetainCommonFacts(t *testing.T) {
	native := func() testinput.Producer {
		return testinput.Producer{Component: "tool", Source: &testinput.Revision{Repository: "repo", Commit: "commit", Tree: "tree"},
			ToolchainImage: "image", ToolchainLocal: true, VersionStamps: map[string]string{"VERSION": "v1", "BUILD": "1"}}
	}
	for _, tc := range []struct {
		name string
		edit func(*testinput.Producer)
		want func(*testinput.Producer)
	}{
		{"different revision", func(p *testinput.Producer) { p.Source.Commit = "other" }, func(p *testinput.Producer) { p.Source = nil }},
		{"missing source", func(p *testinput.Producer) { p.Source = nil }, func(p *testinput.Producer) { p.Source = nil }},
		{"native image", func(p *testinput.Producer) { p.ToolchainImage = "other" }, func(p *testinput.Producer) { p.ToolchainImage, p.ToolchainLocal = "", false }},
		{"local access", func(p *testinput.Producer) { p.ToolchainLocal = false }, func(p *testinput.Producer) { p.ToolchainLocal = false }},
		// The first native build that refuses the image gives the reason.
		{"local refusal", func(p *testinput.Producer) { p.ToolchainLocal, p.ToolchainRefusal = false, "no root" },
			func(p *testinput.Producer) { p.ToolchainLocal, p.ToolchainRefusal = false, "no root" }},
		// Different images describe no toolchain, so no refusal either.
		{"refused other image", func(p *testinput.Producer) {
			p.ToolchainImage, p.ToolchainLocal, p.ToolchainRefusal = "other", false, "no root"
		},
			func(p *testinput.Producer) { p.ToolchainImage, p.ToolchainLocal = "", false }},
		{"different stamp", func(p *testinput.Producer) { p.VersionStamps["BUILD"] = "2" }, func(p *testinput.Producer) { delete(p.VersionStamps, "BUILD") }},
		{"no common stamps", func(p *testinput.Producer) { p.VersionStamps = map[string]string{"VERSION": "v2"} }, func(p *testinput.Producer) { p.VersionStamps = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, other, want := native(), native(), native()
			tc.edit(&other)
			tc.want(&want)
			retainCommonFacts(&got, other)
			retainCommonFacts(&got, native()) // A later match cannot restore a discarded fact.
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("common facts = %+v, want %+v", got, want)
			}
		})
	}
}

func TestTestInputsMemberModes(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want bool
	}{
		{"host-package", true}, {"tarball", false}, {"file", false}, {ArtifactReleaseCompanion, false},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			member := Artifact{Name: "tool", Component: "tool", Kind: tc.kind}
			if hasExecutableMember([]Artifact{member}, "tool") != tc.want ||
				hasExecutableMember([]Artifact{member}, "other") || hasExecutableMember([]Artifact{member, member}, "tool") {
				t.Fatalf("incorrect executable membership for %s", tc.kind)
			}
		})
	}
}

// Require an example of every field, even when omitempty would hide an
// addition from byte comparison. Exact decoding rejects deleted fields.
func checkGoldenFields(t *testing.T, typ reflect.Type, objects []any) {
	t.Helper()
	for i := range typ.NumField() {
		field := typ.Field(i)
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		var values []any
		for _, object := range objects {
			if value, ok := object.(map[string]any)[key]; ok {
				if rows, ok := value.([]any); ok {
					values = append(values, rows...)
				} else {
					values = append(values, value)
				}
			}
		}
		if len(values) == 0 {
			t.Errorf("golden record omits %s.%s", typ, field.Name)
			continue
		}
		child := field.Type
		if child.Kind() == reflect.Pointer || child.Kind() == reflect.Slice {
			child = child.Elem()
		}
		if child.Kind() == reflect.Struct {
			checkGoldenFields(t, child, values)
		}
	}
}

func TestTestInputsDescribeWithoutSuiteAdmission(t *testing.T) {
	for _, mode := range []string{"acquired", "missing-version", "image", "nix", "no-cli"} {
		t.Run(mode, func(t *testing.T) {
			plan := cliTestPlan(t, "amd64", mode, 2)
			record, err := TestInputs(plan)
			if err != nil || len(record.Outputs) != 2 {
				t.Fatalf("projection: %+v, %v", record, err)
			}
			for i, out := range record.Outputs {
				p := out.Producers[0]
				if out.Name != plan.Builds[i].Name || out.Platform != plan.Builds[i].Platform ||
					out.BuildDigest != plan.Builds[i].BuildDigest || out.Digest != "" || p.SubjectDigest != "" ||
					p.Component != plan.Builds[i].Components[0] || (p.Source == nil) != (mode == "acquired") ||
					p.ExecutableMember != (mode != "image") || (mode == "missing-version" && len(p.VersionStamps) != 0) {
					t.Fatalf("unexpected facts: %+v", out)
				}
			}
		})
	}
	_, err := TestInputs(nil)
	assertFactoryErrorCode(t, err, e.CodeUsage)
}
