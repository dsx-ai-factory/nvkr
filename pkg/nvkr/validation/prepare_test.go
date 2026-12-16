// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// selectionFixture adds a suite group that names no artifact beside the shipped suites.
func selectionFixture(t *testing.T) string {
	t.Helper()
	root := registrationFixture(t)
	for _, id := range []string{"nvke/e2e/bootstrap", "nvke/nvkectl/nvkectl"} {
		raw := bytes.ReplaceAll(shippedContract(t), []byte("id: nvke/nvkectl/contract"), []byte("id: "+id))
		writeCatalogFile(t, filepath.Join(root, id+".yaml"), raw)
	}
	return root
}

func preparedIDs(p *PreparedValidation) string {
	var ids []string
	for _, suite := range p.Suites() {
		ids = append(ids, suite.ID)
	}
	return strings.Join(ids, ",")
}

func TestPrepareSelectionOrderAndDeduplication(t *testing.T) {
	root := selectionFixture(t)
	for _, tc := range []struct {
		name       string
		selections []string
		want       string
	}{
		{"exact", []string{"nvke/nvkectl/contract"}, "nvke/nvkectl/contract"},
		{"user-order", []string{"nvke/nvkectl/contract", "nvke/nvkectl/cli"}, "nvke/nvkectl/contract,nvke/nvkectl/cli"},
		{"suite-group", []string{"nvke/nvkectl"}, "nvke/nvkectl/cli,nvke/nvkectl/contract,nvke/nvkectl/nvkectl"},
		{"repository", []string{"nvke"}, "nvke/e2e/bootstrap,nvke/nvkectl/cli,nvke/nvkectl/contract,nvke/nvkectl/nvkectl"},
		{"exact-then-parent", []string{"nvke/nvkectl/contract", "nvke"}, "nvke/nvkectl/contract,nvke/e2e/bootstrap,nvke/nvkectl/cli,nvke/nvkectl/nvkectl"},
		{"parent-then-exact", []string{"nvke", "nvke/nvkectl/cli"}, "nvke/e2e/bootstrap,nvke/nvkectl/cli,nvke/nvkectl/contract,nvke/nvkectl/nvkectl"},
		{"repeated-segment-name", []string{"nvke/nvkectl/nvkectl"}, "nvke/nvkectl/nvkectl"},
		{"repeated", []string{"nvke/nvkectl/cli", "nvke/nvkectl/cli"}, "nvke/nvkectl/cli"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Prepare(t.Context(), root, tc.selections, "local", nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := preparedIDs(p); got != tc.want {
				t.Fatalf("selected %s, want %s", got, tc.want)
			}
			if p.Environment() != "local" {
				t.Fatal(p.Environment())
			}
		})
	}
}

func TestPrepareRefusesSelections(t *testing.T) {
	root := selectionFixture(t)
	for _, tc := range []struct {
		name       string
		selections []string
		code       e.Code
	}{
		{"none", nil, e.CodeUsage},
		{"empty", []string{""}, e.CodeUsage},
		{"trailing-slash", []string{"nvke/"}, e.CodeUsage},
		{"empty-segment", []string{"nvke//cli"}, e.CodeUsage},
		{"uppercase", []string{"NVKE"}, e.CodeUsage},
		{"too-deep", []string{"nvke/nvkectl/contract/extra"}, e.CodeUsage},
		{"unknown-suite", []string{"nvke/nvkectl/missing"}, e.CodeUnsupported},
		{"unknown-parent", []string{"other"}, e.CodeUnsupported},
		{"unknown-after-valid", []string{"nvke/nvkectl/cli", "nvke/missing"}, e.CodeUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Prepare(t.Context(), root, tc.selections, "local", nil)
			catalogCode(t, err, tc.code)
			if p != nil {
				t.Fatal("refusal returned a prepared validation")
			}
		})
	}
}

// Any Definition output name is one file name, so it can be staged.
func TestPrepareAdmitsDefinitionOutputNames(t *testing.T) {
	for _, output := range []string{"nvkectl.v2", "nvke_cli", "a"} {
		root := selectionFixture(t)
		writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(shippedContract(t), []byte("output: nvkectl"), []byte("output: "+output), 1))
		if _, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil); err != nil {
			t.Fatalf("output %q refused: %v", output, err)
		}
	}
}

