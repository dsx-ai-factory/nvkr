// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cistore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/boundedzip"
)

func TestGitHubLocatorSelectionAdmission(t *testing.T) {
	for _, tc := range []struct {
		name      string
		selection GitHubLocatorSelection
		valid     bool
	}{
		{"exact", GitHubLocatorSelection{Name: "nvkr-helper"}, true},
		{"singleton pattern", GitHubLocatorSelection{Pattern: "nvkr-helper"}, true},
		{"brace selection", GitHubLocatorSelection{Pattern: "{nvkr-b,nvkr-a}"}, true},
		{"empty", GitHubLocatorSelection{}, false},
		{"both", GitHubLocatorSelection{Name: "a", Pattern: "a"}, false},
		{"wildcard", GitHubLocatorSelection{Pattern: "nvkr-*"}, false},
		{"duplicate", GitHubLocatorSelection{Pattern: "{a,a}"}, false},
		{"empty member", GitHubLocatorSelection{Pattern: "{a,}"}, false},
		{"traversal", GitHubLocatorSelection{Name: "../a"}, false},
		{"oversized", GitHubLocatorSelection{Pattern: strings.Repeat("a", MaxGitHubLocatorArtifacts*257+3)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := admitGitHubLocatorSelection(testRequest, tc.selection)
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertCode(t, err, e.CodeUsage)
		})
	}
}

