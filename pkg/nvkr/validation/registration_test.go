// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const shippedRegistrations = "../../../inputs/testing/validator-catalog"

// registrationFixture copies the shipped registrations into a private root.
func registrationFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"nvke/nvkectl/contract.yaml", "nvke/nvkectl/cli.yaml"} {
		raw, err := os.ReadFile(filepath.Join(shippedRegistrations, name))
		if err != nil {
			t.Fatal(err)
		}
		writeCatalogFile(t, filepath.Join(root, name), raw)
	}
	return root
}

func shippedContract(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(shippedRegistrations, "nvke/nvkectl/contract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRegistrationsShippedCatalogDeterministicAndDetached(t *testing.T) {
	c, err := LoadRegistrations(t.Context(), shippedRegistrations)
	if err != nil {
		t.Fatal(err)
	}
	list := c.List()
	if len(list) != 2 || list[0].ID != "nvke/nvkectl/cli" || list[1].ID != "nvke/nvkectl/contract" {
		t.Fatalf("unexpected discovery: %+v", list)
	}
	contract := list[1]
	if contract.Inputs["executable"] != (RegistrationInput{Output: "nvkectl", Component: "nvkectl", Format: "executable"}) ||
		contract.TestOrigin.FromInput != "executable" || contract.Image.FromInput != "executable" ||
		contract.WorkingDirectory != "cli" || contract.Timeout != "30m" ||
		strings.Join(contract.Requires.Platforms, ",") != "linux/amd64,linux/arm64" ||
		strings.Join(contract.Requires.Capabilities, ",") != "docker" {
		t.Fatalf("shipped contract registration changed: %+v", contract)
	}
	// Both shipped suites carry the earlier CLI result checks, each requiring its own contract package.
	for i, want := range []string{"github.com/dsx-ai-factory/nvke/cli/cmd/nvkectl", "command-line-arguments"} {
		if results := list[i].Results; results == nil || results.Interpreter != GoTestJSONInterpreter ||
			results.GoTestJSON == nil || strings.Join(results.GoTestJSON.RequiredPackages, ",") != want {
			t.Fatalf("%s results not interpreted by %s requiring %s: %+v", list[i].ID, GoTestJSONInterpreter, want, results)
		}
	}
	// The offline test container has only loopback, where these upstream tests
	// skip; the CLI suite excludes them so skips stay fatal.
	requireSkipsExactly(t, list[0].Command[len(list[0].Command)-1],
		[]string{"TestBootstrapSiteOTLPFlagUnreachableNeverFailsTheCommand", "TestBootstrapSiteOTLPFlagWinsOverEnvironment"},
		[]string{"TestBootstrapSiteOTLPFlagWinsOverEnvironmentLater", "TestBootstrapSiteOTLPFlagUnreachable", "TestBootstrapSiteOTLPFlag"})
	before, err := canonical.Marshal(c.List())
	if err != nil {
		t.Fatal(err)
	}
	list[0].Inputs["executable"] = RegistrationInput{Output: "poison"}
	list[0].Command[0] = "poison"
	list[0].Acquisition.Command[0] = "poison"
	list[0].Environment["NVKECTL_ARTIFACT"] = "poison"
	list[0].Requires.Platforms[0] = "poison"
	list[0].Requires.Capabilities[0] = "poison"
	list[0].Results.Interpreter = "poison"
	list[0].Results.GoTestJSON.RequiredPackages[0] = "poison"
	after, _ := canonical.Marshal(c.List())
	if !bytes.Equal(before, after) {
		t.Fatal("caller mutated loaded registrations")
	}
	described, err := c.Describe("nvke/nvkectl/contract")
	if err != nil || described.ID != "nvke/nvkectl/contract" {
		t.Fatalf("%+v %v", described, err)
	}
	// Describe takes exact IDs only; parent paths and suffixes are not aliases.
	for _, id := range []string{"contract", "nvke/nvkectl", "nvke", "nvke/nvkectl/contract/", ""} {
		_, err := c.Describe(id)
		catalogCode(t, err, e.CodeUnsupported)
	}
}

func TestRegistrationsSuiteGroupsNeedNotNameAnArtifact(t *testing.T) {
	root := registrationFixture(t)
	raw := bytes.ReplaceAll(shippedContract(t), []byte("id: nvke/nvkectl/contract"), []byte("id: nvke/e2e/bootstrap"))
	writeCatalogFile(t, filepath.Join(root, "nvke/e2e/bootstrap.yaml"), raw)
	c, err := LoadRegistrations(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range c.List() {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, ",") != "nvke/e2e/bootstrap,nvke/nvkectl/cli,nvke/nvkectl/contract" {
		t.Fatal(ids)
	}
}

func TestRegistrationsHeldRootSurvivesDirectoryReplacement(t *testing.T) {
	path := registrationFixture(t)
	before, err := LoadRegistrations(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := openCatalogRoot(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err := os.Rename(path, filepath.Join(t.TempDir(), "original")); err != nil {
		t.Fatal(err)
	}
	writeCatalogFile(t, filepath.Join(path, "nvke/nvkectl/contract.yaml"), []byte("replacement: invalid\n"))
	after, err := loadRegistrationRoot(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := canonical.Marshal(before.List())
	got, _ := canonical.Marshal(after.List())
	if !bytes.Equal(want, got) {
		t.Fatal("discovery resolved entries through the replacement directory")
	}
}

// v2 adds the versionStamp and member selectors; v1 declares neither, and a v2
// role whose version is read must name its stamp.
func TestRegistrationV2Selectors(t *testing.T) {
	v1 := string(shippedContract(t))
	v2 := strings.Replace(v1, "validator-registration/v1", "validator-registration/v2", 1)
	selector := func(raw, field string) string {
		return strings.Replace(raw, "    format: executable\n", "    format: executable\n    "+field+"\n", 1)
	}
	for _, tc := range []struct {
		name, raw string
		ok        bool
		message   string // a refusal's expected text, where its reason matters
	}{
		{"v2-named-stamp", selector(v2, "versionStamp: NVKECTL_VERSION"), true, ""},
		{"v2-stamp-and-member", selector(selector(v2, "versionStamp: NVKECTL_VERSION"), "member: nvkectl"), true, ""},
		{"v2-version-read-without-stamp", v2, false, ""},
		{"v2-unread-version-needs-no-stamp", strings.Replace(v2, "  NVKECTL_ARTIFACT_VERSION: ${inputs.executable.version}\n", "", 1), true, ""},
		{"v2-acquisition-version-read-without-stamp", strings.Replace(strings.Replace(v2,
			"  NVKECTL_ARTIFACT_VERSION: ${inputs.executable.version}\n", "", 1),
			"command: [go, mod, download]", "command: [go, mod, download, \"${inputs.executable.version}\"]", 1), false, ""},
		// The same document with the stamp loads, so the refusal above is the missing stamp.
		{"v2-acquisition-version-read-with-stamp", selector(strings.Replace(strings.Replace(v2,
			"  NVKECTL_ARTIFACT_VERSION: ${inputs.executable.version}\n", "", 1),
			"command: [go, mod, download]", "command: [go, mod, download, \"${inputs.executable.version}\"]", 1), "versionStamp: NVKECTL_VERSION"), true, ""},
		{"v2-invalid-stamp-name", selector(v2, "versionStamp: NVKECTL VERSION"), false, ""},
		{"v2-unsafe-member", selector(selector(v2, "versionStamp: NVKECTL_VERSION"), "member: \"bad\\u0000name\""), false, ""},
		{"v1-stamp", selector(v1, "versionStamp: NVKECTL_VERSION"), false, ""},
		{"v1-member", selector(v1, "member: nvkectl"), false, ""},
		// v1 refuses the selectors by name, so an empty value is refused too.
		{"v1-empty-stamp", selector(v1, `versionStamp: ""`), false, ""},
		{"v1-empty-member", selector(v1, `member: ""`), false, ""},
		// In v2 an empty selector names nothing; omitting it is the fallback.
		{"v2-empty-member", selector(selector(v2, "versionStamp: NVKECTL_VERSION"), `member: ""`), false, "names nothing"},
		{"v2-empty-stamp", selector(strings.Replace(v2, "  NVKECTL_ARTIFACT_VERSION: ${inputs.executable.version}\n", "", 1), `versionStamp: ""`), false, ""},
		// Where the version is read, an empty stamp is still reported as empty.
		{"v2-empty-stamp-read", selector(v2, `versionStamp: ""`), false, "names nothing"},
		// A member is matched exactly, so one that can never match is refused at loading.
		{"v2-blank-member", selector(selector(v2, "versionStamp: NVKECTL_VERSION"), `member: " "`), false, "without surrounding space"},
		{"v2-padded-member", selector(selector(v2, "versionStamp: NVKECTL_VERSION"), `member: " nvkectl"`), false, "without surrounding space"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), []byte(tc.raw))
			catalog, err := LoadRegistrations(t.Context(), root)
			if !tc.ok {
				catalogCode(t, err, e.CodeUsage)
				if !strings.Contains(err.Error(), tc.message) {
					t.Fatalf("refusal %q does not say %q", err, tc.message)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range catalog.List() {
				if entry.ID == "nvke/nvkectl/contract" && entry.APIVersion != registrationV2 {
					t.Fatalf("loaded %+v", entry)
				}
			}
		})
	}
}

// A returned v2 registration shares no selector with the catalog: writing
// through its pointers changes neither later reads nor Describe.
func TestRegistrationV2SelectorsAreDetached(t *testing.T) {
	v2 := strings.Replace(string(shippedContract(t)), "validator-registration/v1", "validator-registration/v2", 1)
	v2 = strings.Replace(v2, "    format: executable\n", "    format: executable\n    versionStamp: NVKECTL_VERSION\n    member: nvkectl\n", 1)
	root := registrationFixture(t)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), []byte(v2))
	catalog, err := LoadRegistrations(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range catalog.List() {
		if input := entry.Inputs["executable"]; entry.APIVersion == registrationV2 {
			*input.VersionStamp, *input.Member = "POISON", "poison"
		}
	}
	described, err := catalog.Describe("nvke/nvkectl/contract")
	if err != nil {
		t.Fatal(err)
	}
	*described.Inputs["executable"].Member = "poison"
	described, err = catalog.Describe("nvke/nvkectl/contract")
	if err != nil {
		t.Fatal(err)
	}
	if input := described.Inputs["executable"]; input.VersionStamp == nil || *input.VersionStamp != "NVKECTL_VERSION" ||
		input.Member == nil || *input.Member != "nvkectl" {
		t.Fatalf("caller changed the catalog's selectors: %+v", input)
	}
}

func TestRegistrationsStrictDocuments(t *testing.T) {
	valid := string(shippedContract(t))
	for _, tc := range []struct{ name, raw string }{
		{"unknown-field", valid + "extra: true\n"},
		{"unknown-nested-field", strings.Replace(valid, "image:\n  fromInput: executable", "image:\n  fromInput: executable\n  reference: example.invalid/image@sha256:0", 1)},
		{"case-alias", strings.Replace(valid, "apiVersion:", "APIVersion:", 1)},
		{"nested-case-alias", strings.Replace(valid, "acquisition:\n  command:", "acquisition:\n  Command:", 1)},
		{"duplicate-key", valid + "timeout: 10m\n"},
		{"old-version", strings.Replace(valid, "nvkr.dev/validator-registration/v1", "nvkr.dev/validator/v1", 1)},
		{"unknown-version", strings.Replace(valid, "validator-registration/v1", "validator-registration/v3", 1)},
		{"wrong-kind", strings.Replace(valid, "kind: ValidatorRegistration", "kind: Validator", 1)},
		{"null", strings.Replace(valid, "timeout: 30m", "timeout: null", 1)},
		{"type", strings.Replace(valid, "timeout: 30m", "timeout: [30m]", 1)},
		{"multi-document", valid + "---\n" + valid},
		{"anchor", strings.Replace(valid, "platforms: [linux/amd64, linux/arm64]", "platforms: &p [linux/amd64, linux/arm64]", 1)},
		{"merge", strings.Replace(valid, "testOrigin:\n  fromInput: executable", "testOrigin:\n  <<: {fromInput: executable}", 1)},
		{"empty", ""},
		{"oversize", valid + "#" + strings.Repeat(" ", 1<<20) + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), []byte(tc.raw))
			_, err := LoadRegistrations(t.Context(), root)
			catalogCode(t, err, e.CodeUsage)
		})
	}
}