func TestPrepareAdmitsEnvironmentAndExecutorRequirements(t *testing.T) {
	for _, tc := range []struct {
		name, environment, old, replacement string
		code                                e.Code
	}{
		{"no-environment", "", "", "", e.CodeUsage},
		{"unknown-environment", "forge", "", "", e.CodeUnsupported},
		{"unmet-capability", "local", "capabilities: [docker]", "capabilities: [docker, bare-metal]", e.CodeEngineCapability},
		{"unsupported-platform", "local", "platforms: [linux/amd64, linux/arm64]", "platforms: [linux/amd64, darwin/arm64]", e.CodeEngineCapability},
		{"unsupported-format", "local", "format: executable", "format: helm-oci", e.CodeEngineCapability},
		// The executor stages each input as /inputs/<role>/<output>.
		{"unstageable-output-name", "local", "output: nvkectl", "output: bin/nvkectl", e.CodeEngineCapability},
		{"unstageable-output-dots", "local", "output: nvkectl", "output: ..", e.CodeEngineCapability},
		{"unstageable-output-hidden", "local", "output: nvkectl", "output: .nvkectl", e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := selectionFixture(t)
			if tc.old != "" {
				raw := shippedContract(t)
				if !bytes.Contains(raw, []byte(tc.old)) {
					t.Fatalf("fixture no longer contains %q", tc.old)
				}
				writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1))
			}
			p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl"}, tc.environment, nil)
			catalogCode(t, err, tc.code)
			if p != nil {
				t.Fatal("refusal returned a prepared validation")
			}
			// Only selected suites are admitted; an unselected suite cannot block another.
			if tc.old != "" {
				if _, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/cli"}, tc.environment, nil); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Admission is not specific to a component: an executable of any component is admitted.
func TestPrepareAdmitsAnyComponent(t *testing.T) {
	root := selectionFixture(t)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(shippedContract(t), []byte("component: nvkectl"), []byte("component: kubectl"), 1))
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	if input := p.Suites()[0].Inputs["executable"]; input.Component != "kubectl" {
		t.Fatalf("input %+v", input)
	}
}

// With several unsupported roles, the refusal names the first in sorted order.
func TestPrepareAdmissionRefusalDeterministic(t *testing.T) {
	roles := "inputs:\n"
	for _, role := range []string{"e", "d", "c", "b", "a"} {
		roles += "  " + role + ":\n    output: nvkectl\n    component: kubectl\n    format: helm-oci\n"
	}
	raw := bytes.Replace(shippedContract(t), []byte("inputs:\n"), []byte(roles), 1)
	root := selectionFixture(t)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	for range 20 {
		_, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
		catalogCode(t, err, e.CodeEngineCapability)
		if !strings.Contains(err.Error(), `role "a"`) {
			t.Fatalf("refusal named another role: %v", err)
		}
	}
}

func TestPrepareFreezesSelectedDocuments(t *testing.T) {
	root := selectionFixture(t)
	path := filepath.Join(root, "nvke/nvkectl/contract.yaml")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(original)
	suites := p.Suites()
	if len(suites) != 1 || suites[0].DocumentSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("unexpected frozen suites: %+v", suites)
	}
	writeCatalogFile(t, path, bytes.Replace(original, []byte("timeout: 30m"), []byte("timeout: 1m"), 1))
	suites[0].Command[0] = "poison"
	suites[0].Inputs["executable"] = RegistrationInput{Output: "poison"}
	again := p.Suites()
	if again[0].Timeout != "30m" || again[0].Command[0] != "make" || again[0].Inputs["executable"].Output != "nvkectl" ||
		again[0].DocumentSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("prepared validation changed after preparation: %+v", again[0])
	}
}

func TestPrepareContextAdmission(t *testing.T) {
	root := selectionFixture(t)
	_, err := Prepare(testutil.NilContext(), root, []string{"nvke"}, "local", nil)
	catalogCode(t, err, e.CodeUsage)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Prepare(canceled, root, []string{"nvke"}, "local", nil)
	catalogCode(t, err, e.CodeTimeout)
}

// parameterFixture declares stage, dryRun and kube on the contract suite and
// stage, with another default, on the cli suite.
func parameterFixture(t *testing.T) string {
	t.Helper()
	root := registrationFixture(t)
	declareParameters(t, root, "nvke/nvkectl/contract", "parameters:\n  stage: {default: full}\n  dryRun: {default: 'false'}\n  kube: {}\n")
	declareParameters(t, root, "nvke/nvkectl/cli", "parameters:\n  stage: {default: quick}\n")
	return root
}

func suiteParameters(t *testing.T, p *PreparedValidation) map[string]map[string]string {
	t.Helper()
	values := map[string]map[string]string{}
	for _, suite := range p.Suites() {
		values[suite.ID] = suite.ParameterValues
	}
	return values
}

