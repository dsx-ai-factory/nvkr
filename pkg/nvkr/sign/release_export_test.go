// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const releaseExportGolden = `{"_type":"https://in-toto.io/Statement/v1","predicate":{"attempt":"1","release":"ghcr.io/example/releases@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","run":"https://github.com/example/repo/actions/runs/123","schema":"sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","spec":"sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"},"predicateType":"https://nvkr.dev/release-export/v1","subject":[{"digest":{"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"name":"nvke-install.yaml"}]}`

func validReleaseExportStatement() ReleaseExportStatement {
	return ReleaseExportStatement{
		Type:          releaseExportStatementType,
		Subject:       []ReleaseExportSubject{{Name: "nvke-install.yaml", Digest: ReleaseExportSHA256{SHA256: strings.Repeat("a", 64)}}},
		PredicateType: ReleaseExportPredicateType,
		Predicate: ReleaseExportPredicate{
			Release: "ghcr.io/example/releases@sha256:" + strings.Repeat("b", 64),
			Run:     "https://github.com/example/repo/actions/runs/123",
			Attempt: "1",
			Spec:    "sha256:" + strings.Repeat("c", 64),
			Schema:  "sha256:" + strings.Repeat("d", 64),
		},
	}
}

func TestReleaseExportCanonicalGolden(t *testing.T) {
	raw, digest, err := validReleaseExportStatement().Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != releaseExportGolden {
		t.Fatalf("canonical bytes = %s, want %s", raw, releaseExportGolden)
	}
	const wantDigest = "sha256:20dcdb2146d43c77674ef64ce5e1d16e3e871654708750c68d8d0fea486f84e0"
	if digest != wantDigest {
		t.Fatalf("canonical digest = %q, want %q", digest, wantDigest)
	}
}

func TestReleaseExportDigestBindsSubject(t *testing.T) {
	_, original, err := validReleaseExportStatement().Canonical()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*ReleaseExportStatement)
	}{
		{"name", func(s *ReleaseExportStatement) { s.Subject[0].Name = "other.yaml" }},
		{"digest", func(s *ReleaseExportStatement) { s.Subject[0].Digest.SHA256 = strings.Repeat("e", 64) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statement := validReleaseExportStatement()
			tc.mutate(&statement)
			_, digest, err := statement.Canonical()
			if err != nil {
				t.Fatal(err)
			}
			if digest == original {
				t.Fatal("changed subject retained the original digest")
			}
		})
	}
}

