// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// selectOne selects one input role as a suite with these platforms does.
func selectOne(d provenance.Description, platforms []string, input RegistrationInput, use inputUse) (selectedInput, error) {
	out, err := findOutput(d, input)
	if err != nil {
		return selectedInput{}, err
	}
	candidates, err := outputPlatforms(out)
	if err != nil {
		return selectedInput{}, err
	}
	platform, err := suitePlatform("suite", platforms, map[string][]string{"input": candidates})
	if err != nil {
		return selectedInput{}, err
	}
	return selectProducer(out, platform, input, use)
}

// Selection keeps the ADR-24 v1 rules for binding and for build-first.
func TestSelectInputAppliesV1Rules(t *testing.T) {
	input := RegistrationInput{Output: "nvkectl", Component: "nvkectl", Format: lifecycle.OutputExecutable}
	platforms := []string{"linux/amd64", "linux/arm64"}
	producer := func(d *provenance.Description) *provenance.Producer { return &d.Outputs[0].Producers[0] }
	for _, tc := range []struct {
		name    string
		mutate  func(*provenance.Description)
		input   func(*RegistrationInput)
		code    e.Code
		version string
	}{
		{name: "current-stamp", version: "v1.2.3"},
		{name: "legacy-stamp", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps = map[string]string{"NKECTL_VERSION": "v1.0.0"}
		}, version: "v1.0.0"},
		{name: "equal-stamps", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps["NKECTL_VERSION"] = "v1.2.3"
		}, version: "v1.2.3"},
		{name: "conflicting-stamps", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps["NKECTL_VERSION"] = "v1.0.0"
		}, code: e.CodeInvalidCatalog},
		{name: "empty-stamp", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps["NVKECTL_VERSION"] = " "
		}, code: e.CodeInvalidCatalog},
		{name: "no-stamp", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps = map[string]string{"BUILD_VERSION": "v1.2.3"}
		}, code: e.CodeInvalidCatalog},
		{name: "cli-variant", mutate: func(d *provenance.Description) { producer(d).Component = "nvkectl-local-site" },
			input: func(i *RegistrationInput) { i.Component = "nvkectl-local-site" }, version: "v1.2.3"},
		{name: "not-a-cli", mutate: func(d *provenance.Description) { producer(d).Component = "containerd" },
			input: func(i *RegistrationInput) { i.Component = "containerd" }, code: e.CodeEngineCapability},
		{name: "missing-output", input: func(i *RegistrationInput) { i.Output = "other" }, code: e.CodeProvenanceMissing},
		{name: "repeated-output", mutate: func(d *provenance.Description) { d.Outputs = append(d.Outputs, d.Outputs[0]) },
			code: e.CodeAmbiguous},
		{name: "wrong-format", mutate: func(d *provenance.Description) { d.Outputs[0].Format = lifecycle.OutputOCI },
			code: e.CodeEngineCapability},
		{name: "undeclared-platform", mutate: func(d *provenance.Description) { d.Outputs[0].Platform = "darwin/arm64" },
			code: e.CodeEngineCapability},
		{name: "index", mutate: func(d *provenance.Description) {
			out := &d.Outputs[0]
			out.Children = []provenance.Child{{Platform: out.Platform, BuildDigest: out.BuildDigest, Producers: out.Producers}}
			out.Platform, out.Producers = "", nil
		}, code: e.CodeEngineCapability},
		{name: "missing-component", mutate: func(d *provenance.Description) { producer(d).Component = "kubectl" },
			code: e.CodeProvenanceMissing},
		{name: "repeated-component", mutate: func(d *provenance.Description) {
			d.Outputs[0].Producers = append(d.Outputs[0].Producers, d.Outputs[0].Producers[0])
		}, code: e.CodeAmbiguous},
		{name: "not-standalone", mutate: func(d *provenance.Description) {
			d.Outputs[0].Producers = append(d.Outputs[0].Producers, provenance.Producer{Component: "kubectl"})
		}, code: e.CodeEngineCapability},
		{name: "acquired", mutate: func(d *provenance.Description) {
			producer(d).Source, producer(d).AcquisitionDigest = nil, fixtureSubject
		}, code: e.CodeEngineCapability},
		// A historical record keeps no acquisition fact, so an acquired producer
		// read back from a Run is refused as one.
		{name: "revision-missing", mutate: func(d *provenance.Description) { producer(d).Source = nil },
			code: e.CodeEngineCapability},
		{name: "run-built-toolchain", mutate: func(d *provenance.Description) {
			producer(d).ToolchainImage, producer(d).ToolchainBuild = "", fixtureBuildDigest
		}, code: e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixtureRun().provenance
			selected := input
			if tc.mutate != nil {
				tc.mutate(&d)
			}
			if tc.input != nil {
				tc.input(&selected)
			}
			chosen, err := selectOne(d, platforms, selected, inputUse{v1: true})
			if tc.code != "" {
				catalogCode(t, err, tc.code)
				if tc.name == "index" && !strings.Contains(err.Error(), "multi-platform index") {
					t.Fatalf("index refusal does not name the index: %v", err)
				}
				return
			}
			if err != nil || chosen.version != tc.version || chosen.output.Name != "nvkectl" || chosen.producer.ToolchainImage != fixtureImage {
				t.Fatalf("selected %+v, %v", chosen, err)
			}
		})
	}
}

