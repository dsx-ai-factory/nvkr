// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cistore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func platformSeedBackend(t *testing.T, source func(int) map[string]any, policy func(string, int) (int, any)) *storageFixture {
	t.Helper()
	f, _ := publicationBackend(t, policy)
	base := f.b.client.Transport
	reads := 0
	f.b.client.Transport = admissionTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/repos/Example/Source" {
			return base.RoundTrip(r)
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer publisher-secret" {
			t.Error("source admission must use a read with the selected repository token")
		}
		reads++
		p := platformCarrierRepository()
		if source != nil {
			p = source(reads)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return admissionResponseFor(r, http.StatusOK, "", string(raw)), nil
	})
	return f
}

func seededPlatformPackage(packageName string) map[string]any {
	p := publicationPackage(packageName)
	p["repository"] = platformCarrierRepository()
	return p
}

func admitSeedFixture(ctx context.Context, t *testing.T, f *storageFixture, packageName string) error {
	t.Helper()
	if packageName != "source/ci-artifacts" {
		return f.b.admitPublication(ctx, "Example/Source", []string{"ghcr.io/example/" + packageName},
			PublicationOptions{Options: publisherOptions, PlatformToken: true, AllowPublicPackages: true})
	}
	opts := publisherOptions
	opts.RepositoryToken = opts.Token
	opts.PlatformTokenCarrier = true
	root := t.TempDir()
	writePayload(t, root, "payload", "private payload", 0600)
	_, err := f.b.upload(ctx, testRequest, root, []string{"payload"}, opts)
	return err
}

func assertMetadataSeed(t *testing.T, f *storageFixture, packageName string) {
	t.Helper()
	ref, err := name.NewTag("ghcr.io/example/"+packageName+":privacy-probe-v1", name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	image, err := remote.Image(ref, f.b.registryOptions(t.Context(), publisherOptions)...)
	if err != nil {
		t.Fatal(err)
	}
	// Pin the entire manifest and config, including fields beyond labels/Cmd.
	// Variable Env, annotations, timestamps or additional metadata change this.
	digest, err := image.Digest()
	if err != nil || digest.String() != "sha256:1635cb6342a416460ab5b18a9a2b8829c9c35d26f369f254bd0fbfbe67899dd1" {
		t.Fatalf("seed differs from the fixed metadata-only image: digest=%s error=%v", digest, err)
	}
	layers, err := image.Layers()
	if err != nil || len(layers) != 0 {
		t.Fatalf("seed has payload layers: %v", err)
	}
	config, err := image.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Config.Labels) != 1 || config.Config.Labels["nvkr.dev/ci-carrier-seed"] != "metadata-only-v1" ||
		!slices.Equal(config.Config.Cmd, []string{"/__nvkr_ci_carrier_not_executable__"}) {
		t.Fatal("seed includes source, Run or executable metadata")
	}
}

func TestPlatformTokenSeedsEveryPackageKind(t *testing.T) {
	for _, packageName := range []string{"source/output", "source/output-evidence", "source/releases", "source/exports/manifest", "source/ci-artifacts"} {
		for _, visibility := range []string{"private", "internal"} {
			for _, link := range []struct {
				name string
				edit func(map[string]any)
			}{
				{"unlinked", func(p map[string]any) { delete(p, "repository") }},
				{"null link", func(p map[string]any) { p["repository"] = nil }},
				{"linked", func(p map[string]any) { p["repository"].(map[string]any)["visibility"] = visibility }},
			} {
				t.Run(packageName+"/"+visibility+"/"+link.name, func(t *testing.T) {
					reads := 0
					f := platformSeedBackend(t, func(int) map[string]any {
						p := platformCarrierRepository()
						p["visibility"] = visibility
						return p
					}, func(packageName string, count int) (int, any) {
						reads = count
						if count <= 4 { // Admission, pre-seed, then two delayed API observations.
							return http.StatusNotFound, nil
						}
						p := seededPlatformPackage(packageName)
						p["visibility"] = visibility
						link.edit(p)
						return http.StatusOK, p
					})
					var waits []time.Duration
					var seedCalls int64
					f.b.wait = func(_ context.Context, delay time.Duration) error {
						waits = append(waits, delay)
						if seedCalls == 0 {
							seedCalls = f.transport.calls.Load()
						} else if f.transport.calls.Load() != seedCalls {
							t.Fatal("confirmation repeated seed or wrote payload")
						}
						return nil
					}
					if err := admitSeedFixture(t.Context(), t, f, packageName); err != nil {
						t.Fatal(err)
					}
					if reads != 6 || seedCalls == 0 || !slices.Equal(waits, []time.Duration{2 * time.Second, 4 * time.Second}) {
						t.Fatalf("missing seed confirmation or final recheck: reads=%d seedCalls=%d waits=%v", reads, seedCalls, waits)
					}
					assertMetadataSeed(t, f, packageName)
				})
			}
		}
	}
}

