// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func inventoryPublicationFixture() PublicationRoot {
	build := "sha256:" + strings.Repeat("a", 64)
	subject := "sha256:" + strings.Repeat("b", 64)
	return PublicationRoot{Release: &ReleaseMetadata{DefinitionDigest: build, EnvironmentDigest: build, PlanDigest: build, ContentSubject: build}, Objects: []PublishedObject{
		{Name: "chart", Kind: "helm-oci", ArtifactType: "application/vnd.nvkr.helm-bundle.v1", DescriptorDigest: subject, Output: &OutputBinding{Format: "helm-oci", BuildDigest: build, Repository: "chart"}},
		{Name: "inventory", Kind: "bundle-oci", ArtifactType: MediaBundle, Output: &OutputBinding{Format: "bundle-oci", BuildDigest: build, Repository: "inventory", Components: []string{"inventory"}, InventoryProducers: []derivedoutput.ProducerEvidence{{Component: "inventory", Binding: &derivedoutput.ProducerBinding{Schema: derivedoutput.InventoryV1, RepositoryPrefix: "registry.example.com/nvke", Inputs: []derivedoutput.ProducerInput{{Name: "controller", Output: "chart", Kind: "helm-oci", BuildDigest: build}}}, Materials: []derivedoutput.Material{{Name: "chart", Digest: subject}}}}}},
	}}
}

func TestInventoryPublicationMembership(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*PublicationRoot)
		code e.Code
	}{
		{"exact aggregate", nil, ""},
		{"output local", func(p *PublicationRoot) { p.Objects = p.Objects[1:] }, ""},
		{"changed build", func(p *PublicationRoot) { p.Objects[0].Output.BuildDigest = "sha256:" + strings.Repeat("c", 64) }, e.CodeVerifyFailed},
		{"changed kind", func(p *PublicationRoot) {
			p.Objects[0].Output.Format = "oci"
			p.Objects[0].Output.Components = []string{"chart"}
			p.Objects[0].Kind = "container-image"
			p.Objects[0].ArtifactType = "application/vnd.oci.image.manifest.v1+json"
		}, e.CodeVerifyFailed},
		{"changed repository", func(p *PublicationRoot) { p.Objects[0].Output.Repository = "other" }, e.CodeVerifyFailed},
		{"changed descriptor", func(p *PublicationRoot) { p.Objects[0].DescriptorDigest = "sha256:" + strings.Repeat("c", 64) }, e.CodeVerifyFailed},
		{"missing named sibling", func(p *PublicationRoot) { p.Objects[0].Name = "other"; p.Objects[0].Output.Repository = "other" }, e.CodeReleaseIncomplete},
		{"coexisting record forms", func(p *PublicationRoot) {
			p.Objects[1].Output.Derived = &derivedoutput.Binding{Encoding: derivedoutput.InventoryV1}
		}, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := inventoryPublicationFixture()
			if err := validateReleaseMetadata(root); err != nil {
				t.Fatal(err)
			}
			if tc.edit != nil {
				tc.edit(&root)
			}
			err := validateReleaseMetadata(root)
			assertInventoryPublicationCode(t, err, tc.code)
			if tc.name == "coexisting record forms" && !strings.Contains(err.Error(), "legacy derived and inventory producer records cannot coexist") {
				t.Fatalf("wrong admission refusal: %v", err)
			}
		})
	}
}

func TestInventoryPublicationFileSubject(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		subject string
	}{
		{"exact", "inventory: original\n", "inventory: original\n"},
		{"changed archive layer", "inventory: changed\n", "inventory: original\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive, err := derivedoutput.InventoryArchive(t.Context(), []byte(tc.payload))
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(t.TempDir(), "inventory.tar.gz")
			if err := os.WriteFile(source, archive, 0600); err != nil {
				t.Fatal(err)
			}
			layout := filepath.Join(t.TempDir(), "bundle")
			_, err = BuildBundleArtifact(t.Context(), layout, "inventory", source, digestBytes(archive))
			if err != nil {
				t.Fatal(err)
			}
			descriptor, err := PayloadDescriptor(t.Context(), layout)
			if err != nil {
				t.Fatal(err)
			}
			object := PublishedObject{DescriptorDigest: descriptor.Digest, Size: descriptor.Size, BlobDigest: digestBytes(archive)}
			err = verifyInventoryFileSubject(t.Context(), layout, object, digestBytes([]byte(tc.subject)))
			code := e.Code("")
			if tc.payload != tc.subject {
				code = e.CodeVerifyFailed
			}
			assertInventoryPublicationCode(t, err, code)
		})
	}
}

func assertInventoryPublicationCode(t *testing.T, err error, code e.Code) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}
