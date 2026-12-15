// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func executableIndexRunFixture(t *testing.T) (*Run, Artifact) {
	t.Helper()
	request := delivery.ExecutableIndexRequest{Identity: delivery.ExecutableIndexIdentity{Purpose: "cli", SourcePolicy: delivery.ExecutableSourceIncluded, Sources: []delivery.ExecutableSourceIdentity{{Repository: "https://example.com/cli", Tag: "v1", Commit: strings.Repeat("a", 40), SourceDateEpoch: 123}}}, RequiredPlatforms: []string{"linux/amd64", "linux/arm64"}}
	required := &factory.ExecutableIndexPlan{RequiredPlatforms: request.RequiredPlatforms}
	var logical []ir.ExecutableIndexBuildChild
	var results []string
	for i, platform := range request.RequiredPlatforms {
		path := filepath.Join(t.TempDir(), "cli")
		if err := os.WriteFile(path, []byte(platform), 0o600); err != nil {
			t.Fatal(err)
		}
		request.Children = append(request.Children, delivery.ExecutableIndexChildInput{Platform: platform, Executables: []string{"cli"}, Files: []delivery.BinaryFileInput{{Name: "cli", Path: path, InstallPath: "/usr/local/bin/cli", Mode: 0o755}}})
		build := "sha256:" + strings.Repeat(string(rune('a'+i)), 64)
		required.Children = append(required.Children, factory.ExecutableIndexChildPlan{Platform: platform, BuildTarget: "cli/" + platform, BuildDigest: build, Components: []string{"cli"}})
		logical = append(logical, ir.ExecutableIndexBuildChild{Platform: platform, BuildDigest: build, Components: []string{"cli"}})
		results = append(results, "result/cli/"+platform+"/cli")
	}
	index, err := delivery.BuildExecutableIndex(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	description, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	binding := &delivery.ExecutableIndexBinding{Description: description}
	for i, child := range description.Children {
		binding.Builds = append(binding.Builds, delivery.ExecutableIndexBuildBinding{Platform: child.Platform, BuildDigest: required.Children[i].BuildDigest, BuildSubjects: []delivery.BuildSubject{{Component: "cli", Digest: child.Record.Entries[0].SHA256}}})
	}
	digest, err := ir.ExecutableIndexBuildDigest(request.RequiredPlatforms, logical)
	if err != nil {
		t.Fatal(err)
	}
	run := testRun()
	run.Expected = []requiredOutput{{Name: "cli", Kind: OutputExecutable, ArtifactID: "package/cli", MemberArtifactID: "package/cli", BuildDigest: digest, Components: []string{"cli"}, ComponentResults: results, ExecutableIndex: required}}
	return run, Artifact{Name: "cli", Kind: OutputExecutable, Digest: description.Digest, BuildDigest: digest, Components: []string{"cli"}, ExecutableIndex: binding}
}

func TestExecutableIndexRunCompleteness(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Run, *Artifact)
	}{
		{"complete", nil},
		{"missing binding", func(_ *Run, a *Artifact) { a.ExecutableIndex = nil }},
		{"missing child", func(_ *Run, a *Artifact) { a.ExecutableIndex.Builds = a.ExecutableIndex.Builds[:1] }},
		{"sibling result", func(r *Run, _ *Artifact) { r.Expected[0].ComponentResults[1] = r.Expected[0].ComponentResults[0] }},
		{"foreign build", func(_ *Run, a *Artifact) {
			a.ExecutableIndex.Builds[1].BuildDigest = a.ExecutableIndex.Builds[0].BuildDigest
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, artifact := executableIndexRunFixture(t)
			if tc.mutate != nil {
				tc.mutate(run, &artifact)
			}
			bound, err := bindObserved(run, []Artifact{artifact})
			if tc.mutate != nil {
				assertCode(t, err, e.CodeVerifyFailed)
				return
			}
			if err != nil || bound.Status != RunComplete {
				t.Fatalf("bound=%+v, %v", bound, err)
			}
			artifact.ExecutableIndex.Builds[0].BuildSubjects[0].Component = "changed"
			run.Expected[0].ExecutableIndex.Children[0].Components[0] = "changed"
			if bound.Observed[0].ExecutableIndex.Builds[0].BuildSubjects[0].Component != "cli" || bound.Expected[0].ExecutableIndex.Children[0].Components[0] != "cli" {
				t.Fatal("Run aliases native membership")
			}
		})
	}
}

func TestExecutableIndexAuthenticityRequiresEveryChild(t *testing.T) {
	_, artifact := executableIndexRunFixture(t)
	artifact.Reference = "registry.example.test/cli@" + artifact.Digest
	output := delivery.PublicationOutput{Output: artifact}
	refs, err := delivery.ExecutableIndexChildReferences(artifact.Reference, artifact.ExecutableIndex)
	if err != nil {
		t.Fatal(err)
	}
	for _, fail := range []string{"", refs[0], refs[1]} {
		t.Run(fail, func(t *testing.T) {
			var seen []string
			got, err := authenticateReleaseOutputs(t.Context(), []delivery.PublicationOutput{output}, func(_ context.Context, ref string) error {
				seen = append(seen, ref)
				if ref == fail {
					return e.New(e.CodeSignatureInvalid, "missing native signature")
				}
				return nil
			})
			if fail != "" {
				assertCode(t, err, e.CodeSignatureInvalid)
				if got != nil {
					t.Fatal("partial authority")
				}
				return
			}
			if err != nil || len(seen) != 3 || seen[0] != artifact.Reference || seen[1] != refs[0] || seen[2] != refs[1] {
				t.Fatalf("subjects=%v, %v", seen, err)
			}
		})
	}
}
