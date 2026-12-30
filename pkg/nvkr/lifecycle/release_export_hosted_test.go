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
	"github.com/google/go-containerregistry/pkg/name"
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
		{name: "good"}, {name: "json"}, {name: "rerun"}, {name: "composite"}, {name: "credentialed"},
		{"missing reader user", e.CodeTrustPolicyMissing}, {"missing reader password", e.CodeTrustPolicyMissing}, {"missing reader", e.CodeTrustPolicyMissing},
		{"foreign workflow", e.CodeUntrustedSigner}, {"definition path", e.CodeUnverifiedRef}, {"environment path", e.CodeUnverifiedRef},
		{"noncanonical reference", e.CodeVerifyFailed}, {"not GitHub Actions", e.CodeEngineCapability}, {"non GitHub server", e.CodeEngineCapability},
		{"other repository", e.CodeVerifyFailed}, {"other Definition", e.CodeUnverifiedRef}, {"other Environment", e.CodeUnverifiedRef},
		{"other Run", e.CodeVerifyFailed}, {"future attempt", e.CodeVerifyFailed}, {"tampered Data", e.CodePipelineDrift}, {"local schema", e.CodeInvalidCatalog},
		{"unknown export", e.CodeEngineCapability}, {"wrong host", e.CodeEngineCapability}, {"sign failure", e.CodeSignatureInvalid}, {"existing output", e.CodeImmutableViolation}, {"existing symlink", e.CodeImmutableViolation}, {"existing file", e.CodeImmutableViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := publishingLifecycleExportFixture(t)
			extension := ".yaml"
			if tc.name == "json" {
				extension = ".json"
				plan.Exports[0].Spec.Data = bytes.Replace(plan.Exports[0].Spec.Data, []byte("format: yaml"), []byte("format: json"), 1)
				plan.Exports[0].Spec.SHA256 = "sha256:" + sign.ReleaseExportSubjectSHA256(plan.Exports[0].Spec.Data)
				mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
					pin := lock.ExportFiles["install-spec"]
					pin.SHA256 = plan.Exports[0].Spec.SHA256
					lock.ExportFiles["install-spec"] = pin
				})
				var err error
				plan, err = CompileFiles(t.Context(), "definition.json", "environment.json", plan.GeneratorVersion, factory.CompileOptions{Exports: plan.Exports})
				if err != nil {
					t.Fatal(err)
				}
			}
			credentialed := tc.name == "credentialed" || strings.HasPrefix(tc.name, "missing reader")
			if credentialed {
				plan.Environment.Publication.Anonymous = false
				plan.Environment.Publication.CredentialRef = "github:GITHUB_TOKEN"
				writeCanonicalTestFile(t, "environment.json", plan.Environment)
				var err error
				plan, err = CompileFiles(t.Context(), "definition.json", "environment.json", plan.GeneratorVersion, factory.CompileOptions{Exports: plan.Exports})
				if err != nil {
					t.Fatal(err)
				}
			}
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
			if tc.name == "noncanonical reference" {
				reference = strings.Replace(reference, "@", ":alias@", 1)
				parsed, err := name.NewDigest(reference, name.StrictValidation)
				if err != nil || parsed.Name() != fixture.reference {
					t.Fatalf("fixture must parse to the same canonical digest: %v", err)
				}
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
			t.Setenv("NVKR_REGISTRY_USER", "")
			t.Setenv("NVKR_CREDENTIAL", "")
			if credentialed {
				if tc.name != "missing reader user" && tc.name != "missing reader" {
					t.Setenv("NVKR_REGISTRY_USER", "synthetic-reader")
				}
				if tc.name != "missing reader password" && tc.name != "missing reader" {
					t.Setenv("NVKR_CREDENTIAL", "synthetic-password")
				}
			}
			switch tc.name {
			case "foreign workflow":
				t.Setenv("GITHUB_WORKFLOW_REF", "example/repo/.github/workflows/foreign.yml@refs/heads/main")
			case "not GitHub Actions":
				t.Setenv("GITHUB_ACTIONS", "false")
			case "non GitHub server":
				t.Setenv("GITHUB_SERVER_URL", "https://github.example.test")
			}
			consumerCalls, signCalls := 0, 0
			var held *delivery.Publication
			consumer := func(options ConsumerOptions) (*Consumer, error) {
				consumerCalls++
				wantCredential := sign.Credential{}
				if credentialed {
					wantCredential = sign.Credential{Registry: "registry.example.test", Username: "synthetic-reader", Password: "synthetic-password"}
				}
				if options.Registry.Anonymous == credentialed || options.Credential != wantCredential || options.Registry.Username != wantCredential.Username || options.Registry.Password != wantCredential.Password {
					t.Fatal("consumer lost its exact registry reader")
				}
				if options.CosignDigest != "sha256:"+strings.Repeat("2", 64) {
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
				if statement.Subject[0].Name != "install"+extension {
					t.Fatalf("wrong signed subject name: %s", statement.Subject[0].Name)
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
			if tc.name == "existing symlink" {
				if err := os.Symlink(filepath.Join(out, "missing"), out); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "existing file" {
				if err := os.WriteFile(out, []byte("existing"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "existing output" {
				if err := os.Mkdir(out, 0700); err != nil {
					t.Fatal(err)
				}
			}
			environmentPath := "environment.json"
			if tc.name == "definition path" {
				raw, err := os.ReadFile(definitionPath)
				if err != nil {
					t.Fatal(err)
				}
				definitionPath = "same-definition.json"
				exportTestWrite(t, definitionPath, raw)
			}
			if tc.name == "environment path" {
				raw, err := os.ReadFile(environmentPath)
				if err != nil {
					t.Fatal(err)
				}
				environmentPath = "same-environment.json"
				exportTestWrite(t, environmentPath, raw)
			}
			err = signHostedReleaseExport(t.Context(), definitionPath, environmentPath, "plan.json", selected, reference, out, host, consumer, signer)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				switch tc.name {
				case "noncanonical reference", "definition path", "environment path", "foreign workflow", "missing reader", "missing reader user", "missing reader password", "not GitHub Actions", "non GitHub server", "wrong host":
					if consumerCalls != 0 {
						t.Fatal("rejected invocation reached Release consumption")
					}
				}
				late := tc.name == "sign failure"
				if signCalls != 0 && !late {
					t.Fatal("rejected input reached signing")
				}
				if strings.HasPrefix(tc.name, "existing ") {
					info, statErr := os.Lstat(out)
					if statErr != nil {
						t.Fatal(statErr)
					}
					switch tc.name {
					case "existing output":
						entries, err := os.ReadDir(out)
						if err != nil || len(entries) != 0 {
							t.Fatal("existing directory changed")
						}
					case "existing file":
						raw, err := os.ReadFile(out)
						if err != nil || string(raw) != "existing" {
							t.Fatal("existing file changed")
						}
					case "existing symlink":
						if info.Mode()&os.ModeSymlink == 0 {
							t.Fatal("existing symlink changed")
						}
					}
				} else {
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
				file, err := os.ReadFile(filepath.Join(out, "install"+extension))
				if err != nil || !bytes.Equal(file, signed) {
					t.Fatalf("file differs: %v", err)
				}
				bundle, err := os.ReadFile(filepath.Join(out, "install"+extension+".sigstore.json"))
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
