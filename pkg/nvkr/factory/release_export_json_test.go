// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/registry"
)

func exportPushSpecFixture(format string) ExportFilePlan {
	raw := bytes.Replace(exportSpecBytes("install", "install-schema"), []byte("format: yaml"), []byte("format: "+format), 1)
	return ExportFilePlan{Data: raw, SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256(raw))}
}

func jsonExportFixture(t *testing.T, root string, plan *Plan) *Plan {
	t.Helper()
	capture := &plan.Exports[0].Spec
	capture.Data = bytes.Replace(capture.Data, []byte("format: yaml"), []byte("format: json"), 1)
	capture.SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256(capture.Data))
	lock := readExportFixtureLock(t, root)
	pin := lock.ExportFiles[capture.Pin]
	pin.SHA256 = capture.SHA256
	lock.ExportFiles[capture.Pin] = pin
	writeExportFixtureLock(t, root, lock)
	refreshExportFixtureOverlay(t, root)
	return recompileExportFixture(t, root, plan)
}

func TestGitHubReleaseExportJSONPaths(t *testing.T) {
	for _, tc := range []struct {
		name         string
		push, scoped bool
	}{
		{name: "retained only"},
		{name: "separate push", push: true},
		{name: "inline push", push: true, scoped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			plan.Definition.Exports[0].Push = &tc.push
			if tc.scoped {
				plan.Environment.Publication.CredentialRef = ProductionRegistryWriteCredential
			}
			plan = jsonExportFixture(t, root, plan)
			bundle, err := Render(t.Context(), plan, EngineGitHub)
			if err != nil {
				t.Fatal(err)
			}
			second, err := Render(t.Context(), plan, EngineGitHub)
			if err != nil || !maps.EqualFunc(bundle.Files, second.Files, bytes.Equal) {
				t.Fatalf("JSON workflow regeneration changed bytes: %v", err)
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
			doc := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
			job := doc.Jobs[githubExportJobID("install")]
			uploads := 0
			for _, step := range job.Steps {
				if step.ID != githubExportUploadID {
					continue
				}
				uploads++
				if got, want := step.With["path"], "nvkr-export/install/install.json\nnvkr-export/install/install.json.sigstore.json"; got != want {
					t.Fatalf("upload paths=%q, want %q", got, want)
				}
			}
			if uploads != 1 {
				t.Fatalf("uploads=%d", uploads)
			}
			if _, exists := doc.Jobs[githubExportPushJobID("install")]; exists != (tc.push && !tc.scoped) {
				t.Fatal("JSON changed push job admission")
			}
			changed := bytes.Replace(bundle.Files[bundle.WorkflowPath], []byte("install.json"), []byte("install.yaml"), 1)
			if bytes.Equal(changed, bundle.Files[bundle.WorkflowPath]) {
				t.Fatal("fixture did not exercise a JSON retained path")
			}
			bundle.Files[bundle.WorkflowPath] = changed
			assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), plan, bundle), e.CodePipelineDrift)
		})
	}
}

func TestReleaseExportPushFormats(t *testing.T) {
	for _, tc := range []struct {
		format, file, mediaType string
	}{
		{"yaml", "file: unchanged\n", releaseexport.FileMediaType},
		{"json", "{\n  \"file\": \"unchanged\"\n}\n", releaseexport.JSONFileMediaType},
	} {
		t.Run(tc.format, func(t *testing.T) {
			server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(true)))
			defer server.Close()
			root := t.TempDir()
			filename := "install." + tc.format
			bundle := []byte(`{"synthetic":"bundle"}`)
			for _, file := range []struct {
				name string
				raw  []byte
			}{{filename, []byte(tc.file)}, {filename + ".sigstore.json", bundle}} {
				if err := os.WriteFile(filepath.Join(root, file.name), file.raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			plan := &Plan{Exports: []ExportPlan{{Name: "install", Push: true, Spec: exportPushSpecFixture(tc.format)}}, Environment: authored.Environment{
				Publication: &authored.Publication{RepositoryPrefix: strings.TrimPrefix(server.URL, "http://") + "/project", PlainHTTP: true, Anonymous: true}, Signing: cosignSigningProfile(),
			}}
			t.Setenv("GITHUB_STEP_SUMMARY", "")
			fileRef, bundleRef, err := pushReleaseExportFiles(t.Context(), plan, "install", root, cistore.AdmitPublication)
			if err != nil {
				t.Fatal(err)
			}
			options := delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}
			pulled, err := delivery.PullDocumentArtifact(t.Context(), strings.TrimPrefix(fileRef, "oci://"), tc.mediaType, 16<<20, options)
			if err != nil || string(pulled) != tc.file {
				t.Fatalf("file round trip=%q: %v", pulled, err)
			}
			subject, err := delivery.DescribeDocumentArtifact([]byte(tc.file), tc.mediaType)
			if err != nil {
				t.Fatal(err)
			}
			pulled, err = delivery.PullDocumentArtifactWithSubject(t.Context(), strings.TrimPrefix(bundleRef, "oci://"), sbom.BundleMediaType, 16<<20, &subject, options)
			if err != nil || !bytes.Equal(pulled, bundle) {
				t.Fatalf("bundle round trip=%q: %v", pulled, err)
			}
			wrongType := releaseexport.FileMediaType
			if tc.format == "yaml" {
				wrongType = releaseexport.JSONFileMediaType
			}
			_, err = delivery.PullDocumentArtifact(t.Context(), strings.TrimPrefix(fileRef, "oci://"), wrongType, 16<<20, options)
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
			again, againBundle, err := pushReleaseExportFiles(t.Context(), plan, "install", root, cistore.AdmitPublication)
			if err != nil || again != fileRef || againBundle != bundleRef {
				t.Fatalf("repeat push changed references: %s %s %v", again, againBundle, err)
			}
		})
	}
}

func TestReleaseExportPushFormatAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, format string
		corrupt      bool
		code         e.Code
	}{
		{"unknown format", "xml", false, e.CodeInvalidCatalog},
		{"changed capture", "json", true, e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
			defer server.Close()
			spec := exportPushSpecFixture(tc.format)
			if tc.corrupt {
				spec.Data = append(spec.Data, '\n')
			}
			plan := &Plan{Exports: []ExportPlan{{Name: "install", Push: true, Spec: spec}}, Environment: authored.Environment{
				Publication: &authored.Publication{RepositoryPrefix: strings.TrimPrefix(server.URL, "http://") + "/project", PlainHTTP: true, Anonymous: true}, Signing: cosignSigningProfile(),
			}}
			file, bundle, err := pushReleaseExportFiles(t.Context(), plan, "install", "/must-not-read", func(context.Context, string, []string, cistore.PublicationOptions) error {
				t.Fatal("invalid format or capture reached publication admission")
				return nil
			})
			assertFactoryErrorCode(t, err, tc.code)
			if calls.Load() != 0 || file != "" || bundle != "" {
				t.Fatal("invalid format or capture performed registry work")
			}
		})
	}
}
