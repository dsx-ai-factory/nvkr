// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/kubeprofile"
)

const liveToken = "synthetic-observation-test-token"
const liveNodeList = `{"apiVersion":"v1","kind":"NodeList","metadata":{"resourceVersion":"nodes-v1"},"items":[{"metadata":{"name":"node-1","uid":"nuid-1"},"status":{"nodeInfo":{"operatingSystem":"linux","architecture":"arm64"}}},{"metadata":{"name":"node-without-pods","uid":"nuid-2"},"status":{"nodeInfo":{"operatingSystem":"linux","architecture":"amd64"}}}]}`
const liveNamespace = `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"cluster-uid"}}`

type testLiveAPI struct {
	server *httptest.Server
	opts   LiveOptions
	mu     sync.Mutex
	hits   []string
	config map[string]any
}

func cleanLiveEnv(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		if admitLiveEnvironment([]string{entry}) == nil {
			continue
		}
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func assertLiveCode(t *testing.T, err error, code e.Code) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("code = %v, want %s", err, code)
	}
}

func testJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func livePod(namespace, name, imageID string) string {
	return fmt.Sprintf(`{"metadata":{"name":%q,"namespace":%q,"uid":%q,"annotations":{"private":"annotation-secret"},"labels":{"app":"test","private":"label-secret"}},"spec":{"nodeName":"node-1","containers":[{"name":"main","image":"registry.example/app:v1","env":[{"name":"PRIVATE","value":"env-secret"}]}],"volumes":[{"name":"private-volume","secret":{"secretName":"volume-secret"}}]},"status":{"containerStatuses":[{"name":"main","imageID":%q}]},"unknown-private":"unknown-secret"}`, name, namespace, "uid-"+name, imageID)
}
func livePodList(items, next string) string {
	return `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"pods-v1","continue":` + strconvQuote(next) + `},"items":[` + items + `]}`
}
func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

func newTestLiveAPI(t *testing.T, auth string, override func(http.ResponseWriter, *http.Request) bool) *testLiveAPI {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig success requires Linux or macOS")
	}
	cleanLiveEnv(t)
	api := &testLiveAPI{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		api.hits = append(api.hits, r.URL.RequestURI())
		api.mu.Unlock()
		if auth == "cert" {
			if len(r.TLS.PeerCertificates) != 1 {
				t.Error("client certificate missing")
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected bearer token")
			}
		} else if r.Header.Get("Authorization") != "Bearer "+liveToken {
			t.Error("bearer token missing")
		}
		if r.Method != "GET" || r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected method, Accept or Content-Type")
		}
		if override != nil && override(w, r) {
			return
		}
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			testJSON(w, 200, liveNamespace)
		case "/api/v1/nodes":
			testJSON(w, 200, liveNodeList)
		case "/api/v1/namespaces/ns-a/pods", "/api/v1/namespaces/ns-b/pods":
			namespace := strings.Split(r.URL.Path, "/")[4]
			testJSON(w, 200, livePodList(livePod(namespace, "pod-1", "containerd://registry.example/app@"+digestA), ""))
		default:
			testJSON(w, 404, `{"kind":"Status","code":404}`)
		}
	})
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	var certPEM, keyPEM []byte
	if auth == "cert" {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic-client"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
		if err != nil {
			t.Fatal(err)
		}
		certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		key, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(certPEM)
		server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	api.server = server
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	user := map[string]any{"token": liveToken}
	if auth == "cert" {
		user = map[string]any{"client-certificate-data": base64.StdEncoding.EncodeToString(certPEM), "client-key-data": base64.StdEncoding.EncodeToString(keyPEM)}
	}
	api.config = map[string]any{
		"apiVersion": "v1", "kind": "Config", "current-context": "test-target",
		"clusters": []any{map[string]any{"name": "test-cluster", "cluster": map[string]any{"server": server.URL, "certificate-authority-data": base64.StdEncoding.EncodeToString(ca)}}},
		"users":    []any{map[string]any{"name": "test-user", "user": user}},
		"contexts": []any{map[string]any{"name": "test-target", "context": map[string]any{"cluster": "test-cluster", "user": "test-user"}}},
	}
	api.opts = LiveOptions{Context: "test-target", Scope: LiveScope{Namespaces: []string{"ns-a"}}, Now: func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }}
	api.writeConfig(t)
	return api
}

func (a *testLiveAPI) writeConfig(t *testing.T) {
	t.Helper()
	raw, err := json.Marshal(a.config)
	if err != nil {
		t.Fatal(err)
	}
	a.opts.KubeconfigPath = filepath.Join(t.TempDir(), "kubeconfig")
	if err = os.WriteFile(a.opts.KubeconfigPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	a.opts.KubeconfigDigest = "sha256:" + hex.EncodeToString(sum[:])
}
func (a *testLiveAPI) hitCount() int { a.mu.Lock(); defer a.mu.Unlock(); return len(a.hits) }
func (a *testLiveAPI) cluster() map[string]any {
	return a.config["clusters"].([]any)[0].(map[string]any)["cluster"].(map[string]any)
}
func (a *testLiveAPI) user() map[string]any {
	return a.config["users"].([]any)[0].(map[string]any)["user"].(map[string]any)
}

func TestCollectLiveHappy(t *testing.T) {
	for _, auth := range []string{"token", "cert"} {
		t.Run(auth, func(t *testing.T) {
			api := newTestLiveAPI(t, auth, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Query().Get("limit") != "2" && r.URL.Path != "/api/v1/namespaces/kube-system" {
					t.Error("wrong page size")
				}
				if strings.HasSuffix(r.URL.Path, "/pods") {
					if r.URL.Query().Get("labelSelector") != "app=test" {
						t.Error("selector not frozen")
					}
					ns := strings.Split(r.URL.Path, "/")[4]
					name, next := "pod-a", "page2"
					if r.URL.Query().Get("continue") == "page2" {
						name, next = "pod-b", ""
					}
					testJSON(w, 200, livePodList(livePod(ns, name, "containerd://registry.example/app@"+digestA), next))
					return true
				}
				if r.URL.Path == "/api/v1/nodes" {
					if r.URL.Query().Get("continue") == "" {
						testJSON(w, 200, strings.Replace(liveNodeList, `"resourceVersion":"nodes-v1"`, `"resourceVersion":"nodes-v1","continue":"node-page2"`, 1))
					} else {
						testJSON(w, 200, `{"apiVersion":"v1","kind":"NodeList","metadata":{"resourceVersion":"nodes-v1"},"items":[]}`)
					}
					return true
				}
				return false
			})
			api.opts.Budgets.PageSize = 2
			api.opts.Scope = LiveScope{Namespaces: []string{"ns-b", "ns-a", "ns-a"}, PodLabelSelector: "app=test"}
			original := slices.Clone(api.opts.Scope.Namespaces)
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, "")
			if snap.Coverage != CoverageComplete || snap.Assertion != liveAssertion || snap.Projection != ProjectionVersion || len(snap.Containers) != 4 || len(snap.Live.Nodes) != 2 || snap.Live.ClusterUID != "cluster-uid" || snap.Live.Target != "test-target" {
				t.Fatalf("bad capture: %+v", snap)
			}
			if !reflect.DeepEqual(api.opts.Scope.Namespaces, original) || !reflect.DeepEqual(snap.Live.Scope.Namespaces, []string{"ns-a", "ns-b"}) {
				t.Fatal("scope was mutated or not frozen")
			}
			if !snap.CapturedAt.Equal(api.opts.Now()) || len(snap.Live.Lists) != 4 || len(snap.Live.Operations) != 5 || api.hitCount() != 9 {
				t.Fatalf("bad metadata: %+v", snap.Live)
			}
			for _, list := range snap.Live.Lists {
				if list.Pages != 2 || len(list.ResourceVersions) != 2 {
					t.Fatalf("list: %+v", list)
				}
			}
			for _, row := range snap.Containers {
				if row.RequestedImage != "registry.example/app:v1" || row.Status != RowObserved || row.Digest != digestA || row.Node.UID != "nuid-1" {
					t.Fatalf("row: %+v", row)
				}
			}
			raw, _ := json.Marshal(snap)
			for _, secret := range []string{liveToken, "annotation-secret", "label-secret", "env-secret", "volume-secret", "unknown-secret", "certificate-authority-data", "client-key-data"} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("retained sensitive field %s", secret)
				}
			}
		})
	}
}

func TestCollectLiveRowsAndImportParity(t *testing.T) {
	type row struct {
		statuses string
		status   RowStatus
		imageID  string
		digest   string
	}
	named := row{`[{"name":"main","imageID":"containerd://registry.example/app@` + digestA + `"}]`, RowObserved, "containerd://registry.example/app@" + digestA, digestA}
	bare := row{`[{"name":"main","imageID":"` + digestA + `"}]`, RowObserved, digestA, ""}
	schemeBare := row{`[{"name":"main","imageID":"containerd://` + digestA + `"}]`, RowObserved, "containerd://" + digestA, ""}
	opaque := row{`[{"name":"main","imageID":"runtime-local-id"}]`, RowObserved, "runtime-local-id", ""}
	invalidOpaque := row{`[{"name":"main","imageID":"runtime-local-id#42"}]`, RowObserved, "runtime-local-id#42", ""}
	missing := row{`[]`, RowStatusMissing, "", ""}
	ambiguous := row{`[{"name":"main","imageID":"one"},{"name":"main","imageID":"two"}]`, RowStatusAmbiguous, "", ""}
	empty := row{`[{"name":"main","imageID":""}]`, RowImageIDMissing, "", ""}
	identityGap := Gap{Code: "runtime-identity-unavailable", Detail: "container runtime identity was not observed"}
	digestGap := Gap{Code: "runtime-digest-unavailable", Detail: "container runtime image ID yields no named digest"}
	for _, tc := range []struct {
		name              string
		main, init, debug row
		wantGaps          []Gap
	}{
		{"observed", named, named, named, nil},
		{"bare", bare, bare, bare, []Gap{digestGap}},
		{"scheme-bare", schemeBare, schemeBare, schemeBare, []Gap{digestGap}},
		{"opaque", opaque, opaque, opaque, []Gap{digestGap}},
		{"opaque-invalid", invalidOpaque, invalidOpaque, invalidOpaque, []Gap{digestGap}},
		{"missing", missing, missing, missing, []Gap{identityGap}},
		{"ambiguous", ambiguous, ambiguous, ambiguous, []Gap{identityGap}},
		{"empty", empty, empty, empty, []Gap{identityGap}},
		{"mixed", bare, missing, named, []Gap{digestGap, identityGap}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				initStatuses := strings.ReplaceAll(tc.init.statuses, `"main"`, `"init"`)
				ephemeralStatuses := strings.ReplaceAll(tc.debug.statuses, `"main"`, `"debug"`)
				pod := `{"metadata":{"name":"pod","namespace":"ns-a","uid":"puid"},"spec":{"containers":[{"name":"main","image":"app:v1"}],"initContainers":[{"name":"init","image":"app:v1"}],"ephemeralContainers":[{"name":"debug","image":"app:v1"}]},"status":{"containerStatuses":` + tc.main.statuses + `,"initContainerStatuses":` + initStatuses + `,"ephemeralContainerStatuses":` + ephemeralStatuses + `}}`
				testJSON(w, 200, livePodList(pod, ""))
				return true
			})
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, "")
			var items []workloadImageItem
			var wantRows []ContainerImage
			for _, container := range []struct {
				name string
				kind ContainerType
				want row
			}{{"debug", ContainerEphemeral, tc.debug}, {"init", ContainerInit, tc.init}, {"main", ContainerRegular, tc.main}} {
				items = append(items, workloadImageItem{
					Context: map[string]text{"namespace": "ns-a", "pod": "pod", "pod-uid": "puid", "container": text(container.name), "container-type": text(container.kind)},
					Data:    map[string]text{"requested-image": "app:v1", "status": text(container.want.status), "runtime-image-id": text(container.want.imageID)},
				})
				wantRows = append(wantRows, ContainerImage{
					Namespace: "ns-a", Pod: "pod", PodUID: "puid", Container: container.name, ContainerType: container.kind,
					RequestedImage: "app:v1", Status: container.want.status, RuntimeImageID: container.want.imageID, Digest: container.want.digest,
				})
			}
			raw, err := json.Marshal(map[string]any{
				"apiVersion": snapshotAPIVersion,
				"kind":       snapshotKind,
				"measurements": []any{map[string]any{
					"type": measurementTypeK8s,
					"subtypes": []any{map[string]any{
						"subtype": subtypeWorkloadImages,
						"data":    map[string]string{"coverage": "complete"},
						"items":   items,
					}},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			imported, err := LoadSnapshotFile(context.Background(), write(t, "snapshot.json", string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			// Import list coverage returns unknown before checking gaps, so only the live cases catch misclassification.
			for _, source := range []struct {
				name      string
				snapshot  *Snapshot
				wantLists string
			}{{"live", snap, "complete"}, {"import", imported, "unknown"}} {
				t.Run(source.name, func(t *testing.T) {
					s := source.snapshot
					if !slices.Equal(s.Containers, wantRows) {
						t.Errorf("rows = %+v, want %+v", s.Containers, wantRows)
					}
					if !slices.Equal(s.Gaps, tc.wantGaps) {
						t.Errorf("gaps = %+v, want %+v", s.Gaps, tc.wantGaps)
					}
					if s.Coverage != CoverageComplete {
						t.Errorf("capture coverage = %s, want complete", s.Coverage)
					}
					placement := ExpectedPlacement{Selector: WorkloadSelector{Namespace: "ns-a"}}
					coverage := requirementCoverage(s, captureMetadata(s), placement)
					if coverage.Status != source.wantLists || len(coverage.Gaps) != 0 {
						t.Errorf("list coverage = %+v, want %s without gaps", coverage, source.wantLists)
					}
					assertRuntimeText(t, s, wantRows, tc.wantGaps)
				})
			}
		})
	}
}

func assertRuntimeText(t *testing.T, s *Snapshot, rows []ContainerImage, gaps []Gap) {
	t.Helper()
	var out bytes.Buffer
	if err := FormatDiagnosticContext(t.Context(), &out, s, nil, "text"); err != nil {
		t.Fatal(err)
	}
	var want strings.Builder
	for _, row := range rows {
		digest := "unavailable"
		if row.Digest != "" {
			digest = row.Digest + " (kind unknown)"
		}
		fmt.Fprintf(&want, "  ns-a/pod %s (%s): %s\n    Pod UID: puid\n    Requested: app:v1\n", row.Container, row.ContainerType, row.Status)
		fmt.Fprintf(&want, "    Runtime imageID: %s\n    Observed digest: %s\n    Node:  (UID ) /\n", row.RuntimeImageID, digest)
	}
	for _, gap := range gaps {
		fmt.Fprintf(&want, "Gap: %s: %s\n", gap.Code, gap.Detail)
	}
	want.WriteString("Unsigned diagnostic; no qualification or release authority.\n")
	if _, got, ok := strings.Cut(out.String(), "Containers: 3\n"); !ok || got != want.String() {
		t.Errorf("runtime text = %q, want %q", got, want.String())
	}
}

func TestCollectLivePartialFailures(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		missingNode bool
	}{
		{name: "denied", status: 403}, {name: "missing", status: 404}, {name: "missing-node", missingNode: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/namespaces/ns-b/pods" {
					return false
				}
				if tc.missingNode {
					testJSON(w, 200, livePodList(strings.ReplaceAll(livePod("ns-b", "pod-2", digestA), "node-1", "missing-node"), ""))
				} else {
					testJSON(w, tc.status, `{"kind":"Status","code":`+fmt.Sprint(tc.status)+`}`)
				}
				return true
			})
			api.opts.Scope.Namespaces = []string{"ns-b", "ns-a"}
			snap, err := CollectLive(context.Background(), api.opts)
			code := e.CodeFetchFailed
			if tc.status == 403 {
				code = e.CodeObservationDenied
			}
			if tc.status == 404 {
				code = e.CodeObservationNotFound
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) < 1 || len(snap.Live.Scope.Namespaces) != 2 || len(snap.Gaps) == 0 {
				t.Fatalf("lost facts: %+v", snap)
			}
			if tc.missingNode && snap.Containers[1].Node != (Node{Name: "missing-node"}) {
				t.Fatal("missing node identity invented")
			}
		})
	}
}