func TestPlatformTokenSeedRefusesUnsafeConfirmation(t *testing.T) {
	for _, packageName := range []string{"source/releases", "source/ci-artifacts"} {
		for _, tc := range []struct {
			name    string
			status  int
			wantMsg string
			edit    func(map[string]any)
		}{
			{name: "public", wantMsg: platformTokenPackageVisibilityMsg, edit: func(p map[string]any) { p["visibility"] = "public" }},
			{name: "public unlinked", wantMsg: platformTokenPackageVisibilityMsg, edit: func(p map[string]any) { p["visibility"] = "public"; delete(p, "repository") }},
			{name: "unknown visibility", wantMsg: platformTokenPackageVisibilityMsg, edit: func(p map[string]any) { delete(p, "visibility") }},
			{name: "public linked repository", wantMsg: platformTokenLinkedRepoPublicMsg, edit: func(p map[string]any) {
				p["repository"] = map[string]any{"id": 2, "full_name": "Example/Other", "private": false, "visibility": "public"}
			}},
			{name: "unknown privacy linked repository", wantMsg: platformTokenLinkedRepoPublicMsg, edit: func(p map[string]any) {
				p["repository"] = map[string]any{"id": 2, "full_name": "Example/Other"}
			}},
			{name: "unknown linked visibility", wantMsg: platformTokenLinkedRepoPublicMsg, edit: func(p map[string]any) {
				p["repository"] = map[string]any{"id": 2, "full_name": "Example/Other", "private": true, "visibility": "future"}
			}},
			{name: "wrong package", wantMsg: "platform-token package metadata is unavailable", edit: func(p map[string]any) { p["name"] = "source/other" }},
			{name: "wrong owner", wantMsg: "platform-token package metadata is unavailable", edit: func(p map[string]any) { p["owner"] = map[string]any{"login": "Other"} }},
			{name: "wrong type", wantMsg: "platform-token package metadata is unavailable", edit: func(p map[string]any) { p["package_type"] = "npm" }},
			{name: "inaccessible", status: http.StatusForbidden, wantMsg: "platform-token package metadata is unavailable"},
		} {
			t.Run(packageName+"/"+tc.name, func(t *testing.T) {
				var f *storageFixture
				var seedCalls int64
				observations := 0
				f = platformSeedBackend(t, nil, func(packageName string, count int) (int, any) {
					if count <= 2 {
						return http.StatusNotFound, nil
					}
					observations++
					if observations > 1 {
						return http.StatusOK, seededPlatformPackage(packageName)
					}
					seedCalls = f.transport.calls.Load()
					p := seededPlatformPackage(packageName)
					if tc.edit != nil {
						tc.edit(p)
					}
					status := tc.status
					if status == 0 {
						status = http.StatusOK
					}
					return status, p
				})
				f.b.wait = func(context.Context, time.Duration) error {
					t.Fatal("unsafe confirmation must not retry")
					return nil
				}
				err := admitSeedFixture(t.Context(), t, f, packageName)
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeTrustPolicyMissing {
					t.Fatalf("got %v, want coded %s", err, e.CodeTrustPolicyMissing)
				}
				if coded.Msg != tc.wantMsg {
					t.Fatalf("confirmation message = %q, want %q (err=%v)", coded.Msg, tc.wantMsg, err)
				}
				if e.ExitCode(err) != 25 || e.Retryable(err) {
					t.Fatalf("confirmation exit=%d retryable=%v, want 25/false", e.ExitCode(err), e.Retryable(err))
				}
				if observations != 1 || seedCalls == 0 || f.transport.calls.Load() != seedCalls {
					t.Fatal("unsafe confirmation allowed payload writes")
				}
				assertMetadataSeed(t, f, packageName)
			})
		}
	}
}