// Each selected suite receives only the names it declares, supplied or
// defaulted; the empty string is a value.
func TestPrepareResolvesParameters(t *testing.T) {
	root := parameterFixture(t)
	for _, tc := range []struct {
		name       string
		selections []string
		supplied   []ParameterValue
		want       map[string]map[string]string
	}{
		{"defaults", bothSuites, []ParameterValue{{Name: "kube", Value: "1.36"}}, map[string]map[string]string{
			"nvke/nvkectl/contract": {"stage": "full", "dryRun": "false", "kube": "1.36"}, "nvke/nvkectl/cli": {"stage": "quick"}}},
		{"supplied-to-every-declaring-suite", bothSuites, []ParameterValue{{Name: "stage", Value: "bootstrap"}, {Name: "kube", Value: "1.36"}},
			map[string]map[string]string{"nvke/nvkectl/contract": {"stage": "bootstrap", "dryRun": "false", "kube": "1.36"}, "nvke/nvkectl/cli": {"stage": "bootstrap"}}},
		{"empty-value", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: ""}, {Name: "dryRun", Value: "true"}},
			map[string]map[string]string{"nvke/nvkectl/contract": {"stage": "full", "dryRun": "true", "kube": ""}}},
		{"verbatim", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: "a=b,c ${inputs.executable.path} é"}},
			map[string]map[string]string{"nvke/nvkectl/contract": {"stage": "full", "dryRun": "false", "kube": "a=b,c ${inputs.executable.path} é"}}},
		{"longest-value", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: strings.Repeat("v", 4096)}},
			map[string]map[string]string{"nvke/nvkectl/contract": {"stage": "full", "dryRun": "false", "kube": strings.Repeat("v", 4096)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Prepare(t.Context(), root, tc.selections, "local", tc.supplied)
			if err != nil {
				t.Fatal(err)
			}
			if got := suiteParameters(t, p); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parameters %v, want %v", got, tc.want)
			}
		})
	}
	// A suite that declares none receives none.
	p, err := Prepare(t.Context(), selectionFixture(t), []string{"nvke/nvkectl/cli"}, "local", nil)
	if err != nil || p.Suites()[0].ParameterValues != nil {
		t.Fatalf("undeclared parameters received: %v %v", err, p)
	}
	// Prepared values are detached from the caller's copy.
	p, err = Prepare(t.Context(), root, []string{"nvke/nvkectl/cli"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Suites()[0].ParameterValues["stage"] = "changed"
	if p.Suites()[0].ParameterValues["stage"] != "quick" {
		t.Fatal("prepared parameter values are shared with callers")
	}
}

// Refusals name the parameter and never repeat its value.
func TestPrepareRefusesParameters(t *testing.T) {
	root := parameterFixture(t)
	// tool names the program; a literal or an input path beside it is never empty.
	for id, change := range map[string]func(string) string{
		"nvke/nvkectl/tool": func(raw string) string {
			return strings.Replace(raw, "command:\n  - make\n", "command:\n  - ${parameters.tool}${parameters.tool}\n", 1)
		},
		"nvke/nvkectl/fetch": func(raw string) string {
			return strings.Replace(raw, "command: [go, mod, download]", "command: ['${parameters.tool}', mod, download]", 1)
		},
		"nvke/nvkectl/literal": func(raw string) string {
			return strings.Replace(raw, "command:\n  - make\n", "command:\n  - make${parameters.tool}\n", 1)
		},
	} {
		writeCatalogFile(t, filepath.Join(root, id+".yaml"), []byte(change(registrationText(t, id))+"parameters:\n  tool: {}\n"))
	}
	if _, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/literal"}, "local", []ParameterValue{{Name: "tool", Value: ""}}); err != nil {
		t.Fatal(err)
	}
	const secret = "s3cr3t-value"
	for _, tc := range []struct {
		name       string
		selections []string
		supplied   []ParameterValue
		rule       string
	}{
		{"undeclared", bothSuites, []ParameterValue{{Name: "kube", Value: "1.36"}, {Name: "dryrun", Value: secret}}, `parameter "dryrun"`},
		// dryRun is declared, but not by the selected suite.
		{"declared-by-unselected-suite", []string{"nvke/nvkectl/cli"}, []ParameterValue{{Name: "dryRun", Value: secret}}, `parameter "dryRun"`},
		{"missing", []string{"nvke/nvkectl/contract"}, nil, `requires parameter "kube"`},
		{"twice", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: "1"}, {Name: "kube", Value: secret}}, `parameter "kube" is given more than once`},
		{"name-empty", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "", Value: secret}}, "parameter names"},
		{"name-form", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "dry-run", Value: secret}}, "parameter names"},
		{"value-nul", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: secret + "\x00"}}, `parameter "kube" value`},
		{"value-newline", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: secret + "\nforged line"}}, `parameter "kube" value`},
		{"value-bidi", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: secret + "\u202e"}}, `parameter "kube" value`},
		{"value-utf8", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: secret + "\xff"}}, `parameter "kube" value`},
		{"value-long", []string{"nvke/nvkectl/contract"}, []ParameterValue{{Name: "kube", Value: secret + strings.Repeat("v", 4097-len(secret))}}, `parameter "kube" value`},
		// The isolated command refuses an empty program, so the refusal comes before any build.
		{"empty-program", []string{"nvke/nvkectl/tool"}, []ParameterValue{{Name: "tool", Value: ""}}, "without a program"},
		{"empty-acquisition-program", []string{"nvke/nvkectl/fetch"}, []ParameterValue{{Name: "tool", Value: ""}}, "without a program"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Prepare(t.Context(), root, tc.selections, "local", tc.supplied)
			catalogMessage(t, err, e.CodeUsage, tc.rule)
			if p != nil || strings.Contains(err.Error(), secret) {
				t.Fatalf("refusal returned a validation or repeated the value: %v", err)
			}
		})
	}
}

