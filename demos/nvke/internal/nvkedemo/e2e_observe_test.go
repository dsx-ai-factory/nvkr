// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkedemo

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/conformance"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/observation"
	"github.com/google/go-containerregistry/pkg/name"
)

// These checks are E2E assertions against this attempt's local native manifests,
// not observation's authenticated Release comparison or release authorization.
func nativeE2EObserve(ctx context.Context, site *NativeSite, tenant *NativeTenant, binary string) error {
	operation := func(ctx context.Context) error {
		scope := site.scope
		out, config := scope.out, filepath.Join(scope.out, "site.kubeconfig")
		controller, err := nativeControllerForAssets(ctx, scope.attempt.assets)
		if err != nil {
			return err
		}
		if tenant != nil {
			out = tenant.state.out
			config = filepath.Join(out, "tenant.kubeconfig")
		}
		return nativeE2EObserveCluster(ctx, scope.runner, scope.tools, out, config, binary, controller.name, scope.attempt.assets, tenant != nil)
	}
	if tenant != nil {
		return tenant.operate(ctx, true, operation)
	}
	return site.operate(ctx, nil, operation)
}

func nativeE2EObserveCluster(ctx context.Context, runner Runner, tools, out, config, binary, controller string, assets NativeAssets, tenant bool) (result error) {
	defer func() {
		if result != nil {
			result = e.Wrap(e.CodeVerifyFailed, result, "native E2E observe failed")
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	work, err := os.MkdirTemp(out, "e2e-observe-")
	if err != nil {
		return err
	}
	// No ambient proxies, Kubernetes overrides or signing/publication secrets
	// cross this child boundary. Do not change the parent process environment.
	runner = Runner{Work: work, Env: []string{"PATH=" + environmentValue(runner.Env, "PATH"), "HOME=" + work, "TMPDIR=" + work}}
	raw, err := boundedRegularRead(config, 1<<20)
	if err != nil {
		return err
	}
	config = filepath.Join(work, "access.kubeconfig")
	if err := privateWrite(config, raw); err != nil {
		return err
	}
	pin, err := DigestFile(ctx, config)
	if err != nil {
		return err
	}
	args := []string{filepath.Join(tools, "kubectl"), "--kubeconfig", config}
	current, err := runner.Capture(ctx, append(slices.Clone(args), "config", "current-context"), "context", 10*time.Second)
	if err != nil {
		return err
	}
	selectedContext := strings.TrimSpace(string(current))
	if selectedContext == "" || strings.ContainsAny(selectedContext, "\r\n\x00") {
		return e.New(e.CodeVerifyFailed, "observation requires an explicit kubeconfig context")
	}
	args = append(args, "--context", selectedContext, "--request-timeout=10s")
	// Keep preparatory API objects transient. Only the selected metadata and
	// image placements below are retained; no raw API stdout goes to a log.
	inventory := Runner{Env: runner.Env, directory: work}
	cluster, err := captureJSON[struct{ Metadata struct{ Name, UID string } }](ctx, inventory,
		append(slices.Clone(args), "get", "namespace", "kube-system", "-o", "json"), "cluster-uid")
	if err != nil {
		return err
	}
	if cluster.Metadata.Name != "kube-system" || !safeTenantIdentity(cluster.Metadata.UID) {
		return e.New(e.CodeVerifyFailed, "observation requires the live kube-system UID")
	}
	// Freeze all existing namespaces, including the source-selected NVKE
	// namespaces. Do not narrow scope to only the successful/expected rows.
	namespaces, err := captureJSON[struct {
		Items []struct{ Metadata struct{ Name string } }
	}](ctx, inventory,
		append(slices.Clone(args), "get", "namespaces", "-o", "json"), "namespaces")
	if err != nil {
		return err
	}
	var scope []string
	for _, ns := range namespaces.Items {
		if ns.Metadata.Name == "" || slices.Contains(scope, ns.Metadata.Name) {
			return e.New(e.CodeVerifyFailed, "observation namespace inventory is empty or ambiguous")
		}
		scope = append(scope, ns.Metadata.Name)
	}
	slices.Sort(scope)
	if len(scope) == 0 {
		return e.New(e.CodeVerifyFailed, "observation namespace inventory is unavailable")
	}
	// This separate PodSpec inventory freezes which deployed containers must
	// appear. It supplies placement only; expected digests come from assets.
	pods, err := captureJSON[e2eObservePods](ctx, inventory,
		append(slices.Clone(args), "get", "pods", "--all-namespaces", "-o", "json"), "placements")
	if err != nil {
		return err
	}
	pods.Items = slices.DeleteFunc(pods.Items, func(pod struct {
		Metadata podMetadata
		Spec     struct{ Containers, InitContainers, EphemeralContainers []podContainer }
	}) bool {
		return !slices.Contains(scope, pod.Metadata.Namespace)
	})
	expected, err := nativeE2EObserveExpected(assets, pods, controller, tenant)
	if err != nil {
		return err
	}
	destination := filepath.Join(work, "capture")
	command := []string{binary, "observe", "--kubeconfig", config, "--kubeconfig-digest", pin,
		"--context", selectedContext, "--expected-cluster-uid", cluster.Metadata.UID,
		// Up to 64 namespaces plus both Node lists, with room for pagination.
		// The collector still enforces its time, byte and per-list page limits.
		"--max-requests", "256", "--collection-timeout", "1m", "--timeout", "90s", "--format", "json", "--out-dir", destination}
	for _, ns := range scope {
		command = append(command, "--namespace", ns)
	}
	if err := runner.Run(ctx, command, "observe", 100*time.Second); err != nil {
		return err
	}
	raw, err = boundedRegularRead(filepath.Join(destination, "observation.json"), diagnosticLimit)
	if err != nil {
		return err
	}
	var snapshot observation.Snapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decode private observation diagnostic")
	}
	return nativeE2ECheckObservation(snapshot, expected, cluster.Metadata.UID, selectedContext, assets.arch, scope)
}

type e2eObservePods struct {
	Items []struct {
		Metadata podMetadata
		Spec     struct {
			Containers          []podContainer
			InitContainers      []podContainer
			EphemeralContainers []podContainer
		}
	}
}

type e2eObserveKey struct {
	namespace, pod, uid, container string
	kind                           observation.ContainerType
}

// A frozen container placement is bound to its own Run-derived manifest. Equal
// image bytes cannot let a sibling container satisfy a missing placement.
func nativeE2EObserveExpected(assets NativeAssets, pods e2eObservePods, controller string, tenant bool) (map[e2eObserveKey]string, error) {
	repositories := make(map[string]string)
	for role, image := range assets.Images {
		reference, err := name.ParseReference(image.Reference, name.StrictValidation)
		if err != nil || !canonical.IsDigest(image.ManifestDigest) {
			return nil, e.New(e.CodeVerifyFailed, "invalid Run-derived observation image for role %s", role)
		}
		repo := reference.Context().Name()
		if _, exists := repositories[repo]; exists {
			return nil, e.New(e.CodeVerifyFailed, "ambiguous Run-derived image repository")
		}
		repositories[repo] = role
	}
	// The provisioned provider belongs to the temporary bootstrap cluster,
	// which bootstrapOnHost stops before the site callback. It is not a
	// required workload on the retained site or tenant.
	required := []string{"controller", "capnico", "ovn"}
	if tenant {
		required = []string{"ovn", "workload"}
	} else {
		// These site services back the controller's database, workflows and
		// identity. A foreign repository must not silently remove a selected
		// service from the expectations derived below. Other selected images
		// include optional chart hooks and image volumes, not required Pods.
		for _, role := range []string{"runtime-postgresql", "runtime-temporal-server", "runtime-spire-server"} {
			if _, selected := assets.Images[role]; selected {
				required = append(required, role)
			}
		}
	}
	seen := make(map[string]bool)
	expected := make(map[e2eObserveKey]string)
	for _, pod := range pods.Items {
		groups := []struct {
			kind       observation.ContainerType
			containers []podContainer
		}{{observation.ContainerRegular, pod.Spec.Containers}, {observation.ContainerInit, pod.Spec.InitContainers}, {observation.ContainerEphemeral, pod.Spec.EphemeralContainers}}
		for _, group := range groups {
			for _, container := range group.containers {
				// Kubernetes permits default registry, library namespace and tag.
				// Run-derived references above remain strictly validated.
				ref, err := name.ParseReference(container.Image, name.WeakValidation)
				if err != nil {
					return nil, e.New(e.CodeVerifyFailed, "invalid deployed image reference")
				}
				role, selected := repositories[ref.Context().Name()]
				if !selected {
					continue
				}
				key := e2eObserveKey{pod.Metadata.Namespace, pod.Metadata.Name, pod.Metadata.UID, container.Name, group.kind}
				if key.namespace == "" || key.pod == "" || key.uid == "" || key.container == "" || expected[key] != "" {
					return nil, e.New(e.CodeVerifyFailed, "ambiguous deployed observation placement")
				}
				if role == "controller" && (key.namespace != controller || key.container != controller || group.kind != observation.ContainerRegular) {
					return nil, e.New(e.CodeVerifyFailed, "controller placement differs from source-selected identity")
				}
				expected[key] = assets.Images[role].ManifestDigest
				seen[role] = true
			}
		}
	}
	for _, role := range required {
		if !seen[role] {
			return nil, e.New(e.CodeVerifyFailed, "required NVKE workload %s is not deployed for observation", role)
		}
	}
	return expected, nil
}

func nativeE2ECheckObservation(snapshot observation.Snapshot, expected map[e2eObserveKey]string, uid, target, arch string, namespaces []string) error {
	if snapshot.Coverage != observation.CoverageComplete || snapshot.Live == nil || snapshot.Live.ClusterUID != uid || snapshot.Live.Target != target ||
		snapshot.Live.Scope.PodLabelSelector != "" || !slices.Equal(snapshot.Live.Scope.Namespaces, namespaces) {
		return e.New(e.CodeVerifyFailed, "observation capture incomplete or target/scope differs")
	}
	for _, ns := range append(slices.Clone(namespaces), "") {
		resource := "pods"
		want := 1
		if ns == "" {
			resource = "nodes"
			// This E2E invokes the live collector, which records an initial
			// list and a recheck. Require both, and every page complete.
			want = 2
		}
		count := 0
		for _, list := range snapshot.Live.Lists {
			if list.Resource != resource || list.Namespace != ns {
				continue
			}
			if !list.Complete || list.Pages <= 0 || len(list.ResourceVersions) != list.Pages {
				return e.New(e.CodeVerifyFailed, "observation has incomplete %s list for namespace %s", resource, ns)
			}
			for _, version := range list.ResourceVersions {
				if version == "" || version != list.ResourceVersions[0] {
					return e.New(e.CodeVerifyFailed, "observation has inconsistent %s list versions for namespace %s", resource, ns)
				}
			}
			count++
		}
		if count != want {
			return e.New(e.CodeVerifyFailed, "observation lacks complete %s list for namespace %s", resource, ns)
		}
	}
	seen := make(map[e2eObserveKey]bool)
	for _, row := range snapshot.Containers {
		key := e2eObserveKey{row.Namespace, row.Pod, row.PodUID, row.Container, row.ContainerType}
		digest, selected := expected[key]
		if !selected {
			// Assertions cover the frozen Pod inventory only. Later Pods,
			// even from Run repositories, are outside this check's scope.
			// A replacement cannot satisfy a missing inventoried Pod UID.
			continue
		}
		// Reuse OCI fact parsing. Never accept a requested tag, bare config ID,
		// index or empty status as the native manifest this attempt loaded.
		runtime := conformance.ParseRuntimeImageID(row.RuntimeImageID)
		if seen[key] || row.Status != observation.RowObserved || row.Digest != digest || runtime.Digest != digest ||
			row.Node.UID == "" || row.Node.OS != "linux" || row.Node.Architecture != arch {
			return e.New(e.CodeVerifyFailed, "observation runtime manifest mismatch or unavailable for %s/%s container %s", row.Namespace, row.Pod, row.Container)
		}
		seen[key] = true
	}
	if len(expected) == 0 || len(seen) != len(expected) {
		return e.New(e.CodeVerifyFailed, "observation did not capture every deployed Run image container (%d/%d)", len(seen), len(expected))
	}
	return nil
}