func TestPlatformTokenSeedRefusesUnsafeSourceBeforeWrite(t *testing.T) {
	for _, packageName := range []string{"source/releases", "source/ci-artifacts"} {
		for _, tc := range []struct {
			name string
			at   int
			edit func(map[string]any)
		}{
			{"public", 1, func(p map[string]any) { p["private"], p["visibility"] = false, "public" }},
			{"unknown", 1, func(p map[string]any) { delete(p, "private") }},
			{"changed before seed", 2, func(p map[string]any) { p["private"], p["visibility"] = false, "public" }},
		} {
			t.Run(packageName+"/"+tc.name, func(t *testing.T) {
				f := platformSeedBackend(t, func(count int) map[string]any {
					p := platformCarrierRepository()
					if count >= tc.at {
						tc.edit(p)
					}
					return p
				}, func(string, int) (int, any) { return http.StatusNotFound, nil })
				f.b.wait = func(context.Context, time.Duration) error {
					t.Fatal("unsafe source must stop before seed confirmation waits")
					return nil
				}
				assertCode(t, admitSeedFixture(t.Context(), t, f, packageName), e.CodeTrustPolicyMissing)
				if f.transport.calls.Load() != 0 {
					t.Fatal("unsafe source allowed a seed")
				}
			})
		}
	}
}

func TestPlatformTokenSeedConfirmationBoundsAndFinalRecheck(t *testing.T) {
	for _, packageName := range []string{"source/releases", "source/ci-artifacts"} {
		for _, mode := range []string{"absent", "canceled", "public at final check", "absent at final check", "source public after seed"} {
			t.Run(packageName+"/"+mode, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var f *storageFixture
				var seedCalls int64
				f = platformSeedBackend(t, func(int) map[string]any {
					p := platformCarrierRepository()
					if mode == "source public after seed" && f.transport.calls.Load() > 0 {
						seedCalls = f.transport.calls.Load()
						p["private"], p["visibility"] = false, "public"
					}
					return p
				}, func(packageName string, count int) (int, any) {
					if count <= 2 {
						return http.StatusNotFound, nil
					}
					seedCalls = f.transport.calls.Load()
					if mode == "absent" || mode == "canceled" {
						return http.StatusNotFound, nil
					}
					if mode == "absent at final check" && count >= 4 {
						return http.StatusNotFound, nil
					}
					p := seededPlatformPackage(packageName)
					if count >= 4 {
						p["visibility"] = "public"
					}
					return http.StatusOK, p
				})
				waits := 0
				f.b.wait = func(ctx context.Context, _ time.Duration) error {
					waits++
					if mode == "canceled" {
						cancel()
						return ctx.Err()
					}
					return nil
				}
				code := e.CodeTrustPolicyMissing
				wantWaits := 0
				switch mode {
				case "absent":
					wantWaits = 5
				case "canceled":
					code, wantWaits = e.CodeTimeout, 1
				}
				assertCode(t, admitSeedFixture(ctx, t, f, packageName), code)
				if waits != wantWaits || seedCalls == 0 || f.transport.calls.Load() != seedCalls {
					t.Fatalf("unsafe final admission: waits=%d seedCalls=%d registryCalls=%d", waits, seedCalls, f.transport.calls.Load())
				}
			})
		}
	}
}