func TestRegistrationFieldValidation(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement string }{
		{"id-differs-from-path", "id: nvke/nvkectl/contract", "id: nvke/nvkectl/cli"},
		{"id-invalid", "id: nvke/nvkectl/contract", "id: NVKE/nvkectl/contract"},
		{"description-missing", "description: Run upstream process contracts against a built nvkectl executable\n", ""},
		{"description-unsafe", "description: Run upstream process contracts against a built nvkectl executable\n", "description: \"Run\\u0007upstream\"\n"},
		{"inputs-missing", "inputs:\n  executable:\n    output: nvkectl\n    component: nvkectl\n    format: executable\n", ""},
		{"inputs-empty", "inputs:\n  executable:\n    output: nvkectl\n    component: nvkectl\n    format: executable\n", "inputs: {}\n"},
		{"role-name", "  executable:\n    output", "  Executable:\n    output"},
		{"output-missing", "    output: nvkectl\n", ""},
		{"component-missing", "    component: nvkectl\n", ""},
		{"format-missing", "    format: executable\n", ""},
		{"test-origin-role", "testOrigin:\n  fromInput: executable", "testOrigin:\n  fromInput: other"},
		{"test-origin-missing", "testOrigin:\n  fromInput: executable\n", ""},
		{"image-role", "image:\n  fromInput: executable", "image:\n  fromInput: other"},
		{"image-missing", "image:\n  fromInput: executable\n", ""},
		{"working-directory-parent", "workingDirectory: cli", "workingDirectory: ../cli"},
		{"working-directory-absolute", "workingDirectory: cli", "workingDirectory: /src/cli"},
		{"working-directory-unclean", "workingDirectory: cli", "workingDirectory: cli/./cmd"},
		{"working-directory-dot", "workingDirectory: cli", "workingDirectory: ."},
		{"working-directory-backslash", "workingDirectory: cli", "workingDirectory: 'cli\\cmd'"},
		{"command-missing", "command:\n  - make\n  - --no-print-directory\n  - test-artifact\n  - GO=go\n  - GO_TEST_FLAGS=-count=1 -timeout=15m -json\n", ""},
		{"command-empty", "command:\n  - make\n  - --no-print-directory\n  - test-artifact\n  - GO=go\n  - GO_TEST_FLAGS=-count=1 -timeout=15m -json\n", "command: []\n"},
		{"command-empty-argument", "  - --no-print-directory\n", "  - ''\n"},
		{"command-unsafe-argument", "  - --no-print-directory\n", "  - \"a\\nb\"\n"},
		{"acquisition-empty", "acquisition:\n  command: [go, mod, download]", "acquisition: {}"},
		{"acquisition-empty-command", "acquisition:\n  command: [go, mod, download]", "acquisition:\n  command: []"},
		{"environment-name", "  NVKECTL_ARTIFACT: ", "  1NVKECTL_ARTIFACT: "},
		{"environment-reference-role", "${inputs.executable.path}", "${inputs.other.path}"},
		{"environment-reference-attribute", "${inputs.executable.path}", "${inputs.executable.digest}"},
		{"environment-reference-unclosed", "${inputs.executable.path}", "${inputs.executable.path"},
		{"environment-reference-scope", "${inputs.executable.path}", "${env.HOME}"},
		{"command-reference-role", "  - --no-print-directory\n", "  - ${inputs.typo.path}\n"},
		{"command-reference-unclosed", "  - --no-print-directory\n", "  - ${inputs.executable.path\n"},
		{"acquisition-reference-scope", "command: [go, mod, download]", "command: [go, mod, '${env.HOME}']"},
		// Acquisition runs without inputs, so an input path does not exist for it.
		{"acquisition-input-path", "command: [go, mod, download]", "command: [go, mod, 'x=${inputs.executable.version}/${inputs.executable.path}']"},
		{"acquisition-input-path-executable", "command: [go, mod, download]", "command: ['${inputs.executable.path}']"},
		{"platforms-missing", "  platforms: [linux/amd64, linux/arm64]\n", ""},
		{"platforms-empty", "platforms: [linux/amd64, linux/arm64]", "platforms: []"},
		{"platform-form", "platforms: [linux/amd64, linux/arm64]", "platforms: [linux]"},
		{"platform-duplicate", "platforms: [linux/amd64, linux/arm64]", "platforms: [linux/amd64, linux/amd64]"},
		{"capability-form", "capabilities: [docker]", "capabilities: [Docker]"},
		{"capability-duplicate", "capabilities: [docker]", "capabilities: [docker, docker]"},
		{"timeout-missing", "timeout: 30m\n", ""},
		{"timeout-zero", "timeout: 30m", "timeout: 0s"},
		{"timeout-negative", "timeout: 30m", "timeout: -1m"},
		{"timeout-form", "timeout: 30m", "timeout: soon"},
		{"results-empty", "results:\n  interpreter: go-test-json/v1\n  goTestJSON:\n    requiredPackages: [command-line-arguments]\n", "results: {}\n"},
		{"results-interpreter-missing", "  interpreter: go-test-json/v1\n", ""},
		{"results-interpreter-unknown", "interpreter: go-test-json/v1", "interpreter: junit/v1"},
		{"results-interpreter-unversioned", "interpreter: go-test-json/v1", "interpreter: go-test-json"},
		// go-test-json/v1 needs its own settings block.
		{"results-go-test-json-missing", "  goTestJSON:\n    requiredPackages: [command-line-arguments]\n", ""},
		{"results-packages-missing", "  goTestJSON:\n    requiredPackages: [command-line-arguments]\n", "  goTestJSON: {}\n"},
		// Required packages are a go-test-json/v1 setting, not a field of every interpreter.
		{"results-packages-outside-go-test-json", "  goTestJSON:\n    requiredPackages: [command-line-arguments]\n", "  requiredPackages: [command-line-arguments]\n"},
		{"results-packages-empty", "requiredPackages: [command-line-arguments]", "requiredPackages: []"},
		{"results-package-empty", "requiredPackages: [command-line-arguments]", "requiredPackages: ['']"},
		{"results-package-space", "requiredPackages: [command-line-arguments]", "requiredPackages: ['a b']"},
		{"results-package-absolute", "requiredPackages: [command-line-arguments]", "requiredPackages: [/a/b]"},
		{"results-package-trailing-slash", "requiredPackages: [command-line-arguments]", "requiredPackages: [a/b/]"},
		{"results-package-empty-element", "requiredPackages: [command-line-arguments]", "requiredPackages: [a//b]"},
		{"results-package-duplicate", "requiredPackages: [command-line-arguments]", "requiredPackages: [a, a]"},
		// Go has no package path elements . or ..
		{"results-package-dot-dot", "requiredPackages: [command-line-arguments]", "requiredPackages: [example.com/a/../b]"},
		{"results-package-dot", "requiredPackages: [command-line-arguments]", "requiredPackages: [example.com/a/./b]"},
		{"results-unknown-field", "  goTestJSON:\n", "  report: junit.xml\n  goTestJSON:\n"},
		{"results-go-test-json-unknown-field", "    requiredPackages: [command-line-arguments]\n", "    requiredPackages: [command-line-arguments]\n    report: junit.xml\n"},
		// junit-xml/v1 needs its own settings block, naming one report file in the report directory.
		{"results-junit-xml-missing", goTestJSONResults, "results:\n  interpreter: junit-xml/v1\n"},
		{"results-junit-xml-report-missing", goTestJSONResults, "results:\n  interpreter: junit-xml/v1\n  junitXML: {}\n"},
		{"results-junit-xml-report-empty", goTestJSONResults, junitXMLResults("''")},
		{"results-junit-xml-report-path", goTestJSONResults, junitXMLResults("reports/site.xml")},
		{"results-junit-xml-report-absolute", goTestJSONResults, junitXMLResults("/reports/site.xml")},
		{"results-junit-xml-report-dot", goTestJSONResults, junitXMLResults("'.'")},
		{"results-junit-xml-report-dot-dot", goTestJSONResults, junitXMLResults("'..'")},
		{"results-junit-xml-report-hidden", goTestJSONResults, junitXMLResults(".site.xml")},
		{"results-junit-xml-report-space", goTestJSONResults, junitXMLResults("'site report.xml'")},
		{"results-junit-xml-report-backslash", goTestJSONResults, junitXMLResults("'a\\b.xml'")},
		{"results-junit-xml-report-reference", goTestJSONResults, junitXMLResults("'${inputs.executable.version}.xml'")},
		{"results-junit-xml-report-long", goTestJSONResults, junitXMLResults(strings.Repeat("a", 252) + ".xml")},
		{"results-junit-xml-unknown-field", goTestJSONResults, junitXMLResults("site.xml") + "    requiredPackages: [command-line-arguments]\n"},
		// Each interpreter carries only its own settings.
		{"results-junit-xml-with-go-test-json-settings", goTestJSONResults, junitXMLResults("site.xml") + "  goTestJSON:\n    requiredPackages: [command-line-arguments]\n"},
		{"results-go-test-json-with-junit-xml-settings", goTestJSONResults, goTestJSONResults + "  junitXML:\n    report: site.xml\n"},
		// A name is a lowercase letter followed by at most 62 letters and digits.
		{"parameter-name-uppercase", "timeout: 30m", "timeout: 30m\nparameters:\n  DryRun: {}"},
		{"parameter-name-digit", "timeout: 30m", "timeout: 30m\nparameters:\n  1run: {}"},
		{"parameter-name-dash", "timeout: 30m", "timeout: 30m\nparameters:\n  dry-run: {}"},
		{"parameter-name-long", "timeout: 30m", "timeout: 30m\nparameters:\n  a" + strings.Repeat("b", 63) + ": {}"},
		{"parameters-too-many", "timeout: 30m", "timeout: 30m\n" + declaredParameters(maxParameters+1)},
		// Defaults are strings: YAML false or 1 is not the string a suite reads.
		{"parameter-default-bool", "timeout: 30m", "timeout: 30m\nparameters:\n  dryRun: {default: false}"},
		{"parameter-default-number", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: 1}"},
		// A YAML timestamp would reach the suite rewritten, as 2026-12-15T00:00:00Z.
		{"parameter-default-date", "timeout: 30m", "timeout: 30m\nparameters:\n  since: {default: 2026-12-15}"},
		{"parameter-default-timestamp", "timeout: 30m", "timeout: 30m\nparameters:\n  since: {default: 2026-12-15T10:00:00Z}"},
		{"parameter-default-binary", "timeout: 30m", "timeout: 30m\nparameters:\n  blob: {default: !!binary aGk=}"},
		{"command-date-argument", "  - --no-print-directory\n", "  - 2026-12-15\n"},
		{"environment-date-value", "${inputs.executable.path}", "2026-12-15"},
		{"description-date", "description: Run upstream process contracts against a built nvkectl executable", "description: 2026-12-15"},
		// Only tags with a JSON type are admitted; YAML reads an application tag's value as plain text.
		{"parameter-default-application-tag", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: !custom text}"},
		{"application-tagged-map", "timeout: 30m", "timeout: 30m\nparameters: !custom\n  kube: {}"},
		{"application-tagged-list", "command: [go, mod, download]", "command: !custom [go, mod, download]"},
		{"set-tagged-map", "timeout: 30m", "timeout: 30m\nparameters: !!set\n  kube: {}"},
		// Values are printable text, as environment values are: no line break,
		// escape, bidi control or zero-width character can reshape the record.
		{"parameter-default-newline", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: \"a\\nb\"}"},
		{"parameter-default-escape", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: \"a\\eb\"}"},
		{"parameter-default-bidi", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: \"a\\u202eb\"}"},
		{"parameter-default-zero-width", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: \"a\\u200bb\"}"},
		{"parameter-default-null", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: null}"},
		{"parameter-default-nul", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: \"a\\0b\"}"},
		{"parameter-default-long", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: " + strings.Repeat("a", 4097) + "}"},
		{"parameter-null", "timeout: 30m", "timeout: 30m\nparameters:\n  kube:"},
		{"parameter-unknown-field", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {value: a}"},
		{"parameters-list", "timeout: 30m", "timeout: 30m\nparameters: [kube]"},
		// A reference names a declared parameter.
		{"parameter-reference-undeclared", "  - --no-print-directory\n", "  - ${parameters.kube}\n"},
		// Literal text alone over the launch budget: 70 bindings of 4000 bytes.
		{"environment-over-launch-budget", "environment:\n", "environment:\n" + literalBindings(70, 4000)},
		{"parameter-environment-undeclared", "${inputs.executable.path}", "${parameters.kube}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := shippedContract(t)
			if !bytes.Contains(raw, []byte(tc.old)) {
				t.Fatalf("fixture no longer contains %q", tc.old)
			}
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1))
			_, err := LoadRegistrations(t.Context(), root)
			catalogCode(t, err, e.CodeUsage)
		})
	}
}

