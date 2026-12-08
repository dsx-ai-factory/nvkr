// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"sigs.k8s.io/yaml"
)

const hostedExportIdentity = `^https://github\.com/example/repo/\.github/workflows/nvkr-run\.yml@refs/heads/main$`

func publishingLifecycleExportFixture(t *testing.T) *factory.Plan {
	t.Helper()
	base := exportLifecycleInputsFixture(t)
	raw, err := os.ReadFile("catalog/" + catalog.RegistryFile)
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
		t.Fatal(err)
	}
	registry["sources"].(map[string]any)["cosign"] = catalog.Source{Repo: "https://example.invalid/cosign", Tool: &catalog.ToolSource{Format: factory.ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ExecutablePath: "cosign"}}
	writeCanonicalTestFile(t, "catalog/"+catalog.RegistryFile, registry)
	mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
		lock.Pins["cosign"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1, Tool: &catalog.ToolPin{Format: factory.ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ArchiveDigest: "sha256:" + strings.Repeat("1", 64), ExecutablePath: "cosign", ExecutableDigest: "sha256:" + strings.Repeat("2", 64)}}
	})
	base.Definition.CosignTool = "cosign"
	base.Environment.Publication = &authored.Publication{RepositoryPrefix: "registry.example.test/product", Anonymous: true}
	base.Environment.Signing = &authored.Signing{Mode: factory.SigningModeCosign, Identity: hostedExportIdentity, Issuer: "https://token.actions.githubusercontent.com"}
	writeCanonicalTestFile(t, "definition.json", base.Definition)
	writeCanonicalTestFile(t, "environment.json", base.Environment)
	plan, _, err := factory.CaptureCompileFiles(t.Context(), ".", "definition.json", "environment.json", base.GeneratorVersion, factory.CompileOptions{Exports: base.Exports})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestReleaseExportHostedCaller(t *testing.T) {
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{name: "good"}, {name: "rerun"}, {name: "composite"},
		{"other repository", e.CodeVerifyFailed}, {"other Definition", e.CodeUnverifiedRef}, {"other Environment", e.CodeUnverifiedRef},
		{"other Run", e.CodeVerifyFailed}, {"future attempt", e.CodeVerifyFailed}, {"tampered Data", e.CodePipelineDrift}, {"local schema", e.CodeInvalidCatalog},
		{"unknown export", e.CodeEngineCapability}, {"wrong host", e.CodeEngineCapability}, {"sign failure", e.CodeSignatureInvalid}, {"existing output", e.CodeImmutableViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := publishingLifecycleExportFixture(t)
			definitionPath := "definition.json"
			if tc.name == "composite" {
				member := plan.Definition.Clone()
				member.Exports = nil
				writeCanonicalTestFile(t, "member.json", member)
				digest, err := member.Digest()
				if err != nil {
					t.Fatal(err)
				}
				definitionPath = "composite.json"
				writeCanonicalTestFile(t, definitionPath, authored.CompositeDefinition{APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind, Metadata: authored.Metadata{Name: "composite-export"}, Exports: plan.Definition.Exports, Members: []authored.CompositeMember{{Name: member.Metadata.Name, Definition: "member.json", Digest: digest}}})
				var err2 error
				plan, err2 = CompileFiles(t.Context(), definitionPath, "environment.json", plan.GeneratorVersion, factory.CompileOptions{Exports: plan.Exports})
				if err2 != nil {
					t.Fatal(err2)
				}
			}
			attempt, producing := "1", "https://github.com/example/repo/actions/runs/123/attempts/1"
			switch tc.name {
			case "rerun":
				attempt = "2"
			case "other Run":
				producing = "https://github.com/example/repo/actions/runs/124/attempts/1"
			case "future attempt":
				producing = "https://github.com/example/repo/actions/runs/123/attempts/2"
			}
			fixture := exactInputFixtureForPlanAndInvocation(t, plan.Definition, plan.Environment, plan, producing, func(request *delivery.PublicationRequest) {
				request.Release.Composition = plan.Composition.Clone()
				if plan.Composition != nil {
					request.Release.DefinitionDigest = plan.DefinitionDigest
				}
			})
			fixture.reference = plan.Targets["release"].Ref + "@" + fixture.rootDigest
			reference := fixture.reference
			if tc.name == "other repository" {
				reference = "registry.example.test/other@" + fixture.rootDigest
			}
			if tc.name == "other Definition" {
				definition := plan.Definition.Clone()
				definition.Metadata.Name = "different"
				writeCanonicalTestFile(t, definitionPath, definition)
			}
			if tc.name == "other Environment" {
				environment := plan.Environment.Clone()
				environment.Metadata.Name = "different"
				writeCanonicalTestFile(t, "environment.json", environment)
			}
			if tc.name == "tampered Data" {
				plan.Exports[0].Spec.Data = append(plan.Exports[0].Spec.Data, ' ')
			}
			if tc.name == "local schema" {
				plan.Exports[0].Spec.Data = bytes.ReplaceAll(plan.Exports[0].Spec.Data, []byte("schema: {pin: install-schema}"), []byte("schema: {file: schema.json, sha256: "+plan.Exports[0].Schema.SHA256+"}"))
				plan.Exports[0].Spec.SHA256 = "sha256:" + sign.ReleaseExportSubjectSHA256(plan.Exports[0].Spec.Data)
			}
			raw, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			exportTestWrite(t, "plan.json", raw)
			for key, value := range map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "example/repo", "GITHUB_WORKFLOW_REF": "example/repo/.github/workflows/nvkr-run.yml@refs/heads/main", "GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": attempt} {
				t.Setenv(key, value)
			}
			consumerCalls, signCalls := 0, 0
			var held *delivery.Publication
			consumer := func(options ConsumerOptions) (*Consumer, error) {
				consumerCalls++
				if options.CosignDigest != "sha256:"+strings.Repeat("2", 64) || options.Credential != (sign.Credential{}) {
					t.Fatal("consumer lost exact pinned tool or gained credentials")
				}
				c := fixture.consumer(t, &held)
				verifier := c.verifier.(*releaseVerifier)
				verifier.record.Identity = hostedExportIdentity
				verifier.record.Issuer = plan.Environment.Signing.Issuer
				verifier.record.ObservedIdentity = "https://github.com/example/repo/.github/workflows/nvkr-run.yml@refs/heads/main"
				verifier.record.ObservedIssuer = plan.Environment.Signing.Issuer
				return c, nil
			}
			var signed []byte
			signer := func(_ context.Context, path, digest, identity, issuer string, statement sign.ReleaseExportStatement, file []byte, _ string) ([]byte, error) {
				signCalls++
				if path != ".nvkr/factory/tools/cosign/cosign" || digest != "sha256:"+strings.Repeat("2", 64) || identity != hostedExportIdentity || issuer != plan.Environment.Signing.Issuer {
					t.Fatal("signer lost pinned inputs")
				}
				if statement.Predicate.Run != "https://github.com/example/repo/actions/runs/123" || statement.Predicate.Attempt != attempt || statement.Predicate.Release != reference || statement.Predicate.Spec != plan.Exports[0].Spec.SHA256 || statement.Predicate.Schema != plan.Exports[0].Schema.SHA256 || statement.Subject[0].Digest.SHA256 != sign.ReleaseExportSubjectSHA256(file) {
					t.Fatalf("wrong signed statement: %+v", statement)
				}
				signed = append([]byte(nil), file...)
				if tc.name == "sign failure" {
					return nil, e.New(e.CodeSignatureInvalid, "synthetic signer failure")
				}
				return []byte("synthetic bundle"), nil
			}
			host, selected := "linux", "install"
			if tc.name == "wrong host" {
				host = "darwin"
			}
			if tc.name == "unknown export" {
				selected = "unknown"
			}
			out := filepath.Join(t.TempDir(), "output")
			if tc.name == "existing output" {
				if err := os.Mkdir(out, 0700); err != nil {
					t.Fatal(err)
				}
			}
			err = signHostedReleaseExport(t.Context(), definitionPath, "environment.json", "plan.json", selected, reference, out, host, consumer, signer)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				late := tc.name == "sign failure" || tc.name == "existing output"
				if signCalls != 0 && !late {
					t.Fatal("rejected input reached signing")
				}
				if tc.name != "existing output" {
					if _, err := os.Stat(out); !os.IsNotExist(err) {
						t.Fatal("failed export published partial files")
					}
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if signCalls != 1 || consumerCalls != 1 {
					t.Fatal("expected one verification and signing")
				}
				file, err := os.ReadFile(filepath.Join(out, "install.yaml"))
				if err != nil || !bytes.Equal(file, signed) {
					t.Fatalf("file differs: %v", err)
				}
				bundle, err := os.ReadFile(filepath.Join(out, "install.yaml.sigstore.json"))
				if err != nil || string(bundle) != "synthetic bundle" {
					t.Fatalf("bundle differs: %v", err)
				}
			}
			if held != nil {
				if _, err := held.Description(reference); err == nil {
					t.Fatal("held Release was not closed")
				}
			}
		})
	}
}