func TestCollectLiveBudgets(t *testing.T) {
	for _, tc := range []struct {
		name    string
		budgets LiveBudgets
	}{
		{"bytes", LiveBudgets{MaxBytes: int64(len(liveNamespace) + len(liveNodeList) + len(livePodList(livePod("ns-a", "pod-1", digestA), "page2")) + 8)}},
		{"requests", LiveBudgets{MaxRequests: 3}},
		{"pages", LiveBudgets{MaxPages: 1}},
		{"containers", LiveBudgets{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				name := "pod-1"
				if r.URL.Query().Get("continue") != "" {
					name = "pod-2"
				}
				if tc.name == "containers" {
					pods := make([]string, MaxContainers+1)
					for i := range pods {
						pods[i] = livePod("ns-a", fmt.Sprint("pod-", i), digestA)
					}
					testJSON(w, 200, livePodList(strings.Join(pods, ","), ""))
					return true
				}
				testJSON(w, 200, livePodList(livePod("ns-a", name, digestA), "page2"))
				return true
			})
			api.opts.Budgets = tc.budgets
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
			if snap == nil || snap.Coverage != CoverageLimited || len(snap.Containers) == 0 {
				t.Fatalf("lost partial facts: %+v", snap)
			}
			if tc.name == "requests" && api.hitCount() != 3 {
				t.Fatalf("wire count = %d", api.hitCount())
			}
			if tc.name == "containers" && len(snap.Containers) != MaxContainers {
				t.Fatal("container ceiling not applied")
			}
		})
	}
}

func TestCollectLiveRetryCounting(t *testing.T) {
	for _, status := range []int{429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/nodes" {
					return false
				}
				w.Header().Set("Retry-After", "0")
				testJSON(w, status, `{"kind":"Status","code":`+fmt.Sprint(status)+`}`)
				return true
			})
			api.opts.Budgets.MaxRequests = 3
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			snap, err := CollectLive(ctx, api.opts)
			assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
			if api.hitCount() != 3 || snap.Coverage != CoverageUnavailable {
				t.Fatalf("unbounded or sleeping retry: hits=%d snapshot=%+v", api.hitCount(), snap)
			}
		})
	}
}

func TestCollectLiveRedirect(t *testing.T) {
	for _, host := range []string{"same", "other"} {
		t.Run(host, func(t *testing.T) {
			var hits atomic.Int64
			target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
			defer target.Close()
			const redirectedPath = "/api/v1/nodes?limit=1&continue=redirect-target"
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.RequestURI() == redirectedPath {
					hits.Add(1)
				}
				if r.URL.Path != "/api/v1/namespaces/kube-system" {
					return false
				}
				location := redirectedPath
				if host == "other" {
					location = target.URL + redirectedPath
				}
				w.Header().Set("Location", location)
				testJSON(w, 302, `{}`)
				return true
			})
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeFetchFailed)
			if snap == nil || snap.Coverage == CoverageComplete || hits.Load() != 0 {
				t.Fatal("redirect followed or failure lost")
			}
		})
	}
}

func TestCollectLiveEnvironmentRefusals(t *testing.T) {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "https_proxy", "KUBE_CLIENT_BACKOFF_BASE", "KUBE_FEATURE_WatchListClient", "COSIGN_PASSWORD", "SIGSTORE_TEST", "TUF_TEST", "ACTIONS_ID_TOKEN_REQUEST_URL", "ACTIONS_ID_TOKEN_REQUEST_TOKEN", "NVKR_CREDENTIAL", "NVKR_CI_STORAGE_TOKEN", "NVKR_CI_STORAGE_USER", "NVKR_GITHUB_TOKEN", "NVKR_REGISTRY_PASSWORD", "NVKR_REGISTRY_USER", "NVKR_PIN_SOURCE_TOKEN_", "NVKR_PIN_SOURCE_TOKEN_TEST", "GITHUB_TOKEN", "GH_TOKEN", "DOCKER_CONFIG", "REGISTRY_AUTH_FILE"} {
		for _, value := range []string{"", "synthetic-value"} {
			t.Run(name+"/"+value, func(t *testing.T) {
				api := newTestLiveAPI(t, "token", nil)
				t.Setenv(name, value)
				snap, err := CollectLive(context.Background(), api.opts)
				assertLiveCode(t, err, e.CodeEngineCapability)
				if snap != nil || api.hitCount() != 0 {
					t.Fatal("work before environment admission")
				}
			})
		}
	}
}

func TestCollectLiveKubeconfigAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testLiveAPI)
		code   e.Code
	}{
		{"proxy-url", func(a *testLiveAPI) { a.cluster()["proxy-url"] = "https://proxy.invalid" }, e.CodeVerifyFailed},
		{"external-ca", func(a *testLiveAPI) { a.cluster()["certificate-authority"] = "/synthetic/ca" }, e.CodeVerifyFailed},
		{"external-token", func(a *testLiveAPI) { a.user()["tokenFile"] = "/synthetic/token" }, e.CodeVerifyFailed},
		{"exec", func(a *testLiveAPI) { a.user()["exec"] = map[string]any{"command": "synthetic"} }, e.CodeVerifyFailed},
		{"auth-provider", func(a *testLiveAPI) { a.user()["auth-provider"] = map[string]any{"name": "synthetic"} }, e.CodeVerifyFailed},
		{"invalid-ca", func(a *testLiveAPI) {
			a.cluster()["certificate-authority-data"] = base64.StdEncoding.EncodeToString([]byte("not a CA"))
		}, e.CodeVerifyFailed},
		{"invalid-keypair", func(a *testLiveAPI) {
			delete(a.user(), "token")
			a.user()["client-certificate-data"] = "YmFk"
			a.user()["client-key-data"] = "YmFk"
		}, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			tc.change(api)
			api.writeConfig(t)
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, tc.code)
			if snap != nil || api.hitCount() != 0 {
				t.Fatal("work before kubeconfig admission")
			}
		})
	}
	for _, name := range []string{"unpinned", "changed-bytes", "not-private", "wrong-context"} {
		t.Run(name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			code := e.CodeUnpinnedInput
			switch name {
			case "unpinned":
				api.opts.KubeconfigDigest = ""
				code = e.CodeUsage
			case "changed-bytes":
				if err := os.WriteFile(api.opts.KubeconfigPath, []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			case "not-private":
				if err := os.Chmod(api.opts.KubeconfigPath, 0644); err != nil {
					t.Fatal(err)
				}
			case "wrong-context":
				api.opts.Context = "other"
				code = e.CodeVerifyFailed
			}
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, code)
			if snap != nil || api.hitCount() != 0 {
				t.Fatal("work before kubeconfig admission")
			}
		})
	}
}

func TestCollectLiveTargetUID(t *testing.T) {
	for _, denied := range []bool{false, true} {
		t.Run(fmt.Sprint(denied), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if denied {
					testJSON(w, 403, `{"kind":"Status","code":403}`)
					return true
				}
				return false
			})
			api.opts.ExpectedClusterUID = "other-uid"
			snap, err := CollectLive(context.Background(), api.opts)
			if denied {
				assertLiveCode(t, err, e.CodeObservationDenied)
				if snap == nil || snap.Coverage != CoverageUnavailable || len(snap.Live.Operations) != 1 || len(snap.Gaps) < 2 {
					t.Fatalf("missing UID failure facts: %+v", snap)
				}
			} else {
				assertLiveCode(t, err, e.CodeVerifyFailed)
				if snap == nil || snap.Coverage != CoverageUnavailable || snap.Live.ClusterUID != "cluster-uid" || snap.Live.Target != api.opts.Context || !reflect.DeepEqual(snap.Live.Scope, api.opts.Scope) || len(snap.Live.Nodes) != 0 || len(snap.Containers) != 0 || !reflect.DeepEqual(snap.Live.Operations, []LiveOperation{{Resource: "namespaces", Verb: "get", Namespace: "kube-system"}}) || !slices.ContainsFunc(snap.Gaps, func(g Gap) bool { return g.Code == gapTargetVerification }) {
					t.Fatalf("wrong UID admitted or failed target evidence lost: %+v", snap)
				}
			}
			if api.hitCount() != 1 {
				t.Fatal("node or Pod reads after failed target check")
			}
			for _, detail := range []string{"unread nodes", "unread namespace ns-a"} {
				if !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: detail}) {
					t.Errorf("missing %s gap", detail)
				}
			}
		})
	}
}

func TestCollectLiveTargetUIDCaseSensitive(t *testing.T) {
	for _, expected := range []string{"cluster-uid", "other-uid"} {
		t.Run(expected, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/namespaces/kube-system" {
					return false
				}
				testJSON(w, 200, strings.Replace(liveNamespace, `"uid":"cluster-uid"`, `"uid":"cluster-uid","UID":"other-uid"`, 1))
				return true
			})
			api.opts.ExpectedClusterUID = expected
			snap, err := CollectLive(context.Background(), api.opts)
			if expected == "other-uid" {
				assertLiveCode(t, err, e.CodeVerifyFailed)
				if snap == nil || snap.Coverage != CoverageUnavailable || snap.Live.ClusterUID != "cluster-uid" || len(snap.Containers) != 0 || len(snap.Live.Nodes) != 0 || api.hitCount() != 1 {
					t.Fatal("differently cased UID admitted the wrong target")
				}
				return
			}
			assertLiveCode(t, err, "")
			if snap == nil || snap.Live.ClusterUID != "cluster-uid" || snap.Coverage != CoverageComplete {
				t.Fatal("differently cased UID replaced the exact UID")
			}
		})
	}
}

func TestCollectLiveCaseSensitiveResources(t *testing.T) {
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		var body string
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			body = liveNamespace
		case "/api/v1/nodes":
			body = strings.Replace(liveNodeList, `"uid":"nuid-1"`, `"uid":"nuid-1","UID":"other-node"`, 1)
		default:
			pod := strings.Replace(livePod("ns-a", "pod", digestA), `"uid":"uid-pod"`, `"uid":"uid-pod","UID":"other-pod"`, 1)
			body = livePodList(pod, "")
		}
		body = strings.TrimSuffix(body, "}") + `,"Kind":"Ignored","Items":[]}`
		testJSON(w, 200, body)
		return true
	})
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, "")
	if snap == nil || snap.Coverage != CoverageComplete || len(snap.Containers) != 1 || len(snap.Live.Nodes) != 2 || snap.Containers[0].PodUID != "uid-pod" || snap.Containers[0].Node.UID != "nuid-1" {
		t.Fatalf("differently cased fields changed observed facts: %+v", snap)
	}
}

func TestCollectLiveNamelessNodeUnscheduledPod(t *testing.T) {
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/v1/nodes":
			testJSON(w, 200, strings.Replace(liveNodeList, `"name":"node-1"`, `"name":""`, 1))
		case "/api/v1/namespaces/ns-a/pods":
			pod := strings.Replace(livePod("ns-a", "pod", digestA), `"nodeName":"node-1"`, `"nodeName":""`, 1)
			testJSON(w, 200, livePodList(pod, ""))
		default:
			return false
		}
		return true
	})
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, e.CodeFetchFailed)
	if snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) != 1 || snap.Containers[0].Node != (Node{}) || slices.ContainsFunc(snap.Live.Nodes, func(n Node) bool { return n.Name == "" }) || !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "nodes"}) {
		t.Fatalf("nameless node supplied facts to an unscheduled Pod: %+v", snap)
	}
}