// v2 reads the named stamp alone, binds any component, and requires a source
// revision only for the test origin and a toolchain image only for the image.
func TestSelectInputAppliesV2Rules(t *testing.T) {
	platforms := []string{"linux/amd64", "linux/arm64"}
	producer := func(d *provenance.Description) *provenance.Producer { return &d.Outputs[0].Producers[0] }
	for _, tc := range []struct {
		name    string
		mutate  func(*provenance.Description)
		input   func(*RegistrationInput)
		use     inputUse
		code    e.Code
		version string
	}{
		{name: "named-stamp", input: func(i *RegistrationInput) { i.VersionStamp = new("NVKECTL_VERSION") }, version: "v1.2.3"},
		{name: "other-stamp-alone", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps["BUILD_VERSION"] = "v9"
		}, input: func(i *RegistrationInput) { i.VersionStamp = new("BUILD_VERSION") }, version: "v9"},
		{name: "no-version-read"},
		{name: "missing-stamp", input: func(i *RegistrationInput) { i.VersionStamp = new("BUILD_VERSION") }, code: e.CodeProvenanceMissing},
		{name: "blank-stamp", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps["BUILD_VERSION"] = " "
		}, input: func(i *RegistrationInput) { i.VersionStamp = new("BUILD_VERSION") }, code: e.CodeProvenanceMissing},
		{name: "legacy-alias-not-implied", mutate: func(d *provenance.Description) {
			producer(d).VersionStamps = map[string]string{"NKECTL_VERSION": "v1.0.0"}
		}, input: func(i *RegistrationInput) { i.VersionStamp = new("NVKECTL_VERSION") }, code: e.CodeProvenanceMissing},
		{name: "any-component", mutate: func(d *provenance.Description) { producer(d).Component = "containerd" },
			input: func(i *RegistrationInput) { i.Component = "containerd" }},
		{name: "shared-output", mutate: func(d *provenance.Description) {
			d.Outputs[0].Producers = append(d.Outputs[0].Producers, provenance.Producer{Component: "runc"})
		}},
		{name: "acquired-input", mutate: func(d *provenance.Description) {
			producer(d).Source, producer(d).AcquisitionDigest, producer(d).ToolchainImage = nil, fixtureSubject, ""
		}},
		{name: "acquired-test-origin", mutate: func(d *provenance.Description) {
			producer(d).Source, producer(d).AcquisitionDigest = nil, fixtureSubject
		}, use: inputUse{testOrigin: true}, code: e.CodeEngineCapability},
		{name: "revision-missing-test-origin", mutate: func(d *provenance.Description) { producer(d).Source = nil },
			use: inputUse{testOrigin: true}, code: e.CodeProvenanceMissing},
		{name: "run-built-toolchain-image", mutate: func(d *provenance.Description) {
			producer(d).ToolchainImage, producer(d).ToolchainBuild = "", fixtureBuildDigest
		}, use: inputUse{image: true}, code: e.CodeEngineCapability},
		{name: "index", mutate: func(d *provenance.Description) {
			out := &d.Outputs[0]
			out.Children = []provenance.Child{{Platform: out.Platform, BuildDigest: out.BuildDigest, Producers: out.Producers}}
			out.Platform, out.Producers = "", nil
		}, code: e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixtureRun().provenance
			input := RegistrationInput{Output: "nvkectl", Component: "nvkectl", Format: lifecycle.OutputExecutable}
			if tc.mutate != nil {
				tc.mutate(&d)
			}
			if tc.input != nil {
				tc.input(&input)
			}
			chosen, err := selectOne(d, platforms, input, tc.use)
			if tc.code != "" {
				catalogCode(t, err, tc.code)
				return
			}
			if err != nil || chosen.version != tc.version {
				t.Fatalf("selected %+v, %v", chosen, err)
			}
		})
	}
}

