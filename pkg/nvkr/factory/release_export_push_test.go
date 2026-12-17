// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/exportprofile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/registry"
	"sigs.k8s.io/yaml"
)

func TestReleaseExportPushDefaults(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name                           string
		value                          *bool
		publication, development, want bool
		code                           e.Code
	}{
		{"default on", nil, true, false, true, ""}, {"explicit true", &yes, true, false, true, ""}, {"explicit false", &no, true, false, false, ""},
		{"development off", nil, true, true, false, ""}, {"development opt out", &no, true, true, false, ""},
		{"development push refused", &yes, true, true, false, e.CodeEngineCapability},
		{"development precedence", &yes, false, true, false, e.CodeEngineCapability},
		{"no publication off", nil, false, false, false, ""}, {"no publication explicit false", &no, false, false, false, ""},
		{"no publication explicit true", &yes, false, false, false, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := authored.Environment{GitHubDevelopment: tc.development, Signing: cosignSigningProfile()}
			if tc.publication {
				env.Publication = &authored.Publication{RepositoryPrefix: "ghcr.io/example/project"}
			}
			got, err := effectiveExportPush([]authored.Export{{Name: "install", Push: tc.value}}, env)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			if err != nil || got["install"] != tc.want {
				t.Fatalf("push=%v err=%v", got, err)
			}
		})
	}
}

func TestReleaseExportPushPlanCapture(t *testing.T) {
	root, base, _ := exportFactoryFixture(t)
	env := base.Environment.Clone()
	env.Publication = &authored.Publication{RepositoryPrefix: "ghcr.io/example/project", CredentialRef: "github:GITHUB_TOKEN"}
	env.Signing = cosignSigningProfile()
	configureExportCosignFixture(t, root, base)
	writeSnapshotFixtureDocument(t, root, snapshotEnvironment, env)
	var defaultCapture []byte
	var defaultDigest string
	for _, mode := range []string{"default", "true", "false"} {
		t.Run(mode, func(t *testing.T) {
			definition := base.Definition.Clone()
			if mode != "default" {
				v := mode == "true"
				definition.Exports[0].Push = &v
			}
			writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
			plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, base.GeneratorVersion, CompileOptions{Exports: base.Exports})
			if err != nil {
				t.Fatal(err)
			}
			if plan.Exports[0].Push != (mode != "false") {
				t.Fatalf("effective Push=%t", plan.Exports[0].Push)
			}
			capture, err := json.Marshal(plan.Exports)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "default":
				defaultCapture, defaultDigest = capture, digest
			case "true":
				if !bytes.Equal(capture, defaultCapture) {
					t.Fatal("default and explicit true have different Plan export captures")
				}
			case "false":
				if digest == defaultDigest {
					t.Fatal("opt out did not change Plan digest")
				}
			}
			plan.Exports[0].Push = !plan.Exports[0].Push
			assertFactoryErrorCode(t, plan.Validate(), e.CodePipelineDrift)
		})
	}
	definition := base.Definition.Clone()
	definition.Outputs[0].Name = "exports"
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	_, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, base.GeneratorVersion, CompileOptions{Exports: base.Exports})
	assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
}