func TestPlatformTokenMissingCarrierDownloadDoesNotSeed(t *testing.T) {
	missing := false
	f := platformSeedBackend(t, nil, func(packageName string, _ int) (int, any) {
		if missing {
			return http.StatusNotFound, nil
		}
		return http.StatusOK, seededPlatformPackage(packageName)
	})
	opts := publisherOptions
	opts.RepositoryToken = opts.Token
	opts.PlatformTokenCarrier = true
	root := t.TempDir()
	writePayload(t, root, "payload", "private payload", 0600)
	locator, err := f.b.upload(t.Context(), testRequest, root, []string{"payload"}, opts)
	if err != nil {
		t.Fatal(err)
	}
	missing = true
	calls := f.transport.calls.Load()
	assertCode(t, f.b.download(t.Context(), testRequest, locator, filepath.Join(root, "download"), opts), e.CodeTrustPolicyMissing)
	if f.transport.calls.Load() != calls {
		t.Fatal("download seeded the missing carrier")
	}
}

func TestPlatformTokenWholeSetRefusalPreventsSeed(t *testing.T) {
	f := platformSeedBackend(t, nil, func(packageName string, _ int) (int, any) {
		if strings.HasSuffix(packageName, "/output") {
			return http.StatusNotFound, nil
		}
		p := seededPlatformPackage(packageName)
		p["visibility"] = "public"
		return http.StatusOK, p
	})
	err := f.b.admitPublication(t.Context(), "Example/Source", []string{"ghcr.io/example/source/output", "ghcr.io/example/source/releases"},
		PublicationOptions{Options: publisherOptions, PlatformToken: true})
	assertCode(t, err, e.CodeTrustPolicyMissing)
	if f.transport.calls.Load() != 0 {
		t.Fatal("inadmissible sibling did not prevent seed")
	}
}

func TestPlatformTokenSeedConfirmationPrecedesPayloadAccess(t *testing.T) {
	for _, refusal := range []string{"public", "unknown visibility"} {
		t.Run(refusal, func(t *testing.T) {
			f := platformSeedBackend(t, nil, func(packageName string, count int) (int, any) {
				if count <= 2 {
					return http.StatusNotFound, nil
				}
				p := seededPlatformPackage(packageName)
				if refusal == "public" {
					p["visibility"] = "public"
				} else {
					delete(p, "visibility")
				}
				return http.StatusOK, p
			})
			opts := publisherOptions
			opts.RepositoryToken = opts.Token
			opts.PlatformTokenCarrier = true
			_, err := f.b.upload(t.Context(), testRequest, filepath.Join(t.TempDir(), "absent"), []string{"payload"}, opts)
			assertCode(t, err, e.CodeTrustPolicyMissing)
			assertMetadataSeed(t, f, "source/ci-artifacts")
		})
	}
}

func TestPlatformTokenSeedRechecksConcurrentCreation(t *testing.T) {
	for _, packageName := range []string{"source/releases", "source/ci-artifacts"} {
		for _, valid := range []bool{false, true} {
			t.Run(packageName+"/"+map[bool]string{false: "public", true: "private"}[valid], func(t *testing.T) {
				f := platformSeedBackend(t, nil, func(packageName string, count int) (int, any) {
					if count == 1 {
						return http.StatusNotFound, nil
					}
					p := seededPlatformPackage(packageName)
					if !valid {
						p["visibility"] = "public"
					}
					return http.StatusOK, p
				})
				err := admitSeedFixture(t.Context(), t, f, packageName)
				if !valid {
					assertCode(t, err, e.CodeTrustPolicyMissing)
				} else if err != nil {
					t.Fatal(err)
				}
				if (!valid || packageName != "source/ci-artifacts") && f.transport.calls.Load() != 0 {
					t.Fatal("concurrent package creation did not prevent seed")
				}
				ref, err := name.NewTag("ghcr.io/example/"+packageName+":privacy-probe-v1", name.StrictValidation)
				if err != nil {
					t.Fatal(err)
				}
				_, err = remote.Head(ref, f.b.registryOptions(t.Context(), publisherOptions)...)
				var registryErr *transport.Error
				if !errors.As(err, &registryErr) || registryErr.StatusCode != http.StatusNotFound {
					t.Fatalf("concurrent package creation should leave the seed tag absent: %v", err)
				}
			})
		}
	}
}