// A refusal the document decoder makes names the line and column it found,
// since it has no typed field to name; a type error names the field itself.
func TestRegistrationDocumentRefusalsNameTheirPlace(t *testing.T) {
	raw := shippedContract(t)
	line := bytes.Count(raw, []byte("\n")) + 2
	for _, tc := range []struct{ name, block, place string }{
		{"date", "  since: {default: 2026-12-15}\n", fmt.Sprintf("line %d column 20:", line)},
		{"application-tag", "  since: {default: !custom x}\n", fmt.Sprintf("line %d column 20:", line)},
		{"null", "  since: {default: null}\n", fmt.Sprintf("line %d column 20:", line)},
		{"duplicate-key", "  since: {}\n  since: {}\n", fmt.Sprintf("line %d column 3:", line+1)},
		{"bool", "  since: {default: false}\n", "parameters.since.default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), append(bytes.Clone(raw), "parameters:\n"+tc.block...))
			_, err := LoadRegistrations(t.Context(), root)
			catalogMessage(t, err, e.CodeUsage, tc.place)
		})
	}
}

func TestRegistrationOptionalFields(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement string }{
		{"no-working-directory", "workingDirectory: cli\n", ""},
		{"no-acquisition", "acquisition:\n  command: [go, mod, download]\n", ""},
		{"no-environment", "environment:\n  # The executor mounts source read-only at /src and a writable /cache shared by\n" +
			"  # acquisition and the offline test; Go state and HOME must point there or at /tmp.\n" +
			"  CGO_ENABLED: \"0\"\n  GOCACHE: /cache/go-build\n  GOFLAGS: -mod=readonly -modcacherw\n  GOPATH: /cache/go\n" +
			"  GOTOOLCHAIN: local\n  GOWORK: \"off\"\n  HOME: /tmp\n" +
			"  NVKECTL_ARTIFACT: ${inputs.executable.path}\n  NVKECTL_ARTIFACT_VERSION: ${inputs.executable.version}\n", ""},
		{"no-capabilities", "  capabilities: [docker]\n", ""},
		{"literal-environment", "${inputs.executable.path}", "/opt/nvkectl"},
		{"empty-literal-environment", "${inputs.executable.path}", "''"},
		{"embedded-reference", "${inputs.executable.path}", "path=${inputs.executable.path};v=${inputs.executable.version}"},
		{"command-reference", "  - --no-print-directory\n", "  - ${inputs.executable.path}\n"},
		// Without results, the verdict follows the process outcome.
		{"no-results", "results:\n  interpreter: go-test-json/v1\n  goTestJSON:\n    requiredPackages: [command-line-arguments]\n", ""},
		{"several-required-packages", "requiredPackages: [command-line-arguments]", "requiredPackages: [command-line-arguments, example.com/a.b/c_d-e~f+g]"},
		// Go tests a directory whose name starts with a dot under that name.
		{"dot-prefixed-required-package", "requiredPackages: [command-line-arguments]", "requiredPackages: [example.com/.hidden, example.com/a./b]"},
		{"junit-xml", goTestJSONResults, junitXMLResults("site.junit.xml")},
		{"junit-xml-longest-report", goTestJSONResults, junitXMLResults(strings.Repeat("a", 251) + ".xml")},
		{"junit-xml-report-characters", goTestJSONResults, junitXMLResults("Site_2-a.b.XML")},
		// Quoted, a date is text and keeps its exact spelling.
		{"parameter-quoted-date-default", "timeout: 30m", "timeout: 30m\nparameters:\n  since: {default: '2026-12-15'}"},
		{"parameter-tagged-date-default", "timeout: 30m", "timeout: 30m\nparameters:\n  since: {default: !!str 2026-12-15}"},
		{"parameter-printable-default", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: 'Grüße a=b,c ${...}'}"},
		{"parameter-without-default", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {}"},
		// The empty string is a value.
		{"parameter-empty-default", "timeout: 30m", "timeout: 30m\nparameters:\n  gpu: {default: ''}"},
		{"parameter-longest-default", "timeout: 30m", "timeout: 30m\nparameters:\n  kube: {default: " + strings.Repeat("a", 4096) + "}"},
		{"parameter-longest-name", "timeout: 30m", "timeout: 30m\nparameters:\n  a" + strings.Repeat("B", 62) + ": {}"},
		{"parameters-most", "timeout: 30m", "timeout: 30m\n" + declaredParameters(maxParameters)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := shippedContract(t)
			if !bytes.Contains(raw, []byte(tc.old)) {
				t.Fatalf("fixture no longer contains %q", tc.old)
			}
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1))
			if _, err := LoadRegistrations(t.Context(), root); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRegistrationsDirectoryLayout(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, string)
	}{
		{"file-in-root", func(t *testing.T, root string) { writeCatalogFile(t, filepath.Join(root, "README.md"), []byte("x")) }},
		{"hidden-file", func(t *testing.T, root string) {
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/.DS_Store"), []byte("x"))
		}},
		{"file-at-group-level", func(t *testing.T, root string) {
			writeCatalogFile(t, filepath.Join(root, "nvke/contract.yaml"), shippedContract(t))
		}},
		{"directory-at-suite-level", func(t *testing.T, root string) {
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/deeper/contract.yaml"), shippedContract(t))
		}},
		{"directory-named-yaml", func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, "nvke/nvkectl/extra.yaml"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"yml-extension", func(t *testing.T, root string) {
			if err := os.Rename(filepath.Join(root, "nvke/nvkectl/cli.yaml"), filepath.Join(root, "nvke/nvkectl/cli.yml")); err != nil {
				t.Fatal(err)
			}
		}},
		{"invalid-repository-name", func(t *testing.T, root string) {
			writeCatalogFile(t, filepath.Join(root, "Other/nvkectl/contract.yaml"), shippedContract(t))
		}},
		{"invalid-suite-name", func(t *testing.T, root string) {
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/Other.yaml"), shippedContract(t))
		}},
		{"empty-repository", func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, "other"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty-suite-group", func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, "nvke/empty"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty-catalog", func(t *testing.T, root string) {
			if err := os.RemoveAll(filepath.Join(root, "nvke")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := registrationFixture(t)
			tc.mutate(t, root)
			_, err := LoadRegistrations(t.Context(), root)
			catalogCode(t, err, e.CodeUsage)
		})
	}
}

