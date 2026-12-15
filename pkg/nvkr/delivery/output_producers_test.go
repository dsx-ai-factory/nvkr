// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func producerRecordFixture() OutputProducers {
	return OutputProducers{APIVersion: OutputProducersAPIVersion, Producers: []OutputProducer{{
		Output: "nvkectl", Component: "nvkectl", Format: "executable", Platform: "linux/arm64",
		BuildDigest:   "sha256:" + strings.Repeat("a", 64),
		Source:        &ProducerSource{Repository: "https://example.invalid/nvke", Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40)},
		Toolchain:     &ProducerToolchain{Image: "golang@sha256:" + strings.Repeat("c", 64), Local: true},
		VersionStamps: map[string]string{"NVKECTL_VERSION": "v1.2.3"}, ExecutableMember: true,
	}}}
}

// Validate requires a well-formed record and judges no fact's use.
func TestOutputProducersValidate(t *testing.T) {
	if err := producerRecordFixture().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*OutputProducers)
	}{
		{"api-version", func(r *OutputProducers) { r.APIVersion = "nvkr.dev/output-producers/v2" }},
		{"empty-output", func(r *OutputProducers) { r.Producers[0].Output = "" }},
		{"unsafe-component", func(r *OutputProducers) { r.Producers[0].Component = "a\u202eb" }},
		{"empty-format", func(r *OutputProducers) { r.Producers[0].Format = "" }},
		{"empty-platform", func(r *OutputProducers) { r.Producers[0].Platform = "" }},
		{"build-digest", func(r *OutputProducers) { r.Producers[0].BuildDigest = "a" }},
		{"incomplete-source", func(r *OutputProducers) { r.Producers[0].Source.Commit = "" }},
		{"empty-toolchain", func(r *OutputProducers) { r.Producers[0].Toolchain.Image = "" }},
		// Admission is either granted or refused with its reason, never both or neither.
		{"admitted-with-refusal", func(r *OutputProducers) { r.Producers[0].Toolchain.LocalRefusal = "no root" }},
		{"refused-without-reason", func(r *OutputProducers) { r.Producers[0].Toolchain.Local = false }},
		{"duplicate", func(r *OutputProducers) { r.Producers = append(r.Producers, r.Producers[0]) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := producerRecordFixture()
			tc.mutate(&record)
			var coded *e.Error
			if err := record.Validate(); !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
				t.Fatalf("expected verify-failed, got %v", err)
			}
		})
	}
	// Another build of the same output and component is a separate entry.
	record := producerRecordFixture()
	other := record.Producers[0]
	other.BuildDigest, other.Platform = "sha256:"+strings.Repeat("b", 64), "linux/amd64"
	record.Producers = append(record.Producers, other)
	if err := record.Validate(); err != nil {
		t.Fatal(err)
	}
}

// Lookup returns every build's entry for an output and component, detached
// from the record.
func TestOutputProducersLookup(t *testing.T) {
	record := producerRecordFixture()
	other := record.Producers[0]
	other.BuildDigest = "sha256:" + strings.Repeat("b", 64)
	record.Producers = append(record.Producers, other)
	found := record.Lookup("nvkectl", "nvkectl")
	if len(found) != 2 || len(record.Lookup("nvkectl", "kubectl")) != 0 || len(record.Lookup("kubectl", "nvkectl")) != 0 {
		t.Fatalf("lookup found %d entries", len(found))
	}
	found[0].Source.Commit, found[0].Toolchain.Image, found[0].VersionStamps["NVKECTL_VERSION"] = "x", "x", "x"
	if p := record.Producers[0]; p.Source.Commit == "x" || p.Toolchain.Image == "x" || p.VersionStamps["NVKECTL_VERSION"] == "x" {
		t.Fatal("lookup shares state with the record")
	}
}

func TestOutputProducersSort(t *testing.T) {
	record := OutputProducers{Producers: []OutputProducer{
		{Output: "b", Component: "a", BuildDigest: "sha256:1"},
		{Output: "a", Component: "b", BuildDigest: "sha256:2"},
		{Output: "a", Component: "b", BuildDigest: "sha256:1"},
		{Output: "a", Component: "a", BuildDigest: "sha256:3"},
	}}
	record.Sort()
	var got []string
	for _, p := range record.Producers {
		got = append(got, p.Output+p.Component+p.BuildDigest)
	}
	if strings.Join(got, " ") != "aasha256:3 absha256:1 absha256:2 basha256:1" {
		t.Fatalf("order %v", got)
	}
}
