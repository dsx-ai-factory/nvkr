// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func resolveCP(t *testing.T) (*buildgraph.Resolved, string) {
	t.Helper()
	cat, err := catalog.LoadContext(context.Background(), catalog.Dir("../../../testdata/catalogs/kubernetes-layered"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := buildgraph.Resolve(cat, buildgraph.Selection{Components: []string{"cni-plugins", "kube-apiserver", "kubectl", "kubelet"}, Platform: "linux/amd64"})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := buildgraph.Compile(res)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return res, digest
}

func TestSBOMDeterministic(t *testing.T) {
	res, digest := resolveCP(t)
	a, err := fromBuild(res, digest, nil).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := fromBuild(res, digest, nil).Marshal()
	if !bytes.Equal(a, b) {
		t.Fatal("SBOM marshaling is not deterministic")
	}
}

func TestSBOMFoldsArtifactHashes(t *testing.T) {
	res, digest := resolveCP(t)
	b := fromBuild(res, digest, map[string]string{"kubectl": "sha256:abc"})
	var found bool
	for _, c := range b.Components {
		if c.Name == "kubectl" {
			if len(c.Hashes) != 1 || c.Hashes[0].Content != "abc" || c.Hashes[0].Alg != "SHA-256" {
				t.Fatalf("kubectl hash not folded correctly: %+v", c.Hashes)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("kubectl not in SBOM")
	}
}

func TestPURL(t *testing.T) {
	if got := purl("https://github.com/etcd-io/etcd", "9f4b12"); got != "pkg:github/etcd-io/etcd@9f4b12" {
		t.Errorf("github purl wrong: %s", got)
	}
	if got := purl("https://example.com/foo/bar.git", "abc"); got != "pkg:generic/bar@abc?download_url=https://example.com/foo/bar.git" {
		t.Errorf("generic purl wrong: %s", got)
	}
}

// ADR-13 §1: per-artifact SBOMs + an aggregate index, all deterministic.
func TestPerArtifactAndIndex(t *testing.T) {
	res, digest := resolveCP(t)
	hashes := make(map[string]string)
	for _, component := range res.Components {
		if component.FromSource || component.Prebuilt != nil {
			hashes[component.Name] = "sha256:" + strings.Repeat("a", 64)
		}
	}
	boms1, idx1, err := PerArtifact(res, digest, hashes)
	if err != nil {
		t.Fatal(err)
	}
	if len(boms1) == 0 || len(idx1.Entries) != len(boms1) {
		t.Fatalf("expected one SBOM+index entry per artifact, got %d boms / %d entries", len(boms1), len(idx1.Entries))
	}
	// each per-artifact SBOM is bound to a single subject artifact
	for name, b := range boms1 {
		if len(b.Components) != 0 || b.Metadata.Component.Name != name {
			t.Fatalf("per-artifact SBOM for %q is not single-subject in metadata: components=%+v subject=%q",
				name, b.Components, b.Metadata.Component.Name)
		}
	}
	// index digest is deterministic across runs
	_, idx2, _ := PerArtifact(res, digest, hashes)
	d1, _ := idx1.Digest()
	d2, _ := idx2.Digest()
	if d1 != d2 {
		t.Fatalf("sbom index digest not deterministic: %s vs %s", d1, d2)
	}
}

func TestSBOMAndIndexRejectSemanticAmbiguityBeforeDigest(t *testing.T) {
	res, buildDigest := resolveCP(t)
	hashes := make(map[string]string)
	for _, component := range res.Components {
		if component.FromSource || component.Prebuilt != nil {
			hashes[component.Name] = "sha256:" + strings.Repeat("a", 64)
		}
	}
	boms, index, err := PerArtifact(res, buildDigest, hashes)
	if err != nil {
		t.Fatal(err)
	}

	var subject *BOM
	for _, bom := range boms {
		subject = bom
		break
	}
	if subject == nil {
		t.Fatal("missing per-artifact SBOM fixture")
	}
	badHash := cloneBOM(subject)
	badHash.Metadata.Component.Hashes[0].Content = strings.Repeat("A", 64)
	if _, err := badHash.Digest(); sbomCode(err) != nvkrerr.CodeUnverifiedRef {
		t.Fatalf("uppercase subject hash must not acquire an SBOM identity, got %v", err)
	}

	badSubject := cloneBOM(subject)
	badSubject.Metadata.Component.Name = "other"
	if _, err := badSubject.Marshal(); sbomCode(err) != nvkrerr.CodeUnverifiedRef {
		t.Fatalf("metadata/subject substitution must fail closed, got %v", err)
	}

	badIndex := *index
	badIndex.Entries = append([]IndexEntry(nil), index.Entries...)
	badIndex.Entries[1] = badIndex.Entries[0]
	if _, err := badIndex.Digest(); sbomCode(err) != nvkrerr.CodeInvalidCatalog {
		t.Fatalf("duplicate index artifact must not acquire an identity, got %v", err)
	}
	badIndex = *index
	badIndex.Entries = append([]IndexEntry(nil), index.Entries...)
	badIndex.Entries[0].ArtifactSHA = ""
	if _, err := badIndex.Digest(); sbomCode(err) != nvkrerr.CodeUnverifiedRef {
		t.Fatalf("unbound index artifact must not acquire an identity, got %v", err)
	}
}

func TestRunBuiltToolchainComposition(t *testing.T) {
	for _, builder := range []string{"oci-hermetic", catalog.BuilderPinnedTool} {
		t.Run(builder, func(t *testing.T) {
			res, digest := resolveCP(t)
			component := res.Components[0]
			component.FromSource = builder != catalog.BuilderPinnedTool
			component.BuilderType = builder
			component.ToolchainTool = "management-runtime"
			component.ToolchainImage, component.ToolchainImages = "", nil
			component.Tool = "aicr"
			component.ToolExecutable = &catalog.ToolPin{ExecutableDigest: "sha256:" + strings.Repeat("b", 64)}
			res.Components = []catalog.NamedComponent{component}
			boms, index, err := PerArtifact(res, digest, map[string]string{component.Name: "sha256:" + strings.Repeat("a", 64)})
			if err != nil {
				t.Fatal(err)
			}
			if err := index.Validate(); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, prop := range boms[component.Name].Metadata.Component.Properties {
				if prop.Name == "nvkr:toolchain" {
					t.Fatal("Run-built toolchain described as prebuilt image")
				}
				if prop.Name == "nvkr:toolchainTool" && prop.Value == component.ToolchainTool {
					found = true
				}
			}
			if !found {
				t.Fatal("SBOM omitted internal runtime selection")
			}
		})
	}
}