func TestCollectLiveRequiredPodFields(t *testing.T) {
	for _, field := range []string{"name", "uid", "containers"} {
		for _, nextPage := range []bool{false, true} {
			t.Run(fmt.Sprint(field, "/", nextPage), func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, "/pods") {
						return false
					}
					if nextPage && r.URL.Query().Get("continue") == "" {
						testJSON(w, 200, livePodList(livePod("ns-a", "first", digestA), "page2"))
						return true
					}
					pod := livePod("ns-a", "bad", digestA)
					switch field {
					case "name":
						pod = strings.Replace(pod, `"name":"bad"`, `"name":""`, 1)
					case "uid":
						pod = strings.Replace(pod, `"uid":"uid-bad"`, `"uid":""`, 1)
					case "containers":
						pod = `{"metadata":{"name":"bad","namespace":"ns-a","uid":"uid-bad"},"spec":{"containers":[]}}`
					}
					if !nextPage {
						pod = livePod("ns-a", "first", digestA) + "," + pod
					}
					testJSON(w, 200, livePodList(pod, ""))
					return true
				})
				snap, err := CollectLive(context.Background(), api.opts)
				assertLiveCode(t, err, e.CodeFetchFailed)
				if snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) != 1 || snap.Containers[0].Pod != "first" || len(snap.Live.Nodes) != 2 || !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "namespace ns-a"}) {
					t.Fatalf("malformed Pod accepted or earlier facts lost: %+v", snap)
				}
			})
		}
	}
}

func TestCollectLiveTruncatedFailure(t *testing.T) {
	for _, status := range []int{401, 403, 404, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var attempts atomic.Int64
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/namespaces/ns-a/pods" {
					return false
				}
				if attempts.Add(1) == 1 {
					w.Header().Set("Content-Length", "1024")
					testJSON(w, status, fmt.Sprintf(`{"kind":"Status","code":%d}`, status))
					return true
				}
				testJSON(w, 200, livePodList(livePod("ns-a", "pod-1", digestA), ""))
				return true
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			snap, err := CollectLive(context.Background(), api.opts)
			code := e.CodeFetchFailed
			if status == 401 || status == 403 {
				code = e.CodeObservationDenied
			}
			if status == 404 {
				code = e.CodeObservationNotFound
			}
			if status >= 500 {
				code = e.CodeUnavailable
			}
			assertLiveCode(t, err, code)
			if e.Retryable(err) != (status >= 500) || attempts.Load() != 1 || snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) != 1 || snap.Containers[0].Namespace != "ns-b" || api.hitCount() != 5 || !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "namespace ns-a"}) {
				t.Fatalf("truncated failure retried or lost: attempts=%d snapshot=%+v", attempts.Load(), snap)
			}
		})
	}
}

type liveReadSignal struct {
	io.ReadCloser
	started chan struct{}
	once    sync.Once
}

func (b *liveReadSignal) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	return b.ReadCloser.Read(p)
}

func TestLiveCaptureNon2xxBodyDeadline(t *testing.T) {
	for _, status := range []int{403, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var attempts atomic.Int64
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/namespaces/ns-b/pods" {
					return false
				}
				attempts.Add(1)
				w.Header().Set("Content-Length", "1024")
				testJSON(w, status, `{"kind":"Status"`)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return true
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			o, err := admitLiveOptions(context.Background(), api.opts)
			assertLiveCode(t, err, "")
			client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
			assertLiveCode(t, err, "")
			defer client.close()
			started := make(chan struct{})
			transport := client.guard.base
			client.guard.base = liveTestRT(func(r *http.Request) (*http.Response, error) {
				resp, err := transport.RoundTrip(r)
				if err == nil && resp.StatusCode == status {
					resp.Body = &liveReadSignal{ReadCloser: resp.Body, started: started}
				}
				return resp, err
			})
			bounded, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			parent, expire := context.WithCancelCause(bounded)
			defer expire(context.Canceled)
			ctx := liveFinalizationContext{Context: parent, err: func() error {
				if errors.Is(context.Cause(parent), context.DeadlineExceeded) {
					return context.DeadlineExceeded
				}
				return parent.Err()
			}}
			joined := make(chan struct{})
			go func() {
				defer close(joined)
				select {
				case <-started:
					// Expire only after the client enters the non-2xx body read.
					expire(context.DeadlineExceeded)
				case <-parent.Done():
					if errors.Is(bounded.Err(), context.DeadlineExceeded) {
						t.Error("parent deadline expired before the non-2xx body read signal")
					}
				}
			}()
			defer func() { expire(context.Canceled); <-joined }()
			s := &Snapshot{Live: &LiveMetadata{Scope: o.Scope}}
			c := &liveCapture{s: s, client: client, nodes: map[string]Node{}, conflictedNodes: map[string]bool{}, rows: map[[5]string]ContainerImage{}}
			c.list(ctx, "nodes", "")
			c.list(ctx, "pods", "ns-a")
			c.list(ctx, "pods", "ns-b")
			c.recheckNodes(ctx)
			snap, err := c.finish(ctx, o.Now)
			code := e.CodeTimeout
			if status == 403 {
				code = e.CodeObservationDenied
			}
			assertLiveCode(t, err, code)
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) || attempts.Load() != 1 || snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) != 1 || snap.Containers[0].Namespace != "ns-a" {
				t.Fatalf("body deadline lost: attempts=%d snapshot=%+v", attempts.Load(), snap)
			}
		})
	}
}

func TestCollectLiveMandatoryUIDFailure(t *testing.T) {
	for _, mode := range []string{"wrong-name", "bytes", "missing-uid", "oversized-uid"} {
		for _, expected := range []bool{false, true} {
			t.Run(fmt.Sprint(mode, "/expected=", expected), func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if r.URL.Path != "/api/v1/namespaces/kube-system" {
						return false
					}
					body := liveNamespace
					switch mode {
					case "wrong-name":
						body = strings.Replace(body, "kube-system", "other-namespace", 1)
					case "missing-uid":
						body = strings.Replace(body, `,"uid":"cluster-uid"`, "", 1)
					case "oversized-uid":
						body = strings.Replace(body, "cluster-uid", strings.Repeat("x", maxFieldBytes+1), 1)
					}
					testJSON(w, 200, body)
					return true
				})
				if expected {
					api.opts.ExpectedClusterUID = "cluster-uid"
					api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
				}
				if mode == "bytes" {
					api.opts.Budgets.MaxBytes = int64(len(liveNamespace) - 1)
				}
				snap, err := CollectLive(context.Background(), api.opts)
				code := e.CodeFetchFailed
				if mode == "bytes" {
					code = e.CodeObservationBudgetExceeded
				}
				assertLiveCode(t, err, code)
				coverage, hits, containers, nodes := CoveragePartial, 4, 1, 2
				if expected {
					coverage, hits, containers, nodes = CoverageUnavailable, 1, 0, 0
				} else if mode == "bytes" {
					coverage, hits, containers, nodes = CoverageUnavailable, 1, 0, 0
				}
				if mode == "bytes" {
					var budget *liveBudgetError
					if !errors.As(err, &budget) {
						t.Fatal("byte budget cause lost")
					}
				}
				if snap == nil || snap.Coverage != coverage || snap.Live.ClusterUID != "" || len(snap.Gaps) == 0 || len(snap.Containers) != containers || len(snap.Live.Nodes) != nodes || api.hitCount() != hits {
					t.Fatalf("UID failure lost or independent reads changed: %+v", snap)
				}
				if expected {
					for _, namespace := range api.opts.Scope.Namespaces {
						if !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "unread namespace " + namespace}) {
							t.Errorf("missing unread namespace %s gap", namespace)
						}
					}
				}
			})
		}
	}
}

func TestLiveClientRetryThenEOF(t *testing.T) {
	var attempts atomic.Int64
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/namespaces/kube-system" {
			return false
		}
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			testJSON(w, 429, `{"kind":"Status","code":429}`)
			return true
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return true
		}
		_ = conn.Close()
		return true
	})
	o, err := admitLiveOptions(context.Background(), api.opts)
	if err != nil {
		t.Fatal(err)
	}
	client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	// Allow one retry without exhausting the transport's request budget.
	client.budgets.MaxRequests = 1
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = client.get(ctx, "/api/v1/namespaces/kube-system", nil, "Namespace", &struct{}{})
	assertLiveCode(t, err, e.CodeUnavailable)
	if api.hitCount() != 2 || attempts.Load() != 2 || client.guard.requests != 2 {
		t.Fatalf("expected two transport attempts, got %d", api.hitCount())
	}
}

func TestCollectLiveTimeoutIncludesAdmission(t *testing.T) {
	for _, stage := range []string{"namespace", "environment", "kubeconfig"} {
		t.Run(stage, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			api.opts.Budgets.Timeout = time.Nanosecond
			switch stage {
			case "namespace":
				api.opts.Scope.Namespaces = []string{"Not/valid"}
			case "environment":
				t.Setenv("HTTP_PROXY", "")
			case "kubeconfig":
				api.opts.KubeconfigPath = filepath.Join(t.TempDir(), "missing-kubeconfig")
			}
			snap, err := collectLive(context.Background(), api.opts, func(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
				if timeout != time.Nanosecond {
					t.Fatalf("admission did not use the selected timeout: %v", timeout)
				}
				bounded, cancel := context.WithTimeout(parent, timeout)
				// Synchronize with expiry of the actual collection budget before
				// releasing admission, independent of timer scheduling latency.
				<-bounded.Done()
				return bounded, cancel
			})
			assertLiveCode(t, err, e.CodeTimeout)
			if snap != nil || api.hitCount() != 0 {
				t.Fatal("expired admission budget allowed collection")
			}
		})
	}
}

func TestCollectLiveCancellationAndTimeout(t *testing.T) {
	for _, mode := range []string{"before", "page-two", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			pageTwo := make(chan struct{})
			joined := make(chan struct{})
			go func() {
				defer close(joined)
				select {
				case <-pageTwo:
					cancel()
				case <-ctx.Done():
				}
			}()
			defer func() { cancel(); <-joined }()
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				if r.URL.Query().Get("continue") == "" {
					testJSON(w, 200, livePodList(livePod("ns-a", "pod-1", digestA), "page2"))
					return true
				}
				close(pageTwo)
				<-r.Context().Done()
				return true
			})
			captureCtx := ctx
			switch mode {
			case "before":
				cancel()
			case "deadline":
				var stop context.CancelFunc
				captureCtx, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer stop()
			}
			snap, err := CollectLive(captureCtx, api.opts)
			assertLiveCode(t, err, e.CodeTimeout)
			if mode != "page-two" {
				if snap != nil || api.hitCount() != 0 {
					t.Fatal("read after cancellation or deadline")
				}
				return
			}
			if snap == nil || len(snap.Containers) != 1 || snap.Containers[0].Pod != "pod-1" || snap.Coverage != CoveragePartial || len(snap.Gaps) == 0 {
				t.Fatalf("lost interrupted facts: %+v", snap)
			}
		})
	}
}

func TestLiveClientInterruptedInvalidResponse(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt bool
		code      e.Code
	}{
		{"canceled", true, e.CodeTimeout},
		{"active", false, e.CodeFetchFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			o, err := admitLiveOptions(context.Background(), api.opts)
			assertLiveCode(t, err, "")
			client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
			assertLiveCode(t, err, "")
			defer client.close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client.guard.base = liveTestRT(func(*http.Request) (*http.Response, error) {
				if tc.interrupt {
					cancel()
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
			})
			err = client.get(ctx, "/api/v1/namespaces/kube-system", nil, "Namespace", &struct{}{})
			assertLiveCode(t, err, tc.code)
		})
	}
}