func TestReleaseExportPushFiles(t *testing.T) {
	for _, mode := range []string{"success", "registry down", "timeout", "bundle refused", "missing file", "missing bundle", "oversized file", "oversized bundle", "symlink", "push off", "unknown", "development", "local signer", "unsigned", "missing writer", "missing username", "missing password"} {
		t.Run(mode, func(t *testing.T) {
			handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(true))
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/manifests/") {
					count := writes.Add(1)
					if mode == "bundle refused" && count == 2 {
						w.WriteHeader(http.StatusForbidden)
						return
					}
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			root := t.TempDir()
			file, bundle := []byte("file: unchanged\n"), []byte(`{"synthetic":"bundle"}`)
			filePath, bundlePath := filepath.Join(root, "install.yaml"), filepath.Join(root, "install.yaml.sigstore.json")
			if err := os.WriteFile(filePath, file, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(bundlePath, bundle, 0600); err != nil {
				t.Fatal(err)
			}
			prefix := strings.TrimPrefix(server.URL, "http://") + "/project"
			plan := &Plan{Exports: []ExportPlan{{Name: "install", Push: true, Spec: exportPushSpecFixture("yaml")}}, Environment: authored.Environment{Publication: &authored.Publication{RepositoryPrefix: prefix, PlainHTTP: true, Anonymous: true}, Signing: cosignSigningProfile()}}
			export := "install"
			want := e.CodeVerifyFailed
			switch mode {
			case "oversized file", "oversized bundle":
				path, limit := filePath, int64(16<<20)
				if mode == "oversized bundle" {
					path, limit = bundlePath, exportprofile.MaxBundleBytes
				}
				f, err := os.OpenFile(path, os.O_WRONLY, 0600)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(limit + 1); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			case "missing writer", "missing username", "missing password":
				plan.Environment.Publication.RepositoryPrefix = "ghcr.io/example/project"
				plan.Environment.Publication.PlainHTTP = false
				plan.Environment.Publication.CredentialRef = "github:NVKR_REGISTRY_WRITE"
				plan.Environment.Publication.Anonymous = false
				t.Setenv("NVKR_REGISTRY_USER", "synthetic")
				t.Setenv("NVKR_CREDENTIAL", "synthetic")
				if mode != "missing password" {
					t.Setenv("NVKR_REGISTRY_USER", "")
				}
				if mode != "missing username" {
					t.Setenv("NVKR_CREDENTIAL", "")
				}
				want = e.CodeTrustPolicyMissing
			case "push off":
				plan.Exports[0].Push = false
				want = e.CodeInvalidCatalog
			case "unknown":
				export = "unknown"
				want = e.CodeInvalidCatalog
			case "development":
				plan.Environment.GitHubDevelopment = true
				want = e.CodeEngineCapability
			case "local signer":
				plan.Environment.LocalPublication = &authored.LocalPublication{}
				want = e.CodeEngineCapability
			case "unsigned":
				plan.Environment.Signing = nil
				want = e.CodeEngineCapability
			case "bundle refused":
				want = e.CodeRegistryAuthFailed
			case "registry down":
				server.Close()
				want = e.CodeUnavailable
			case "timeout":
				want = e.CodeTimeout
			}
			// Missing inputs use a fresh directory so no destructive fixture edits are needed.
			if mode == "missing file" {
				root = t.TempDir()
			}
			if mode == "missing bundle" {
				root = t.TempDir()
				if err := os.WriteFile(filepath.Join(root, "install.yaml"), file, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "symlink" {
				root = t.TempDir()
				if err := os.Symlink(filePath, filepath.Join(root, "install.yaml")); err != nil {
					t.Fatal(err)
				}
			}
			summary := filepath.Join(t.TempDir(), "summary")
			t.Setenv("GITHUB_STEP_SUMMARY", summary)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "timeout" {
				cancel()
			}
			before, readErr := os.ReadDir(root)
			if readErr != nil {
				t.Fatal(readErr)
			}
			gotFile, gotBundle, err := pushReleaseExportFiles(ctx, plan, export, root, func(context.Context, string, []string, cistore.PublicationOptions) error {
				t.Fatal("non-GHCR admission")
				return nil
			})
			after, readErr := os.ReadDir(root)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if len(before) != len(after) {
				t.Fatal("push changed its input directory")
			}
			for i := range before {
				if before[i].Name() != after[i].Name() || before[i].Type() != after[i].Type() {
					t.Fatal("push changed its input files")
				}
			}
			if mode != "success" {
				assertFactoryErrorCode(t, err, want)
				if gotFile != "" || gotBundle != "" {
					t.Fatal("partial push returned references")
				}
				if mode != "bundle refused" && writes.Load() != 0 {
					t.Fatal("refusal wrote registry")
				}
				if _, err := os.Stat(summary); !os.IsNotExist(err) {
					t.Fatal("failure wrote summary")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			options := delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}
			pulled, err := delivery.PullDocumentArtifact(t.Context(), strings.TrimPrefix(gotFile, "oci://"), releaseexport.FileMediaType, 16<<20, options)
			if err != nil || !bytes.Equal(file, pulled) {
				t.Fatal("file changed", err)
			}
			subject, err := delivery.DescribeDocumentArtifact(file, releaseexport.FileMediaType)
			if err != nil {
				t.Fatal(err)
			}
			pulled, err = delivery.PullDocumentArtifactWithSubject(t.Context(), strings.TrimPrefix(gotBundle, "oci://"), sbom.BundleMediaType, sbom.MaxBundleBytes, &subject, options)
			if err != nil || !bytes.Equal(bundle, pulled) {
				t.Fatal("bundle changed", err)
			}
			summaryRaw, err := os.ReadFile(summary)
			if err != nil || string(summaryRaw) != gotFile+"\n"+gotBundle+"\n" {
				t.Fatal("summary differs", err)
			}
			second, _, err := pushReleaseExportFiles(t.Context(), plan, export, root, cistore.AdmitPublication)
			if err != nil || second != gotFile {
				t.Fatal("rerun changes file reference", err)
			}
		})
	}
}

func TestReleaseExportPushAdmission(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_SERVER_URL", "https://github.com")
	t.Setenv("GITHUB_REPOSITORY", "example/project")
	t.Setenv("NVKR_REGISTRY_USER", "synthetic-user")
	t.Setenv("NVKR_CREDENTIAL", "synthetic-writer")
	t.Setenv(githubRepositoryTokenEnv, "synthetic-metadata")
	for _, tc := range []struct {
		name, credential string
		policy           e.Code
	}{
		{"platform missing", "github:GITHUB_TOKEN", e.CodeTrustPolicyMissing},
		{"platform unlinked", "github:GITHUB_TOKEN", e.CodeTrustPolicyMissing},
		{"platform public", "github:GITHUB_TOKEN", e.CodeTrustPolicyMissing},
		{"scoped missing created private", "github:NVKR_REGISTRY_WRITE", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := 0
			repository, options, err := admitGitHubPublicationRepository(t.Context(), Target{Ref: "ghcr.io/example/project/exports/install", CredentialRef: tc.credential}, false,
				func(_ context.Context, source string, repositories []string, opts cistore.PublicationOptions) error {
					called++
					if source != "example/project" || len(repositories) != 1 || repositories[0] != "ghcr.io/example/project/exports/install" || opts.Token != "synthetic-writer" || opts.RepositoryToken != "synthetic-metadata" || opts.PlatformToken != (tc.credential == "github:GITHUB_TOKEN") {
						t.Fatalf("wrong admission: %s %v %+v", source, repositories, opts)
					}
					if tc.policy != "" {
						return e.New(tc.policy, "synthetic admission refusal")
					}
					return nil
				})
			if tc.policy != "" {
				assertFactoryErrorCode(t, err, tc.policy)
			} else if err != nil || repository.Name() != "ghcr.io/example/project/exports/install" || options.PlatformToken {
				t.Fatalf("wrong admitted destination: %s %v", repository.Name(), err)
			}
			if called != 1 {
				t.Fatalf("admission calls=%d", called)
			}
		})
	}
	for _, tc := range []struct {
		name, hostOS, actions string
		code                  e.Code
	}{
		{"unsupported host", "darwin", "true", e.CodeEngineCapability}, {"not GitHub", "linux", "", e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GITHUB_ACTIONS", tc.actions)
			file, bundle, err := pushHostedReleaseExport(t.Context(), "/must-not-read", "/must-not-read", "/must-not-read", "install", "/must-not-read", tc.hostOS, cistore.AdmitPublication)
			assertFactoryErrorCode(t, err, tc.code)
			if file != "" || bundle != "" {
				t.Fatal("admission exposed references")
			}
		})
	}
}

func TestReleaseExportPushHostedPlanReplay(t *testing.T) {
	root, base, _ := exportFactoryFixture(t)
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(true)))
	defer server.Close()
	environment := base.Environment.Clone()
	environment.Publication = &authored.Publication{RepositoryPrefix: strings.TrimPrefix(server.URL, "http://") + "/project", PlainHTTP: true, Anonymous: true}
	environment.Signing = cosignSigningProfile()
	definition := base.Definition.Clone()
	definition.CosignTool = "cosign"
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	registryRaw, err := os.ReadFile(filepath.Join(root, "catalog", catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var registryDocument map[string]any
	if err := yaml.UnmarshalStrict(registryRaw, &registryDocument); err != nil {
		t.Fatal(err)
	}
	registryDocument["sources"].(map[string]any)["cosign"] = catalog.Source{Repo: "https://example.invalid/cosign", Tool: &catalog.ToolSource{Format: ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ExecutablePath: "cosign"}}
	writeSnapshotFixtureDocument(t, root, "catalog/"+catalog.RegistryFile, registryDocument)
	lock := readExportFixtureLock(t, root)
	lock.Pins["cosign"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1, Tool: &catalog.ToolPin{Format: ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ArchiveDigest: testCosignArchiveDigest, ExecutablePath: "cosign", ExecutableDigest: testCosignExecutableDigest}}
	writeExportFixtureLock(t, root, lock)
	refreshExportFixtureOverlay(t, root)
	writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
	plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, base.GeneratorVersion, CompileOptions{Exports: base.Exports})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "plan.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	files := t.TempDir()
	if err := os.WriteFile(filepath.Join(files, "install.yaml"), []byte("file: exact\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, "install.yaml.sigstore.json"), []byte(`{"synthetic":"bundle"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_SERVER_URL", "https://github.com")
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	for _, tc := range []struct {
		name, definition string
		code             e.Code
	}{
		{"matching inputs", snapshotDefinition, ""}, {"different paths", "other.json", e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, bundle, err := pushHostedReleaseExport(t.Context(), tc.definition, snapshotEnvironment, "plan.json", "install", files, "linux", cistore.AdmitPublication)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				if file != "" || bundle != "" {
					t.Fatal("drift exposed references")
				}
				return
			}
			if err != nil || !strings.HasPrefix(file, "oci://") || !strings.HasPrefix(bundle, "oci://") {
				t.Fatalf("refs=%s %s err=%v", file, bundle, err)
			}
		})
	}
	changed := plan.Definition.Clone()
	value := false
	changed.Exports[0].Push = &value
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, changed)
	file, bundle, err := pushHostedReleaseExport(t.Context(), snapshotDefinition, snapshotEnvironment, "plan.json", "install", files, "linux", cistore.AdmitPublication)
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	if file != "" || bundle != "" {
		t.Fatal("authored drift exposed references")
	}
}