func TestRegistrationsRefuseMissingRootAndCancellation(t *testing.T) {
	_, err := LoadRegistrations(t.Context(), filepath.Join(t.TempDir(), "missing"))
	catalogCode(t, err, e.CodeUsage)
	file := filepath.Join(t.TempDir(), "file")
	writeCatalogFile(t, file, []byte("x"))
	_, err = LoadRegistrations(t.Context(), file)
	catalogCode(t, err, e.CodeUsage)
	_, err = LoadRegistrations(t.Context(), "")
	catalogCode(t, err, e.CodeUsage)
	_, err = LoadRegistrations(testutil.NilContext(), shippedRegistrations)
	catalogCode(t, err, e.CodeUsage)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = LoadRegistrations(canceled, shippedRegistrations)
	catalogCode(t, err, e.CodeTimeout)
}

// References name declared parameters, in command, acquisition and
// environment values alike, and may sit inside a longer value.
func TestRegistrationParameterReferences(t *testing.T) {
	for _, tc := range []struct {
		name, old, replacement string
		valid                  bool
	}{
		{"command", "  - --no-print-directory\n", "  - -e2e.versions=cli=${inputs.executable.version},kube=${parameters.kube}\n", true},
		{"environment", "${inputs.executable.path}", "${parameters.kube}", true},
		{"acquisition", "command: [go, mod, download]", "command: [go, mod, '${parameters.kube}']", true},
		{"repeated", "  - --no-print-directory\n", "  - ${parameters.kube}${parameters.kube}\n", true},
		{"other", "  - --no-print-directory\n", "  - ${parameters.stage}\n", false},
		{"form", "  - --no-print-directory\n", "  - ${parameters.kube.value}\n", false},
		{"unclosed", "  - --no-print-directory\n", "  - ${parameters.kube\n", false},
		{"scope", "  - --no-print-directory\n", "  - ${parameter.kube}\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := shippedContract(t)
			if !bytes.Contains(raw, []byte(tc.old)) || !bytes.HasSuffix(raw, []byte("\n")) {
				t.Fatalf("fixture no longer contains %q", tc.old)
			}
			raw = append(bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1), "parameters:\n  kube: {default: '1.36'}\n"...)
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
			_, err := LoadRegistrations(t.Context(), root)
			if tc.valid && err != nil {
				t.Fatal(err)
			}
			if !tc.valid {
				catalogCode(t, err, e.CodeUsage)
			}
		})
	}
}

