// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provenance

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func descriptionFixture() Description {
	return Description{SchemaVersion: DescriptionSchemaVersion, Attempt: "local", PlanDigest: provenanceDigest('1'),
		ContentSubject: provenanceDigest('2'), Outputs: []Output{{
			Name: "cli", Format: "executable", BuildDigest: provenanceDigest('3'), Digest: provenanceDigest('4'),
			Platform: "linux/amd64", Producers: []Producer{{
				Component: "tool", Source: &Revision{Repository: "https://example.test/tool", Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40)},
				SourceTag: "cli/v1", VersionStamps: map[string]string{"VERSION": "1", "BUILD": "2"},
				Members: []Member{{Name: "cli", Digest: provenanceDigest('5')}},
				SBOMs:   []SBOM{{Stage: "build-output", Subject: provenanceDigest('5'), Digest: provenanceDigest('6')}},
			}},
		}}}
}

func TestDescriptionCanonical(t *testing.T) {
	want := `{"attempt":"local","contentSubject":"` + provenanceDigest('2') +
		`","outputs":[{"buildDigest":"` + provenanceDigest('3') + `","digest":"` + provenanceDigest('4') +
		`","format":"executable","name":"cli","platform":"linux/amd64","producers":[{"component":"tool","members":[{"digest":"` +
		provenanceDigest('5') + `","name":"cli"}],"sboms":[{"digest":"` + provenanceDigest('6') +
		`","stage":"build-output","subject":"` + provenanceDigest('5') + `"}],"source":{"commit":"` + strings.Repeat("a", 40) +
		`","repository":"https://example.test/tool","tree":"` + strings.Repeat("b", 40) +
		`"},"sourceTag":"cli/v1","versionStamps":{"BUILD":"2","VERSION":"1"}}]}],"planDigest":"` +
		provenanceDigest('1') + `","schemaVersion":"nvkr.dev/provenance-description/v1"}`
	raw, err := descriptionFixture().Marshal()
	if err != nil || string(raw) != want {
		t.Fatalf("canonical description changed: %s, %v", raw, err)
	}
	if _, err := DecodeDescription(raw); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, old, replacement string }{
		{"version", "/v1\"}", "/v2\"}"},
		{"unknown", `"attempt"`, `"added":true,"attempt"`},
		{"duplicate key", `"BUILD":"2"`, `"BUILD":"2","BUILD":"2"`},
		{"out of scope", `"members"`, `"invocationId":"other","members"`},
		{"historical permission", `"versionStamps"`, `"toolchainLocal":true,"versionStamps"`},
		{"legacy index field", `"producers"`, `"sharedProducers"`},
		{"noncanonical", `"BUILD":"2","VERSION":"1"`, `"VERSION":"1","BUILD":"2"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeDescription([]byte(strings.Replace(want, tc.old, tc.replacement, 1)))
			requireCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func TestDescriptionOrderAndScope(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Description, *Output, *Producer)
	}{
		{"duplicate output", func(d *Description, o *Output, _ *Producer) { d.Outputs = append(d.Outputs, *o) }},
		{"unordered output", func(d *Description, o *Output, _ *Producer) {
			d.Outputs = append(d.Outputs, *o)
			d.Outputs[1].Name = "abc"
		}},
		{"duplicate producer", func(_ *Description, o *Output, p *Producer) { o.Producers = append(o.Producers, *p) }},
		{"missing platform", func(_ *Description, o *Output, _ *Producer) { o.Platform = "" }},
		{"unknown format", func(_ *Description, o *Output, _ *Producer) { o.Format = "other" }},
		{"duplicate member name", func(_ *Description, _ *Output, p *Producer) {
			p.Members = append(p.Members, Member{Name: "cli", Digest: provenanceDigest('9')})
		}},
		{"unordered members", func(_ *Description, _ *Output, p *Producer) {
			p.Members = append(p.Members, Member{Name: "abc", Digest: provenanceDigest('9')})
		}},
		{"duplicate stage", func(_ *Description, _ *Output, p *Producer) { p.SBOMs = append(p.SBOMs, p.SBOMs[0]) }},
		{"duplicate child", func(_ *Description, o *Output, _ *Producer) {
			child := Child{Platform: o.Platform, BuildDigest: o.BuildDigest, Subject: o.Digest, Producers: o.Producers}
			o.Children, o.Producers, o.Platform = []Child{child, child}, nil, ""
		}},
		{"incomplete source", func(_ *Description, _ *Output, p *Producer) { p.Source.Tree = "" }},
		{"short commit", func(_ *Description, _ *Output, p *Producer) { p.Source.Commit = "abcd" }},
		{"acquired source", func(_ *Description, _ *Output, p *Producer) { p.AcquisitionDigest = provenanceDigest('7') }},
		{"tag without source", func(_ *Description, _ *Output, p *Producer) { p.Source = nil }},
		{"conflicting toolchain", func(_ *Description, _ *Output, p *Producer) {
			p.ToolchainBuild, p.ToolchainImage = provenanceDigest('7'), "tool@"+provenanceDigest('8')
		}},
		{"mutable toolchain image", func(_ *Description, _ *Output, p *Producer) {
			p.ToolchainImage = "registry.example.test/sdk:latest"
		}},
		{"toolchain digest without name", func(_ *Description, _ *Output, p *Producer) { p.ToolchainImage = "@" + provenanceDigest('7') }},
		{"toolchain with two names", func(_ *Description, _ *Output, p *Producer) {
			p.ToolchainImage = "sdk@extra@" + provenanceDigest('7')
		}},
		{"toolchain with a space in the name", func(_ *Description, _ *Output, p *Producer) { p.ToolchainImage = "sdk name@" + provenanceDigest('7') }},
		{"producer packaging SBOM", func(_ *Description, _ *Output, p *Producer) { p.SBOMs[0].Stage = "packaging" }},
		{"children repeat subject", func(_ *Description, o *Output, _ *Producer) {
			o.Children = indexChildren(o, "tool", "tool")
			o.Children[1].Subject = o.Children[0].Subject
			o.Producers, o.Platform = nil, ""
		}},
		{"children select different components", func(_ *Description, o *Output, _ *Producer) {
			o.Children = indexChildren(o, "tool", "other")
			o.Producers, o.Platform = nil, ""
		}},
		{"bad tool digest", func(_ *Description, _ *Output, p *Producer) { p.ToolDigest = "invalid" }},
		{"empty stamp", func(_ *Description, _ *Output, p *Producer) { p.VersionStamps[""] = "1" }},
		{"mixed index", func(_ *Description, o *Output, _ *Producer) {
			o.Children = []Child{{Platform: o.Platform, BuildDigest: o.BuildDigest, Subject: o.Digest, Producers: o.Producers}}
			o.Platform = ""
		}},
		{"index with native platform", func(_ *Description, o *Output, _ *Producer) {
			o.Children = []Child{{Platform: o.Platform, BuildDigest: o.BuildDigest, Subject: o.Digest, Producers: o.Producers}}
			o.Producers = nil
		}},
		{"preview with observations", func(d *Description, o *Output, p *Producer) {
			d.ContentSubject, o.Digest, p.SBOMs = "", "", nil
		}},
		{"preview with SBOM", func(d *Description, o *Output, p *Producer) {
			d.ContentSubject, o.Digest, p.Members = "", "", nil
		}},
		{"missing material", func(_ *Description, _ *Output, p *Producer) { p.Materials = map[string]string{"recipe": "missing"} }},
		{"self material", func(_ *Description, _ *Output, p *Producer) { p.Materials = map[string]string{"recipe": p.Component} }},
		{"unnamed material", func(_ *Description, o *Output, p *Producer) {
			p.Materials = map[string]string{"": "upstream"}
			o.Producers = append(o.Producers, Producer{Component: "upstream"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := descriptionFixture()
			tc.edit(&d, &d.Outputs[0], &d.Outputs[0].Producers[0])
			_, err := d.Marshal()
			requireCode(t, err, e.CodeVerifyFailed)
			raw, err := canonical.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			_, err = DecodeDescription(raw)
			requireCode(t, err, e.CodeVerifyFailed)
		})
	}
}

// indexChildren gives the two components their own children, on amd64 then arm64,
// with a revision and BUILD stamp that differ between children.
func indexChildren(o *Output, first, second string) []Child {
	children := make([]Child, 0, 2)
	for i, component := range []string{first, second} {
		p := o.Producers[0]
		p.Component = component
		p.Source = &Revision{Repository: p.Source.Repository, Commit: strings.Repeat(string(rune('a'+i)), 40), Tree: p.Source.Tree}
		p.VersionStamps = map[string]string{"VERSION": "1", "BUILD": fmt.Sprint(i)}
		children = append(children, Child{Platform: []string{"linux/amd64", "linux/arm64"}[i],
			BuildDigest: provenanceDigest(byte('a' + i)), Subject: provenanceDigest(byte('c' + i)), Producers: []Producer{p}})
	}
	return children
}

// The controls for the two rejections above: index children may differ in
// facts but not in components, and a toolchain image is any digest pin.
func TestDescriptionAcceptedVariants(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Output, *Producer)
	}{
		{"divergent index children", func(o *Output, _ *Producer) {
			o.Children = indexChildren(o, "tool", "tool")
			o.Producers, o.Platform = nil, ""
		}},
		{"pinned toolchain reference", func(_ *Output, p *Producer) { p.ToolchainImage = "registry.example.test/sdk@" + provenanceDigest('7') }},
		{"local toolchain digest", func(_ *Output, p *Producer) { p.ToolchainImage = provenanceDigest('7') }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := descriptionFixture()
			tc.edit(&d.Outputs[0], &d.Outputs[0].Producers[0])
			raw, err := d.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeDescription(raw); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDescriptionMemberSelection(t *testing.T) {
	p := descriptionFixture().Outputs[0].Producers[0]
	if got, err := p.Member(""); err != nil || got != p.Members[0] {
		t.Fatalf("single member: %+v, %v", got, err)
	}
	p.Members = append(p.Members, Member{Name: "other", Digest: provenanceDigest('7')})
	_, err := p.Member("")
	requireCode(t, err, e.CodeAmbiguous)
	_, err = p.Member("missing")
	requireCode(t, err, e.CodeProvenanceMissing)
	if got, err := p.Member("other"); err != nil || got != p.Members[1] {
		t.Fatalf("named member: %+v, %v", got, err)
	}
}

func TestDescriptionSize(t *testing.T) {
	_, err := DecodeDescription(nil)
	requireCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), fmt.Sprintf("0 bytes; expected 1 to %d", MaxDescriptionBytes)) {
		t.Fatal(err)
	}
	d := descriptionFixture()
	raw, err := d.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	stamps := d.Outputs[0].Producers[0].VersionStamps
	stamps["VERSION"] = strings.Repeat("x", (20<<20)-len(raw)+1)
	raw, err = d.Marshal()
	if err != nil || len(raw) != 20<<20 {
		t.Fatalf("20 MiB: %d bytes, %v", len(raw), err)
	}
	if _, err := DecodeDescription(raw); err != nil {
		t.Fatal(err)
	}
	stamps["VERSION"] += "x"
	_, err = d.Marshal()
	requireCode(t, err, e.CodeVerifyFailed)
	oversized := bytes.Replace(raw, []byte(`"VERSION":"`), []byte(`"VERSION":"x`), 1)
	_, err = DecodeDescription(oversized)
	requireCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), fmt.Sprintf("%d bytes; expected 1 to %d", len(oversized), MaxDescriptionBytes)) {
		t.Fatal(err)
	}
}