func TestLiveClientCanceledCompleteWrongKind(t *testing.T) {
	api := newTestLiveAPI(t, "token", nil)
	o, err := admitLiveOptions(context.Background(), api.opts)
	assertLiveCode(t, err, "")
	client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
	assertLiveCode(t, err, "")
	defer client.close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.guard.base = liveTestRT(func(*http.Request) (*http.Response, error) {
		cancel()
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"apiVersion":"v1","kind":"Pod"}`))}, nil
	})
	err = client.get(ctx, "/api/v1/namespaces/kube-system", nil, "Namespace", &struct{}{})
	assertLiveCode(t, err, e.CodeFetchFailed)
}

type liveTestRT func(*http.Request) (*http.Response, error)

func (f liveTestRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLiveRoundTripperAllowlist(t *testing.T) {
	for _, tc := range []struct{ name, method, path string }{
		{"foreign-host", "GET", "https://other.invalid/api/v1/nodes?limit=1"},
		{"watch", "GET", "/api/v1/nodes?limit=1&watch=true"},
		{"watch-false", "GET", "/api/v1/nodes?limit=1&watch=false"},
		{"bookmarks", "GET", "/api/v1/nodes?limit=1&allowWatchBookmarks=true"},
		{"post", "POST", "/api/v1/nodes?limit=1"},
		{"secrets", "GET", "/api/v1/secrets"},
		{"secrets-cluster-get", "GET", "/api/v1/secrets/release"},
		{"secrets-namespaced-list", "GET", "/api/v1/namespaces/ns-a/secrets?limit=1"},
		{"secrets-namespaced-get", "GET", "/api/v1/namespaces/ns-a/secrets/release"},
		{"configmaps-cluster-list", "GET", "/api/v1/configmaps?limit=1"},
		{"configmaps-cluster-get", "GET", "/api/v1/configmaps/release"},
		{"configmaps-namespaced-list", "GET", "/api/v1/namespaces/ns-a/configmaps?limit=1"},
		{"configmaps-namespaced-get", "GET", "/api/v1/namespaces/ns-a/configmaps/release"},
		{"applications-cluster-list", "GET", "/apis/argoproj.io/v1alpha1/applications?limit=1"},
		{"applications-cluster-get", "GET", "/apis/argoproj.io/v1alpha1/applications/app"},
		{"applications-namespaced-list", "GET", "/apis/argoproj.io/v1alpha1/namespaces/ns-a/applications?limit=1"},
		{"applications-namespaced-get", "GET", "/apis/argoproj.io/v1alpha1/namespaces/ns-a/applications/app"},
		{"argo-named-destination-secret", "GET", "/api/v1/namespaces/argocd/secrets/cluster-destination"},
		{"all-pods", "GET", "/api/v1/pods?limit=1"},
		{"other-namespace", "GET", "/api/v1/namespaces/other/pods?limit=1&labelSelector=app%3Dtest"},
		{"exec", "GET", "/api/v1/namespaces/ns-a/pods/pod/exec"},
		{"selector-wrong", "GET", "/api/v1/namespaces/ns-a/pods?limit=1&labelSelector=app%3Dwrong"},
		{"selector-missing", "GET", "/api/v1/namespaces/ns-a/pods?limit=1"},
		{"selector-duplicate", "GET", "/api/v1/namespaces/ns-a/pods?limit=1&labelSelector=app%3Dtest&labelSelector=app%3Dtest"},
		{"limit-missing", "GET", "/api/v1/nodes"},
		{"limit-zero", "GET", "/api/v1/nodes?limit=0"},
		{"limit-large", "GET", "/api/v1/nodes?limit=251"},
		{"limit-duplicate", "GET", "/api/v1/nodes?limit=1&limit=1"},
		{"continue-duplicate", "GET", "/api/v1/nodes?limit=1&continue=a&continue=b"},
		{"query-malformed", "GET", "/api/v1/nodes?limit=1&continue=%zz"},
		{"dot-segment", "GET", "/api/v1/namespaces/ns-a/../nodes?limit=1"},
		{"encoded-slash", "GET", "/api/v1/namespaces/ns-a/pods/..%2fsecrets?limit=1"},
		{"encoded-dot", "GET", "/api/v1/%2e/nodes?limit=1"},
		{"namespace-query", "GET", "/api/v1/namespaces/kube-system?limit=1"},
		{"unknown-query", "GET", "/api/v1/nodes?limit=1&secret=x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, err := admitLiveOptions(context.Background(), LiveOptions{KubeconfigPath: "unused", KubeconfigDigest: digestA, Context: "test", Scope: LiveScope{Namespaces: []string{"ns-a"}, PodLabelSelector: "app=test"}})
			if err != nil {
				t.Fatal(err)
			}
			var hits int
			guard := &liveRoundTripper{base: liveTestRT(func(*http.Request) (*http.Response, error) { hits++; return nil, errors.New("unexpected network") }), host: "example.invalid", scope: o.Scope, budgets: o.Budgets, warnings: &warningCount{}}
			target := tc.path
			if !strings.HasPrefix(target, "https://") {
				target = "https://example.invalid" + target
			}
			req, err := http.NewRequestWithContext(context.Background(), tc.method, target, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := guard.RoundTrip(req)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			if hits != 0 || guard.requests != 0 {
				t.Errorf("disallowed attempt counted or sent: requests=%d transport calls=%d", guard.requests, hits)
			}
			assertLiveCode(t, err, e.CodeFetchFailed)
		})
	}
}

func TestCollectLiveMalformedResponses(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"wrong-kind", strings.Replace(livePodList("", ""), `"PodList"`, `"NodeList"`, 1)},
		{"missing-items", `{"apiVersion":"v1","kind":"PodList"}`},
		{"null-items", `{"apiVersion":"v1","kind":"PodList","items":null}`},
		{"foreign-pod", livePodList(livePod("foreign", "pod", digestA), "")},
		{"duplicate-key", strings.Replace(livePodList("", ""), `"kind":"PodList"`, `"kind":"PodList","kind":"PodList"`, 1)},
		{"bad-json", `{"kind":"PodList","items":[`},
		{"field-limit", livePodList(livePod("ns-a", strings.Repeat("x", maxFieldBytes+1), digestA), "")},
		{"loop", livePodList(livePod("ns-a", "pod", digestA), "page2")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				if r.URL.Query().Get("continue") == "" {
					testJSON(w, 200, livePodList(livePod("ns-a", "first", digestA), "page2"))
				} else {
					testJSON(w, 200, tc.body)
				}
				return true
			})
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeFetchFailed)
			for name, reason := range map[string]string{"wrong-kind": "unexpected API response kind or version", "duplicate-key": "malformed API JSON"} {
				if tc.name == name && !strings.Contains(err.Error(), reason) {
					t.Fatalf("fixture did not reach %s: %v", reason, err)
				}
			}
			if (tc.name == "missing-items" || tc.name == "null-items") && !strings.Contains(err.Error(), "API list has no items array") {
				t.Fatalf("fixture did not reach items validation: %v", err)
			}
			if snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) < 1 {
				t.Fatalf("lost earlier facts: %+v", snap)
			}
		})
	}
}

func TestCollectLiveWarnings(t *testing.T) {
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Add("Warning", `299 synthetic "warning-secret https://private.invalid?token=synthetic-private-token"`)
		w.Header().Add("Warning", `299 synthetic "second-warning-secret"`)
		return false
	})
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = write
	defer func() { os.Stderr = old; _ = write.Close(); _ = read.Close() }()
	snap, err := CollectLive(context.Background(), api.opts)
	os.Stderr = old
	_ = write.Close()
	stderr, readErr := io.ReadAll(read)
	if readErr != nil {
		t.Fatal(readErr)
	}
	assertLiveCode(t, err, "")
	if len(stderr) != 0 || snap.Live.DroppedWarnings != 8 {
		t.Fatalf("warnings: count=%d stderr=%q", snap.Live.DroppedWarnings, stderr)
	}
	raw, _ := json.Marshal(snap)
	for _, value := range []string{"warning-secret", "private.invalid", "synthetic-private-token", "second-warning-secret"} {
		if strings.Contains(string(raw), value) {
			t.Fatal("raw warning retained")
		}
	}
}

func TestCollectLiveDuplicateRows(t *testing.T) {
	for _, variant := range []string{"identical", "image-id", "missing-image-id"} {
		conflict := variant != "identical"
		var retained *Snapshot
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprint(variant, "/", reverse), func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, "/pods") {
						return false
					}
					id := digestA
					page := r.URL.Query().Get("continue")
					if conflict && (page == "page2") != reverse {
						id = digestB
						if variant == "missing-image-id" {
							id = ""
						}
					}
					next := "page2"
					switch page {
					case "page2":
						next = "page3"
					case "page3":
						next = ""
					}
					items := livePod("ns-a", "unrelated-before-"+page, digestA) + "," + livePod("ns-a", "pod", id) + "," + livePod("ns-a", "unrelated-after-"+page, digestA)
					testJSON(w, 200, livePodList(items, next))
					return true
				})
				snap, err := CollectLive(context.Background(), api.opts)
				code, coverage, count := e.Code(""), CoverageComplete, 7
				if conflict {
					code, coverage, count = e.CodeFetchFailed, CoveragePartial, 6
				}
				assertLiveCode(t, err, code)
				if snap == nil || len(snap.Containers) != count || snap.Coverage != coverage {
					t.Fatalf("ambiguous duplicates accepted: %+v", snap)
				}
				if conflict && (len(snap.Gaps) == 0 || slices.ContainsFunc(snap.Containers, func(row ContainerImage) bool { return row.Pod == "pod" })) {
					t.Fatal("disputed row retained or gap lost")
				}
				if reverse && !reflect.DeepEqual(retained, snap) {
					t.Fatalf("page order changed retained facts: %+v / %+v", retained, snap)
				}
				retained = snap
			})
		}
	}
}

func TestCollectLiveDuplicateNodes(t *testing.T) {
	for _, field := range []string{"identical", "uid", "os", "arch"} {
		var retained *Snapshot
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprint(field, "/", reverse), func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if r.URL.Path != "/api/v1/nodes" {
						return false
					}
					page := r.URL.Query().Get("continue")
					body := liveNodeList
					if (page == "page2") != reverse {
						switch field {
						case "uid":
							body = strings.Replace(body, "nuid-1", "other-uid", 1)
						case "os":
							body = strings.Replace(body, "linux", "other-os", 1)
						case "arch":
							body = strings.Replace(body, "arm64", "amd64", 1)
						}
					}
					next := "page2"
					switch page {
					case "page2":
						next = "page3"
					case "page3":
						next = ""
					}
					body = strings.Replace(body, `"resourceVersion":"nodes-v1"`, `"resourceVersion":"nodes-v1","continue":`+strconvQuote(next), 1)
					testJSON(w, 200, body)
					return true
				})
				snap, err := CollectLive(context.Background(), api.opts)
				code, coverage, count := e.Code(""), CoverageComplete, 2
				wantNode := Node{Name: "node-1", UID: "nuid-1", OS: "linux", Architecture: "arm64"}
				if field != "identical" {
					code, coverage, count = e.CodeFetchFailed, CoveragePartial, 1
					wantNode = Node{Name: "node-1"}
				}
				assertLiveCode(t, err, code)
				if snap == nil || snap.Coverage != coverage || len(snap.Live.Nodes) != count || len(snap.Containers) != 1 || snap.Containers[0].Node != wantNode {
					t.Fatalf("conflicting node attribution: %+v", snap)
				}
				if field != "identical" && (len(snap.Gaps) == 0 || snap.Live.Nodes[0].Name != "node-without-pods") {
					t.Fatal("gap or unrelated node lost")
				}
				for _, list := range snap.Live.Lists {
					if list.Resource == "nodes" && list.Complete != (field == "identical") {
						t.Fatal("conflicted node list marked complete")
					}
				}
				if reverse && !reflect.DeepEqual(retained, snap) {
					t.Fatalf("page order changed retained facts: %+v / %+v", retained, snap)
				}
				retained = snap
			})
		}
	}
}

func TestCollectLiveUntrustedCA(t *testing.T) {
	api := newTestLiveAPI(t, "token", nil)
	otherPublic, otherPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(3), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, otherPublic, otherPrivate)
	if err != nil {
		t.Fatal(err)
	}
	api.cluster()["certificate-authority-data"] = base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	api.writeConfig(t)
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, e.CodeFetchFailed)
	if snap == nil || snap.Coverage != CoverageUnavailable || api.hitCount() != 0 {
		t.Fatal("untrusted TLS target accepted")
	}
}

func TestCollectLiveBadOptions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*LiveOptions)
	}{
		{"path", func(o *LiveOptions) { o.KubeconfigPath = "" }},
		{"context", func(o *LiveOptions) { o.Context = "" }},
		{"namespaces", func(o *LiveOptions) { o.Scope.Namespaces = nil }},
		{"too-many-namespaces", func(o *LiveOptions) { o.Scope.Namespaces = slices.Repeat([]string{"ns-a"}, maxLiveNamespaces+1) }},
		{"namespace-format", func(o *LiveOptions) { o.Scope.Namespaces = []string{"Not/valid"} }},
		{"selector", func(o *LiveOptions) { o.Scope.PodLabelSelector = "app===" }},
		{"timeout", func(o *LiveOptions) { o.Budgets.Timeout = maxLiveTimeout + 1 }},
		{"requests", func(o *LiveOptions) { o.Budgets.MaxRequests = maxLiveRequests + 1 }},
		{"digest syntax", func(o *LiveOptions) { o.KubeconfigDigest = "not-a-digest" }},
		{"bytes", func(o *LiveOptions) { o.Budgets.MaxBytes = maxLiveBytes + 1 }},
		{"page-size", func(o *LiveOptions) { o.Budgets.PageSize = maxLivePageSize + 1 }},
		{"pages", func(o *LiveOptions) { o.Budgets.MaxPages = maxLivePages + 1 }},
		{"negative", func(o *LiveOptions) { o.Budgets.Timeout = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			tc.change(&api.opts)
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeUsage)
			if snap != nil || api.hitCount() != 0 {
				t.Fatal("work before option admission")
			}
		})
	}
	snap, err := CollectLive(testutil.NilContext(), LiveOptions{})
	assertLiveCode(t, err, e.CodeUsage)
	if snap != nil {
		t.Fatal("nil context accepted")
	}
}

func TestCollectLiveErrorPrecedence(t *testing.T) {
	for _, mode := range []string{"unavailable", "timeout", "denied-last"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/api/v1/namespaces/ns-a/pods" {
					status := 403
					if mode == "denied-last" {
						status = 503
					}
					testJSON(w, status, fmt.Sprintf(`{"kind":"Status","code":%d}`, status))
					return true
				}
				if r.URL.Path == "/api/v1/namespaces/ns-b/pods" {
					switch mode {
					case "timeout":
						cancel()
						<-r.Context().Done()
					case "denied-last":
						testJSON(w, 403, `{"kind":"Status","code":403}`)
					default:
						testJSON(w, 503, `{"kind":"Status","code":503}`)
					}
					return true
				}
				return false
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			snap, err := CollectLive(ctx, api.opts)
			assertLiveCode(t, err, e.CodeObservationDenied)
			if snap == nil || snap.Coverage != CoverageUnavailable || !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "namespace ns-a"}) || !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "namespace ns-b"}) {
				t.Fatal("multiple causes not retained")
			}
		})
	}
}

func TestLiveTransportConfiguration(t *testing.T) {
	api := newTestLiveAPI(t, "token", nil)
	o, err := admitLiveOptions(context.Background(), api.opts)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	tr := c.transport
	if tr.Proxy != nil || !tr.DisableKeepAlives || !tr.DisableCompression || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 || tr.TLSClientConfig.RootCAs == nil || tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout <= 0 || tr.MaxResponseHeaderBytes != 64<<10 {
		t.Fatal("unsafe transport configuration")
	}
	// A second request after the wire budget is spent cannot reach the transport.
	c.guard.budgets.MaxRequests = 1
	for i := range 2 {
		req, _ := http.NewRequestWithContext(context.Background(), "GET", api.server.URL+"/api/v1/namespaces/kube-system", nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.guard.RoundTrip(req)
		if i == 0 {
			assertLiveCode(t, err, "")
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		} else {
			assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
		}
	}
	if api.hitCount() != 1 {
		t.Fatal("request budget exceeded")
	}
}

func TestLiveScopeWithoutSelectorRefusesSelector(t *testing.T) {
	u, _ := url.Parse("https://example.invalid/api/v1/namespaces/ns-a/pods?limit=1&labelSelector=app%3Dtest")
	guard := &liveRoundTripper{host: "example.invalid", scope: LiveScope{Namespaces: []string{"ns-a"}}, budgets: LiveBudgets{PageSize: 1}}
	if guard.allowed(&http.Request{Method: "GET", URL: u}) {
		t.Fatal("unfrozen selector accepted")
	}
}

func TestCollectLiveUnavailable(t *testing.T) {
	for _, mode := range []string{"5xx", "5xx-after-page", "dial"} {
		t.Run(mode, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if mode != "dial" && r.URL.Path == "/api/v1/nodes" {
					if mode == "5xx-after-page" && r.URL.Query().Get("continue") == "" {
						testJSON(w, 200, `{"apiVersion":"v1","kind":"NodeList","metadata":{"resourceVersion":"nodes-v1","continue":"page2"},"items":[]}`)
						return true
					}
					testJSON(w, 503, `{"kind":"Status","code":503}`)
					return true
				}
				return false
			})
			if mode == "dial" {
				api.server.Close()
			}
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeUnavailable)
			if mode == "dial" {
				if snap == nil || snap.Coverage != CoverageUnavailable {
					t.Fatal("dial failure lost")
				}
			} else {
				if snap == nil || len(snap.Containers) != 1 || snap.Coverage != CoveragePartial || snap.Containers[0].Node != (Node{Name: "node-1"}) {
					t.Fatalf("scheduled node name or partial facts lost: %+v", snap)
				}
				if !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "nodes"}) || slices.ContainsFunc(snap.Gaps, func(g Gap) bool { return g.Code == gapNodeMissing }) {
					t.Fatal("failed node list must retain its read gap without claiming a missing node")
				}
			}
		})
	}
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v1/nodes" {
			testJSON(w, 503, `{"kind":"Status","code":503}`)
			return true
		}
		if strings.HasSuffix(r.URL.Path, "/pods") {
			testJSON(w, 200, livePodList("", ""))
			return true
		}
		return false
	})
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, e.CodeUnavailable)
	if snap == nil || snap.Coverage != CoveragePartial {
		t.Fatal("5xx failure lost")
	}
}

func TestCollectLiveContentType(t *testing.T) {
	for _, contentType := range []string{"", "text/plain", "application/yaml"} {
		t.Run(contentType, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				w.Header()["Content-Type"] = []string{contentType}
				w.WriteHeader(200)
				_, _ = io.WriteString(w, livePodList("", ""))
				return true
			})
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeFetchFailed)
			if snap == nil || len(snap.Live.Nodes) != 2 || snap.Coverage != CoverageUnavailable {
				t.Fatal("content type failure lost facts")
			}
		})
	}
}

func TestLiveRetryResponseBytesAndWarnings(t *testing.T) {
	var retries atomic.Int64
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/nodes" {
			return false
		}
		retries.Add(1)
		w.Header().Set("Retry-After", "0")
		w.Header().Set("Warning", `299 synthetic "private-retry-warning"`)
		testJSON(w, 503, `{"kind":"Status","code":503}`)
		return true
	})
	api.opts.Budgets.MaxBytes = int64(len(liveNamespace) + len(`{"kind":"Status","code":503}`) + 1)
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
	if snap == nil || snap.Coverage != CoverageUnavailable || snap.Live.DroppedWarnings != 2 || retries.Load() != 2 {
		t.Fatalf("retry bytes or warnings not counted: %+v", snap)
	}
}

func TestLiveJSONValidationOnRetry(t *testing.T) {
	var attempts atomic.Int64
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/namespaces/ns-a/pods" {
			return false
		}
		attempts.Add(1)
		w.Header().Set("Retry-After", "0")
		testJSON(w, 503, `{"code":503,"code":503}`)
		return true
	})
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, e.CodeFetchFailed)
	if snap == nil || snap.Coverage != CoverageUnavailable || attempts.Load() != 1 {
		t.Fatal("ambiguous retry response accepted")
	}
}

func TestLiveUnknownFieldsAllResources(t *testing.T) {
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		var body string
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			body = liveNamespace
		case "/api/v1/nodes":
			body = liveNodeList
		default:
			body = livePodList(livePod("ns-a", "pod", digestA), "")
		}
		body = strings.TrimSuffix(body, "}") + `,"unknown-secret-field":{"credentials":"synthetic-private-value"}}`
		testJSON(w, 200, body)
		return true
	})
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, "")
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "synthetic-private-value") || strings.Contains(string(raw), "unknown-secret-field") {
		t.Fatal("unknown fields retained")
	}
}

func TestCollectLiveDiscardsClientLogs(t *testing.T) {
	state := klog.CaptureState()
	defer state.Restore()
	flags := flag.NewFlagSet("live-logging", flag.ContinueOnError)
	klog.InitFlags(flags)
	if err := flags.Set("v", "10"); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := funcr.NewJSON(func(line string) { logs.WriteString(line) }, funcr.Options{Verbosity: 10})
	klog.SetLogger(logger)
	ctx := klog.NewContext(context.Background(), logger)
	klog.V(8).Info("global logger probe")
	klog.FromContext(ctx).V(10).Info("context logger probe")
	if logs.Len() == 0 {
		t.Fatal("log capture is not enabled")
	}
	logs.Reset()
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("contextual=%t", enabled), func(t *testing.T) {
			klog.EnableContextualLogging(enabled)
			defer klog.EnableContextualLogging(true)
			api := newTestLiveAPI(t, "token", nil)
			snap, err := CollectLive(ctx, api.opts)
			if enabled {
				assertLiveCode(t, err, "")
				if snap == nil || snap.Coverage != CoverageComplete {
					t.Fatal("safe logging configuration refused")
				}
			} else {
				assertLiveCode(t, err, e.CodeEngineCapability)
				if snap != nil || api.hitCount() != 0 {
					t.Fatal("unsafe global logging allowed collection")
				}
			}
			if logs.Len() != 0 {
				t.Fatal("client emitted private logs")
			}
		})
	}
	const secret = "synthetic-private-response-secret"
	const token = "synthetic-private-continue-token"
	for _, status := range []int{200, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var attempts atomic.Int64
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				body := livePodList(livePod("ns-a", "first", digestA), token)
				responseStatus := 200
				if r.URL.Query().Get("continue") != "" {
					if r.URL.Query().Get("continue") != token {
						t.Error("unexpected continue token")
					}
					if attempts.Add(1) == 1 {
						w.Header().Set("Retry-After", "0")
						responseStatus, body = 503, `{"kind":"Status","code":503}`
					} else {
						responseStatus, body = status, livePodList(livePod("ns-a", "second", digestA), "")
					}
				}
				body = strings.TrimSuffix(body, "}") + `,"private":"` + secret + `"}`
				testJSON(w, responseStatus, body)
				return true
			})
			snap, err := CollectLive(ctx, api.opts)
			code, coverage := e.Code(""), CoverageComplete
			if status != 200 {
				code, coverage = e.CodeObservationDenied, CoveragePartial
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != coverage || attempts.Load() != 2 {
				t.Fatalf("unexpected retry capture: %+v", snap)
			}
			raw, marshalErr := json.Marshal(snap)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			for _, value := range []string{secret, token, liveToken, api.server.URL} {
				if strings.Contains(logs.String()+fmt.Sprint(err)+string(raw), value) {
					t.Fatal("private response or URL retained")
				}
			}
			if logs.Len() != 0 {
				t.Fatal("client emitted logs")
			}
		})
	}
}

func TestCollectLiveDuplicateNamesRespectRowBudget(t *testing.T) {
	for _, names := range []int{MaxContainers / 3, MaxContainers/3 + 1, MaxContainers} {
		t.Run(fmt.Sprint(names), func(t *testing.T) {
			var specs []string
			for i := 0; i < names; i++ {
				spec := fmt.Sprintf(`{"name":"duplicate-%d","image":"app:v1"}`, i)
				specs = append(specs, spec, spec)
			}
			var pods []string
			for i := 0; i < MaxContainers+1; i++ {
				pods = append(pods, livePod("ns-b", fmt.Sprintf("pod-%d", i), digestA))
			}
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/api/v1/namespaces/ns-a/pods":
					pod := `{"metadata":{"name":"bad","namespace":"ns-a","uid":"bad-uid"},"spec":{"containers":[` + strings.Join(specs, ",") + `]}}`
					testJSON(w, 200, livePodList(pod, ""))
				case "/api/v1/namespaces/ns-b/pods":
					start, end, next := 0, 500, "second"
					switch r.URL.Query().Get("continue") {
					case "second":
						start, end, next = 500, 1000, "last"
					case "last":
						start, end, next = 1000, len(pods), ""
					}
					testJSON(w, 200, livePodList(strings.Join(pods[start:end], ","), next))
				default:
					return false
				}
				return true
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			snap, err := CollectLive(context.Background(), api.opts)
			code := e.CodeFetchFailed
			if names > MaxContainers/3 {
				code = e.CodeObservationBudgetExceeded
			}
			assertLiveCode(t, err, code)
			if snap == nil || len(snap.Containers) > MaxContainers {
				t.Fatalf("duplicate tombstones bypassed the row limit: rows=%d", len(snap.Containers))
			}
		})
	}
}

func TestCollectLiveRequiredContainerFields(t *testing.T) {
	for _, group := range []string{"containers", "initContainers", "ephemeralContainers"} {
		for _, field := range []string{"name", "image"} {
			t.Run(group+"/"+field, func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, "/pods") {
						return false
					}
					name, image := "bad", "app:v1"
					if field == "name" {
						name = ""
					} else {
						image = ""
					}
					bad := fmt.Sprintf(`{"name":%q,"image":%q}`, name, image)
					spec := `"containers":[{"name":"before","image":"app:v1"}]`
					if group == "containers" {
						spec = strings.TrimSuffix(spec, "]") + "," + bad + "]"
					} else {
						spec += `,"` + group + `":[` + bad + `]`
					}
					pod := `{"metadata":{"name":"bad","namespace":"ns-a","uid":"uid-bad"},"spec":{` + spec + `},"status":{"containerStatuses":[{"name":"before","imageID":"` + digestA + `"}]}}`
					testJSON(w, 200, livePodList(livePod("ns-a", "first", digestA)+","+pod, ""))
					return true
				})
				snap, err := CollectLive(context.Background(), api.opts)
				assertLiveCode(t, err, e.CodeFetchFailed)
				if snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) != 2 || !slices.ContainsFunc(snap.Containers, func(row ContainerImage) bool { return row.Pod == "first" }) || !slices.ContainsFunc(snap.Containers, func(row ContainerImage) bool { return row.Container == "before" }) {
					t.Fatalf("malformed container accepted or earlier facts lost: %+v", snap)
				}
				for _, row := range snap.Containers {
					if row.Container == "" || row.RequestedImage == "" || row.Container == "bad" {
						t.Fatal("malformed container retained")
					}
				}
			})
		}
	}
}

func TestCollectLiveSelectorMismatch(t *testing.T) {
	api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/pods") {
			return false
		}
		bad := strings.Replace(livePod("ns-a", "mismatch", digestA), `"app":"test"`, `"app":"other"`, 1)
		testJSON(w, 200, livePodList(livePod("ns-a", "first", digestA)+","+bad, ""))
		return true
	})
	api.opts.Scope.PodLabelSelector = "app=test"
	snap, err := CollectLive(context.Background(), api.opts)
	assertLiveCode(t, err, e.CodeFetchFailed)
	if snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) != 1 || snap.Containers[0].Pod != "first" || len(snap.Live.Nodes) != 2 {
		t.Fatalf("selector mismatch accepted or earlier facts lost: %+v", snap)
	}
	raw, marshalErr := json.Marshal(snap)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if strings.Contains(string(raw), "label-secret") || strings.Contains(string(raw), `"labels"`) {
		t.Fatal("Pod labels retained")
	}
}

func TestCollectLivePodPageCoverage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		items      string
		code       e.Code
		coverage   Coverage
		containers int
	}{
		{"empty", "", "", CoverageComplete, 0},
		{"selector-first", strings.Replace(livePod("ns-a", "bad", digestA), `"app":"test"`, `"app":"other"`, 1), e.CodeFetchFailed, CoverageUnavailable, 0},
		{"selector-after-good", livePod("ns-a", "first", digestA) + "," + strings.Replace(livePod("ns-a", "bad", digestA), `"app":"test"`, `"app":"other"`, 1), e.CodeFetchFailed, CoveragePartial, 1},
		{"projection-first", strings.Replace(livePod("ns-a", "bad", digestA), `"uid":"uid-bad"`, `"uid":""`, 1), e.CodeFetchFailed, CoverageUnavailable, 0},
		{"projection-after-good", livePod("ns-a", "first", digestA) + "," + strings.Replace(livePod("ns-a", "bad", digestA), `"uid":"uid-bad"`, `"uid":""`, 1), e.CodeFetchFailed, CoveragePartial, 1},
		{"foreign", livePod("foreign", "bad", digestA), e.CodeFetchFailed, CoverageUnavailable, 0},
		{"container-after-good", `{"metadata":{"namespace":"ns-a","name":"first","uid":"uid-first","labels":{"app":"test"}},"spec":{"containers":[{"name":"valid","image":"app:v1"},{"name":"bad","image":""}]}}`, e.CodeFetchFailed, CoveragePartial, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				testJSON(w, 200, livePodList(tc.items, ""))
				return true
			})
			api.opts.Scope.PodLabelSelector = "app=test"
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, tc.code)
			if snap == nil || snap.Coverage != tc.coverage || len(snap.Containers) != tc.containers {
				t.Fatalf("invalid Pod page coverage or retained facts: %+v", snap)
			}
			if tc.containers > 0 && snap.Containers[0].Pod != "first" {
				t.Fatal("earlier Pod was not retained")
			}
			var podLists []LiveList
			for _, list := range snap.Live.Lists {
				if list.Resource == "pods" {
					podLists = append(podLists, list)
				}
			}
			wantLists := []LiveList{{Resource: "pods", Namespace: "ns-a", Pages: 1, Complete: tc.name == "empty", ResourceVersions: []string{"pods-v1"}}}
			if !reflect.DeepEqual(podLists, wantLists) {
				t.Fatalf("decoded page metadata changed: %+v", podLists)
			}
		})
	}
}

func TestCollectLiveEmptyPodPageBudgetCoverage(t *testing.T) {
	for _, budget := range []string{"requests", "bytes"} {
		t.Run(budget, func(t *testing.T) {
			emptyPage := livePodList("", "")
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				testJSON(w, http.StatusOK, emptyPage)
				return true
			})
			// Allow the Namespace, initial Nodes and empty Pods, but not the Node recheck.
			if budget == "requests" {
				api.opts.Budgets.MaxRequests = 3
			} else {
				api.opts.Budgets.MaxBytes = int64(len(liveNamespace) + len(liveNodeList) + len(emptyPage))
			}
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
			var exhausted *liveBudgetError
			if !errors.As(err, &exhausted) || !strings.Contains(err.Error(), budget+" budget exhausted") {
				t.Fatalf("unexpected budget failure: %v", err)
			}
			if snap == nil || snap.Coverage != CoverageLimited || len(snap.Containers) != 0 || api.hitCount() != 3 {
				t.Fatalf("empty Pod page did not retain coverage after budget exhaustion: %+v", snap)
			}
			wantLists := []LiveList{
				{Resource: "nodes", Pages: 1, Complete: true, ResourceVersions: []string{"nodes-v1"}},
				{Resource: "pods", Namespace: "ns-a", Pages: 1, Complete: true, ResourceVersions: []string{"pods-v1"}},
			}
			if !reflect.DeepEqual(snap.Live.Lists, wantLists) || !slices.Contains(snap.Gaps, Gap{Code: gapLiveRead, Detail: "node identity recheck"}) {
				t.Fatalf("budget was not exhausted at the Node recheck: %+v", snap)
			}
		})
	}
}

func TestCollectLiveAPIVersion(t *testing.T) {
	for _, resource := range []string{"namespace", "nodes", "pods"} {
		for _, version := range []string{"wrong", "missing"} {
			t.Run(resource+"/"+version, func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					var body string
					switch {
					case resource == "namespace" && r.URL.Path == "/api/v1/namespaces/kube-system":
						body = liveNamespace
					case resource == "nodes" && r.URL.Path == "/api/v1/nodes":
						body = liveNodeList
					case resource == "pods" && strings.HasSuffix(r.URL.Path, "/pods"):
						body = livePodList(livePod("ns-a", "bad-version", digestA), "")
					default:
						return false
					}
					replacement := `"apiVersion":"v2",`
					if version == "missing" {
						replacement = ""
					}
					testJSON(w, 200, strings.Replace(body, `"apiVersion":"v1",`, replacement, 1))
					return true
				})
				snap, err := CollectLive(context.Background(), api.opts)
				assertLiveCode(t, err, e.CodeFetchFailed)
				coverage := CoveragePartial
				if resource == "pods" {
					coverage = CoverageUnavailable
				}
				if snap == nil || snap.Coverage != coverage {
					t.Fatalf("version failure lost: %+v", snap)
				}
				switch resource {
				case "namespace":
					if snap.Live.ClusterUID != "" || len(snap.Live.Nodes) != 2 || len(snap.Containers) != 1 {
						t.Fatal("namespace version accepted or independent facts lost")
					}
				case "nodes":
					if len(snap.Live.Nodes) != 0 || len(snap.Containers) != 1 || snap.Containers[0].Node != (Node{Name: "node-1"}) {
						t.Fatal("node list version accepted or independent facts lost")
					}
				case "pods":
					if len(snap.Containers) != 0 || len(snap.Live.Nodes) != 2 {
						t.Fatal("Pod list version accepted or earlier facts lost")
					}
				}
			})
		}
	}
}

func TestCollectLiveListResourceVersion(t *testing.T) {
	for _, resource := range []string{"nodes", "pods"} {
		for _, failure := range []string{"missing-first", "missing-second", "changed"} {
			t.Run(resource+"/"+failure, func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if (resource == "nodes" && r.URL.Path != "/api/v1/nodes") || (resource == "pods" && !strings.HasSuffix(r.URL.Path, "/pods")) {
						return false
					}
					next, name := "page2", "first"
					second := r.URL.Query().Get("continue") != ""
					if second {
						next, name = "", "second"
					}
					body := livePodList(livePod("ns-a", name, digestA), next)
					if resource == "nodes" {
						body = strings.Replace(liveNodeList, `"resourceVersion":"nodes-v1"`, `"resourceVersion":"nodes-v1","continue":`+strconvQuote(next), 1)
						if second {
							body = strings.ReplaceAll(body, "node-1", "node-second")
						}
					}
					version := resource + "-v1"
					if failure == "missing-first" || (failure == "missing-second" && second) {
						body = strings.Replace(body, `"resourceVersion":"`+version+`",`, "", 1)
					} else if failure == "changed" && second {
						body = strings.Replace(body, version, "changed-version", 1)
					}
					testJSON(w, 200, body)
					return true
				})
				snap, err := CollectLive(context.Background(), api.opts)
				assertLiveCode(t, err, e.CodeFetchFailed)
				coverage := CoveragePartial
				if resource == "pods" && failure == "missing-first" {
					coverage = CoverageUnavailable
				}
				if snap == nil || snap.Coverage != coverage || snap.Live.ClusterUID != "cluster-uid" {
					t.Fatalf("list version failure lost: %+v", snap)
				}
				if resource == "nodes" {
					count := 2
					if failure == "missing-first" {
						count = 0
					}
					if len(snap.Live.Nodes) != count || len(snap.Containers) != 1 || slices.ContainsFunc(snap.Live.Nodes, func(n Node) bool { return n.Name == "node-second" }) {
						t.Fatal("invalid page projected or earlier facts lost")
					}
				} else {
					count := 1
					if failure == "missing-first" {
						count = 0
					}
					if len(snap.Containers) != count || len(snap.Live.Nodes) != 2 || (count == 1 && snap.Containers[0].Pod != "first") {
						t.Fatal("invalid page projected or earlier facts lost")
					}
				}
			})
		}
	}
}

func TestCollectLiveExactByteBudget(t *testing.T) {
	first := livePodList(livePod("ns-a", "first", digestA), "page2")
	second := livePodList(livePod("ns-a", "second", digestA), "")
	total := int64(len(liveNamespace) + 2*len(liveNodeList) + len(first) + len(second))
	for _, delta := range []int64{0, -1} {
		t.Run(fmt.Sprint(delta), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				body := first
				if r.URL.Query().Get("continue") != "" {
					body = second
				}
				testJSON(w, 200, body)
				return true
			})
			api.opts.Budgets.MaxBytes = total + delta
			snap, err := CollectLive(context.Background(), api.opts)
			code, coverage, count := e.Code(""), CoverageComplete, 2
			if delta < 0 {
				code, coverage, count = e.CodeObservationBudgetExceeded, CoverageLimited, 2
				var budget *liveBudgetError
				if !errors.As(err, &budget) || !strings.Contains(err.Error(), "bytes budget exhausted") {
					t.Fatalf("expected byte-budget error, got %v", err)
				}
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != coverage || len(snap.Containers) != count || len(snap.Live.Nodes) != 2 || snap.Containers[0].Pod != "first" || api.hitCount() != 5 {
				t.Fatalf("incorrect boundary or earlier facts lost: %+v", snap)
			}
		})
	}
}

func TestCollectLiveServerPathPrefix(t *testing.T) {
	for _, prefix := range []string{"/cluster", "/nested/cluster/"} {
		t.Run(prefix, func(t *testing.T) {
			base := strings.TrimSuffix(prefix, "/")
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				path, ok := strings.CutPrefix(r.URL.Path, base)
				if !ok {
					t.Error("request escaped server prefix")
					return false
				}
				switch path {
				case "/api/v1/namespaces/kube-system":
					testJSON(w, 200, liveNamespace)
				case "/api/v1/nodes":
					testJSON(w, 200, liveNodeList)
				case "/api/v1/namespaces/ns-a/pods":
					testJSON(w, 200, livePodList(livePod("ns-a", "pod", digestA), ""))
				default:
					t.Error("unexpected prefixed path")
				}
				return true
			})
			api.cluster()["server"] = api.server.URL + prefix
			api.writeConfig(t)
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, "")
			if snap == nil || snap.Coverage != CoverageComplete || len(snap.Containers) != 1 || api.hitCount() != 4 {
				t.Fatalf("prefixed server failed: %+v", snap)
			}
		})
	}
}

func TestCollectLiveUnsafeServerPath(t *testing.T) {
	for _, path := range []string{"/a%2fb", "/a%2Fb", "/a%5cb", "/a%5Cb", "/a/./b", "/a/../b", "/a/%2e/b", "/a/%2E%2e/b", "/tenant//cluster"} {
		t.Run(path, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			api.cluster()["server"] = api.server.URL + path
			api.writeConfig(t)
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeVerifyFailed)
			if snap != nil || api.hitCount() != 0 {
				t.Fatal("unsafe server path admitted or requested")
			}
		})
	}
}

func TestLiveServerPrefixGuard(t *testing.T) {
	for _, path := range []string{
		"/api/v1/nodes?limit=1",
		"/cluster-other/api/v1/nodes?limit=1",
		"/cluster/../api/v1/nodes?limit=1",
		"/cluster/%2e%2e/api/v1/nodes?limit=1",
		"/cluster%2fapi/v1/nodes?limit=1",
		"/cluster%2Fapi/v1/nodes?limit=1",
		"/cluster%5capi/v1/nodes?limit=1",
		"/cluster/api/v1/nodes?limit=1",
	} {
		t.Run(path, func(t *testing.T) {
			var hits int
			g := &liveRoundTripper{host: "example.invalid", prefix: "/cluster", budgets: LiveBudgets{PageSize: 1, MaxRequests: 2, MaxBytes: 1024}, warnings: &warningCount{}, base: liveTestRT(func(*http.Request) (*http.Response, error) {
				hits++
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}
			req, err := http.NewRequestWithContext(context.Background(), "GET", "https://example.invalid"+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := g.RoundTrip(req)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			if path == "/cluster/api/v1/nodes?limit=1" {
				assertLiveCode(t, err, "")
				if hits != 1 || g.requests != 1 {
					t.Fatal("valid prefixed request did not reach transport")
				}
				return
			}
			assertLiveCode(t, err, e.CodeFetchFailed)
			var budget *liveBudgetError
			if errors.As(err, &budget) || !strings.Contains(err.Error(), "outside the frozen allowlist") || hits != 0 || g.requests != 0 {
				t.Fatal("outside or unsafe prefix reached transport")
			}
		})
	}
}

func TestCollectLiveLastRequestRetry(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		retryAfter bool
		code       e.Code
		coverage   Coverage
	}{
		{"429-retry", http.StatusTooManyRequests, true, e.CodeObservationBudgetExceeded, CoverageLimited},
		{"503-retry", http.StatusServiceUnavailable, true, e.CodeObservationBudgetExceeded, CoverageLimited},
		{"503-no-retry", http.StatusServiceUnavailable, false, e.CodeUnavailable, CoveragePartial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lists atomic.Int64
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/nodes" || lists.Add(1) == 1 {
					return false
				}
				if tc.retryAfter {
					w.Header().Set("Retry-After", "0")
				}
				testJSON(w, tc.status, fmt.Sprintf(`{"kind":"Status","code":%d}`, tc.status))
				return true
			})
			// Namespace, initial Nodes, Pods, then the final Node recheck.
			api.opts.Budgets.MaxRequests = 4
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, tc.code)
			var budget *liveBudgetError
			if errors.As(err, &budget) != tc.retryAfter {
				t.Fatalf("unexpected budget classification: %v", err)
			}
			if snap == nil || snap.Coverage != tc.coverage || len(snap.Containers) != 1 || lists.Load() != 2 || api.hitCount() != api.opts.Budgets.MaxRequests {
				t.Fatalf("last request retry changed coverage or retained facts: %+v", snap)
			}
		})
	}
}

func TestCollectLiveNonOKSuccessStatus(t *testing.T) {
	for _, status := range []int{http.StatusCreated, http.StatusAccepted, http.StatusPartialContent} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				testJSON(w, status, livePodList(livePod("ns-a", "pod-1", digestA), ""))
				return true
			})
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeFetchFailed)
			if !strings.Contains(err.Error(), "API read did not return 200") {
				t.Fatalf("unexpected terminal status failure: %v", err)
			}
			if snap == nil || snap.Coverage != CoverageUnavailable || len(snap.Containers) != 0 || api.hitCount() != 4 {
				t.Fatalf("non-200 Pod list accepted: %+v", snap)
			}
		})
	}
}

func TestLiveClientLastRequestFailure(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/plain"} {
		t.Run(contentType, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, _ *http.Request) bool {
				w.Header().Set("Content-Type", contentType)
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"kind":"Status","code":503}`)
				return true
			})
			api.opts.Budgets.MaxRequests = 1
			o, err := admitLiveOptions(context.Background(), api.opts)
			assertLiveCode(t, err, "")
			client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
			assertLiveCode(t, err, "")
			defer client.close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err = client.get(ctx, "/api/v1/namespaces/kube-system", nil, "Namespace", &struct{}{})
			assertLiveCode(t, err, e.CodeUnavailable)
			var budget *liveBudgetError
			if errors.As(err, &budget) || ctx.Err() != nil || api.hitCount() != 1 || client.guard.requests != 1 {
				t.Fatalf("last permitted failure lost: %v", err)
			}
		})
	}
}

