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

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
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
	stack, err := catalog.ApplyStack(base.Builds[0].CatalogSnapshot)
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
	if len(record.Outputs) != 2 || len(record.Outputs[0].Producers) != 1 {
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
	record.Outputs[0].Digest = "sha256:" + strings.Repeat("2", 64)
	record.Outputs[0].Producers[0].SubjectDigest = "sha256:" + strings.Repeat("3", 64)
	record.Outputs[1].Digest = "sha256:" + strings.Repeat("4", 64)
	checkGolden("complete")
	record.Outputs[0].Producers[0].VersionStamps["NKECTL_VERSION"] = "edited"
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

func TestPlanProducersMatchNativeSBOMs(t *testing.T) {
	plan := testInputPlan(t)
	outputs, legacy, err := PlanProducers(plan)
	if err != nil {
		t.Fatal(err)
	}
	children := outputs[1].Children
	if len(children) != 2 || children[0].Platform != "linux/amd64" || children[1].Platform != "linux/arm64" {
		t.Fatalf("native children: %+v", children)
	}
	for i, child := range children {
		build := plan.Builds[i+1]
		docs, _, err := sbom.PerArtifact(&buildgraph.Resolved{Platform: build.Platform, Components: build.ResolvedComponents},
			build.BuildDigest, map[string]string{"sample": "sha256:" + strings.Repeat("1", 64)})
		if err != nil {
			t.Fatal(err)
		}
		props := map[string]string{}
		for _, prop := range docs["sample"].Metadata.Component.Properties {
			props[prop.Name] = prop.Value
		}
		p := child.Producers[0]
		if p.Component != "sample" || child.BuildDigest != build.BuildDigest || p.Source == nil ||
			p.Source.Repository != props["nvkr:repo"] || p.Source.Commit != props["nvkr:commit"] ||
			p.Source.Tree != props["nvkr:treeHash"] || p.SourceTag == "" || p.SourceTag != props["nvkr:tag"] ||
			p.VersionStamps["NKECTL_VERSION"] != "v1" {
			t.Fatalf("producer %+v differs from native SBOM %+v", p, props)
		}
		p.VersionStamps["NKECTL_VERSION"] = "edited"
		if legacy.Outputs[1].Producers[0].VersionStamps["NKECTL_VERSION"] != "v1" ||
			build.ResolvedComponents[0].VersionStamp["NKECTL_VERSION"] != "v1" {
			t.Fatal("native producer aliases the Plan or historical projection")
		}
	}
}

func TestPlanProducersToolAndMaterial(t *testing.T) {
	def, env, stack := pinnedToolFactoryInputs(t, nil)
	plan, err := Compile(t.Context(), def, env, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	outputs, legacy, err := PlanProducers(plan)
	if err != nil {
		t.Fatal(err)
	}
	d := provenance.Description{SchemaVersion: provenance.DescriptionSchemaVersion, Attempt: "fixture",
		PlanDigest: legacy.Source.PlanDigest, Outputs: outputs}
	if _, err := d.Marshal(); err != nil {
		t.Fatal(err)
	}
	consumer, tool := outputs[0].Producers[0], outputs[0].Producers[1]
	if consumer.Materials["recipe"] != tool.Component || tool.ToolDigest != pinnedToolFixturePin.ExecutableDigest ||
		tool.Source != nil || tool.SourceTag != "" || tool.AcquisitionDigest != "" {
		t.Fatalf("incorrect producer identities: %+v", outputs)
	}
	consumer.Materials["recipe"] = "absent"
	_, err = d.Marshal()
	assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
}

// Graph admission allows one build or pull node per component, so the
// projection reads that node alone and treats a second one as internal.
func TestNativeProducerSingleNode(t *testing.T) {
	tool := ir.Node{Component: "tool", Kind: ir.KindBuild, BuilderType: ir.BuilderPinnedTool,
		Digest: "sha256:" + strings.Repeat("a", 64), Materials: []ir.MaterialBinding{{Binding: "a", Component: "one"}}}
	hermetic := ir.Node{Component: "tool", Kind: ir.KindBuild, Toolchain: "runner@sha256:" + strings.Repeat("b", 64)}
	pull := ir.Node{Component: "tool", Kind: ir.KindPull, Digest: "sha256:" + strings.Repeat("c", 64)}
	other := ir.Node{Component: "other", Kind: ir.KindPull, Digest: "sha256:" + strings.Repeat("d", 64)}
	for _, tc := range []struct {
		name   string
		node   ir.Node
		want   provenance.Producer
		legacy bool
	}{
		{"pinned tool", tool, provenance.Producer{Component: "tool", ToolDigest: tool.Digest, Materials: map[string]string{"a": "one"}}, true},
		{"hermetic", hermetic, provenance.Producer{Component: "tool", ToolchainImage: hermetic.Toolchain}, true},
		{"pull", pull, provenance.Producer{Component: "tool", AcquisitionDigest: pull.Digest}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := &BuildPlan{Components: []string{"tool"}, ResolvedComponents: []catalog.NamedComponent{{Name: "tool"}},
				Graph: &ir.Graph{Nodes: []ir.Node{other, tc.node}}}
			got, legacy, err := nativeProducer(build, "tool")
			if err != nil || (legacy != nil) != tc.legacy || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("producer %+v, legacy node %v, error %v", got, legacy, err)
			}
		})
	}
	build := &BuildPlan{Components: []string{"tool"}, ResolvedComponents: []catalog.NamedComponent{{Name: "tool"}},
		Graph: &ir.Graph{Nodes: []ir.Node{pull, tool}}}
	_, _, err := nativeProducer(build, "tool")
	assertFactoryErrorCode(t, err, e.CodeInternal)
}