func TestPlatformTokenCarrierSeedSourceRefusalCode(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			sourceReads := 0
			f := platformCarrierFixture(t, func(endpoint string, count int) (int, any) {
				if endpoint == "source" {
					sourceReads++
					if count > 1 {
						return status, nil
					}
					return http.StatusOK, platformCarrierRepository()
				}
				return http.StatusNotFound, nil
			})
			_, err := f.b.upload(t.Context(), testRequest, filepath.Join(t.TempDir(), "absent"), []string{"payload"},
				Options{Token: "test-secret", RepositoryToken: "test-secret", PlatformTokenCarrier: true})
			assertCode(t, err, e.CodeTrustPolicyMissing)
			if e.Retryable(err) || sourceReads != 2 || f.transport.calls.Load() != 0 {
				t.Fatalf("source refusal must stop before seed without retries: reads=%d registryCalls=%d error=%v",
					sourceReads, f.transport.calls.Load(), err)
			}
		})
	}
}

func TestPackageSeedWriteFailureCodes(t *testing.T) {
	for _, platformToken := range []bool{true, false} {
		for _, tc := range []struct {
			name   string
			cause  error
			code   e.Code
			cancel bool
		}{
			{"connection refused", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, e.CodeUnavailable, false},
			{"response reset", &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, e.CodeUnavailable, false},
			{"incomplete response", io.ErrUnexpectedEOF, e.CodeUnavailable, false},
			{"provider unavailable", &transport.Error{StatusCode: http.StatusServiceUnavailable}, e.CodeUnavailable, false},
			{"request timeout", context.DeadlineExceeded, e.CodeTimeout, false},
			{"request canceled", context.Canceled, e.CodeTimeout, false},
			{"parent canceled", context.Canceled, e.CodeTimeout, true},
			{"permanent refusal", &transport.Error{StatusCode: http.StatusForbidden}, e.CodeFetchFailed, false},
		} {
			profile := "independent"
			if platformToken {
				profile = "platform-token"
			}
			t.Run(profile+"/"+tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				packageReads := 0
				f := platformSeedBackend(t, nil, func(string, int) (int, any) {
					packageReads++
					return http.StatusNotFound, nil
				})
				registryCalls := 0
				f.b.transport = admissionTransportFunc(func(r *http.Request) (*http.Response, error) {
					registryCalls++
					if tc.cancel {
						cancel()
					}
					return nil, &url.Error{Op: r.Method, URL: "https://publisher-secret@ghcr.io/private-path", Err: tc.cause}
				})
				f.b.wait = func(context.Context, time.Duration) error {
					t.Fatal("failed seed must not start confirmation")
					return nil
				}
				opts := publisherOptions
				if platformToken {
					opts.RepositoryToken = opts.Token
				}
				opts.PlatformTokenCarrier = platformToken
				_, err := f.b.upload(ctx, testRequest, filepath.Join(t.TempDir(), "absent"), []string{"payload"}, opts)
				want := tc.code
				if !platformToken && !tc.cancel {
					want = e.CodeFetchFailed // Preserve the independent credential's existing boundary.
				}
				assertCode(t, err, want)
				if registryCalls == 0 || packageReads > 2 || strings.Contains(err.Error(), "publisher-secret") || strings.Contains(err.Error(), "private-path") {
					t.Fatalf("seed failure must be sanitized and stop before confirmation or payload: calls=%d reads=%d error=%v", registryCalls, packageReads, err)
				}
			})
		}
	}
}