type liveRetryBackoff struct {
	rest.NoBackoff
	wait func()
}

func (b *liveRetryBackoff) SleepWithContext(ctx context.Context, delay time.Duration) {
	if delay > 0 {
		b.wait()
	}
	b.NoBackoff.SleepWithContext(ctx, delay)
}

func TestLiveRetryBudgetInterruption(t *testing.T) {
	for _, tc := range []struct {
		name           string
		maxRequests    int
		beforeResponse bool
		code           e.Code
	}{
		{"refused retry after wait", 1, false, e.CodeObservationBudgetExceeded},
		{"remaining budget during retry wait", 2, false, e.CodeTimeout},
		{"final request before response", 1, true, e.CodeTimeout},
		{"remaining budget before response", 2, true, e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if tc.beforeResponse {
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(5 * time.Second):
						t.Error("request context did not cancel")
					}
					return true
				}
				w.Header().Set("Retry-After", "60")
				testJSON(w, 429, `{"kind":"Status","code":429}`)
				return true
			})
			api.opts.Budgets.MaxRequests = tc.maxRequests
			o, err := admitLiveOptions(context.Background(), api.opts)
			assertLiveCode(t, err, "")
			client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
			assertLiveCode(t, err, "")
			defer client.close()
			var waited bool
			client.backoff = &liveRetryBackoff{wait: func() {
				waited = true
				cancel()
			}}
			err = client.get(ctx, "/api/v1/namespaces/kube-system", nil, "Namespace", &struct{}{})
			assertLiveCode(t, err, tc.code)
			var budget *liveBudgetError
			if tc.code == e.CodeObservationBudgetExceeded {
				if !errors.As(err, &budget) || e.Retryable(err) || client.guard.failed() == nil {
					t.Fatalf("actual retry refusal lost: %v", err)
				}
			} else if errors.As(err, &budget) || !e.Retryable(err) || client.guard.failed() != nil {
				t.Fatalf("unrefused request reported budget exhaustion: %v", err)
			}
			if !errors.Is(ctx.Err(), context.Canceled) || api.hitCount() != 1 || client.guard.requests != 1 || waited == tc.beforeResponse {
				t.Fatalf("expected one attempt and cancellation at the selected boundary; retry wait = %t", waited)
			}
		})
	}
}

