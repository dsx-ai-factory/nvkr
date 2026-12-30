// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func executablePublicationFixture(t *testing.T) (string, Result, *ExecutableIndexBinding) {
	t.Helper()
	return executablePublicationFixtureWithRequest(t, executableRequest(t))
}

func executablePublicationFixtureWithRequest(t *testing.T, request ExecutableIndexRequest) (string, Result, *ExecutableIndexBinding) {
	t.Helper()
	index, description := builtExecutableIndex(t, request)
	layout := filepath.Join(t.TempDir(), "index")
	if err := index.WriteLayout(t.Context(), layout); err != nil {
		t.Fatal(err)
	}
	binding := &ExecutableIndexBinding{Description: description}
	var builds []ir.ExecutableIndexBuildChild
	var evidence []ObjectInput
	for _, child := range description.Children {
		build := digestBytes([]byte("build " + child.Platform))
		subject := child.Record.Entries[0].SHA256
		binding.Builds = append(binding.Builds, ExecutableIndexBuildBinding{Platform: child.Platform, BuildDigest: build, BuildSubjects: []BuildSubject{{Component: "cli", Digest: subject}}})
		builds = append(builds, ir.ExecutableIndexBuildChild{Platform: child.Platform, BuildDigest: build, Components: []string{"cli"}})
		bom, err := sbom.NewSubject(build, "cli", subject)
		if err != nil {
			t.Fatal(err)
		}
		bom, err = sbom.ForSubject(bom, subject, "build-output", "")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := bom.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		semantic, err := bom.Digest()
		if err != nil {
			t.Fatal(err)
		}
		evidence = append(evidence, ObjectInput{Name: "sbom-" + strings.TrimPrefix(semantic, "sha256:"), Kind: "sbom", ArtifactType: "application/vnd.cyclonedx+json", LayerMediaType: "application/vnd.cyclonedx+json", SemanticDigest: semantic, Bytes: raw,
			Evidence: &EvidenceBinding{Outputs: []string{"cli"}, Platform: child.Platform, Component: "cli", Stage: "build-output", SubjectKind: "file", SubjectDigest: subject}})
	}
	build, err := ir.ExecutableIndexBuildDigest(description.RequiredPlatforms, builds)
	if err != nil {
		t.Fatal(err)
	}
	objects := append([]ObjectInput{{Name: "cli", Kind: "executable-index", ArtifactType: MediaOCIIndex, Path: layout, Layout: true, SemanticDigest: description.Digest, BlobDigest: description.Digest,
		Output: &OutputBinding{Repository: "cli", Format: "executable", BuildDigest: build, Components: []string{"cli"}, ExecutableIndex: binding}}}, evidence...)
	content, err := ContentDigest([]Output{{Name: "cli", Kind: "executable", Digest: description.Digest, BuildDigest: build, Components: []string{"cli"}, ExecutableIndex: binding}})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "publication")
	result, err := BuildPublicationRoot(t.Context(), out, PublicationRequest{Release: &ReleaseMetadata{DefinitionDigest: build, EnvironmentDigest: build, PlanDigest: build, ContentSubject: content}, Objects: objects})
	if err != nil {
		t.Fatal(err)
	}
	return out, result, binding
}

func TestExecutableIndexMemberRequiresSelectedRole(t *testing.T) {
	request := executableRequest(t)
	for i := range request.Children {
		for j := range request.Children[i].Files {
			request.Children[i].Files[j].Mode = 0o755
		}
	}
	root, result, _ := executablePublicationFixtureWithRequest(t, request)
	publication, err := OpenPublication(t.Context(), root, result.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer publication.Close()
	var out bytes.Buffer
	_, err = publication.WriteExecutablePlatformMember(t.Context(), "cli", "linux/amd64", "cli.sigstore.json", &out)
	requireExecutableCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "not a selected executable") {
		t.Fatalf("wrong refusal: %v", err)
	}
	if out.Len() != 0 {
		t.Fatal("unselected executable member was exposed")
	}
}

