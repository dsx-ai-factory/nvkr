// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestReleaseExportJSONVerify(t *testing.T) {
	for _, tc := range []struct {
		name         string
		localFile    bool
		localBundle  bool
		explicit     bool
		fallback     bool
		wrongFormat  bool
		unknownMedia bool
		code         e.Code
	}{
		{name: "local", localFile: true, localBundle: true},
		{name: "OCI discovery"},
		{name: "OCI fallback discovery", fallback: true},
		{name: "OCI explicit", explicit: true},
		{name: "local file OCI bundle", localFile: true},
		{name: "OCI file local bundle", localBundle: true},
		{name: "OCI file local bundle signed format mismatch", localBundle: true, wrongFormat: true, code: e.CodeVerifyFailed},
		{name: "OCI signed format mismatch", wrongFormat: true, code: e.CodeVerifyFailed},
		{name: "local file OCI signed format mismatch", localFile: true, wrongFormat: true, code: e.CodeVerifyFailed},
		{name: "OCI unknown media", unknownMedia: true, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(!tc.fallback)))
			defer server.Close()
			options := ReleaseExportVerificationOptions{ConsumerOptions: ConsumerOptions{Registry: delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}}}
			repo := strings.TrimPrefix(server.URL, "http://") + "/exports/install"
			file := []byte("{\n  \"release\": \"test\"\n}\n")
			statement := exportTestStatement(file)
			statement.Subject[0].Name = "install.json"
			if tc.wrongFormat {
				statement.Subject[0].Name = "install.yaml"
			}
			bundle := exportTestBundle(t, exportTestCanonical(t, statement), exportTestIdentity, exportTestIssuer)
			media := releaseexport.JSONFileMediaType
			if tc.unknownMedia {
				media = "application/vnd.nvkr.other.v1+json"
			}
			fileRef, err := delivery.PushDocumentArtifact(t.Context(), repo, media, file, options.Registry)
			if err != nil {
				t.Fatal(err)
			}
			subject, err := delivery.DescribeDocumentArtifact(file, media)
			if err != nil {
				t.Fatal(err)
			}
			bundleRef, err := delivery.PushDocumentArtifactWithSubject(t.Context(), repo, sbom.BundleMediaType, bundle, &subject, options.Registry)
			if err != nil {
				t.Fatal(err)
			}
			fileInput, bundleInput := "oci://"+fileRef, ""
			if tc.localFile {
				// A local name deliberately does not select the signed format.
				fileInput = filepath.Join(t.TempDir(), "downloaded-file")
				exportTestWrite(t, fileInput, file)
			}
			if tc.localBundle {
				bundleInput = filepath.Join(t.TempDir(), "bundle.json")
				exportTestWrite(t, bundleInput, bundle)
			} else if tc.explicit || tc.localFile {
				bundleInput = "oci://" + bundleRef
			}
			calls := 0
			runner := sign.RunnerFunc(func(context.Context, string, []string, io.Writer, io.Writer) error { calls++; return nil })
			got, err := verifyReleaseExportFilesWith(t.Context(), runner, statement.Predicate.Release, exportTestIdentity, exportTestIssuer, fileInput, bundleInput, options)
			if tc.code != "" {
				requireLifecycleCode(t, err, tc.code)
				if !reflect.DeepEqual(got, ReleaseExportVerification{}) {
					t.Fatal("refusal exposed output")
				}
				if tc.unknownMedia && calls != 0 {
					t.Fatal("unknown media type reached signer")
				}
				return
			}
			if err != nil || !bytes.Equal(got.File, file) || got.Predicate != statement.Predicate || calls != 1 {
				t.Fatalf("verify: result=%+v calls=%d err=%v", got, calls, err)
			}
			if !tc.localBundle && got.BundleReference != "oci://"+bundleRef {
				t.Fatalf("wrong bundle reference: %s", got.BundleReference)
			}
		})
	}
}

func TestReleaseExportLocalFileOCIBundleFetchFailure(t *testing.T) {
	var manifestRequests atomic.Int32
	bundleDigest := "sha256:" + strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.WriteHeader(http.StatusOK)
		case "/v2/exports/install/manifests/" + bundleDigest:
			manifestRequests.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	file := []byte("release: test\n")
	filePath := filepath.Join(t.TempDir(), "downloaded-file")
	exportTestWrite(t, filePath, file)
	bundleRef := "oci://" + strings.TrimPrefix(server.URL, "http://") + "/exports/install@" + bundleDigest
	options := ReleaseExportVerificationOptions{ConsumerOptions: ConsumerOptions{Registry: delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}}}
	runner := sign.RunnerFunc(func(context.Context, string, []string, io.Writer, io.Writer) error {
		t.Error("bundle fetch failure reached signer")
		return nil
	})
	got, err := verifyReleaseExportFilesWith(t.Context(), runner, exportTestStatement(file).Predicate.Release, exportTestIdentity, exportTestIssuer, filePath, bundleRef, options)
	requireLifecycleCode(t, err, e.CodeFetchFailed)
	if !reflect.DeepEqual(got, ReleaseExportVerification{}) {
		t.Fatal("fetch failure exposed output")
	}
	if got := manifestRequests.Load(); got != 1 {
		t.Fatalf("bundle manifest requests = %d, want 1", got)
	}
}