func TestCollectLiveNonJSONStatus(t *testing.T) {
	for _, status := range []int{503, 200, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var later atomic.Int64
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/api/v1/namespaces/ns-b/pods" {
					later.Add(1)
				}
				if r.URL.Path != "/api/v1/namespaces/ns-a/pods" {
					return false
				}
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, "synthetic non-JSON response")
				return true
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			snap, err := CollectLive(context.Background(), api.opts)
			code := e.CodeFetchFailed
			if status == 401 || status == 403 {
				code = e.CodeObservationDenied
			}
			if status == 404 {
				code = e.CodeObservationNotFound
			}
			if status >= 500 {
				code = e.CodeUnavailable
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != CoveragePartial || len(snap.Containers) != 1 || later.Load() != 1 {
				t.Fatalf("wrong failure or lost later namespace: %+v", snap)
			}
		})
	}
}

type liveFinalizationContext struct {
	context.Context
	err func() error
}

func (c liveFinalizationContext) Err() error { return c.err() }

func TestLiveFinishContextAfterSort(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		code      e.Code
		duplicate bool
	}{
		{"active", nil, "", false},
		{"deadline", context.DeadlineExceeded, e.CodeTimeout, false},
		{"canceled", context.Canceled, e.CodeTimeout, false},
		{"duplicate", context.DeadlineExceeded, e.CodeTimeout, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			interrupted := Gap{Code: gapLiveRead, Detail: "collection interrupted"}
			sorted := []Gap{{Code: "aaa"}, {Code: "zzz"}}
			gaps := []Gap{sorted[1], sorted[0], sorted[1]}
			if tc.duplicate {
				sorted = slices.Insert(sorted, 1, interrupted)
				gaps = append(gaps, interrupted, interrupted)
			}
			s := &Snapshot{Live: &LiveMetadata{}, Gaps: gaps}
			c := &liveCapture{s: s, client: &liveClient{warnings: &warningCount{}}, podPages: 1}
			ctx := liveFinalizationContext{Context: context.Background(), err: func() error {
				// Expire only once the final gap sort and compaction have completed.
				if reflect.DeepEqual(s.Gaps, sorted) {
					return tc.err
				}
				return nil
			}}
			snap, err := c.finish(ctx, time.Now)
			assertLiveCode(t, err, tc.code)
			coverage := CoverageComplete
			wantGaps := sorted
			if tc.err != nil {
				coverage = CoveragePartial
				if !tc.duplicate {
					wantGaps = slices.Insert(slices.Clone(sorted), 1, interrupted)
				}
			}
			if snap.Coverage != coverage || !reflect.DeepEqual(snap.Gaps, wantGaps) {
				t.Fatalf("finalization missed interruption or changed gap ordering: %+v", snap)
			}
		})
	}
}