// literalBindings declares n environment bindings of size bytes each.
func literalBindings(n, size int) string {
	var text strings.Builder
	for i := range n {
		fmt.Fprintf(&text, "  LITERAL_%d: %s\n", i, strings.Repeat("v", size))
	}
	return text.String()
}

// declaredParameters declares n parameters without defaults.
func declaredParameters(n int) string {
	var text strings.Builder
	text.WriteString("parameters:\n")
	for i := range n {
		fmt.Fprintf(&text, "  p%d: {}\n", i)
	}
	return text.String()
}

// registrationText returns the shipped contract rewritten for id.
func registrationText(t *testing.T, id string) string {
	t.Helper()
	return strings.Replace(string(shippedContract(t)), "id: nvke/nvkectl/contract", "id: "+id, 1)
}

// catalogMessage requires a coded refusal that names the intended rule.
func catalogMessage(t *testing.T, err error, code e.Code, rule string) {
	t.Helper()
	catalogCode(t, err, code)
	if !strings.Contains(err.Error(), rule) {
		t.Fatalf("expected refusal for %q, got %v", rule, err)
	}
}

func TestRegistrationsCatalogBounds(t *testing.T) {
	for _, tc := range []struct {
		name, rule string
		mutate     func(*testing.T, string)
	}{
		{"directory-entries", "entry limit", func(t *testing.T, root string) {
			for i := 0; i <= maxRegistrationDirectoryEntries; i++ {
				id := fmt.Sprintf("nvke/many/s%d", i)
				writeCatalogFile(t, filepath.Join(root, id+".yaml"), []byte(registrationText(t, id)))
			}
		}},
		{"registrations", "registration limit", func(t *testing.T, root string) {
			for i := 0; i < maxRegistrations; i++ {
				id := fmt.Sprintf("nvke/g%d/s%d", i%2, i)
				writeCatalogFile(t, filepath.Join(root, id+".yaml"), []byte(registrationText(t, id)))
			}
		}},
		{"catalog-bytes", "byte limit", func(t *testing.T, root string) {
			for i := 0; i <= maxRegistrationCatalogBytes/maxRegistrationBytes; i++ {
				id := fmt.Sprintf("nvke/large/s%d", i)
				text := registrationText(t, id)
				text += "#" + strings.Repeat(" ", maxRegistrationBytes-len(text)-3) + "\n"
				writeCatalogFile(t, filepath.Join(root, id+".yaml"), []byte(text))
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := registrationFixture(t)
			tc.mutate(t, root)
			_, err := LoadRegistrations(t.Context(), root)
			catalogMessage(t, err, e.CodeUsage, tc.rule)
		})
	}
}

func TestRegistrationFieldBounds(t *testing.T) {
	repeat := func(n int, line func(int) string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(line(i))
		}
		return b.String()
	}
	for _, tc := range []struct{ name, old, replacement, rule string }{
		{"inputs", "inputs:\n", "inputs:\n" + repeat(64, func(i int) string {
			return fmt.Sprintf("  r%d:\n    output: nvkectl\n    component: nvkectl\n    format: executable\n", i)
		}), "1..64 input roles"},
		{"command-arguments", "  - --no-print-directory\n", repeat(256, func(int) string { return "  - x\n" }), "command requires"},
		{"acquisition-arguments", "command: [go, mod, download]", "command: [go" + repeat(256, func(int) string { return ", x" }) + "]", "acquisition command requires"},
		{"environment-bindings", "environment:\n", "environment:\n" + repeat(255, func(i int) string { return fmt.Sprintf("  E%d: x\n", i) }), "256 bindings"},
		{"platforms", "platforms: [linux/amd64, linux/arm64]", "platforms: [linux/amd64, linux/arm64" + repeat(63, func(i int) string { return fmt.Sprintf(", linux/a%d", i) }) + "]", "requires.platforms"},
		{"required-packages", "requiredPackages: [command-line-arguments]", "requiredPackages: [command-line-arguments" + repeat(64, func(i int) string { return fmt.Sprintf(", p%d", i) }) + "]", "requiredPackages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := shippedContract(t)
			if !bytes.Contains(raw, []byte(tc.old)) {
				t.Fatalf("fixture no longer contains %q", tc.old)
			}
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1))
			_, err := LoadRegistrations(t.Context(), root)
			catalogMessage(t, err, e.CodeUsage, tc.rule)
		})
	}
}