func TestStagedMember(t *testing.T) {
	license := provenance.Member{Name: "LICENSE", Digest: fixtureBuildDigest}
	cli := provenance.Member{Name: "nvkectl", Digest: fixtureSubject}
	for _, tc := range []struct {
		name    string
		members []provenance.Member
		member  string
		v1      bool
		want    string
		code    e.Code
	}{
		{name: "v1-component-member", members: []provenance.Member{license, cli}, v1: true, want: "nvkectl"},
		{name: "v1-ignores-only-member", members: []provenance.Member{license}, v1: true, code: e.CodeProvenanceMissing},
		{name: "v2-named", members: []provenance.Member{license, cli}, member: "LICENSE", want: "LICENSE"},
		{name: "v2-named-missing", members: []provenance.Member{cli}, member: "LICENSE", code: e.CodeProvenanceMissing},
		{name: "v2-only-member", members: []provenance.Member{license}, want: "LICENSE"},
		{name: "v2-no-member", code: e.CodeProvenanceMissing},
		{name: "v2-several-members", members: []provenance.Member{license, cli}, code: e.CodeAmbiguous},
		// A member is matched as a literal name: a pattern is never expanded.
		{name: "v2-pattern-is-not-expanded", members: []provenance.Member{cli}, member: "*", code: e.CodeProvenanceMissing},
		{name: "v2-prefix-pattern-is-not-expanded", members: []provenance.Member{cli}, member: "nvkectl*", code: e.CodeProvenanceMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := provenance.Producer{Component: "nvkectl", Members: tc.members}
			input := RegistrationInput{Output: "nvkectl"}
			if tc.member != "" {
				input.Member = new(tc.member)
			}
			name, _, err := stagedMember(p, input, tc.v1)
			if tc.code != "" {
				catalogCode(t, err, tc.code)
				return
			}
			if err != nil || name != tc.want {
				t.Fatalf("staged %q, %v", name, err)
			}
		})
	}
}

// The shipped nvkectl registrations select their inputs from a real planned
// preview of the tutorial Definition, as build-first does before building.
func TestShippedRegistrationsSelectFromARealPreview(t *testing.T) {
	prepared, err := lifecycle.PrepareCapturedFiles(t.Context(), nvkefixture.Root(t), "docs/examples/nvke-tutorial/definition-amd64.yaml",
		"docs/examples/nvke-tutorial/environment-local-amd64.yaml", "test", "select-preview")
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := prepared.RecordedPreview()
	if err != nil {
		t.Fatal(err)
	}
	suites := preparedFixture(t).suites
	if len(suites) != 2 {
		t.Fatalf("shipped suites: %d", len(suites))
	}
	for _, suite := range suites {
		platform, selected, err := selectInputs(recorded, suite)
		if err != nil {
			t.Fatalf("%s: %v", suite.ID, err)
		}
		for role, chosen := range selected {
			if _, _, err := stagedMember(chosen.producer, suite.Inputs[role], suite.use(role).v1); err != nil {
				t.Fatalf("%s %s: %v", suite.ID, role, err)
			}
			if platform != "linux/amd64" || chosen.version == "" || chosen.producer.Source == nil || chosen.producer.ToolchainImage == "" {
				t.Fatalf("%s %s selected %+v on %s", suite.ID, role, chosen, platform)
			}
		}

		// The same suite under v2 names each input's stamp and member; both must
		// be what lifecycle records, and a stamp it does not record is missing.
		v2 := suite
		v2.APIVersion = registrationV2
		v2.Inputs = map[string]RegistrationInput{}
		for role, input := range suite.Inputs {
			input.VersionStamp, input.Member = new("NVKECTL_VERSION"), new("nvkectl")
			v2.Inputs[role] = input
		}
		_, chosen, err := selectInputs(recorded, v2)
		if err != nil {
			t.Fatalf("%s under v2: %v", suite.ID, err)
		}
		for role, input := range v2.Inputs {
			member, _, err := stagedMember(chosen[role].producer, input, false)
			if err != nil || member != "nvkectl" || chosen[role].version != selected[role].version {
				t.Fatalf("%s %s under v2 staged %q at %q, %v", suite.ID, role, member, chosen[role].version, err)
			}
			input.VersionStamp = new("BUILD_VERSION")
			v2.Inputs[role] = input
		}
		_, _, err = selectInputs(recorded, v2)
		catalogCode(t, err, e.CodeProvenanceMissing)
	}
}

// The fakes serve descriptions lifecycle could return: completed, and a
// recorded preview, which is a valid preview once its unobserved member names
// are removed.
func TestFixtureProvenanceIsValid(t *testing.T) {
	run := fixtureRun()
	for name, d := range map[string]provenance.Description{"completed": run.provenance, "preview": asPreview(fixtureBuild().preview),
		"multi-output preview": asPreview(multiRoleRun().provenance)} {
		raw, err := d.Marshal()
		if err != nil {
			t.Fatalf("%s fixture: %v", name, err)
		}
		if _, err := provenance.DecodeDescription(raw); err != nil {
			t.Fatalf("%s fixture does not decode: %v", name, err)
		}
	}
}