func TestCollectLiveIntervalAndFinalCancellation(t *testing.T) {
	for _, mode := range []string{"complete", "cancel", "denied-and-cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if mode == "denied-and-cancel" && r.URL.Path == "/api/v1/namespaces/ns-b/pods" {
					testJSON(w, 403, `{"kind":"Status","code":403}`)
					return true
				}
				return false
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			start := time.Date(2026, 12, 7, 12, 0, 0, 0, time.FixedZone("test", -3600))
			end := start.Add(time.Minute)
			calls := 0
			api.opts.Now = func() time.Time {
				calls++
				if calls == 1 {
					if api.hitCount() != 0 {
						t.Error("start recorded after first API read")
					}
					return start
				}
				if mode != "complete" {
					cancel()
				}
				return end
			}
			snap, err := CollectLive(ctx, api.opts)
			code, coverage, count := e.Code(""), CoverageComplete, 2
			switch mode {
			case "cancel":
				code, coverage = e.CodeTimeout, CoveragePartial
			case "denied-and-cancel":
				code, coverage, count = e.CodeObservationDenied, CoveragePartial, 1
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != coverage || len(snap.Containers) != count || calls != 2 || !snap.Live.StartedAt.Equal(start) || snap.CapturedAt == nil || !snap.CapturedAt.Equal(end) || !snap.Live.StartedAt.Before(*snap.CapturedAt) || snap.Live.StartedAt.Location() != time.UTC || snap.CapturedAt.Location() != time.UTC {
				t.Fatalf("interval, final cancellation or facts lost: %+v", snap)
			}
		})
	}
}

func TestCollectLiveNodeIdentityRecheck(t *testing.T) {
	for _, field := range []string{"unchanged", "uid", "os", "arch", "idle-uid", "missing", "unavailable", "request-budget"} {
		t.Run(field, func(t *testing.T) {
			var lists atomic.Int64
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/nodes" {
					return false
				}
				body := liveNodeList
				if lists.Add(1) > 1 {
					switch field {
					case "uid":
						body = strings.Replace(body, "nuid-1", "replacement-uid", 1)
					case "os":
						body = strings.Replace(body, "linux", "replacement-os", 1)
					case "arch":
						body = strings.Replace(body, "arm64", "amd64", 1)
					case "idle-uid":
						body = strings.Replace(body, "nuid-2", "replacement-uid", 1)
					case "missing":
						body = `{"apiVersion":"v1","kind":"NodeList","metadata":{"resourceVersion":"nodes-v2"},"items":[]}`
					case "unavailable":
						testJSON(w, 503, `{"kind":"Status","code":503}`)
						return true
					}
				}
				testJSON(w, 200, body)
				return true
			})
			if field == "request-budget" {
				api.opts.Budgets.MaxRequests = 3
			}
			snap, err := CollectLive(context.Background(), api.opts)
			wantLists, wantHits := int64(2), 4
			code, coverage := e.Code(""), CoverageComplete
			want := Node{Name: "node-1", UID: "nuid-1", OS: "linux", Architecture: "arm64"}
			if field != "unchanged" {
				code, coverage, want = e.CodeFetchFailed, CoveragePartial, Node{Name: "node-1"}
				if field == "idle-uid" {
					want = Node{Name: "node-1", UID: "nuid-1", OS: "linux", Architecture: "arm64"}
				}
				if field == "unavailable" {
					code = e.CodeUnavailable
				}
				if field == "request-budget" {
					code = e.CodeObservationBudgetExceeded
					coverage, wantLists, wantHits = CoverageLimited, 1, 3
				}
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != coverage || len(snap.Containers) != 1 || snap.Containers[0].Node != want || lists.Load() != wantLists || api.hitCount() != wantHits {
				t.Fatalf("node identity recheck failed: %+v", snap)
			}
			if field != "unchanged" && !slices.ContainsFunc(snap.Gaps, func(g Gap) bool { return g.Code == gapNodeIdentityChanged }) {
				t.Fatal("node identity gap missing")
			}
		})
	}
}

func TestCollectLiveRuntimeGapAndReadFailure(t *testing.T) {
	for _, tc := range []struct {
		name        string
		unavailable bool
		code        e.Code
		coverage    Coverage
	}{
		{"runtime-gap", false, "", CoverageComplete},
		{"runtime-gap-and-503", true, e.CodeUnavailable, CoveragePartial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/api/v1/namespaces/ns-a/pods":
					running := strings.Replace(livePod("ns-a", "running", digestA), `"status":{`, `"status":{"phase":"Running",`, 1)
					creating := strings.Replace(livePod("ns-a", "creating", ""), `"imageID":""`, `"imageID":"","state":{"waiting":{"reason":"ContainerCreating"}}`, 1)
					testJSON(w, 200, livePodList(running+","+creating, ""))
					return true
				case "/api/v1/namespaces/ns-b/pods":
					if tc.unavailable {
						testJSON(w, 503, `{"kind":"Status","code":503}`)
						return true
					}
				}
				return false
			})
			if tc.unavailable {
				api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			}
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, tc.code)
			if snap == nil || snap.Coverage != tc.coverage || len(snap.Containers) != 2 || !slices.ContainsFunc(snap.Gaps, func(g Gap) bool { return g.Code == GapRuntimeIdentityAbsent }) {
				t.Fatalf("runtime gap changed capture failure or coverage: %+v", snap)
			}
		})
	}
}

func TestCollectLiveNoPodPages(t *testing.T) {
	for _, status := range []int{403, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				testJSON(w, status, fmt.Sprintf(`{"kind":"Status","code":%d}`, status))
				return true
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			snap, err := CollectLive(context.Background(), api.opts)
			code := e.CodeObservationDenied
			if status == 503 {
				code = e.CodeUnavailable
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != CoverageUnavailable || len(snap.Live.Nodes) != 2 || len(snap.Containers) != 0 || api.hitCount() != 5 {
				t.Fatalf("Node pages inflated workload coverage: %+v", snap)
			}
		})
	}
}

func TestCollectLiveResponseHeaders(t *testing.T) {
	for _, size := range []int{8 << 10, (64 << 10) + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, _ *http.Request) bool {
				w.Header().Set("X-Synthetic-Padding", strings.Repeat("x", size))
				return false
			})
			api.opts.Budgets.MaxBytes = int64(len(liveNamespace) + 2*len(liveNodeList) + len(livePodList(livePod("ns-a", "pod-1", "containerd://registry.example/app@"+digestA), "")))
			snap, err := CollectLive(context.Background(), api.opts)
			code, coverage := e.Code(""), CoverageComplete
			if size > 64<<10 {
				code, coverage = e.CodeUnavailable, CoverageUnavailable
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != coverage {
				t.Fatalf("header bound or body-only accounting failed: %+v", snap)
			}
		})
	}
}

type liveEndlessReader struct{ bytes int }

func (r *liveEndlessReader) Read(p []byte) (int, error) {
	clear(p)
	r.bytes += len(p)
	return len(p), nil
}