// With several invalid bindings, the refusal names the first in sorted order.
func TestRegistrationEnvironmentRefusalDeterministic(t *testing.T) {
	raw := bytes.Replace(shippedContract(t), []byte("environment:\n"), []byte("environment:\n  E: ${x}\n  D: ${x}\n  C: ${x}\n  B: ${x}\n  A: ${x}\n"), 1)
	root := registrationFixture(t)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	for range 20 {
		_, err := LoadRegistrations(t.Context(), root)
		catalogMessage(t, err, e.CodeUsage, `binding "A"`)
	}
}

// goTestJSONResults is the shipped contract suite's results declaration.
const goTestJSONResults = "results:\n  interpreter: go-test-json/v1\n  goTestJSON:\n    requiredPackages: [command-line-arguments]\n"

// junitXMLResults declares junit-xml/v1 reading the named report, given as YAML.
func junitXMLResults(report string) string {
	return "results:\n  interpreter: junit-xml/v1\n  junitXML:\n    report: " + report + "\n"
}

// withResultInterpreter registers a result interpreter for one test.
func withResultInterpreter(t *testing.T, name string, interpreter resultInterpreter) {
	t.Helper()
	saved := resultInterpreters
	resultInterpreters = maps.Clone(saved)
	resultInterpreters[name] = interpreter
	t.Cleanup(func() { resultInterpreters = saved })
}