func TestReleaseExportPushTokenRealms(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	for _, tc := range []struct{ host, realm string }{
		{"ghcr.io", "https://ghcr.io/token"},
		{"registry.gitlab.com", "https://gitlab.com/jwt/auth"},
		{"registry.example.invalid", ""},
	} {
		t.Run(tc.host, func(t *testing.T) {
			repo := tc.host + "/group/project/exports/install"
			options, err := releaseExportRegistryOptions(Target{Ref: repo})
			if err != nil {
				t.Fatal(err)
			}
			if !options.IsolatedTransport || options.Authority.RegistryHost != tc.host || options.Authority.TokenEndpoint != tc.realm || len(options.Authority.Repositories) != 1 || options.Authority.Repositories[0] != repo {
				t.Fatalf("incorrect authority: %+v", options.Authority)
			}
		})
	}
}

func TestReleaseExportPushDestinationLength(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name         string
		prefixLength int
		push         *bool
		code         e.Code
	}{
		{"last valid", 110, nil, ""},
		{"default too long", 111, nil, e.CodeInvalidCatalog},
		{"explicit too long", 111, &yes, e.CodeInvalidCatalog},
		{"disabled", 111, &no, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := authored.Environment{Signing: cosignSigningProfile(), Publication: &authored.Publication{RepositoryPrefix: "ghcr.io/example/" + strings.Repeat("p", tc.prefixLength)}}
			export := authored.Export{Name: strings.Repeat("x", 128), Push: tc.push}
			_, err := effectiveExportPush([]authored.Export{export}, env)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertFactoryErrorCode(t, err, tc.code)
			}
		})
	}
}