func TestGitHubLocatorAcquisitionAuthenticatesBeforeWriting(t *testing.T) {
	for _, scenario := range []string{"transient ZIP API", "transient ZIP storage", "storage retry after", "canceled ZIP storage wait", "invalid ZIP storage delay", "exhausted ZIP URL renewal", "exhausted ZIP storage", "success flat", "success subdirectories", "singleton subdirectory", "earlier attempt", "retry newest first", "retry oldest first", "retry aggregate overflow", "retry tied", "retry future", "retry corrupt", "retry truncated", "retry repeated id", "retry exact", "partial nonmerged", "empty nonmerged", "missing pattern", "missing exact", "duplicate", "wrong head", "expired", "missing digest", "changed zip", "wrong attempt", "redirect", "secret failure", "occupied index"} {
		t.Run(scenario, func(t *testing.T) {
			index := t.TempDir()
			request := testRequest
			request.Name = ""
			selection := GitHubLocatorSelection{Pattern: "{nvkr-a,nvkr-b}", MergeMultiple: scenario != "success subdirectories" && scenario != "singleton subdirectory" && scenario != "partial nonmerged" && scenario != "empty nonmerged"}
			selection.AllowEarlierAttempts = scenario == "earlier attempt" || scenario == "wrong attempt" || (strings.HasPrefix(scenario, "retry ") && scenario != "retry exact")
			if scenario == "singleton subdirectory" {
				selection.Pattern = "nvkr-a"
			}
			if scenario == "missing exact" {
				selection = GitHubLocatorSelection{Name: "nvkr-a"}
			}
			if scenario == "occupied index" {
				writePayload(t, index, "existing", "retained", 0o600)
			}
			run := githubLocatorRun{ID: json.Number(request.RunID), Attempt: json.Number(request.Attempt), HeadSHA: strings.Repeat("a", 40), HeadBranch: "main",
				Repository: githubLocatorRepository{ID: "1", FullName: request.Repository}, HeadRepository: githubLocatorRepository{ID: "1", FullName: request.Repository}}
			bodies := make(map[string][]byte)
			artifacts := make(map[string]githubLocatorArtifact)
			selectedBytes, indexLimit := 0, MaxGitHubIndexBytes
			for i, name := range []string{"nvkr-a", "nvkr-b"} {
				selected := request
				selected.Name = name
				if scenario == "earlier attempt" && i == 1 {
					selected.Attempt = "1"
				}
				if scenario == "wrong attempt" && i == 1 {
					selected.Attempt = "999"
				}
				value := githubAdapterLocator(selected)
				if scenario == "partial nonmerged" || scenario == "empty nonmerged" {
					value = publicMetadataFixture()
					value.Request = selected
				}
				locator, err := canonical.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				selectedBytes += len(locator)
				body := githubLocatorZIPFixture(t, name+locatorSuffix, locator, false)
				id := strconv.Itoa(i + 1)
				hash := sha256.Sum256(body)
				expired := false
				artifact := githubLocatorArtifact{ID: json.Number(id), Name: name, Size: json.Number(strconv.Itoa(len(body))), Digest: "sha256:" + hex.EncodeToString(hash[:]), Expired: &expired}
				artifact.WorkflowRun.ID = run.ID
				artifact.WorkflowRun.RepositoryID, artifact.WorkflowRun.HeadRepositoryID = "1", "1"
				artifact.WorkflowRun.HeadSHA, artifact.WorkflowRun.HeadBranch = run.HeadSHA, run.HeadBranch
				if i == 1 {
					switch scenario {
					case "wrong head":
						artifact.WorkflowRun.HeadSHA = strings.Repeat("b", 40)
					case "expired":
						expired = true
					case "missing digest":
						artifact.Digest = ""
					case "changed zip":
						body[len(body)-1] ^= 1
					}
				}
				bodies[id], artifacts[name] = body, artifact
			}
			// A distinct provider ID for the same name can come from a rerun.
			extra := artifacts["nvkr-b"]
			extra.ID = "3"
			if scenario == "retry repeated id" {
				extra.ID = artifacts["nvkr-b"].ID
			}
			if strings.HasPrefix(scenario, "retry ") {
				source := request
				source.Name = "nvkr-b"
				source.Attempt = "1"
				if scenario == "retry tied" {
					source.Attempt = request.Attempt
				}
				if scenario == "retry future" {
					source.Attempt = "3"
				}
				raw, marshalErr := canonical.Marshal(githubAdapterLocator(source))
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				if scenario == "retry aggregate overflow" {
					// Only the older, unselected attempt puts us one byte over.
					indexLimit = selectedBytes + len(raw) - 1
				}
				body := githubLocatorZIPFixture(t, source.Name+locatorSuffix, raw, false)
				hash := sha256.Sum256(body)
				extra.Size = json.Number(strconv.Itoa(len(body)))
				extra.Digest = "sha256:" + hex.EncodeToString(hash[:])
				if scenario == "retry corrupt" {
					body[len(body)-1] ^= 1
				}
				bodies["3"] = body
			}
			calls, archives := 0, 0
			zipAPICalls := 0
			archiveReads := map[string]int{}
			signedURLs := map[string]bool{}
			g := newGitHubLocatorClient("test-repository-token")
			var waits []time.Duration
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g.wait = func(_ context.Context, delay time.Duration) error {
				if delay < time.Second { // request pacing, not a retry backoff
					return nil
				}
				waits = append(waits, delay)
				if scenario == "canceled ZIP storage wait" {
					cancel()
					return ctx.Err()
				}
				return nil
			}
			g.client.Transport = chunkRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host == "account.blob.core.windows.net" {
					archives++
					archiveReads[r.URL.Path]++
					if signedURLs[r.URL.RawQuery] {
						t.Fatal("storage retry reused an expiring signed URL")
					}
					signedURLs[r.URL.RawQuery] = true
					if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
						t.Fatal("repository credential escaped to ZIP storage")
					}
					if entries, err := os.ReadDir(index); err != nil || len(entries) != 0 {
						t.Fatal("index was written before complete ZIP admission")
					}
					if scenario == "secret failure" {
						return nil, errors.New("SECRET raw provider credential URL")
					}
					if scenario == "redirect" {
						return githubLocatorHTTPFixture(http.StatusFound, nil, http.Header{"Location": {"https://evil.example/secret"}}), nil
					}
					if scenario == "exhausted ZIP storage" || scenario == "canceled ZIP storage wait" || ((scenario == "transient ZIP storage" || scenario == "exhausted ZIP URL renewal") && archives == 1) {
						return githubLocatorHTTPFixture(http.StatusServiceUnavailable, []byte("SECRET storage busy"), nil), nil
					}
					if scenario == "invalid ZIP storage delay" {
						return githubLocatorHTTPFixture(http.StatusServiceUnavailable, nil, http.Header{"Retry-After": {"SECRET-delay"}}), nil
					}
					if scenario == "storage retry after" && archives == 1 {
						return githubLocatorHTTPFixture(http.StatusServiceUnavailable, nil, http.Header{"Retry-After": {"30"}}), nil
					}
					return githubLocatorHTTPFixture(http.StatusOK, bodies[strings.TrimPrefix(r.URL.Path, "/")], nil), nil
				}
				if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer test-repository-token" {
					t.Fatal("unexpected API credential boundary")
				}
				if strings.Contains(r.URL.Path, "/attempts/") {
					raw, _ := json.Marshal(run)
					return githubLocatorHTTPFixture(200, raw, nil), nil
				}
				if strings.HasSuffix(r.URL.Path, "/artifacts") {
					if r.URL.Query().Get("per_page") != "100" {
						t.Fatal("unbounded exact-name query")
					}
					name := r.URL.Query().Get("name")
					if scenario == "missing exact" || scenario == "empty nonmerged" || ((scenario == "missing pattern" || scenario == "partial nonmerged") && name == "nvkr-b") {
						return githubLocatorHTTPFixture(200, []byte(`{"total_count":0,"artifacts":[]}`), nil), nil
					}
					items := []githubLocatorArtifact{artifacts[name]}
					if scenario == "duplicate" {
						items = append(items, artifacts[name])
					}
					if strings.HasPrefix(scenario, "retry ") && name == "nvkr-b" {
						if scenario == "retry oldest first" {
							items = append([]githubLocatorArtifact{extra}, items...)
						} else {
							items = append(items, extra)
						}
					}
					count := len(items)
					if scenario == "retry truncated" {
						count = 101
					}
					raw, _ := json.Marshal(map[string]any{"total_count": count, "artifacts": items})
					return githubLocatorHTTPFixture(200, raw, nil), nil
				}
				if strings.HasSuffix(r.URL.Path, "/zip") {
					zipAPICalls++
					if scenario == "transient ZIP API" && zipAPICalls == 1 {
						return githubLocatorHTTPFixture(502, nil, nil), nil
					}
					if scenario == "exhausted ZIP URL renewal" && zipAPICalls > 1 {
						return githubLocatorHTTPFixture(http.StatusServiceUnavailable, []byte("SECRET renewal busy"), nil), nil
					}
					parts := strings.Split(r.URL.Path, "/")
					return githubLocatorHTTPFixture(302, nil, http.Header{"Location": {"https://account.blob.core.windows.net/" + parts[len(parts)-2] + "?signed=SECRET-" + strconv.Itoa(zipAPICalls)}}), nil
				}
				t.Fatal("unexpected request")
				return nil, nil
			})
			err := g.fetch(ctx, request, index, selection, indexLimit)
			if scenario == "partial nonmerged" || scenario == "empty nonmerged" {
				if err != nil {
					t.Fatal(err)
				}
				destination := t.TempDir()
				err = DownloadGitHub(t.Context(), request, index, destination, Options{})
				if scenario == "empty nonmerged" {
					assertCode(t, err, e.CodeReleaseIncomplete)
				} else {
					if err != nil {
						t.Fatal(err)
					}
					l := publicMetadataFixture()
					carrier := filepath.Join(destination, "nvkr-a", "metadata.tar")
					if err := transportarchive.Unpack(t.Context(), carrier, destination, []string{l.Metadata.Root}); err != nil {
						t.Fatal(err)
					}
					raw, err := os.ReadFile(filepath.Join(destination, l.Metadata.Root))
					if err != nil || string(raw) != l.Metadata.Entries[0].Text {
						t.Fatal("partial pattern changed nested bytes")
					}
					if _, err := os.Stat(filepath.Join(destination, "metadata.tar")); !os.IsNotExist(err) {
						t.Fatal("partial pattern flattened artifact directory")
					}
				}
				// A Plan needing both members must reject the partial/empty index
				// before restoring even the valid surviving artifact.
				complete := map[string]NestedArchive{
					"nvkr-a": {Member: ".nvkr/carriers/metadata.tar", Allowed: []string{".nvkr/records/value.json"}},
					"nvkr-b": {Member: ".nvkr/carriers/other.tar", Allowed: []string{".nvkr/records/other.json"}},
				}
				fresh := t.TempDir()
				assertCode(t, DownloadGitHubNested(t.Context(), request, index, fresh, complete, Options{}), e.CodeReleaseIncomplete)
				entries, err := os.ReadDir(fresh)
				if err != nil || len(entries) != 0 {
					t.Fatal("incomplete selection restored output")
				}
				return
			}
			switch scenario {
			case "transient ZIP API", "transient ZIP storage", "storage retry after", "success flat", "success subdirectories", "singleton subdirectory", "missing pattern", "earlier attempt", "retry newest first", "retry oldest first":
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "transient ZIP storage" && (zipAPICalls != 3 || archives != 3 || len(archiveReads) != 2) {
					t.Fatalf("storage retry calls: ZIP API=%d storage=%d paths=%v", zipAPICalls, archives, archiveReads)
				}
				if scenario == "storage retry after" && (zipAPICalls != 3 || archives != 3 || len(waits) != 1 || waits[0] != 30*time.Second) {
					t.Fatalf("storage Retry-After: storage=%d waits=%v", archives, waits)
				}
				if scenario == "transient ZIP API" {
					if zipAPICalls != 3 || archives != 2 || len(archiveReads) != 2 {
						t.Fatalf("retry calls: ZIP API=%d storage=%d paths=%v", zipAPICalls, archives, archiveReads)
					}
					for path, count := range archiveReads {
						if count != 1 {
							t.Fatalf("storage archive %s read %d times", path, count)
						}
					}
				}
				for _, name := range []string{"nvkr-a", "nvkr-b"} {
					if (scenario == "missing pattern" || scenario == "singleton subdirectory") && name == "nvkr-b" {
						continue
					}
					path := filepath.Join(index, name+locatorSuffix)
					if scenario == "success subdirectories" || scenario == "singleton subdirectory" {
						path = filepath.Join(index, name, name+locatorSuffix)
					}
					if _, err := os.ReadFile(path); err != nil {
						t.Fatal(err)
					}
					if strings.HasPrefix(scenario, "retry ") {
						raw, readErr := os.ReadFile(path)
						locator, decodeErr := DecodeLocator(raw)
						if readErr != nil || decodeErr != nil || locator.Request.Attempt != request.Attempt {
							t.Fatal("retry did not select the newest authenticated source", readErr, decodeErr)
						}
						expected := request
						expected.Name = name
						want, marshalErr := canonical.Marshal(githubAdapterLocator(expected))
						if marshalErr != nil || !bytes.Equal(raw, want) {
							t.Fatal("retry changed the selected locator bytes", marshalErr)
						}
					}
					if scenario == "earlier attempt" && name == "nvkr-b" {
						raw, err := os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
						locator, err := DecodeLocator(raw)
						if err != nil || locator.Request.Attempt != "1" {
							t.Fatalf("source attempt rewritten: %v", err)
						}
					}
				}
				return
			case "missing exact":
				assertCode(t, err, e.CodeReleaseIncomplete)
			case "retry aggregate overflow":
				assertCode(t, err, e.CodeVerifyFailed)
				if archives != 3 || !strings.Contains(err.Error(), "index exceeds its aggregate bound") {
					t.Fatalf("expected aggregate refusal after all three candidates, got %d downloads: %v", archives, err)
				}
			case "missing digest":
				assertCode(t, err, e.CodeUnpinnedInput)
			case "redirect":
				assertCode(t, err, e.CodeFetchFailed)
			case "secret failure":
				assertCode(t, err, e.CodeUnavailable)
			case "exhausted ZIP storage":
				assertCode(t, err, e.CodeUnavailable)
				if archives != githubLocatorAPIAttempts {
					t.Fatalf("storage retries=%d, want a bounded %d", archives, githubLocatorAPIAttempts)
				}
			case "canceled ZIP storage wait":
				assertCode(t, err, e.CodeTimeout)
				if archives != 1 || len(waits) != 1 {
					t.Fatalf("canceled storage wait: storage=%d waits=%v", archives, waits)
				}
			case "exhausted ZIP URL renewal":
				assertCode(t, err, e.CodeUnavailable)
				if archives != 1 || zipAPICalls != 1+githubLocatorAPIAttempts {
					t.Fatalf("renewal after storage retry: storage=%d ZIP API=%d", archives, zipAPICalls)
				}
			case "invalid ZIP storage delay":
				assertCode(t, err, e.CodeUnavailable)
				if archives != 1 || len(waits) != 0 {
					t.Fatalf("invalid storage delay: storage=%d waits=%v", archives, waits)
				}
			case "occupied index":
				assertCode(t, err, e.CodeImmutableViolation)
				if calls != 0 {
					t.Fatal("occupied index reached provider")
				}
				return
			default:
				assertCode(t, err, e.CodeVerifyFailed)
			}
			if strings.Contains(err.Error(), "SECRET") {
				t.Fatal("raw provider diagnostic escaped")
			}
			if entries, err := os.ReadDir(index); err != nil || len(entries) != 0 {
				t.Fatal("failed acquisition left locator outputs")
			}
			if (scenario == "wrong head" || scenario == "duplicate" || scenario == "retry truncated" || scenario == "retry repeated id" || scenario == "retry exact" || scenario == "expired" || scenario == "missing digest") && archives != 0 {
				t.Fatal("unadmitted selection fetched ZIP bytes")
			}
		})
	}
}

