// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func encodedPlan(t *testing.T, targets ...Target) (Plan, []byte) {
	t.Helper()
	plan := Plan{SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone, Release: ReleaseRef{Reference: reference}, Targets: targets}
	raw, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return plan, raw
}

// A plan decodes to the plan Encode wrote, and its targets are found by id.
func TestDecodePlanReadsWhatEncodeWrites(t *testing.T) {
	plan, raw := encodedPlan(t, runnable("p", "e2e/a"), runnable("p", "e2e/b"))
	decoded, err := DecodePlan(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, plan) {
		t.Fatalf("decoded %+v, want %+v", decoded, plan)
	}
	again, err := decoded.Encode()
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("re-encoding changed the plan: %v", err)
	}
	if target, ok := decoded.Target("e2e/b"); !ok || target.ID != "e2e/b" || target.Executor != ExecutorNVKEE2EGoTest {
		t.Fatalf("target %+v %v", target, ok)
	}
	if _, ok := decoded.Target("e2e/c"); ok {
		t.Fatal("found a target the plan does not list")
	}
}

func TestDecodePlanReadsAPlanWithNoTargets(t *testing.T) {
	_, raw := encodedPlan(t)
	decoded, err := DecodePlan(raw)
	if err != nil || len(decoded.Targets) != 0 {
		t.Fatalf("%+v %v", decoded, err)
	}
	// Encode writes no targets as a list, so null is not its encoding.
	null := strings.Replace(string(raw), `"targets":[]`, `"targets":null`, 1)
	if null == string(raw) {
		t.Fatal("the plan has no empty target list")
	}
	if _, err := DecodePlan([]byte(null)); err == nil || codeOf(t, err) != e.CodeVerifyFailed {
		t.Fatalf("%v", err)
	}
}