func TestReleaseExportPushRegistryOptionsRequireWriter(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	for _, missing := range []string{"username", "password"} {
		t.Run(missing, func(t *testing.T) {
			t.Setenv("NVKR_REGISTRY_USER", "synthetic")
			t.Setenv("NVKR_CREDENTIAL", "synthetic")
			if missing == "username" {
				t.Setenv("NVKR_REGISTRY_USER", "")
			} else {
				t.Setenv("NVKR_CREDENTIAL", "")
			}
			_, err := releaseExportRegistryOptions(Target{Ref: "ghcr.io/example/project/exports/install", CredentialRef: "github:NVKR_REGISTRY_WRITE"})
			assertFactoryErrorCode(t, err, e.CodeTrustPolicyMissing)
		})
	}
}

func TestReleaseExportPushRoutes(t *testing.T) {
	yes, no := true, false
	for _, route := range []string{"github", "gitlab registry", "GitLab", "Tekton", "local", "unsigned", "dry-run", "wrong issuer", "development", "quay", "gar", "gcr", "unknown registry", "long GitLab", "long Tekton"} {
		for mode, value := range []*bool{nil, &yes, &no} {
			t.Run(route+"/"+[]string{"default", "true", "false"}[mode], func(t *testing.T) {
				env := authored.Environment{Signing: cosignSigningProfile(), Publication: &authored.Publication{RepositoryPrefix: "ghcr.io/example/project"}}
				switch route {
				case "gitlab registry":
					env.Publication.RepositoryPrefix = "registry.gitlab.com/group/project"
				case "GitLab", "long GitLab":
					env.GitLab = &authored.GitLab{}
				case "Tekton", "long Tekton":
					env.Tekton = &authored.TektonExecution{}
				case "local":
					env.LocalPublication = &authored.LocalPublication{}
				case "unsigned":
					env.Signing = nil
				case "dry-run":
					env.Signing.Mode = "dry-run"
				case "wrong issuer":
					env.Signing.Issuer = "https://other.example.invalid"
				case "development":
					env.GitHubDevelopment = true
				case "quay":
					env.Publication.RepositoryPrefix = "quay.io/example/project"
				case "gar":
					env.Publication.RepositoryPrefix = "us-docker.pkg.dev/example/project"
				case "gcr":
					env.Publication.RepositoryPrefix = "gcr.io/example/project"
				case "unknown registry":
					env.Publication.RepositoryPrefix = "registry.example.invalid/project"
				}
				export := authored.Export{Name: "install", Push: value}
				if strings.HasPrefix(route, "long ") {
					env.Publication.RepositoryPrefix = "ghcr.io/example/" + strings.Repeat("p", 111)
					export.Name = strings.Repeat("x", 128)
				}
				supported := route == "github" || route == "gitlab registry"
				got, err := effectiveExportPush([]authored.Export{export}, env)
				if !supported && value != nil && *value {
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				} else if err != nil || got[export.Name] != (supported && (value == nil || *value)) {
					t.Fatalf("push=%v err=%v", got, err)
				}
				plan := &Plan{Environment: env, Exports: []ExportPlan{{Name: export.Name, Push: true}}}
				err = admitHostedExportPush(plan, export.Name)
				if !supported {
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestReleaseExportPushTransportBeforeAdmission(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_SERVER_URL", "https://github.com")
	t.Setenv("GITHUB_REPOSITORY", "example/project")
	t.Setenv("NVKR_REGISTRY_USER", "synthetic")
	t.Setenv("NVKR_CREDENTIAL", "synthetic")
	t.Setenv(githubRepositoryTokenEnv, "synthetic")
	for _, variable := range []string{"", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		t.Run(variable, func(t *testing.T) {
			t.Setenv("SSL_CERT_FILE", "")
			t.Setenv("SSL_CERT_DIR", "")
			if variable != "" {
				t.Setenv(variable, "/synthetic/override")
			}
			dir := t.TempDir()
			for _, suffix := range []string{".yaml", ".yaml.sigstore.json"} {
				if err := os.WriteFile(filepath.Join(dir, "install"+suffix), []byte("synthetic"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			plan := &Plan{Environment: authored.Environment{Signing: cosignSigningProfile(), Publication: &authored.Publication{RepositoryPrefix: "ghcr.io/example/project", CredentialRef: "github:NVKR_REGISTRY_WRITE"}}, Exports: []ExportPlan{{Name: "install", Push: true, Spec: exportPushSpecFixture("yaml")}}}
			calls := 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			file, bundle, err := pushReleaseExportFiles(ctx, plan, "install", dir, func(context.Context, string, []string, cistore.PublicationOptions) error {
				calls++
				// Even an ignored admission error cannot reach the network in
				// this test: canceled transport would instead return TIMEOUT.
				cancel()
				return e.New(e.CodeTrustPolicyMissing, "synthetic admission refusal")
			})
			assertFactoryErrorCode(t, err, e.CodeTrustPolicyMissing)
			want := 0
			if variable == "" {
				want = 1
			}
			if calls != want || file != "" || bundle != "" {
				t.Fatalf("calls=%d refs=%s %s", calls, file, bundle)
			}
		})
	}
}

func TestReleaseExportPushAdmissionBeforeFetch(t *testing.T) {
	_, base, _ := exportFactoryFixture(t)
	for _, route := range []string{"development", "GitLab", "Tekton"} {
		t.Run(route, func(t *testing.T) {
			definition := base.Definition.Clone()
			yes := true
			definition.Exports[0].Push = &yes
			env := base.Environment.Clone()
			switch route {
			case "development":
				env.GitHubDevelopment = true
			case "GitLab":
				env.GitLab = &authored.GitLab{}
			case "Tekton":
				env.Tekton = &authored.TektonExecution{}
			}
			// Catalog acquisition precedes export fetching. Refusing even this
			// loader proves neither catalog nor export network work can start.
			_, err := compileDocumentsForExports(t.Context(), "definition.yaml", definition, "environment.yaml", env, base.GeneratorVersion, CompileOptions{FetchExports: true}, func(context.Context, authored.Catalog) (*catalog.Stack, error) {
				t.Fatal("push refusal reached catalog/export acquisition")
				return nil, nil
			}, nil)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}

func configureExportCosignFixture(t *testing.T, root string, base *Plan) {
	t.Helper()
	base.Definition.CosignTool = "cosign"
	raw, err := os.ReadFile(filepath.Join(root, "catalog", catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.UnmarshalStrict(raw, &document); err != nil {
		t.Fatal(err)
	}
	document["sources"].(map[string]any)["cosign"] = catalog.Source{Repo: "https://example.invalid/cosign", Tool: &catalog.ToolSource{Format: ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ExecutablePath: "cosign"}}
	writeSnapshotFixtureDocument(t, root, "catalog/"+catalog.RegistryFile, document)
	lock := readExportFixtureLock(t, root)
	lock.Pins["cosign"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1, Tool: &catalog.ToolPin{Format: ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ArchiveDigest: testCosignArchiveDigest, ExecutablePath: "cosign", ExecutableDigest: testCosignExecutableDigest}}
	writeExportFixtureLock(t, root, lock)
	refreshExportFixtureOverlay(t, root)
}
