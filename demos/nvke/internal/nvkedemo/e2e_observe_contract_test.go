// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkedemo

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/observation"
)

func e2eObservationFixture(t *testing.T) (NativeAssets, e2eObservePods, observation.Snapshot) {
	t.Helper()
	assets := NativeAssets{arch: "amd64", Images: make(map[string]NativeImageAsset)}
	var pods e2eObservePods
	snapshot := observation.Snapshot{Coverage: observation.CoverageComplete, Live: &observation.LiveMetadata{
		Target: "ctx", ClusterUID: "cluster-uid", Scope: observation.LiveScope{Namespaces: []string{"apps", "nvke-controller"}},
		Lists: []observation.LiveList{{Resource: "nodes", Pages: 1, Complete: true, ResourceVersions: []string{"n1"}},
			{Resource: "pods", Namespace: "apps", Pages: 1, Complete: true, ResourceVersions: []string{"p1"}},
			{Resource: "pods", Namespace: "nvke-controller", Pages: 1, Complete: true, ResourceVersions: []string{"p2"}},
			{Resource: "nodes", Pages: 1, Complete: true, ResourceVersions: []string{"n2"}}},
	}}
	for index, role := range []string{"controller", "provisioned-provider", "capnico", "ovn", "workload", "runtime-postgresql"} {
		digest := "sha256:" + strings.Repeat(strconv.Itoa(index+1), 64)
		image := "registry.example.test/" + role
		assets.Images[role] = NativeImageAsset{Reference: image + ":this-run", ManifestDigest: digest}
		namespace, container := "apps", role
		if role == "controller" {
			namespace, container = "nvke-controller", "nvke-controller"
		}
		// Use the existing PodSpec projection and the standard JSON codec.
		raw, err := json.Marshal(map[string]any{"items": []any{map[string]any{
			"metadata": map[string]string{"namespace": namespace, "name": role + "-pod", "uid": role + "-uid"},
			"spec":     map[string]any{"containers": []map[string]string{{"name": container, "image": image + ":this-run"}}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		var one e2eObservePods
		if err := json.Unmarshal(raw, &one); err != nil {
			t.Fatal(err)
		}
		pods.Items = append(pods.Items, one.Items...)
		snapshot.Containers = append(snapshot.Containers, observation.ContainerImage{
			Namespace: namespace, Pod: role + "-pod", PodUID: role + "-uid", Container: container, ContainerType: observation.ContainerRegular,
			RequestedImage: image + ":this-run", RuntimeImageID: image + "@" + digest, Digest: digest, Status: observation.RowObserved,
			Node: observation.Node{Name: "node", UID: "node-uid", OS: "linux", Architecture: assets.arch},
		})
	}
	return assets, pods, snapshot
}

func TestNativeE2EObserveExpected(t *testing.T) {
	for _, row := range []struct {
		name   string
		change func(*NativeAssets, *e2eObservePods)
		valid  bool
	}{
		{"Run outputs and deployed placements", func(*NativeAssets, *e2eObservePods) {}, true},
		{"missing controller", func(_ *NativeAssets, p *e2eObservePods) { p.Items = p.Items[1:] }, false},
		{"bootstrap-only provider absent", func(_ *NativeAssets, p *e2eObservePods) { p.Items = append(p.Items[:1], p.Items[2:]...) }, true},
		{"missing CAPNICo", func(_ *NativeAssets, p *e2eObservePods) { p.Items = append(p.Items[:2], p.Items[3:]...) }, false},
		{"site without OVN", func(_ *NativeAssets, p *e2eObservePods) { p.Items = append(p.Items[:3], p.Items[4:]...) }, false},
		{"controller as init container", func(_ *NativeAssets, p *e2eObservePods) {
			p.Items[0].Spec.InitContainers = p.Items[0].Spec.Containers
			p.Items[0].Spec.Containers = nil
		}, false},
		{"missing UID", func(_ *NativeAssets, p *e2eObservePods) { p.Items[0].Metadata.UID = "" }, false},
		{"duplicate placement", func(_ *NativeAssets, p *e2eObservePods) { p.Items = append(p.Items, p.Items[0]) }, false},
		{"wrong controller namespace", func(_ *NativeAssets, p *e2eObservePods) { p.Items[0].Metadata.Namespace = "apps" }, false},
		{"wrong controller container", func(_ *NativeAssets, p *e2eObservePods) { p.Items[0].Spec.Containers[0].Name = "other" }, false},
		{"missing Run digest", func(a *NativeAssets, _ *e2eObservePods) {
			a.Images["controller"] = NativeImageAsset{Reference: "registry.example.test/controller:tag"}
		}, false},
		{"Run shorthand remains invalid", func(a *NativeAssets, _ *e2eObservePods) {
			image := a.Images["controller"]
			image.Reference = "controller:tag"
			a.Images["controller"] = image
		}, false},
		{"ambiguous repositories", func(a *NativeAssets, _ *e2eObservePods) { a.Images["sibling"] = a.Images["controller"] }, false},
		{"malformed requested image", func(_ *NativeAssets, p *e2eObservePods) { p.Items[0].Spec.Containers[0].Image = "bad image" }, false},
		{"unrelated image is excluded", func(_ *NativeAssets, p *e2eObservePods) {
			p.Items[4].Spec.Containers[0].Image = "registry.example.test/unrelated:tag"
		}, true},
		{"unrelated Kubernetes shorthand", func(_ *NativeAssets, p *e2eObservePods) {
			p.Items[4].Spec.Containers[0].Image = "busybox:1.32.0"
		}, true},
		{"unrelated image with default tag", func(_ *NativeAssets, p *e2eObservePods) {
			p.Items[4].Spec.Containers[0].Image = "busybox"
		}, true},
		{"selected Kubernetes shorthand", func(a *NativeAssets, p *e2eObservePods) {
			image := a.Images["ovn"]
			image.Reference = "index.docker.io/library/ovn:this-run"
			a.Images["ovn"] = image
			p.Items[3].Spec.Containers[0].Image = "ovn:this-run"
		}, true},
		{"foreign database repository", func(_ *NativeAssets, p *e2eObservePods) {
			p.Items[5].Spec.Containers[0].Image = "registry.example.test/foreign-database:tag"
		}, false},
		{"init and ephemeral containers", func(_ *NativeAssets, p *e2eObservePods) {
			p.Items[5].Spec.InitContainers = p.Items[5].Spec.Containers
			p.Items[5].Spec.EphemeralContainers = p.Items[5].Spec.Containers
			p.Items[5].Spec.Containers = nil
		}, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			assets, pods, _ := e2eObservationFixture(t)
			row.change(&assets, &pods)
			expected, err := nativeE2EObserveExpected(assets, pods, "nvke-controller", false)
			if row.valid {
				if err != nil || len(expected) == 0 {
					t.Fatal("expected placements unavailable", err)
				}
			} else {
				assertNightlyCode(t, err, e.CodeVerifyFailed)
			}
		})
	}
	for _, missing := range []string{"", "ovn", "workload"} {
		t.Run("tenant missing "+missing, func(t *testing.T) {
			assets, pods, _ := e2eObservationFixture(t)
			pods.Items = slices.DeleteFunc(pods.Items, func(pod struct {
				Metadata podMetadata
				Spec     struct{ Containers, InitContainers, EphemeralContainers []podContainer }
			}) bool {
				return pod.Metadata.Name == missing+"-pod" || pod.Metadata.Namespace == "nvke-controller"
			})
			_, err := nativeE2EObserveExpected(assets, pods, "nvke-controller", true)
			if missing == "" && err != nil {
				t.Fatal(err)
			} else if missing != "" {
				assertNightlyCode(t, err, e.CodeVerifyFailed)
			}
		})
	}
}

func TestNativeE2ECheckObservation(t *testing.T) {
	for _, row := range []struct {
		name   string
		change func(*observation.Snapshot)
		valid  bool
	}{
		{"complete manifests", func(*observation.Snapshot) {}, true},
		{"recognized containerd imageID", func(s *observation.Snapshot) {
			s.Containers[0].RuntimeImageID = "containerd://" + s.Containers[0].RuntimeImageID
		}, true},
		{"partial coverage", func(s *observation.Snapshot) { s.Coverage = observation.CoveragePartial }, false},
		{"limited coverage", func(s *observation.Snapshot) { s.Coverage = observation.CoverageLimited }, false},
		{"unavailable coverage", func(s *observation.Snapshot) { s.Coverage = observation.CoverageUnavailable }, false},
		{"no live metadata", func(s *observation.Snapshot) { s.Live = nil }, false},
		{"wrong cluster", func(s *observation.Snapshot) { s.Live.ClusterUID = "foreign" }, false},
		{"wrong context", func(s *observation.Snapshot) { s.Live.Target = "foreign" }, false},
		{"narrowed selector", func(s *observation.Snapshot) { s.Live.Scope.PodLabelSelector = "app=controller" }, false},
		{"narrowed namespace", func(s *observation.Snapshot) { s.Live.Scope.Namespaces = s.Live.Scope.Namespaces[1:] }, false},
		{"unfinished list", func(s *observation.Snapshot) { s.Live.Lists[1].Complete = false }, false},
		{"missing initial node list", func(s *observation.Snapshot) { s.Live.Lists = s.Live.Lists[1:] }, false},
		{"missing node recheck", func(s *observation.Snapshot) { s.Live.Lists = s.Live.Lists[:3] }, false},
		{"incomplete node recheck", func(s *observation.Snapshot) { s.Live.Lists[3].Complete = false }, false},
		{"unread node recheck", func(s *observation.Snapshot) { s.Live.Lists[3].Pages = 0 }, false},
		{"extra incomplete node list", func(s *observation.Snapshot) {
			s.Live.Lists = append(s.Live.Lists, observation.LiveList{Resource: "nodes"})
		}, false},
		{"duplicate pod list", func(s *observation.Snapshot) { s.Live.Lists = append(s.Live.Lists, s.Live.Lists[1]) }, false},
		{"missing list version", func(s *observation.Snapshot) { s.Live.Lists[3].ResourceVersions = nil }, false},
		{"empty list version", func(s *observation.Snapshot) { s.Live.Lists[3].ResourceVersions[0] = "" }, false},
		{"changed list version", func(s *observation.Snapshot) {
			s.Live.Lists[3].Pages = 2
			s.Live.Lists[3].ResourceVersions = []string{"n1", "n2"}
		}, false},
		{"paginated node recheck", func(s *observation.Snapshot) {
			s.Live.Lists[3].Pages = 2
			s.Live.Lists[3].ResourceVersions = []string{"n2", "n2"}
		}, true},
		{"missing controller", func(s *observation.Snapshot) { s.Containers = s.Containers[1:] }, false},
		{"missing additional Run workload", func(s *observation.Snapshot) { s.Containers = s.Containers[:5] }, false},
		{"duplicate placement", func(s *observation.Snapshot) { s.Containers = append(s.Containers, s.Containers[0]) }, false},
		{"replaced pod", func(s *observation.Snapshot) { s.Containers[0].PodUID = "replacement" }, false},
		// Only the frozen inventory is asserted. A later Pod does not satisfy
		// an absent original, and its digest is not covered by these assertions.
		{"additional correct Pod outside inventory", func(s *observation.Snapshot) {
			later := s.Containers[0]
			later.PodUID = "later-uid"
			s.Containers = append(s.Containers, later)
		}, true},
		{"additional wrong-digest Pod outside inventory", func(s *observation.Snapshot) {
			later := s.Containers[0]
			later.PodUID = "later-uid"
			later.Digest = "sha256:" + strings.Repeat("f", 64)
			later.RuntimeImageID = "registry.example.test/controller@" + later.Digest
			s.Containers = append(s.Containers, later)
		}, true},
		{"wrong digest despite correct request", func(s *observation.Snapshot) {
			s.Containers[0].Digest = "sha256:" + strings.Repeat("f", 64)
			s.Containers[0].RuntimeImageID = "registry.example.test/controller@" + s.Containers[0].Digest
		}, false},
		{"config ID cannot satisfy digest", func(s *observation.Snapshot) { s.Containers[0].RuntimeImageID = s.Containers[0].Digest }, false},
		{"missing runtime identity", func(s *observation.Snapshot) { s.Containers[0].Status = observation.RowImageIDMissing }, false},
		{"wrong architecture", func(s *observation.Snapshot) { s.Containers[0].Node.Architecture = "arm64" }, false},
		{"Windows node", func(s *observation.Snapshot) { s.Containers[0].Node.OS = "windows" }, false},
		{"missing node identity", func(s *observation.Snapshot) { s.Containers[0].Node.UID = "" }, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			assets, pods, snapshot := e2eObservationFixture(t)
			expected, err := nativeE2EObserveExpected(assets, pods, "nvke-controller", false)
			if err != nil {
				t.Fatal(err)
			}
			row.change(&snapshot)
			err = nativeE2ECheckObservation(snapshot, expected, "cluster-uid", "ctx", assets.arch, []string{"apps", "nvke-controller"})
			if row.valid {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertNightlyCode(t, err, e.CodeVerifyFailed)
			}
		})
	}
}

func TestNativeE2EObserveClusterInvokesCLI(t *testing.T) {
	// External-tool fixture for callback lifetime, argument wiring and privacy.
	// TestObserveNativeE2EInvocation in the root module also exercises these
	// flags through the real CLI and live collector against a synthetic TLS API.
	for _, scenario := range []string{"site", "tenant", "outside frozen namespace", "CLI refusal", "invalid JSON", "wrong runtime digest", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			assets, pods, snapshot := e2eObservationFixture(t)
			if scenario == "outside frozen namespace" {
				later := pods.Items[3]
				later.Metadata.Namespace = "new-namespace"
				later.Metadata.UID = "later-uid"
				pods.Items = append(pods.Items, later)
			}
			root := privateTestDir(t)
			for name, value := range map[string]any{
				"pods.json": pods, "snapshot.json": snapshot,
				"namespaces.json": map[string]any{"items": []any{map[string]any{"metadata": map[string]string{"name": "nvke-controller"}}, map[string]any{"metadata": map[string]string{"name": "apps"}}}},
			} {
				if err := privateJSON(filepath.Join(root, name), value); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "invalid JSON" {
				writeTenantFixture(t, filepath.Join(root, "snapshot.json"), []byte("invalid"), 0600)
			}
			if scenario == "wrong runtime digest" {
				snapshot.Containers[0].Digest = "sha256:" + strings.Repeat("f", 64)
				raw, _ := json.Marshal(snapshot)
				writeTenantFixture(t, filepath.Join(root, "snapshot.json"), raw, 0600)
			}
			writeTenantFixture(t, filepath.Join(root, "kubectl"), []byte(`#!/bin/sh
set -eu
base=${0%/*}
case "$*" in
  *'config current-context') printf 'ctx\n';;
  *'--context ctx --request-timeout=10s get namespace kube-system -o json') printf '{"metadata":{"name":"kube-system","uid":"cluster-uid"}}';;
  *'--context ctx --request-timeout=10s get namespaces -o json') cat "$base/namespaces.json";;
  *'--context ctx --request-timeout=10s get pods --all-namespaces -o json') cat "$base/pods.json";;
  *) exit 99;;
esac
`), 0700)
			cli := `#!/bin/sh
set -eu
test -z "${HTTPS_PROXY+x}${GITHUB_TOKEN+x}${COSIGN_PASSWORD+x}${KUBECONFIG+x}"
base=${0%/*}
printf '%s\n' "$@" > "$base/args"
while test "$#" -gt 0; do
  case "$1" in --out-dir) destination=$2; shift;; --kubeconfig) config=$2; shift;; --kubeconfig-digest) pin=$2; shift;; esac
  shift
done
test -f "$config"
test -n "$pin"
mkdir -m 700 "$destination"
cp "$base/snapshot.json" "$destination/observation.json"
chmod 600 "$destination/observation.json"
`
			if scenario == "CLI refusal" {
				cli = "#!/bin/sh\nexit 57\n"
			}
			binary := filepath.Join(root, "nvkr")
			writeTenantFixture(t, binary, []byte(cli), 0700)
			runner := Runner{Env: []string{"PATH=/usr/bin:/bin", "HTTPS_PROXY=synthetic", "GITHUB_TOKEN=synthetic", "COSIGN_PASSWORD=synthetic", "KUBECONFIG=synthetic"}}
			ctx := t.Context()
			if scenario == "canceled" {
				var cancel func()
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			// Exercise the callback-scoped entry point and its serialized lifetime,
			// as TestEndToEnd does, while replacing external tools only.
			assets.Installer = root
			assets.installerSelection = &nativeInstallerSelection{controller: nativeControllerFixture(t, root, "nvke-controller")}
			attempt := &nativeSiteAttempt{assets: assets}
			tenantOut := filepath.Join(root, "tenant")
			if err := os.Mkdir(tenantOut, 0700); err != nil {
				t.Fatal(err)
			}
			config := filepath.Join(root, "site.kubeconfig")
			writeTenantFixture(t, config, []byte("synthetic-site-kubeconfig"), 0600)
			writeTenantFixture(t, filepath.Join(tenantOut, "tenant.kubeconfig"), []byte("synthetic-tenant-kubeconfig"), 0600)
			err := withNativeSiteScope(ctx, attempt, runner, root, root, func(ctx context.Context, site *NativeSite) error {
				var tenant *NativeTenant
				if scenario == "tenant" {
					tenant = &NativeTenant{state: &nativeTenantState{scope: site.scope, out: tenantOut, ready: true}}
					site.scope.active = tenant.state
				}
				return nativeE2EObserve(ctx, site, tenant, binary)
			})
			if scenario != "site" && scenario != "tenant" && scenario != "outside frozen namespace" {
				code := e.CodeVerifyFailed
				if scenario == "canceled" {
					code = e.CodeTimeout
				}
				assertNightlyCode(t, err, code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(root, "args"))
			if err != nil {
				t.Fatal(err)
			}
			for _, flags := range []string{"observe\n", "--context\nctx\n", "--expected-cluster-uid\ncluster-uid\n", "--kubeconfig-digest\nsha256:", "--namespace\napps\n--namespace\nnvke-controller\n", "--max-requests\n256\n--collection-timeout\n1m\n--timeout\n90s\n--format\njson\n--out-dir\n"} {
				if !strings.Contains(string(raw), flags) {
					t.Fatalf("CLI flags lost %q: %s", flags, raw)
				}
			}
			arguments := strings.Split(strings.TrimSpace(string(raw)), "\n")
			captured := arguments[slices.Index(arguments, "--kubeconfig")+1]
			info, err := os.Stat(captured)
			if err != nil || info.Mode().Perm() != 0600 || captured == config {
				t.Fatal("missing private kubeconfig capture", err)
			}
			for _, phase := range []string{"placements", "cluster-uid", "namespaces"} {
				if _, err := os.Stat(filepath.Join(filepath.Dir(captured), phase+".log")); !os.IsNotExist(err) {
					t.Fatal("raw API inventory must not be retained", err)
				}
			}
			if scenario == "tenant" {
				config = filepath.Join(tenantOut, "tenant.kubeconfig")
				if filepath.Dir(filepath.Dir(captured)) != tenantOut {
					t.Fatal("tenant observation used site output directory")
				}
			}
			wantConfig, err := os.ReadFile(config)
			if err != nil {
				t.Fatal(err)
			}
			gotConfig, err := os.ReadFile(captured)
			if err != nil || !bytes.Equal(gotConfig, wantConfig) {
				t.Fatal("observation used the wrong cluster kubeconfig", err)
			}
			pin, err := DigestFile(t.Context(), config)
			if err != nil || pin != arguments[slices.Index(arguments, "--kubeconfig-digest")+1] {
				t.Fatal("CLI kubeconfig pin differs from captured bytes", err)
			}
		})
	}
}
