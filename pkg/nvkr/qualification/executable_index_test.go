// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualification

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func executableEvidenceFixture(t *testing.T) Evidence {
	t.Helper()
	evidence := evidenceFixture()
	output := &evidence.ArtifactChecks.Outputs[0]
	platforms := []string{"linux/amd64", "linux/arm64"}
	input := delivery.ExecutableIndexRequest{RequiredPlatforms: platforms, Identity: delivery.ExecutableIndexIdentity{Purpose: output.Name, SourcePolicy: delivery.ExecutableSourceIncluded, Sources: []delivery.ExecutableSourceIdentity{{Repository: "https://example.test/tool", Tag: "v1.2.3", Commit: strings.Repeat("a", 40), SourceDateEpoch: 123}}}}
	for _, platform := range platforms {
		path := filepath.Join(t.TempDir(), output.Name)
		if err := os.WriteFile(path, []byte(platform), 0o600); err != nil {
			t.Fatal(err)
		}
		input.Children = append(input.Children, delivery.ExecutableIndexChildInput{Platform: platform, Executables: []string{output.Name}, Files: []delivery.BinaryFileInput{{Name: output.Name, Path: path, InstallPath: "/usr/local/bin/" + output.Name, Mode: 0o755}}})
	}
	index, err := delivery.BuildExecutableIndex(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	description, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	binding := &delivery.ExecutableIndexBinding{Description: description}
	var logical []ir.ExecutableIndexBuildChild
	for _, child := range description.Children {
		binding.Builds = append(binding.Builds, delivery.ExecutableIndexBuildBinding{Platform: child.Platform, BuildDigest: output.BuildDigest, BuildSubjects: []delivery.BuildSubject{{Component: output.Name, Digest: child.Record.Entries[0].SHA256}}})
		logical = append(logical, ir.ExecutableIndexBuildChild{Platform: child.Platform, BuildDigest: output.BuildDigest, Components: []string{output.Name}})
	}
	output.BuildDigest, err = ir.ExecutableIndexBuildDigest(platforms, logical)
	if err != nil {
		t.Fatal(err)
	}
	output.ExecutableIndex = binding
	output.Platform, output.BuildSubjects = "", nil
	output.Subject = description.Digest
	output.Reference = "registry.example.test/" + output.Name + "@" + output.Subject
	smoke := &evidence.ToolSmoke
	smoke.ArtifactChecks = evidence.ArtifactChecks
	smoke.Policy.Cosign.PlatformDigests = map[string]string{"linux/amd64": smoke.Policy.Cosign.Digest, "linux/arm64": smoke.Policy.Cosign.Digest}
	smoke.Policy.Cosign.Digest = ""
	smoke.Policy.Smoke.Images["linux/arm64"] = smoke.Policy.Smoke.Images["linux/amd64"]
	smoke.PolicyDigest, err = smoke.Policy.Digest()
	if err != nil {
		t.Fatal(err)
	}
	template := smoke.Workers[0]
	smoke.Workers = nil
	refs, err := delivery.ExecutableIndexChildReferences(output.Reference, binding)
	if err != nil {
		t.Fatal(err)
	}
	for i, child := range description.Children {
		worker := template
		worker.ArtifactChecks = evidence.ArtifactChecks
		worker.PolicyDigest = smoke.PolicyDigest
		worker.Platform, worker.Image = child.Platform, smoke.Policy.Smoke.Images[child.Platform]
		member := template.Members[0]
		member.Platform, member.Subject, member.BuildDigest = child.Platform, child.ManifestDigest, binding.Builds[i].BuildDigest
		member.PayloadDigest, member.Size = child.Record.Entries[0].SHA256, child.Record.Entries[0].Size
		if !strings.HasSuffix(refs[i], member.Subject) {
			t.Fatal("native reference mismatch")
		}
		worker.Members = []lifecycle.ToolSmokeMember{member}
		smoke.Workers = append(smoke.Workers, worker)
	}
	evidence.Smoke, err = smokeVerdicts(*smoke)
	if err != nil {
		t.Fatal(err)
	}
	return evidence
}

func TestExecutableIndexQualificationEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Evidence)
		code e.Code
	}{
		{name: "complete"},
		{name: "missing child", edit: func(v *Evidence) {
			v.ArtifactChecks.Outputs[0].ExecutableIndex.Builds = v.ArtifactChecks.Outputs[0].ExecutableIndex.Builds[:1]
		}, code: e.CodeVerifyFailed},
		{name: "flat platform", edit: func(v *Evidence) { v.ArtifactChecks.Outputs[0].Platform = "linux/amd64" }, code: e.CodeVerifyFailed},
		{name: "flat subjects", edit: func(v *Evidence) {
			v.ArtifactChecks.Outputs[0].BuildSubjects = v.ArtifactChecks.Outputs[0].ExecutableIndex.Builds[0].BuildSubjects
		}, code: e.CodeVerifyFailed},
		{name: "wrong aggregate build", edit: func(v *Evidence) { v.ArtifactChecks.Outputs[0].BuildDigest = "sha256:" + strings.Repeat("f", 64) }, code: e.CodeVerifyFailed},
		{name: "missing native worker", edit: func(v *Evidence) { v.ToolSmoke.Workers = v.ToolSmoke.Workers[:1] }, code: e.CodeReleaseIncomplete},
		{name: "foreign native payload", edit: func(v *Evidence) {
			v.ToolSmoke.Workers[1].Members[0].PayloadDigest = v.ToolSmoke.Workers[0].Members[0].PayloadDigest
		}, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := executableEvidenceFixture(t)
			if tc.edit != nil {
				tc.edit(&evidence)
			}
			raw, err := evidence.Canonical()
			if tc.code != "" {
				requireCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := Decode(raw)
			if err != nil {
				t.Fatal(err)
			}
			roundTrip, err := canonical.Marshal(decoded)
			if err != nil || string(roundTrip) != string(raw) {
				t.Fatalf("index evidence changed on decode: %v", err)
			}
		})
	}
}