func TestExecutableIndexPublicationRetainsEveryPlatform(t *testing.T) {
	root, result, binding := executablePublicationFixture(t)
	publication, err := OpenPublication(t.Context(), root, result.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer publication.Close()
	description, err := publication.Description("registry.example.test/release@" + result.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	if len(description.Outputs) != 1 || !reflect.DeepEqual(description.Outputs[0].ExecutableIndex, binding) || len(description.Evidence) != 2 {
		t.Fatal("lost output/evidence binding")
	}
	_, err = publication.ExecutableBundle("cli")
	requireExecutableCode(t, err, e.CodeEngineCapability)
	// Retained streaming records own their entries independently of inspection metadata.
	for _, object := range publication.inspection.Root.Objects {
		if object.Output != nil && object.Output.ExecutableIndex != nil {
			for i := range object.Output.ExecutableIndex.Description.Children {
				object.Output.ExecutableIndex.Description.Children[i].Record.Entries[0].Name = "substituted"
			}
		}
	}
	for _, platform := range binding.Description.RequiredPlatforms {
		bundle, err := publication.ExecutablePlatformBundle("cli", platform)
		if err != nil || len(bundle.Entries) != 2 {
			t.Fatalf("bundle=%+v, %v", bundle, err)
		}
		var out bytes.Buffer
		if _, err := publication.WriteExecutablePlatformMember(t.Context(), "cli", platform, "cli", &out); err != nil {
			t.Fatal(err)
		}
		if out.String() != platform+":cli" {
			t.Fatal("wrong platform bytes")
		}
		_, err = publication.WriteExecutablePlatformMember(t.Context(), "cli", platform, "cli.sigstore.json", &out)
		requireExecutableCode(t, err, e.CodeEngineCapability)
	}
	if err := publication.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = publication.ExecutablePlatformBundle("cli", "linux/amd64")
	requireExecutableCode(t, err, e.CodeGateUnmet)
}

func TestExecutableIndexRegistryRoundTrip(t *testing.T) {
	root, result, binding := executablePublicationFixture(t)
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	options := RegistryOptions{PlainHTTP: true, Anonymous: true}
	ref, err := Push(t.Context(), root, strings.TrimPrefix(server.URL, "http://")+"/product/release", options)
	if err != nil {
		t.Fatal(err)
	}
	for _, child := range binding.Description.Children {
		native, err := name.NewDigest(strings.TrimPrefix(server.URL, "http://")+"/product/cli@"+child.ManifestDigest, name.StrictValidation, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}
		referrers, err := remote.Referrers(native, registryOptions(t.Context(), options)...)
		if err != nil {
			t.Fatal(err)
		}
		attachments, err := referrers.IndexManifest()
		if err != nil || len(attachments.Manifests) != 1 {
			t.Fatalf("native SBOM attachment missing: %+v, %v", attachments, err)
		}
	}
	out := filepath.Join(t.TempDir(), "publication")
	pulled, err := Pull(t.Context(), ref, out, options)
	if err != nil || pulled.RootDigest != result.RootDigest {
		t.Fatalf("pull=%+v, %v", pulled, err)
	}
	checked, err := PullCheckedPublication(t.Context(), ref, t.TempDir(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer checked.Close()
	for _, platform := range binding.Description.RequiredPlatforms {
		var retained bytes.Buffer
		if _, err := checked.WriteExecutablePlatformMember(t.Context(), "cli", platform, "cli", &retained); err != nil {
			t.Fatal(err)
		}
		if retained.String() != platform+":cli" {
			t.Fatal("checked publication retained the wrong native bytes")
		}
	}
	files := filepath.Join(t.TempDir(), "files")
	payload, err := PullOutput(t.Context(), ref, "cli", files, "", options)
	if err != nil {
		t.Fatal(err)
	}
	if payload.Payload != PulledPayloadFiles || len(payload.Files) != 4 {
		t.Fatalf("wrong payload: %+v", payload)
	}
	for _, platform := range binding.Description.RequiredPlatforms {
		raw, err := os.ReadFile(filepath.Join(files, strings.ReplaceAll(platform, "/", "-"), "cli"))
		if err != nil || string(raw) != platform+":cli" {
			t.Fatalf("wrong extracted bytes %q: %v", raw, err)
		}
	}
}

func TestExecutableIndexBindingRejectsSubstitution(t *testing.T) {
	_, _, binding := executablePublicationFixture(t)
	for _, tc := range []struct {
		name   string
		mutate func(*ExecutableIndexBinding)
	}{
		{"missing native build", func(b *ExecutableIndexBinding) { b.Builds = b.Builds[:1] }},
		{"wrong platform", func(b *ExecutableIndexBinding) { b.Builds[1].Platform = "linux/amd64" }},
		{"raw subject substitution", func(b *ExecutableIndexBinding) {
			b.Builds[1].BuildSubjects[0].Digest = b.Builds[0].BuildSubjects[0].Digest
		}},
		{"companion role", func(b *ExecutableIndexBinding) {
			b.Description.Children[0].Record.Entries[1].Mode = 0o755
			b.Description.Children[0].Executables = []string{"cli", "cli.sigstore.json"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := binding.Clone()
			tc.mutate(changed)
			requireExecutableCode(t, changed.Validate(), e.CodeVerifyFailed)
		})
	}
}

func TestExecutableIndexOutputRejectsSubstitution(t *testing.T) {
	root, result, _ := executablePublicationFixture(t)
	publication, err := OpenPublication(t.Context(), root, result.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer publication.Close()
	description, err := publication.Description("registry.example.test/release@" + result.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Output)
	}{
		{"aggregate build", func(o *Output) { o.BuildDigest = digestBytes([]byte("different build")) }},
		{"components", func(o *Output) { o.Components = []string{"other"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := description.Outputs[0].Output
			if err := output.Validate(); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&output)
			requireExecutableCode(t, output.Validate(), e.CodeVerifyFailed)
		})
	}
}

func TestExecutableIndexPublicationRejectsMissingKindBinding(t *testing.T) {
	root, _, _ := executablePublicationFixture(t)
	inspection, err := Inspect(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	for i, object := range inspection.Root.Objects {
		if object.Output != nil {
			inspection.Root.Objects[i].Output.ExecutableIndex = nil
			break
		}
	}
	requireExecutableCode(t, inspection.Root.Validate(), e.CodeVerifyFailed)
}

func TestExecutableIndexBindingRequiresEverySelectedExecutable(t *testing.T) {
	request := executableRequest(t)
	for i := range request.Children {
		child := &request.Children[i]
		first := child.Files[0]
		child.Files = nil
		child.Executables = []string{"cli", "cli-b", "cli-c"}
		for _, name := range []string{"cli", "cli-b", "cli-c", "notice"} {
			file := first
			file.Name, file.InstallPath = name, "/usr/local/bin/"+name
			child.Files = append(child.Files, file)
		}
	}
	index, description := builtExecutableIndex(t, request)
	binding := &ExecutableIndexBinding{Description: description}
	for _, child := range description.Children {
		build := ExecutableIndexBuildBinding{Platform: child.Platform, BuildDigest: digestBytes([]byte(child.Platform))}
		for _, file := range child.Record.Entries[:3] {
			build.BuildSubjects = append(build.BuildSubjects, BuildSubject{Component: file.Name, Digest: file.SHA256})
		}
		binding.Builds = append(binding.Builds, build)
	}
	if err := binding.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		selected []string
	}{
		{"omitted executable", []string{"cli", "cli-b"}},
		{"companion claims role", []string{"cli", "cli-b", "cli-c", "notice"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := binding.Clone()
			changed.Description.Children[0].Executables = test.selected
			// Both sets remain multi-executable, so transport annotations do not
			// change. The signed native build membership must reject the change.
			if err := verifyExecutableIndex(t.Context(), index.storage.closure, changed.Description); err != nil {
				t.Fatalf("fixture does not isolate selected build membership: %v", err)
			}
			requireExecutableCode(t, changed.Validate(), e.CodeVerifyFailed)
		})
	}
}