func TestLiveBodyEndlessReader(t *testing.T) {
	for _, limit := range []int64{1, 512, 4096} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			source := &liveEndlessReader{}
			guard := &liveRoundTripper{budgets: LiveBudgets{MaxBytes: limit}}
			body := &liveBody{ReadCloser: io.NopCloser(source), guard: guard}
			_, err := io.ReadAll(body)
			assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
			if int64(source.bytes) != limit+1 || guard.bytes != limit+1 {
				t.Fatalf("read %d bytes beyond budget %d", source.bytes, limit)
			}
			_, err = body.Read(make([]byte, 1024))
			assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
			if int64(source.bytes) != limit+1 {
				t.Fatal("read continued after byte budget failure")
			}
		})
	}
}

func TestCollectLiveExactListBudgetStopsRequests(t *testing.T) {
	for _, resource := range []string{"nodes", "pods"} {
		t.Run(resource, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			limit, hits, containers := len(liveNamespace)+len(liveNodeList), 2, 0
			coverage := CoverageUnavailable
			if resource == "pods" {
				limit += len(livePodList(livePod("ns-a", "pod-1", "containerd://registry.example/app@"+digestA), ""))
				hits, containers = 3, 1
				coverage = CoverageLimited
			}
			api.opts.Budgets.MaxBytes = int64(limit)
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeObservationBudgetExceeded)
			var budget *liveBudgetError
			if !errors.As(err, &budget) {
				t.Fatal("byte budget cause lost")
			}
			if snap == nil || snap.Coverage != coverage || api.hitCount() != hits || len(snap.Containers) != containers {
				t.Fatalf("request sent after exact list byte limit: hits=%d snapshot=%+v", api.hitCount(), snap)
			}
		})
	}
}

func TestCollectLiveTLSServerName(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(fmt.Sprint(valid), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			name := "wrong.example.invalid"
			if valid {
				if len(api.server.Certificate().DNSNames) == 0 {
					t.Fatal("test certificate has no DNS SAN")
				}
				name = api.server.Certificate().DNSNames[0]
			}
			api.cluster()["tls-server-name"] = name
			api.writeConfig(t)
			snap, err := CollectLive(context.Background(), api.opts)
			code, coverage, hits := e.Code(""), CoverageComplete, 4
			if !valid {
				code, coverage, hits = e.CodeFetchFailed, CoverageUnavailable, 0
			}
			assertLiveCode(t, err, code)
			if snap == nil || snap.Coverage != coverage || api.hitCount() != hits {
				t.Fatalf("TLS server name verification failed: %+v", snap)
			}
		})
	}
}

func TestCollectLiveDuplicateContainerKey(t *testing.T) {
	t.Run("two-names", func(t *testing.T) {
		api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasSuffix(r.URL.Path, "/pods") {
				return false
			}
			pod := `{"metadata":{"name":"duplicate","namespace":"ns-a","uid":"duplicate-uid"},"spec":{"containers":[{"name":"a","image":"app:v1"},{"name":"b","image":"app:v1"}],"initContainers":[{"name":"a","image":"app:v1"},{"name":"b","image":"app:v1"}]}}`
			testJSON(w, http.StatusOK, livePodList(livePod("ns-a", "first", digestA)+","+pod, ""))
			return true
		})
		snap, err := CollectLive(context.Background(), api.opts)
		assertLiveCode(t, err, e.CodeFetchFailed)
		if strings.Count(err.Error(), "duplicate container key within Pod") != 1 {
			t.Fatalf("unexpected duplicate failure: %v", err)
		}
		if snap == nil || snap.Coverage != CoveragePartial || !slices.ContainsFunc(snap.Containers, func(row ContainerImage) bool { return row.Pod == "first" }) {
			t.Fatalf("earlier Pod facts lost: %+v", snap)
		}
		for _, name := range []string{"a", "b"} {
			if slices.ContainsFunc(snap.Containers, func(row ContainerImage) bool { return row.Container == name }) {
				t.Errorf("duplicated name %q retained a row: %+v", name, snap.Containers)
			}
		}
	})
	for _, tc := range []struct {
		first, second string
	}{
		{"containers", "containers"},
		{"initContainers", "initContainers"},
		{"ephemeralContainers", "ephemeralContainers"},
		{"containers", "initContainers"},
		{"initContainers", "ephemeralContainers"},
		{"containers", "ephemeralContainers"},
	} {
		for _, image := range []string{"app:v1", "app:v2", ""} {
			t.Run(tc.first+"/"+tc.second+"/"+image, func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, "/pods") {
						return false
					}
					regular := `"containers":[{"name":"regular","image":"app:v1"}],`
					if tc.first == "containers" {
						regular = ""
					}
					spec := `"` + tc.first + `":[{"name":"duplicate","image":"app:v1"}`
					if tc.first != tc.second {
						spec += `],"` + tc.second + `":[`
					} else {
						spec += ","
					}
					spec += `{"name":"duplicate","image":` + strconvQuote(image) + `}]`
					pod := `{"metadata":{"name":"duplicate","namespace":"ns-a","uid":"duplicate-uid"},"spec":{` + regular + spec + `}}`
					testJSON(w, 200, livePodList(livePod("ns-a", "first", digestA)+","+pod, ""))
					return true
				})
				snap, err := CollectLive(context.Background(), api.opts)
				assertLiveCode(t, err, e.CodeFetchFailed)
				if !strings.Contains(err.Error(), "duplicate container key within Pod") {
					t.Fatalf("unexpected duplicate failure: %v", err)
				}
				if snap == nil || snap.Coverage != CoveragePartial || !slices.ContainsFunc(snap.Containers, func(row ContainerImage) bool { return row.Pod == "first" }) || slices.ContainsFunc(snap.Containers, func(row ContainerImage) bool { return row.Container == "duplicate" }) {
					t.Fatalf("duplicate key accepted or earlier facts lost: %+v", snap)
				}
			})
		}
	}
}

func TestLiveAdmissionRefusalReason(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stage   kubeprofile.Stage
		refusal *kubeprofile.Refusal
		code    e.Code
	}{
		{"open", kubeprofile.StageOpen, kubeprofile.ErrNotPrivate, e.CodeUnpinnedInput},
		{"read", kubeprofile.StageRead, kubeprofile.ErrByteBudget, e.CodeVerifyFailed},
		{"profile", kubeprofile.StageProfile, kubeprofile.ErrContext, e.CodeVerifyFailed},
		{"unsupported-platform-open", kubeprofile.StageOpen, kubeprofile.ErrUnsupportedPlatform, e.CodeUnpinnedInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := liveAdmissionFailure(context.Background(), &kubeprofile.AdmissionError{Stage: tc.stage, Err: tc.refusal})
			assertLiveCode(t, err, tc.code)
			if !strings.Contains(err.Error(), tc.refusal.Reason) {
				t.Fatalf("static refusal reason lost: %v", err)
			}
		})
	}
}

func TestCollectLiveUnsupportedHost(t *testing.T) {
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		t.Skip("host admits private kubeconfigs")
	}
	cleanLiveEnv(t)
	path := filepath.Join(t.TempDir(), "kubeconfig")
	raw := []byte("{}")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := CollectLive(context.Background(), LiveOptions{
		KubeconfigPath: path, KubeconfigDigest: fmt.Sprintf("sha256:%x", sha256.Sum256(raw)),
		Context: "test", Scope: LiveScope{Namespaces: []string{"ns-a"}},
	})
	assertLiveCode(t, err, e.CodeUnpinnedInput)
	if snap != nil || !strings.Contains(err.Error(), kubeprofile.ErrUnsupportedPlatform.Reason) {
		t.Fatal("unsupported host did not refuse private-file admission")
	}
}

func TestCollectLiveServerURLAdmission(t *testing.T) {
	for _, suffix := range []string{"?private=value", "?", "#private", "#", "/prefix?private=value", "/prefix#private", "userinfo"} {
		t.Run(suffix, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			server := api.server.URL + suffix
			if suffix == "userinfo" {
				server = strings.Replace(api.server.URL, "https://", "https://synthetic-user@", 1)
			}
			api.cluster()["server"] = server
			api.writeConfig(t)
			snap, err := CollectLive(context.Background(), api.opts)
			assertLiveCode(t, err, e.CodeVerifyFailed)
			if snap != nil || api.hitCount() != 0 {
				t.Fatal("unsupported URL component reached the API")
			}
		})
	}
}

func TestLiveClientListItemBudget(t *testing.T) {
	for _, kind := range []string{"PodList", "NodeList"} {
		for _, count := range []int{maxLivePageItems, maxLivePageItems + 1, 20000} {
			t.Run(fmt.Sprintf("%s/%d", kind, count), func(t *testing.T) {
				items := strings.TrimSuffix(strings.Repeat("{},", count), ",")
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, _ *http.Request) bool {
					testJSON(w, 200, `{"apiVersion":"v1","kind":"`+kind+`","metadata":{"resourceVersion":"v1"},"items":[`+items+`]}`)
					return true
				})
				o, err := admitLiveOptions(context.Background(), api.opts)
				assertLiveCode(t, err, "")
				client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
				assertLiveCode(t, err, "")
				defer client.close()
				// A custom decode destination proves the refusal happens before
				// decoding the typed list, without a large allocation benchmark.
				out := &liveDecodeProbe{}
				path := "/api/v1/nodes"
				if kind == "PodList" {
					path = "/api/v1/namespaces/ns-a/pods"
				}
				err = client.get(context.Background(), path, map[string]string{"limit": client.pageSize()}, kind, out)
				code := e.Code("")
				if count > maxLivePageItems {
					code = e.CodeObservationBudgetExceeded
				}
				assertLiveCode(t, err, code)
				var budget *liveBudgetError
				if count > maxLivePageItems && (!errors.As(err, &budget) || out.decoded) {
					t.Fatal("oversized list reached typed decoding")
				}
				if count == maxLivePageItems && !out.decoded {
					t.Fatal("list at the item boundary was refused")
				}
			})
		}
	}
}

type liveDecodeProbe struct{ decoded bool }

func (p *liveDecodeProbe) UnmarshalJSON([]byte) error { p.decoded = true; return nil }

func TestCollectLiveMissingNodeUID(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !missing || r.URL.Path != "/api/v1/nodes" {
					return false
				}
				testJSON(w, 200, strings.Replace(liveNodeList, `,"uid":"nuid-1"`, "", 1))
				return true
			})
			snap, err := CollectLive(context.Background(), api.opts)
			code := e.Code("")
			if missing {
				code = e.CodeFetchFailed
			}
			assertLiveCode(t, err, code)
			if snap == nil || len(snap.Containers) != 1 {
				t.Fatalf("lost workload facts: %+v", snap)
			}
			if missing && (snap.Coverage != CoveragePartial || snap.Containers[0].Node != (Node{Name: "node-1"}) || len(snap.Gaps) == 0) {
				t.Fatalf("node identity retained without a UID: %+v", snap)
			}
		})
	}
}

func admittedTestKubeconfig(t *testing.T, o LiveOptions) *kubeprofile.Admission {
	t.Helper()
	a, err := kubeprofile.Admit(t.Context(), o.KubeconfigPath, o.KubeconfigDigest, o.Context)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestLiveFinalPermittedRequestBodyDeadline(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   e.Code
	}{
		{401, e.CodeObservationDenied},
		{403, e.CodeObservationDenied},
		{404, e.CodeObservationNotFound},
		{503, e.CodeTimeout},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/namespaces/ns-a/pods" {
					return false
				}
				w.Header().Set("Content-Length", "1024")
				testJSON(w, tc.status, `{"kind":"Status"`)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return true
			})
			api.opts.Budgets.MaxRequests = 3
			o, err := admitLiveOptions(t.Context(), api.opts)
			assertLiveCode(t, err, "")
			client, err := newLiveClient(admittedTestKubeconfig(t, o), o.Scope, o.Budgets)
			assertLiveCode(t, err, "")
			defer client.close()
			for range 2 {
				assertLiveCode(t, client.get(t.Context(), "/api/v1/namespaces/kube-system", nil, "Namespace", &struct{}{}), "")
			}
			started := make(chan struct{})
			base := client.guard.base
			client.guard.base = liveTestRT(func(req *http.Request) (*http.Response, error) {
				resp, err := base.RoundTrip(req)
				if err == nil {
					resp.Body = &liveReadSignal{ReadCloser: resp.Body, started: started}
				}
				return resp, err
			})
			bounded, bound := context.WithTimeout(t.Context(), 5*time.Second)
			defer bound()
			ctx, cancel := context.WithCancel(bounded)
			defer cancel()
			joined := make(chan struct{})
			go func() {
				defer close(joined)
				select {
				case <-started:
					cancel()
				case <-bounded.Done():
					t.Error("body read was not reached")
				}
			}()
			defer func() { cancel(); <-joined }()
			err = client.get(ctx, "/api/v1/namespaces/ns-a/pods", map[string]string{"limit": client.pageSize()}, "PodList", &struct{}{})
			assertLiveCode(t, err, tc.code)
			if client.guard.failed() != nil || client.guard.requests != 3 || api.hitCount() != 3 {
				t.Fatalf("final permitted read invented a refusal: %v", err)
			}
			// A later refused attempt does consume the budget and wins over cancellation.
			assertLiveCode(t, client.get(ctx, "/api/v1/namespaces/kube-system", nil, "Namespace", &struct{}{}), e.CodeObservationBudgetExceeded)
			if api.hitCount() != 3 {
				t.Fatal("refused attempt reached the server")
			}
		})
	}
}

func TestLiveClientRequiresAdmission(t *testing.T) {
	for _, admission := range []*kubeprofile.Admission{nil, {}} {
		client, err := newLiveClient(admission, LiveScope{}, LiveBudgets{})
		assertLiveCode(t, err, e.CodeVerifyFailed)
		if client != nil {
			t.Fatal("client created without admitted credentials")
		}
	}
}