// Loading accepts exactly the registered interpreters, each with only its own
// settings, checked by that interpreter.
func TestRegistrationResultInterpreters(t *testing.T) {
	const goTestJSON = "  interpreter: go-test-json/v1\n  goTestJSON:\n    requiredPackages: [command-line-arguments]\n"
	rejectSettings := errors.New("settings rejected")
	for _, tc := range []struct {
		name, replacement string
		check             error
		loads             bool
	}{
		{"registered-without-settings", "  interpreter: test-report/v1\n", nil, true},
		{"another-interpreters-settings", "  interpreter: test-report/v1\n  goTestJSON:\n    requiredPackages: [command-line-arguments]\n", nil, false},
		{"junit-xml-settings", "  interpreter: test-report/v1\n  junitXML:\n    report: site.xml\n", nil, false},
		{"settings-check-fails", "  interpreter: test-report/v1\n", rejectSettings, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withResultInterpreter(t, "test-report/v1", resultInterpreter{
				check:  func(Results) error { return tc.check },
				decide: func(context.Context, io.Reader, Results) (verdict, error) { return verdict{}, nil },
			})
			raw := shippedContract(t)
			if !bytes.Contains(raw, []byte(goTestJSON)) {
				t.Fatalf("fixture no longer contains %q", goTestJSON)
			}
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(goTestJSON), []byte(tc.replacement), 1))
			list, err := LoadRegistrations(t.Context(), root)
			if !tc.loads {
				catalogCode(t, err, e.CodeUsage)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if results := list.List()[1].Results; results == nil || results.Interpreter != "test-report/v1" {
				t.Fatalf("results %+v", results)
			}
		})
	}
}