// Only the bytes Encode writes decode, and a plan Validate refuses keeps its
// code, so a reader acts on exactly the plan it checked.
func TestDecodePlanRefuses(t *testing.T) {
	_, raw := encodedPlan(t, runnable("p", "e2e/a"), runnable("p", "e2e/b"))
	text := string(raw)
	replace := func(old, replacement string) string {
		if !strings.Contains(text, old) {
			t.Fatalf("the plan lacks %q", old)
		}
		return strings.Replace(text, old, replacement, 1)
	}
	for _, tc := range []struct {
		name, raw string
		code      e.Code
	}{
		{"no final newline", strings.TrimSuffix(text, "\n"), e.CodeVerifyFailed},
		{"two final newlines", text + "\n", e.CodeVerifyFailed},
		{"a space between members", replace(`","`, `", "`), e.CodeVerifyFailed},
		{"members out of order", strings.Replace(replace(`,"schemaVersion":"`+SchemaVersion+`"`, ""),
			`{"qualificationAuthority"`, `{"schemaVersion":"`+SchemaVersion+`","qualificationAuthority"`, 1), e.CodeVerifyFailed},
		{"a member left out", replace(`"qualificationAuthority":"none",`, ""), e.CodeVerifyFailed},
		{"an unknown member", replace(`{"qualificationAuthority"`, `{"other":1,"qualificationAuthority"`), e.CodeVerifyFailed},
		{"a repeated member", replace(`"qualificationAuthority":"none"`, `"qualificationAuthority":"none","qualificationAuthority":"none"`), e.CodeVerifyFailed},
		{"a second document", text + "{}\n", e.CodeVerifyFailed},
		{"an array", "[]\n", e.CodeVerifyFailed},
		{"not JSON", "plan\n", e.CodeVerifyFailed},
		{"empty", "", e.CodeVerifyFailed},
		{"a later schema", replace(SchemaVersion, "nvkr.dev/validation-plan/v2"), e.CodeUnsupported},
		// A later schema with a member this version does not know is still unsupported,
		// which shows the version is read before this version's decoding.
		{"a later schema with a new member", strings.Replace(replace(SchemaVersion, "nvkr.dev/validation-plan/v2"),
			`{"qualificationAuthority"`, `{"planHints":{},"qualificationAuthority"`, 1), e.CodeUnsupported},
		// The framing is checked before the version, so a later schema that is not
		// framed as Encode frames a plan is malformed, not unsupported.
		{"a later schema with no final newline", strings.TrimSuffix(replace(SchemaVersion, "nvkr.dev/validation-plan/v2"), "\n"), e.CodeVerifyFailed},
		{"null", "null\n", e.CodeVerifyFailed},
		{"a repeated schema version", replace(`"schemaVersion":"`+SchemaVersion+`"`,
			`"schemaVersion":"`+SchemaVersion+`","schemaVersion":"nvkr.dev/validation-plan/v2"`), e.CodeVerifyFailed},
		{"a schema version that is not a string", replace(`"schemaVersion":"`+SchemaVersion+`"`, `"schemaVersion":1`), e.CodeVerifyFailed},
		// Only the exact member names the version, so a case variant of it does not
		// change the code, whichever comes first.
		{"a case variant of the schema version after it", replace(`"schemaVersion":"`+SchemaVersion+`"`,
			`"schemaVersion":"`+SchemaVersion+`","SCHEMAVERSION":"nvkr.dev/validation-plan/v2"`), e.CodeVerifyFailed},
		{"a case variant of the schema version before it", replace(`{"qualificationAuthority"`,
			`{"SCHEMAVERSION":"nvkr.dev/validation-plan/v2","qualificationAuthority"`), e.CodeVerifyFailed},
		{"a null schema version", replace(`"schemaVersion":"`+SchemaVersion+`"`, `"schemaVersion":null`), e.CodeVerifyFailed},
		{"no schema", replace(`"schemaVersion":"`+SchemaVersion+`",`, ""), e.CodeUnsupported},
		{"targets out of id order", replace(`"id":"e2e/a"`, `"id":"e2e/z"`), e.CodeUsage},
		{"qualification authority", replace(`"qualificationAuthority":"none"`, `"qualificationAuthority":"release"`), e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodePlan([]byte(tc.raw))
			if err == nil {
				t.Fatal("decoded")
			}
			if code := codeOf(t, err); code != tc.code {
				t.Fatalf("code %s, want %s: %v", code, tc.code, err)
			}
		})
	}
}

// A canonical plan over the bound is refused for its size before it is decoded.
func TestDecodePlanRefusesACanonicalPlanOverTheBound(t *testing.T) {
	big := runnable("p", "e2e/a")
	big.Inputs.TestParams = map[string]string{"k": strings.Repeat("a", MaxPlanBytes)}
	plan := Plan{SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone, Release: ReleaseRef{Reference: reference}, Targets: []Target{big}}
	body, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	_, err = DecodePlan(append(body, '\n'))
	if err == nil || codeOf(t, err) != e.CodeVerifyFailed || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("%v", err)
	}
}

// The writer refuses a plan the reader would refuse for its size: a plan of
// exactly MaxPlanBytes, its final newline included, is written and decodes, and
// one byte more is not written.
func TestEncodeAndDecodeAgreeOnTheSizeBound(t *testing.T) {
	sized := func(valueBytes int) Plan {
		target := runnable("p", "e2e/a")
		target.Inputs.TestParams = map[string]string{"k": strings.Repeat("a", valueBytes)}
		return Plan{SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone, Release: ReleaseRef{Reference: reference}, Targets: []Target{target}}
	}
	probe, err := sized(0).Encode()
	if err != nil {
		t.Fatal(err)
	}
	fits := MaxPlanBytes - len(probe)
	raw, err := sized(fits).Encode()
	if err != nil || len(raw) != MaxPlanBytes {
		t.Fatalf("a plan of %d bytes: %v", len(raw), err)
	}
	if _, err := DecodePlan(raw); err != nil {
		t.Fatal(err)
	}
	_, err = sized(fits + 1).Encode()
	if err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("a plan one byte over the bound: %v", err)
	}
}