func TestPlatformTokenSeedBindsInitialRepositoryID(t *testing.T) {
	for _, packageName := range []string{"source/releases", "source/ci-artifacts"} {
		for _, changeAt := range []int{2, 3, 4} {
			phase := map[int]string{2: "before seed", 3: "confirmation", 4: "final admission"}[changeAt]
			t.Run(packageName+"/"+phase, func(t *testing.T) {
				var f *storageFixture
				var callsAtChange int64
				sourceReads := 0
				f = platformSeedBackend(t, func(count int) map[string]any {
					sourceReads = count
					p := platformCarrierRepository()
					if count >= changeAt {
						p["id"] = 2
						callsAtChange = f.transport.calls.Load()
					}
					return p
				}, func(packageName string, count int) (int, any) {
					if count <= 2 {
						return http.StatusNotFound, nil
					}
					p := seededPlatformPackage(packageName)
					if sourceReads >= changeAt {
						p["repository"].(map[string]any)["id"] = 2
					}
					return http.StatusOK, p
				})
				f.b.wait = func(context.Context, time.Duration) error {
					t.Fatal("replacement repository must not trigger confirmation retries")
					return nil
				}
				assertCode(t, admitSeedFixture(t.Context(), t, f, packageName), e.CodeTrustPolicyMissing)
				if sourceReads != changeAt || f.transport.calls.Load() != callsAtChange || (changeAt == 2 && callsAtChange != 0) {
					t.Fatalf("repository replacement did not stop admission: reads=%d writes=%d writesAtChange=%d", sourceReads, f.transport.calls.Load(), callsAtChange)
				}
			})
		}
	}
}

func TestEnsurePrivatePackageRefusesUnsafeConfirmationDirectly(t *testing.T) {
	for _, packageName := range []string{"source/releases", "source/ci-artifacts"} {
		for _, tc := range []struct {
			name    string
			wantMsg string
			edit    func(map[string]any)
		}{
			{name: "public visibility", wantMsg: platformTokenPackageVisibilityMsg, edit: func(p map[string]any) { p["visibility"] = "public" }},
			{name: "public linked repository", wantMsg: platformTokenLinkedRepoPublicMsg, edit: func(p map[string]any) {
				p["repository"] = map[string]any{"id": 2, "full_name": "Example/Other", "private": false, "visibility": "public"}
			}},
		} {
			t.Run(packageName+"/"+tc.name, func(t *testing.T) {
				var f *storageFixture
				var seedCalls int64
				reads := 0
				f = platformSeedBackend(t, nil, func(name string, count int) (int, any) {
					reads = count
					if count == 1 {
						return http.StatusNotFound, nil
					}
					seedCalls = f.transport.calls.Load()
					p := seededPlatformPackage(name)
					tc.edit(p)
					return http.StatusOK, p
				})
				f.b.wait = func(context.Context, time.Duration) error {
					t.Fatal("unsafe direct seed confirmation must not retry")
					return nil
				}
				repo, err := name.NewRepository("ghcr.io/example/"+packageName, name.StrictValidation)
				if err != nil {
					t.Fatal(err)
				}
				isPrivate := true
				source := repositoryRecord{
					ID:         1,
					FullName:   "Example/Source",
					Owner:      account{Login: "Example", Type: "Organization"},
					Private:    &isPrivate,
					Visibility: json.RawMessage(`"private"`),
				}
				err = f.b.ensurePrivatePackage(t.Context(), repo, source, publisherOptions, platformTokenSeed)
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeTrustPolicyMissing {
					t.Fatalf("got %v, want coded %s", err, e.CodeTrustPolicyMissing)
				}
				if coded.Msg != tc.wantMsg {
					t.Fatalf("direct confirmation message = %q, want %q (err=%v)", coded.Msg, tc.wantMsg, err)
				}
				if e.ExitCode(err) != 25 || e.Retryable(err) {
					t.Fatalf("direct confirmation exit=%d retryable=%v, want 25/false", e.ExitCode(err), e.Retryable(err))
				}
				if reads != 2 || seedCalls == 0 || f.transport.calls.Load() != seedCalls {
					t.Fatalf("unexpected seed confirmation calls: reads=%d seedCalls=%d total=%d", reads, seedCalls, f.transport.calls.Load())
				}
				assertMetadataSeed(t, f, packageName)
			})
		}
	}
}

