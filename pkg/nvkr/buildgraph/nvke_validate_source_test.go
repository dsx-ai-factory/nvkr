// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// The expected invocation follows the Makefile and Dockerfile at the pinned source
// revision. A source pin update requires reviewing that producer contract again.
func TestNVKEValidateSourceProducer(t *testing.T) {
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/nvke"))
	if err != nil {
		t.Fatal(err)
	}
	pin, err := cat.SourcePin("nvke")
	if err != nil {
		t.Fatal(err)
	}
	if pin.Commit != "dadd39df3fee99ce9ddd20a119b1a4e040c0968c" ||
		pin.TreeHash != "ec844a961023fed11fd1b28f5818f29cd1beb1fc" ||
		pin.SourceDateEpoch != 1797379604 || pin.Tag != "v0.25.0-rc.6" {
		t.Fatalf("review validation image producer at updated source: %+v", pin)
	}
	component := cat.Components["nvke-validate"]
	if component.Commit != pin.Commit || component.TreeHash != pin.TreeHash || component.SourceDate != pin.SourceDateEpoch || !component.FromSource || component.Prebuilt != nil {
		t.Fatalf("producer is not bound to the selected source: %+v", component)
	}
	if !reflect.DeepEqual(component.VersionStamp, map[string]string{"BUILD_VERSION": pin.Tag, "GIT_VERSION": pin.Commit}) {
		t.Fatalf("incorrect source stamps: %v", component.VersionStamp)
	}
	doc, err := definition.LoadDefinition(t.Context(), "../../../inputs/definitions/nvke/validate.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wantOutput := definition.DefinitionOutput{
		Name: "nvke-validate", Format: definition.OutputOCI,
		Catalog:    &definition.Catalog{Base: "../../catalogs/nvke"},
		Components: []string{"nvke-validate"}, Platforms: []string{"linux/amd64", "linux/arm64"},
	}
	if !reflect.DeepEqual(doc.Outputs, []definition.DefinitionOutput{wantOutput}) || doc.Catalog.Base != "../../catalogs/nvke" || doc.SBOMTool != "syft-module-tags" || doc.CosignTool != "cosign-module-tags" {
		t.Fatalf("optional Definition changed its exact output or tool selection: %+v", doc)
	}
	for _, tc := range []struct {
		platform string
		arch     string
		wantCode e.Code
	}{
		{platform: "linux/amd64", arch: "amd64"},
		{platform: "linux/arm64", arch: "arm64"},
		{platform: "linux/riscv64", wantCode: e.CodeInvalidCatalog},
		{platform: "darwin/arm64", wantCode: e.CodeInvalidCatalog},
		{platform: "", wantCode: e.CodeInvalidCatalog},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			resolved, err := Resolve(cat, Selection{Components: []string{"nvke-validate"}, Platform: tc.platform, OutputFormat: "oci"})
			if tc.wantCode != "" {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != tc.wantCode {
					t.Fatalf("wanted %s, got %v", tc.wantCode, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			graph := mustCompile(t, resolved)
			builds := 0
			for _, node := range graph.Nodes {
				if node.Kind != ir.KindBuild {
					continue
				}
				builds++
				wantCommand := []string{"sh", "-ec", "buildctl-daemonless.sh build --frontend dockerfile.v0 --local context=/src/. " +
					"--local dockerfile=/src/controller/test/e2e --opt platform=" + tc.platform +
					` --opt "build-arg:SOURCE_DATE_EPOCH=$SOURCE_DATE_EPOCH" --opt "build-arg:VALIDATE_VERSION=$BUILD_VERSION" ` +
					`--opt "build-arg:VALIDATE_REVISION=$GIT_VERSION" --output type=oci,dest=/src/bin/nvke-validate-` + tc.arch + ".oci.tar,oci-mediatypes=true,rewrite-timestamp=true"}
				if !reflect.DeepEqual(node.Command, wantCommand) {
					t.Fatalf("producer invocation differs from reviewed upstream contract:\ngot  %q\nwant %q", node.Command, wantCommand)
				}
				if node.SourceCommit != pin.Commit || node.SourceTreeHash != pin.TreeHash || node.BuilderType != ir.BuilderBuildKit || node.OutputType != "oci-image" ||
					node.Toolchain != "moby/buildkit:v0.35.1-rootless@sha256:7d02292556e66feea6d2d89b7ec143503b57e4f59a4efc6b7ece8547e4d3e5be" ||
					node.Network != ir.NetworkDefault || !node.SourceReadOnly || node.WriteDir != "bin" || node.ArtifactPath != "bin/nvke-validate-"+tc.arch+".oci.tar" {
					t.Fatalf("unexpected build: %+v", node)
				}
				env := make(map[string]string)
				for _, variable := range node.Env {
					env[variable.Name] = variable.Value
				}
				if env["SOURCE_DATE_EPOCH"] != strconv.FormatInt(pin.SourceDateEpoch, 10) || env["BUILD_VERSION"] != pin.Tag || env["GIT_VERSION"] != pin.Commit {
					t.Fatalf("build lost its source epoch/version/revision: %v", env)
				}
			}
			if builds != 1 {
				t.Fatalf("build nodes=%d, want 1", builds)
			}
		})
	}
}

// TestNVKEValidateUpstreamContract checks exact upstream blob integrity, not a
// partial Makefile or Dockerfile grammar. Supply an independently fetched snapshot
// of the pinned source; the ordinary producer test remains offline. Any change to
// these files requires source review before updating this contract. This check
// does not execute the Dockerfile, prove module availability or build an image.
func TestNVKEValidateUpstreamContract(t *testing.T) {
	root := os.Getenv("NVKR_NVKE_VALIDATE_SOURCE_DIR")
	if root == "" {
		t.Skip("set NVKR_NVKE_VALIDATE_SOURCE_DIR to the pinned NVKE source snapshot")
	}
	for _, tc := range []struct{ path, digest string }{
		{"controller/test/e2e/Makefile", "a92b11f09ddabd3aad20bf3f674ceb1a9ce4d4cc73fa21ddfacc20c143d0a461"},
		{"controller/test/e2e/Dockerfile", "6491acba4a56ec6bd18db2516653c2d1236d7d2bc644c2ad2c4492df7a4641cc"},
		{"controller/test/e2e/Dockerfile.dockerignore", "af8f8b68d1a197d4f68032fd3645e872dc89f640fcbd80a2b4f52dd147813653"},
		{"controller/test/e2e/go.mod", "d8dbb1048c22f925e68acd9776d71f6f7fb91380b52749980b3388f2958c8626"},
		{"controller/test/e2e/go.sum", "bd3e5fd05e3db76d98b4db486518b988908415c63d4ac022a215af7e32ec394e"},
		{"controller/api/go.mod", "c8e53802ebaaa543d1a93b8a28963271dbdc1a1908aa7b51df8810bd0fe83775"},
		{"controller/api/go.sum", "586d27540d3ea42ed2d06a41fcf98952869fb8cb0c8b4e58d51a00b57032d60f"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(tc.path)))
			if err != nil {
				t.Fatal(err)
			}
			// Raw SHA-256 is exact blob integrity, never structured identity.
			if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != tc.digest {
				t.Fatalf("upstream contract changed in %s: got %s, want %s; review the producer against the pinned source", tc.path, got, tc.digest)
			}
		})
	}
}