func githubLocatorHTTPFixture(status int, body []byte, header http.Header) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
}

func githubLocatorZIPFixture(t *testing.T, name string, raw []byte, extra bool) []byte {
	t.Helper()
	var output bytes.Buffer
	w := zip.NewWriter(&output)
	member, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(raw); err != nil {
		t.Fatal(err)
	}
	if extra {
		if _, err := w.Create("unexpected"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestGitHubLocatorZIPRejectsUnexpectedMembersAndBounds(t *testing.T) {
	raw, err := canonical.Marshal(githubAdapterLocator(testRequest))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		archive []byte
	}{
		{"extra member", githubLocatorZIPFixture(t, testRequest.Name+locatorSuffix, raw, true)},
		{"wrong path", githubLocatorZIPFixture(t, "../"+testRequest.Name+locatorSuffix, raw, false)},
		{"large member", githubLocatorZIPFixture(t, testRequest.Name+locatorSuffix, bytes.Repeat([]byte("a"), MaxLocatorBytes+1), false)},
		{"empty archive", nil},
		{"noncanonical", githubLocatorZIPFixture(t, testRequest.Name+locatorSuffix, append(raw, '\n'), false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := unpackGitHubLocator(t.Context(), tc.archive, testRequest, false)
			assertCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func TestGitHubLocatorZIPMemberOpenCancellation(t *testing.T) {
	raw := githubLocatorZIPFixture(t, testRequest.Name+locatorSuffix, []byte("{}"), false)
	for _, phase := range []string{"local header", "decompressor opened"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			archive, err := boundedzip.NewReader(ctx, bytes.NewReader(raw), int64(len(raw)), MaxGitHubLocatorZIPBytes)
			if err != nil {
				t.Fatal(err)
			}
			closed := false
			payload := bytes.NewReader(raw)
			if phase == "local header" {
				cancel() // The directory is admitted, but the next ReadAt must fail.
			} else {
				archive.RegisterDecompressor(zip.Deflate, func(io.Reader) io.ReadCloser {
					cancel()
					return &chunkRetryCloser{Reader: payload, close: func() error { closed = true; return nil }}
				})
			}
			got, err := readGitHubLocatorMember(ctx, archive.File[0])
			assertCode(t, err, e.CodeTimeout)
			if got != nil || !errors.Is(err, context.Canceled) || closed != (phase == "decompressor opened") || payload.Len() != len(raw) {
				t.Fatalf("canceled open: returned=%d, read=%d, closed=%t, err=%v", len(got), len(raw)-payload.Len(), closed, err)
			}
		})
	}
}

func TestGitHubLocatorZIPDirectoryBound(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := range 20 {
		if _, err := w.CreateHeader(&zip.FileHeader{Name: strconv.Itoa(i), Comment: strings.Repeat("x", 60<<10)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := unpackGitHubLocator(t.Context(), buf.Bytes(), testRequest, false)
	assertCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), "decoding CI locator ZIP directory") || !strings.Contains(err.Error(), "exceeds its read bound") {
		t.Fatalf("expected bounded directory refusal before member selection, got %v", err)
	}
}

func TestGitHubLocatorZIPDownloadBound(t *testing.T) {
	raw, err := canonical.Marshal(githubAdapterLocator(testRequest))
	if err != nil {
		t.Fatal(err)
	}
	archive := githubLocatorZIPFixture(t, testRequest.Name+locatorSuffix, raw, false)
	// Exercise the real declared limit and a one-byte overflow on a small
	// unknown-length stream without allocating a maximum-size archive.
	for _, tc := range []struct {
		name          string
		length, limit int64
		want          string
	}{
		{"declared", MaxGitHubLocatorZIPBytes + 1, MaxGitHubLocatorZIPBytes, "CI locator HTTP response exceeds its byte bound"},
		{"streamed", -1, int64(len(archive) - 1), "CI locator HTTP response size is invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGitHubLocatorClient("test-repository-token")
			g.client.Transport = chunkRoundTripper(func(*http.Request) (*http.Response, error) {
				response := githubLocatorHTTPFixture(http.StatusOK, archive, nil)
				response.ContentLength = tc.length
				return response, nil
			})
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com/locator.zip", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = g.get(t.Context(), request, tc.limit)
			assertCode(t, err, e.CodeVerifyFailed)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestGitHubLocatorWriterPreservesCollisionAndRemovesOwnedFiles(t *testing.T) {
	for _, flat := range []bool{true, false} {
		t.Run(strconv.FormatBool(flat), func(t *testing.T) {
			index := t.TempDir()
			root, _, err := securepath.OpenDirectory(index)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			locator := githubLocatorBytes{name: "nvkr-a", raw: []byte("validated locator fixture")}
			if err := writeGitHubLocator(root, locator, flat); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(index, locator.name+locatorSuffix)
			var childInfo os.FileInfo
			if !flat {
				path = filepath.Join(index, locator.name, locator.name+locatorSuffix)
				childInfo, err = os.Stat(filepath.Dir(path))
				if err != nil {
					t.Fatal(err)
				}
			}
			assertCode(t, writeGitHubLocator(root, githubLocatorBytes{name: locator.name, raw: []byte("replacement")}, flat), e.CodeImmutableViolation)
			retained, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(retained, locator.raw) {
				t.Fatal("colliding locator was replaced or removed")
			}
			if err := rollbackGitHubLocatorWrite(root, locator.name, flat, childInfo, "", true); err != nil {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(index); err != nil || len(entries) != 0 {
				t.Fatal("owned locator rollback left files")
			}
		})
	}
}