func TestPlatformTokenPublicationSecondRunAdmitsExistingUnlinkedPackage(t *testing.T) {
	destinations := []string{"ghcr.io/example/source/releases", "ghcr.io/example/source/output", "ghcr.io/example/source/output-evidence"}
	for _, visibility := range []string{"private", "internal"} {
		for _, link := range []struct {
			name string
			edit func(map[string]any)
		}{
			{"omitted link", func(p map[string]any) { delete(p, "repository") }},
			{"null link", func(p map[string]any) { p["repository"] = nil }},
			{"private link", func(p map[string]any) {
				p["repository"] = map[string]any{"id": 2, "full_name": "Example/OtherPrivate", "private": true, "visibility": visibility}
			}},
		} {
			t.Run(visibility+"/"+link.name, func(t *testing.T) {
				f := platformSeedBackend(t, nil, func(packageName string, _ int) (int, any) {
					p := seededPlatformPackage(packageName)
					p["visibility"] = visibility
					link.edit(p)
					return http.StatusOK, p
				})
				opts := PublicationOptions{Options: publisherOptions, PlatformToken: true}
				if err := f.b.admitPublication(t.Context(), "Example/Source", destinations, opts); err != nil {
					t.Fatalf("second-run admission failed: %v", err)
				}
				if f.transport.calls.Load() != 0 {
					t.Fatal("existing destination triggered unexpected registry writes")
				}
			})
		}
	}

	t.Run("refuses present public link on private source", func(t *testing.T) {
		f := platformSeedBackend(t, nil, func(packageName string, _ int) (int, any) {
			p := seededPlatformPackage(packageName)
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/Other", "private": false, "visibility": "public"}
			return http.StatusOK, p
		})
		opts := PublicationOptions{Options: publisherOptions, PlatformToken: true}
		err := f.b.admitPublication(t.Context(), "Example/Source", destinations, opts)
		var coded *e.Error
		if !errors.As(err, &coded) || coded.Code != e.CodeTrustPolicyMissing {
			t.Fatalf("got %v, want coded %s", err, e.CodeTrustPolicyMissing)
		}
		if coded.Msg != platformTokenLinkedRepoPublicMsg {
			t.Fatalf("message = %q, want %q", coded.Msg, platformTokenLinkedRepoPublicMsg)
		}
		if e.ExitCode(err) != 25 || e.Retryable(err) {
			t.Fatalf("exit=%d retryable=%v, want 25/false", e.ExitCode(err), e.Retryable(err))
		}
		if f.transport.calls.Load() != 0 {
			t.Fatal("refused existing destination triggered registry writes")
		}
	})

	t.Run("refuses mismatched repository token", func(t *testing.T) {
		f := platformSeedBackend(t, nil, func(string, int) (int, any) {
			t.Fatal("mismatched tokens must fail before contacting GitHub API")
			return http.StatusOK, nil
		})
		opts := publisherOptions
		opts.RepositoryToken = "different-job-token"
		err := f.b.admitPublication(t.Context(), "Example/Source", destinations, PublicationOptions{Options: opts, PlatformToken: true})
		assertCode(t, err, e.CodeTrustPolicyMissing)
		if f.transport.calls.Load() != 0 {
			t.Fatal("mismatched tokens triggered registry writes")
		}
	})
}