// A quoted date default reaches the suite exactly as written.
func TestPrepareKeepsQuotedDateDefaults(t *testing.T) {
	root := registrationFixture(t)
	declareParameters(t, root, "nvke/nvkectl/cli", "parameters:\n  since: {default: '2026-12-15'}\n  until: {default: !!str 2026-12-16}\n")
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/cli"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Suites()[0].ParameterValues; !reflect.DeepEqual(got, map[string]string{"since": "2026-12-15", "until": "2026-12-16"}) {
		t.Fatalf("defaults %v", got)
	}
}

// Once parameters are replaced, every argument and environment binding, and
// each command with the environment, must still fit a process launch; that is
// known before any build. repeated is 33 references to kube.
func TestPrepareRefusesLaunchesOverTheArgumentLimit(t *testing.T) {
	repeated := strings.Repeat("${parameters.kube}", 33)
	for _, tc := range []struct {
		name, old, replacement, value string
		code                          e.Code
	}{
		// 33 values of 3971 bytes and 28 literal bytes are exactly the limit.
		{"argument-at-limit", "  - --no-print-directory\n", "  - " + repeated + strings.Repeat("x", 28) + "\n", strings.Repeat("v", 3971), ""},
		{"argument-over-limit", "  - --no-print-directory\n", "  - " + repeated + strings.Repeat("x", 29) + "\n", strings.Repeat("v", 3971), e.CodeUsage},
		{"environment-over-limit", "${inputs.executable.path}", repeated + strings.Repeat("x", 29), strings.Repeat("v", 3971), e.CodeUsage},
		{"acquisition-over-limit", "command: [go, mod, download]", "command: [go, mod, '" + repeated + strings.Repeat("x", 29) + "']", strings.Repeat("v", 3971), e.CodeUsage},
		// The program reaches the engine as one --entrypoint=<program> argument,
		// so its limit is 13 bytes lower, in either command.
		{"program-at-limit", "  - make\n", "  - " + repeated + strings.Repeat("x", 15) + "\n", strings.Repeat("v", 3971), ""},
		{"program-over-limit", "  - make\n", "  - " + repeated + strings.Repeat("x", 16) + "\n", strings.Repeat("v", 3971), e.CodeUsage},
		{"acquisition-program-at-limit", "command: [go, mod, download]", "command: ['" + repeated + strings.Repeat("x", 15) + "', mod, download]", strings.Repeat("v", 3971), ""},
		{"acquisition-program-over-limit", "command: [go, mod, download]", "command: ['" + repeated + strings.Repeat("x", 16) + "', mod, download]", strings.Repeat("v", 3971), e.CodeUsage},
		// Three arguments under the per-argument limit together exceed the launch budget.
		{"launch-over-budget", "  - --no-print-directory\n", strings.Repeat("  - "+strings.Repeat("${parameters.kube}", 22)+"\n", 3), strings.Repeat("v", 4096), e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := registrationFixture(t)
			raw := shippedContract(t)
			if !bytes.Contains(raw, []byte(tc.old)) {
				t.Fatalf("fixture no longer contains %q", tc.old)
			}
			raw = append(bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1), "parameters:\n  kube: {}\n"...)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
			// The registration alone fits; only its parameter value overflows the launch.
			if _, err := LoadRegistrations(t.Context(), root); err != nil {
				t.Fatal(err)
			}
			_, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", []ParameterValue{{Name: "kube", Value: tc.value}})
			if tc.code == "" && err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				catalogMessage(t, err, tc.code, "once references are replaced")
			}
		})
	}
}