func invalidReleaseExportStatements() []struct {
	name   string
	mutate func(*ReleaseExportStatement)
} {
	return []struct {
		name   string
		mutate func(*ReleaseExportStatement)
	}{
		{"wrong type", func(s *ReleaseExportStatement) { s.Type = "https://in-toto.io/Statement/v0.1" }},
		{"other predicate", func(s *ReleaseExportStatement) { s.PredicateType = ReleaseManifestPredicateType }},
		{"zero subjects", func(s *ReleaseExportStatement) { s.Subject = nil }},
		{"two subjects", func(s *ReleaseExportStatement) { s.Subject = append(s.Subject, s.Subject[0]) }},
		{"no yaml suffix", func(s *ReleaseExportStatement) { s.Subject[0].Name = "nvke-install" }},
		{"uppercase name", func(s *ReleaseExportStatement) { s.Subject[0].Name = "NVKE.yaml" }},
		{"path separator", func(s *ReleaseExportStatement) { s.Subject[0].Name = "path/nvke.yaml" }},
		{"backslash separator", func(s *ReleaseExportStatement) { s.Subject[0].Name = `path\nvke.yaml` }},
		{"empty stem", func(s *ReleaseExportStatement) { s.Subject[0].Name = ".yaml" }},
		{"overlong stem", func(s *ReleaseExportStatement) { s.Subject[0].Name = strings.Repeat("a", 129) + ".yaml" }},
		{"leading punctuation", func(s *ReleaseExportStatement) { s.Subject[0].Name = "-nvke.yaml" }},
		{"trailing punctuation", func(s *ReleaseExportStatement) { s.Subject[0].Name = "nvke-.yaml" }},
		{"short hex", func(s *ReleaseExportStatement) { s.Subject[0].Digest.SHA256 = strings.Repeat("a", 63) }},
		{"uppercase hex", func(s *ReleaseExportStatement) { s.Subject[0].Digest.SHA256 = strings.Repeat("A", 64) }},
		{"non hex", func(s *ReleaseExportStatement) { s.Subject[0].Digest.SHA256 = strings.Repeat("g", 64) }},
		{"empty Run", func(s *ReleaseExportStatement) { s.Predicate.Run = "" }},
		{"non https Run", func(s *ReleaseExportStatement) { s.Predicate.Run = "http://example.com/run/1" }},
		{"relative Run", func(s *ReleaseExportStatement) { s.Predicate.Run = "/run/1" }},
		{"Run without host", func(s *ReleaseExportStatement) { s.Predicate.Run = "https:///run/1" }},
		{"opaque Run", func(s *ReleaseExportStatement) { s.Predicate.Run = "https:run/1" }},
		{"malformed Run", func(s *ReleaseExportStatement) { s.Predicate.Run = "https://example.com/%zz" }},
		{"Run whitespace", func(s *ReleaseExportStatement) { s.Predicate.Run += " a" }},
		{"Run unicode whitespace", func(s *ReleaseExportStatement) { s.Predicate.Run += "\u00a0" }},
		{"Run control", func(s *ReleaseExportStatement) { s.Predicate.Run += "\x7f" }},
		{"empty attempt", func(s *ReleaseExportStatement) { s.Predicate.Attempt = "" }},
		{"non decimal attempt", func(s *ReleaseExportStatement) { s.Predicate.Attempt = "1e2" }},
		{"signed attempt", func(s *ReleaseExportStatement) { s.Predicate.Attempt = "+1" }},
		{"zero attempt", func(s *ReleaseExportStatement) { s.Predicate.Attempt = "0" }},
		{"leading zero attempt", func(s *ReleaseExportStatement) { s.Predicate.Attempt = "01" }},
		{"overlong attempt", func(s *ReleaseExportStatement) { s.Predicate.Attempt = "10000000000" }},
		{"tagged Release", func(s *ReleaseExportStatement) { s.Predicate.Release = "ghcr.io/example/releases:latest" }},
		{"implicit registry", func(s *ReleaseExportStatement) {
			s.Predicate.Release = "example/releases@sha256:" + strings.Repeat("b", 64)
		}},
		{"uppercase Release digest", func(s *ReleaseExportStatement) {
			s.Predicate.Release = "ghcr.io/example/releases@sha256:" + strings.Repeat("B", 64)
		}},
		{"invalid spec", func(s *ReleaseExportStatement) { s.Predicate.Spec = "sha256:bad" }},
		{"invalid schema", func(s *ReleaseExportStatement) { s.Predicate.Schema = "sha256:bad" }},
	}
}

func TestReleaseExportValidate(t *testing.T) {
	for _, tc := range invalidReleaseExportStatements() {
		t.Run(tc.name, func(t *testing.T) {
			statement := validReleaseExportStatement()
			tc.mutate(&statement)
			requireSignCode(t, statement.Validate(), e.CodeVerifyFailed)
			raw, digest, err := statement.Canonical()
			requireSignCode(t, err, e.CodeVerifyFailed)
			if raw != nil || digest != "" {
				t.Fatalf("invalid statement produced bytes %q or digest %q", raw, digest)
			}
		})
	}
}

func TestReleaseExportValidateBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*ReleaseExportStatement)
	}{
		{"valid", func(*ReleaseExportStatement) {}},
		{"single character stem", func(s *ReleaseExportStatement) { s.Subject[0].Name = "a.yaml" }},
		{"128 byte stem", func(s *ReleaseExportStatement) { s.Subject[0].Name = strings.Repeat("a", 128) + ".yaml" }},
		{"stem punctuation", func(s *ReleaseExportStatement) { s.Subject[0].Name = "a.b_c-0.yaml" }},
		{"10 digit attempt", func(s *ReleaseExportStatement) { s.Predicate.Attempt = "9999999999" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statement := validReleaseExportStatement()
			tc.mutate(&statement)
			if err := statement.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDecodeReleaseExportPayload(t *testing.T) {
	want := validReleaseExportStatement()
	got, err := DecodeReleaseExportPayload([]byte(releaseExportGolden))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %+v, want %+v", got, want)
	}
	for _, tc := range []struct{ name, payload string }{
		{"non canonical key order", "{" + strings.TrimSuffix(strings.TrimPrefix(releaseExportGolden, `{"_type":"https://in-toto.io/Statement/v1",`), "}") + `,"_type":"https://in-toto.io/Statement/v1"}`},
		{"trailing whitespace", releaseExportGolden + "\n"},
		{"duplicate keys", strings.Replace(releaseExportGolden, `"attempt":"1"`, `"attempt":"1","attempt":"1"`, 1)},
		{"unknown field", strings.Replace(releaseExportGolden, `"attempt":"1"`, `"attempt":"1","unknown":true`, 1)},
		{"trailing value", releaseExportGolden + "{}"},
		{"malformed JSON", "{"},
		{"empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeReleaseExportPayload([]byte(tc.payload))
			requireSignCode(t, err, e.CodeVerifyFailed)
			if !reflect.DeepEqual(got, ReleaseExportStatement{}) {
				t.Fatalf("rejected payload returned a statement: %+v", got)
			}
		})
	}
	for _, tc := range invalidReleaseExportStatements() {
		t.Run(tc.name, func(t *testing.T) {
			statement := validReleaseExportStatement()
			tc.mutate(&statement)
			raw, err := canonical.Marshal(statement)
			if err != nil {
				t.Fatal(err)
			}
			_, err = DecodeReleaseExportPayload(raw)
			requireSignCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func TestReleaseExportSubjectSHA256(t *testing.T) {
	for _, tc := range []struct{ name, file, want string }{
		{"empty", "", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"abc newline", "abc\n", "edeaaff3f1774ad2888673770c6d64097e391bc362d7d6fb34982ddf0efd18cb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReleaseExportSubjectSHA256([]byte(tc.file)); got != tc.want {
				t.Fatalf("subject hash = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReleaseExportJSONSubject(t *testing.T) {
	for _, tc := range []struct {
		name string
		file string
		code e.Code
	}{
		{"JSON", "nvke-install.json", ""},
		{"single character", "a.json", ""},
		{"maximum stem", strings.Repeat("a", 128) + ".json", ""},
		{"punctuation", "a.b_c-0.json", ""},
		{"overlong stem", strings.Repeat("a", 129) + ".json", e.CodeVerifyFailed},
		{"suffix-like stem", strings.Repeat("a", 124) + ".json.yaml", e.CodeVerifyFailed},
		{"empty stem", ".json", e.CodeVerifyFailed},
		{"uppercase suffix", "a.JSON", e.CodeVerifyFailed},
		{"unknown suffix", "a.toml", e.CodeVerifyFailed},
		{"path", "path/a.json", e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statement := validReleaseExportStatement()
			statement.Subject[0].Name = tc.file
			raw, _, err := statement.Canonical()
			if tc.code != "" {
				requireSignCode(t, err, tc.code)
				if raw != nil {
					t.Fatal("refused subject returned statement bytes")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeReleaseExportPayload(raw)
			if err != nil || !reflect.DeepEqual(decoded, statement) {
				t.Fatalf("subject round trip: %+v, %v", decoded, err)
			}
		})
	}
}