// Today's compiler applies the same catalog stack to both children. Feed the
// projection divergent native builds: each child keeps its own revision and
// stamps, and the v1 row keeps only the shared VERSION stamp. Lifecycle replays
// the same saved bytes in TestLocalProvenanceSavedIndex.
func TestTestInputsSavedIndex(t *testing.T) {
	native := func(arch, commit string) *BuildPlan {
		return &BuildPlan{Name: "nvke-controller/linux/" + arch, Platform: "linux/" + arch, Components: []string{"controller"},
			Graph: &ir.Graph{}, ResolvedComponents: []catalog.NamedComponent{{Name: "controller", Component: catalog.Component{
				FromSource: true, Repo: "https://example.test/controller", Commit: strings.Repeat(commit, 40),
				TreeHash: strings.Repeat(commit, 40), VersionStamp: map[string]string{"VERSION": "1", "BUILD": arch}}}}}
	}
	facts := provenance.Output{Children: []provenance.Child{{Platform: "linux/amd64"}, {Platform: "linux/arm64"}}}
	p, err := (&Plan{}).projectProducer(&facts, []*BuildPlan{native("amd64", "a"), native("arm64", "b")}, "controller", definition.ToolchainImageClassifier{})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct{ commit, build string }{{"a", "amd64"}, {"b", "arm64"}} {
		got := facts.Children[i].Producers
		if len(got) != 1 || got[0].Source == nil || got[0].Source.Commit != strings.Repeat(want.commit, 40) ||
			got[0].VersionStamps["BUILD"] != want.build {
			t.Fatalf("child %d lost its own facts: %+v", i, got)
		}
	}
	record := testinput.Record{SchemaVersion: testinput.SchemaVersion,
		Source: testinput.Source{Kind: testinput.SourceRun, Attempt: "saved",
			PlanDigest: "sha256:" + strings.Repeat("c", 64), ContentSubject: "sha256:" + strings.Repeat("b", 64)},
		Outputs: []testinput.Output{{Name: "nvke-controller", Format: "oci", MultiPlatform: true,
			BuildDigest: "sha256:" + strings.Repeat("a", 64), Digest: "sha256:" + strings.Repeat("9", 64), Producers: []testinput.Producer{p}}}}
	raw, err := canonical.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"testdata/shared-index.json", "../lifecycle/testdata/shared-index.json"} {
		saved, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(raw, bytes.TrimSuffix(saved, []byte("\n"))) {
			t.Fatalf("saved index projection differs from %s: %s, %v", path, raw, err)
		}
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
			outputs, record, err := PlanProducers(plan)
			if err != nil || len(record.Outputs) != 2 {
				t.Fatalf("projection: %+v, %v", record, err)
			}
			for i, out := range record.Outputs {
				p := out.Producers[0]
				if native := outputs[i].Producers[0]; canonical.IsDigest(native.AcquisitionDigest) != (mode == "acquired") {
					t.Fatalf("incorrect acquisition: %+v", native)
				}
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