// requireSkipsExactly checks the CLI suite's last Make argument: its -skip
// pattern, quoted for the shell and with $ doubled for Make as the upstream
// recipe expands GO_TEST_FLAGS unquoted, excludes exactly the skipped names.
func requireSkipsExactly(t *testing.T, argument string, skipped, selected []string) {
	t.Helper()
	const prefix = "GO_TEST_FLAGS=-count=1 -timeout=15m -json '-skip="
	// Make expands a single $ before the quote to nothing, unanchoring the pattern.
	if !strings.HasPrefix(argument, prefix) || !strings.HasSuffix(argument, ")$$'") || strings.Count(argument, "'") != 2 {
		t.Fatalf("shipped CLI suite does not exclude its loopback-only tests: %q", argument)
	}
	expression := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(argument, prefix), "'"), "$$", "$")
	quoted := make([]string, len(skipped))
	for i, name := range skipped {
		quoted[i] = regexp.QuoteMeta(name)
	}
	if want := "^(" + strings.Join(quoted, "|") + ")$"; expression != want {
		t.Fatalf("skip pattern %s, want exactly %s", expression, want)
	}
	pattern, err := regexp.Compile(expression)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range skipped {
		if !pattern.MatchString(name) {
			t.Fatalf("%s is not skipped by %s", name, pattern)
		}
	}
	for _, name := range selected {
		if pattern.MatchString(name) {
			t.Fatalf("%s is skipped by %s", name, pattern)
		}
	}
}
