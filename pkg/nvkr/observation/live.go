// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/credentialenv"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/kubeprofile"
)

// liveAssertion is the proposal assertion for facts read directly from the API.
const liveAssertion = "live-observed"

// Default and maximum live budgets are proposal values pending owner ratification.
const (
	defaultLiveTimeout  = 30 * time.Second
	maxLiveTimeout      = 2 * time.Minute
	defaultLiveRequests = 64
	maxLiveRequests     = 256
	defaultLiveBytes    = 16 << 20
	maxLiveBytes        = 32 << 20
	defaultLivePageSize = 250
	maxLivePageSize     = 500
	defaultLivePages    = 20
	maxLivePages        = 20
	maxLiveNamespaces   = 64
	// Allow the first row beyond the projection cap to reach projection, so
	// row-budget failures can retain the preceding rows from the same page.
	maxLivePageItems = MaxContainers + 1
)

// LiveScope fixes the namespaces and optional Pod selector before collection.
// The namespace ceiling of 64 is a proposal pending owner ratification.
type LiveScope struct {
	Namespaces       []string
	PodLabelSelector string
}

// LiveBudgets bounds one capture. Zero values select package defaults.
// Proposal: MaxPages applies independently to each list.
type LiveBudgets struct {
	Timeout     time.Duration
	MaxRequests int
	MaxBytes    int64
	PageSize    int64
	MaxPages    int
}

// LiveOptions supplies the exact pinned target, scope and collection budgets.
type LiveOptions struct {
	KubeconfigPath      string
	KubeconfigDigest    string
	Context             string
	ExpectedClusterUID  string
	Scope               LiveScope
	Budgets             LiveBudgets
	Now                 func() time.Time
	comparisonSelectors []string
	admission           *kubeprofile.Admission
}

// PreparedLive retains a locally admitted target without making API requests.
// Calls must be serialized, and the caller must Close it after collection.
type PreparedLive struct{ options LiveOptions }

// PrepareLive admits process capabilities and the pinned kubeconfig, including
// its TLS connection fields, before any Release authentication or collection.
func PrepareLive(ctx context.Context, opts LiveOptions) (*PreparedLive, error) {
	if err := CheckLiveCapability(ctx, opts); err != nil {
		return nil, err
	}
	o, err := admitLiveOptions(ctx, opts)
	if err != nil {
		return nil, err
	}
	adm, err := kubeprofile.Admit(ctx, o.KubeconfigPath, o.KubeconfigDigest, o.Context)
	if err != nil {
		return nil, liveAdmissionFailure(ctx, err)
	}
	client, err := newLiveClient(adm, o.Scope, o.Budgets)
	if err != nil {
		_ = adm.Close()
		return nil, err
	}
	client.close()
	o.admission = adm
	return &PreparedLive{options: o}, nil
}

// Collect uses the retained target and optionally the authenticated comparison
// plan. It never reopens the kubeconfig path.
func (p *PreparedLive) Collect(ctx context.Context, plan *FrozenComparisonPlan) (*Snapshot, *ComparisonReport, error) {
	if p == nil || p.options.admission == nil {
		return nil, nil, e.New(e.CodeUsage, "observation: prepared live target is required")
	}
	if plan != nil {
		return CollectAndCompareLive(ctx, p.options, plan)
	}
	snap, err := CollectLive(ctx, p.options)
	return snap, nil, err
}

// Close releases the retained kubeconfig and makes the prepared target unusable.
func (p *PreparedLive) Close() error {
	if p == nil {
		return nil
	}
	err := p.options.admission.Close()
	p.options.admission = nil
	if err != nil {
		return e.New(e.CodeUnavailable, "observation: closing prepared target failed")
	}
	return nil
}

// LiveMetadata contains only allowlisted facts about a live capture.
type LiveMetadata struct {
	Target          string
	ClusterUID      string
	StartedAt       time.Time
	Scope           LiveScope
	Lists           []LiveList
	Nodes           []Node
	Operations      []LiveOperation
	DroppedWarnings int64
	SelectorMatches []PodSelectorMatch
}

// LiveList records each successfully decoded page's resourceVersion.
// Pages counts successfully decoded pages, including pages preceding a failure.
type LiveList struct {
	Resource         string
	Namespace        string
	ResourceVersions []string
	Pages            int
	// Complete is set only after every page was successfully read and projected.
	Complete bool
}

// LiveOperation records a resource and verb used by the collector.
type LiveOperation struct {
	Resource  string
	Verb      string
	Namespace string
}

// CheckLiveCapability admits options and process capabilities without filesystem
// or network I/O. Collection repeats admission and authenticates the kubeconfig.
func CheckLiveCapability(ctx context.Context, opts LiveOptions) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "observation: context is required")
	}
	if _, err := admitLiveOptions(ctx, opts); err != nil {
		return err
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return e.New(e.CodeEngineCapability, "observation: private live reads require Linux or macOS")
	}
	if err := admitLiveEnvironment(os.Environ()); err != nil {
		return err
	}
	_, err := liveLoggingContext(ctx)
	return err
}

// Proposal gap names describe live failures without retaining server messages.
const (
	gapLiveRead            = "live-read-failed"
	gapNodeMissing         = "node-missing"
	gapLiveBudget          = "live-budget-exhausted"
	gapTargetVerification  = "target-verification-failed"
	gapNodeIdentityChanged = "node-identity-changed"
)

// CollectLive reads the admitted target into the same image projection as imports.
// Admission failures return nil. Read failures retain facts and incomplete coverage.
// Denied, missing and over-budget reads use their ADR-03 non-retryable codes.
// Wrong target UID uses CodeVerifyFailed as a proposal mapping.
func CollectLive(ctx context.Context, opts LiveOptions) (*Snapshot, error) {
	return collectLive(ctx, opts, context.WithTimeout)
}

// withTimeout permits deterministic admission-boundary tests without timer races
// or process-global hooks. Production always uses context.WithTimeout.
func collectLive(ctx context.Context, opts LiveOptions, withTimeout func(context.Context, time.Duration) (context.Context, context.CancelFunc)) (*Snapshot, error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "observation: context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "observation: canceled before admission")
	}
	if opts.Budgets.Timeout == 0 {
		opts.Budgets.Timeout = defaultLiveTimeout
	}
	if opts.Budgets.Timeout < 0 || opts.Budgets.Timeout > maxLiveTimeout {
		return nil, e.New(e.CodeUsage, "observation: invalid live options")
	}
	ctx, cancel := withTimeout(ctx, opts.Budgets.Timeout)
	defer cancel()
	o, err := admitLiveOptions(ctx, opts)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "observation: option admission interrupted")
	}
	if err = CheckLiveCapability(ctx, o); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "observation: environment admission interrupted")
	}
	ctx, err = liveLoggingContext(ctx)
	if err != nil {
		return nil, err
	}
	adm := o.admission
	if adm == nil {
		adm, err = kubeprofile.Admit(ctx, o.KubeconfigPath, o.KubeconfigDigest, o.Context)
		if err != nil {
			return nil, liveAdmissionFailure(ctx, err)
		}
		defer func() { _ = adm.Close() }()
	}
	client, err := newLiveClient(adm, o.Scope, o.Budgets)
	if err != nil {
		return nil, err
	}
	defer client.close()
	if err = ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "observation: client admission interrupted")
	}
	s := &Snapshot{collectedLive: true, Assertion: liveAssertion, Projection: ProjectionVersion, Live: &LiveMetadata{Target: o.Context, Scope: o.Scope, StartedAt: o.Now().UTC()}}
	c := &liveCapture{s: s, client: client, selectors: slices.Clone(o.comparisonSelectors), nodes: map[string]Node{}, conflictedNodes: map[string]bool{}, rows: map[[5]string]ContainerImage{}}
	s.Live.Operations = append(s.Live.Operations, LiveOperation{Resource: "namespaces", Verb: "get", Namespace: "kube-system"})
	var ns corev1.Namespace
	err = client.get(ctx, "/api/v1/namespaces/kube-system", nil, "Namespace", &ns)
	if err == nil && ns.Name != "kube-system" {
		err = liveFailure("unexpected namespace name for cluster UID")
	}
	if err == nil && (ns.UID == "" || !liveFields(string(ns.UID))) {
		err = liveFailure("cluster UID is missing or oversized")
	}
	if err != nil {
		c.fail(err, gapLiveRead, "kube-system namespace")
		if o.ExpectedClusterUID != "" {
			c.unavailable = true
			c.gap(gapLiveRead, "unread nodes")
			for _, name := range o.Scope.Namespaces {
				c.gap(gapLiveRead, "unread namespace "+name)
			}
			return c.finish(ctx, o.Now)
		}
	} else {
		s.Live.ClusterUID = string(ns.UID)
		if o.ExpectedClusterUID != "" && string(ns.UID) != o.ExpectedClusterUID {
			c.unavailable = true
			c.fail(e.New(e.CodeVerifyFailed, "observation: target cluster UID differs"), gapTargetVerification, "target cluster UID differs")
			c.gap(gapLiveRead, "unread nodes")
			for _, name := range o.Scope.Namespaces {
				c.gap(gapLiveRead, "unread namespace "+name)
			}
			return c.finish(ctx, o.Now)
		}
	}
	c.list(ctx, "nodes", "")
	for _, name := range o.Scope.Namespaces {
		c.list(ctx, "pods", name)
	}
	c.recheckNodes(ctx)
	return c.finish(ctx, o.Now)
}

func admitLiveOptions(ctx context.Context, o LiveOptions) (LiveOptions, error) {
	if err := ctx.Err(); err != nil {
		return o, e.Wrap(e.CodeTimeout, err, "observation: option admission interrupted")
	}
	bad := func() (LiveOptions, error) { return o, e.New(e.CodeUsage, "observation: invalid live options") }
	if o.KubeconfigPath == "" || !canonical.IsDigest(o.KubeconfigDigest) || o.Context == "" || len(o.Scope.Namespaces) == 0 || len(o.Scope.Namespaces) > maxLiveNamespaces || !liveFields(o.Context, o.ExpectedClusterUID, o.Scope.PodLabelSelector) {
		return bad()
	}
	o.Scope.Namespaces = slices.Clone(o.Scope.Namespaces)
	for _, ns := range o.Scope.Namespaces {
		if err := ctx.Err(); err != nil {
			return o, e.Wrap(e.CodeTimeout, err, "observation: namespace admission interrupted")
		}
		if len(validation.IsDNS1123Label(ns)) != 0 {
			return bad()
		}
	}
	slices.Sort(o.Scope.Namespaces)
	o.Scope.Namespaces = slices.Compact(o.Scope.Namespaces)
	if _, err := labels.Parse(o.Scope.PodLabelSelector); err != nil {
		return bad()
	}
	b := &o.Budgets
	if b.Timeout == 0 {
		b.Timeout = defaultLiveTimeout
	}
	if b.MaxRequests == 0 {
		b.MaxRequests = defaultLiveRequests
	}
	if b.MaxBytes == 0 {
		b.MaxBytes = defaultLiveBytes
	}
	if b.PageSize == 0 {
		b.PageSize = defaultLivePageSize
	}
	if b.MaxPages == 0 {
		b.MaxPages = defaultLivePages
	}
	if b.Timeout < 0 || b.Timeout > maxLiveTimeout || b.MaxRequests < 0 || b.MaxRequests > maxLiveRequests || b.MaxBytes < 0 || b.MaxBytes > maxLiveBytes || b.PageSize < 0 || b.PageSize > maxLivePageSize || b.MaxPages < 0 || b.MaxPages > maxLivePages {
		return bad()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o, nil
}

func admitLiveEnvironment(env []string) error {
	// ADR-29: "Do not mutate global environment, transport or warning handlers."
	// The exact credential list for the generated qualify step needs owner confirmation.
	// factory/source_fetch.go checks NVKR_CREDENTIAL, NVKR_REGISTRY_USER,
	// GITHUB_TOKEN, GH_TOKEN, DOCKER_CONFIG, REGISTRY_AUTH_FILE,
	// NVKR_PIN_SOURCE_TOKEN_ and ACTIONS_ID_TOKEN_ credentials.
	// factory/github.go supplies NVKR_CREDENTIAL and NVKR_REGISTRY_USER.
	// qualification/generate.go exports NVKR_GITHUB_TOKEN, NVKR_REGISTRY_USER,
	// NVKR_REGISTRY_PASSWORD, NVKR_CI_STORAGE_TOKEN and NVKR_CI_STORAGE_USER
	// in the generated qualify step.
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		switch {
		case name == "HTTP_PROXY", name == "HTTPS_PROXY", name == "ALL_PROXY", name == "NO_PROXY",
			strings.HasPrefix(name, "KUBE_CLIENT_BACKOFF_"), strings.HasPrefix(name, "KUBE_FEATURE_"),
			strings.HasPrefix(name, "COSIGN_"), strings.HasPrefix(name, "SIGSTORE_"), strings.HasPrefix(name, "TUF_"),
			name == "ACTIONS_ID_TOKEN_REQUEST_URL", name == "ACTIONS_ID_TOKEN_REQUEST_TOKEN",
			name == "NVKR_CI_STORAGE_TOKEN", name == "NVKR_CI_STORAGE_USER",
			name == "NVKR_GITHUB_TOKEN", name == "NVKR_REGISTRY_PASSWORD", credentialenv.Common(name):
			return e.New(e.CodeEngineCapability, "observation: ambient proxy, Kubernetes overrides or signing/publication credentials are present")
		}
	}
	return nil
}

// Mirror conformance's stage mapping, including its outer open-stage code.
func liveAdmissionFailure(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: kubeconfig admission interrupted")
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return e.Wrap(e.CodeTimeout, err, "observation: kubeconfig admission interrupted")
	}
	var admission *kubeprofile.AdmissionError
	code := e.CodeVerifyFailed
	if errors.As(err, &admission) {
		if admission.Stage == kubeprofile.StageOpen {
			code = e.CodeUnpinnedInput
		}
	}
	var refusal *kubeprofile.Refusal
	if errors.As(err, &refusal) {
		return e.New(code, "observation: private kubeconfig admission failed: %s", refusal.Reason)
	}
	return e.New(code, "observation: private kubeconfig admission failed")
}

func liveFailure(detail string) error { return e.New(e.CodeFetchFailed, "observation: %s", detail) }
func liveFields(values ...string) bool {
	for _, v := range values {
		if len(v) > maxFieldBytes {
			return false
		}
	}
	return true
}

type liveCapture struct {
	selectors       []string
	selectorFacts   map[PodSelectorMatch]bool
	podContainers   map[[3]string]map[[2]string]bool
	conflictedPods  map[[3]string]bool
	s               *Snapshot
	client          *liveClient
	nodes           map[string]Node
	conflictedNodes map[string]bool
	nodesComplete   bool
	rows            map[[5]string]ContainerImage
	cause           error
	limited         bool
	unavailable     bool
	podPages        int
}

func (c *liveCapture) gap(code, detail string) {
	c.s.Gaps = append(c.s.Gaps, Gap{Code: code, Detail: detail})
}
func (c *liveCapture) fail(err error, gap, detail string) {
	if c.cause == nil || (e.Retryable(c.cause) && !e.Retryable(err)) {
		c.cause = err
	}
	c.gap(gap, detail)
	var budget *liveBudgetError
	if errors.As(err, &budget) {
		c.limited = true
	}
}

func (c *liveCapture) list(ctx context.Context, resource, namespace string) {
	target := resource
	path := "/api/v1/nodes"
	if resource == "pods" {
		target = "namespace " + namespace
		path = "/api/v1/namespaces/" + namespace + "/pods"
	}
	if err := c.client.ready(ctx); err != nil {
		c.fail(err, gapLiveRead, "unread "+target)
		return
	}
	c.s.Live.Operations = append(c.s.Live.Operations, LiveOperation{Resource: resource, Verb: "list", Namespace: namespace})
	c.s.Live.Lists = append(c.s.Live.Lists, LiveList{Resource: resource, Namespace: namespace})
	index := len(c.s.Live.Lists) - 1
	token := ""
	listVersion := ""
	seen := map[string]bool{}
	conflicted := false
	selector, err := labels.Parse(c.s.Live.Scope.PodLabelSelector)
	if err != nil {
		c.fail(liveFailure("invalid frozen Pod selector"), gapLiveRead, target)
		return
	}
	for page := 0; ; page++ {
		if page == c.client.budgets.MaxPages {
			c.fail(newLiveBudgetError("pages"), gapLiveBudget, target)
			return
		}
		query := map[string]string{"limit": c.client.pageSize()}
		if token != "" {
			query["continue"] = token
		}
		if resource == "pods" && c.s.Live.Scope.PodLabelSelector != "" {
			query["labelSelector"] = c.s.Live.Scope.PodLabelSelector
		}
		var version, next string
		var err error
		decoded := false
		podCoverage := false
		if resource == "nodes" {
			var list corev1.NodeList
			err = c.client.get(ctx, path, query, "NodeList", &list)
			if err == nil && (list.ResourceVersion == "" || (page > 0 && list.ResourceVersion != listVersion)) {
				err = liveFailure("list resourceVersion is missing or changed")
			}
			if err == nil {
				version, next = list.ResourceVersion, list.Continue
				decoded = true
				for _, n := range list.Items {
					if ctx.Err() != nil {
						err = e.Wrap(e.CodeTimeout, ctx.Err(), "observation: node projection interrupted")
						break
					}
					node := Node{Name: n.Name, UID: string(n.UID), OS: n.Status.NodeInfo.OperatingSystem, Architecture: n.Status.NodeInfo.Architecture}
					if node.Name == "" {
						err = liveFailure("node name is missing")
						break
					}
					if node.UID == "" {
						err = liveFailure("node UID is missing")
						break
					}
					if !liveFields(node.Name, node.UID, node.OS, node.Architecture) {
						err = liveFailure("node field exceeds limit")
						break
					}
					if c.conflictedNodes[node.Name] {
						continue
					}
					if old, ok := c.nodes[node.Name]; ok && old != node {
						delete(c.nodes, node.Name)
						c.conflictedNodes[node.Name] = true
						conflicted = true
						c.fail(liveFailure("conflicting duplicate node identity"), gapLiveRead, "nodes")
						continue
					}
					c.nodes[node.Name] = node
				}
			}
		} else {
			var list corev1.PodList
			err = c.client.get(ctx, path, query, "PodList", &list)
			if err == nil && (list.ResourceVersion == "" || (page > 0 && list.ResourceVersion != listVersion)) {
				err = liveFailure("list resourceVersion is missing or changed")
			}
			if err == nil {
				version, next = list.ResourceVersion, list.Continue
				decoded = true
				for _, pod := range list.Items {
					if pod.Namespace != namespace {
						err = liveFailure("foreign namespace in Pod list")
						break
					}
				}
				if err == nil {
					podCoverage = len(list.Items) == 0
					for _, pod := range list.Items {
						if !selector.Matches(labels.Set(pod.Labels)) {
							err = liveFailure("Pod does not match frozen selector")
							break
						}
						if err = c.projectPod(ctx, pod); err != nil {
							// A Pod can retain earlier valid rows before a later
							// container fails; tombstones alone are not facts.
							for _, row := range c.rows {
								if row.Namespace == pod.Namespace && row.Pod == pod.Name && row.PodUID == string(pod.UID) {
									podCoverage = true
									break
								}
							}
							break
						}
						podCoverage = true
					}
				}
			}
		}
		if decoded && liveFields(version, next) {
			if podCoverage {
				c.podPages++
			}
			c.s.Live.Lists[index].Pages++
			c.s.Live.Lists[index].ResourceVersions = append(c.s.Live.Lists[index].ResourceVersions, version)
		}
		if err != nil {
			c.fail(err, gapLiveRead, target)
			return
		}
		if !liveFields(version, next) {
			c.fail(liveFailure("list metadata exceeds limit"), gapLiveRead, target)
			return
		}
		listVersion = version
		if next == "" {
			for pod := range c.conflictedPods {
				if resource == "pods" && pod[0] == namespace {
					conflicted = true
				}
			}
			// Row conflicts tombstone only the disputed container, retaining
			// unrelated rows. They still prevent successful list projection.
			for key, row := range c.rows {
				if resource == "pods" && key[0] == namespace && row == (ContainerImage{}) {
					conflicted = true
				}
			}
			c.s.Live.Lists[index].Complete = !conflicted
			if resource == "nodes" {
				c.nodesComplete = true
			}
			return
		}
		if seen[next] {
			c.fail(liveFailure("repeated continue token"), gapLiveRead, target)
			return
		}
		seen[next] = true
		token = next
	}
}

func (c *liveCapture) projectPod(ctx context.Context, p corev1.Pod) error {
	if p.Name == "" || p.UID == "" || len(p.Spec.Containers) == 0 {
		return liveFailure("Pod identity or regular containers are missing")
	}
	if !liveFields(p.Namespace, string(p.UID)) {
		return liveFailure("Pod identity field exceeds limit")
	}
	if c.selectorFacts == nil {
		c.selectorFacts = map[PodSelectorMatch]bool{}
	}
	for _, raw := range c.selectors {
		if raw == "" {
			continue
		}
		selector, err := labels.Parse(raw)
		if err != nil {
			return liveFailure("invalid comparison selector")
		}
		fact := PodSelectorMatch{Namespace: p.Namespace, PodUID: string(p.UID), Selector: raw, Matched: selector.Matches(labels.Set(p.Labels))}
		if !c.selectorFacts[fact] {
			c.selectorFacts[fact] = true
			c.s.Live.SelectorMatches = append(c.s.Live.SelectorMatches, fact)
		}
	}
	var node Node
	if p.Spec.NodeName != "" {
		node = c.nodes[p.Spec.NodeName]
	}
	if p.Spec.NodeName != "" && node.Name == "" {
		node.Name = p.Spec.NodeName
		if c.nodesComplete && !c.conflictedNodes[p.Spec.NodeName] {
			c.fail(liveFailure("scheduled node is missing"), gapNodeMissing, "scheduled node absent from observed Nodes")
		}
	}
	groups := []struct {
		kind     ContainerType
		specs    []corev1.Container
		statuses []corev1.ContainerStatus
	}{
		{ContainerRegular, p.Spec.Containers, p.Status.ContainerStatuses},
		{ContainerInit, p.Spec.InitContainers, p.Status.InitContainerStatuses},
		{ContainerEphemeral, nil, p.Status.EphemeralContainerStatuses},
	}
	for _, ephemeral := range p.Spec.EphemeralContainers {
		groups[2].specs = append(groups[2].specs, corev1.Container{Name: ephemeral.Name, Image: ephemeral.Image})
	}
	podKey := [3]string{p.Namespace, p.Name, string(p.UID)}
	if c.conflictedPods[podKey] {
		return nil
	}
	if previous, ok := c.podContainers[podKey]; ok {
		identities := map[[2]string]bool{}
		conflict := false
		for _, group := range groups {
			for _, spec := range group.specs {
				identity := [2]string{string(group.kind), spec.Name}
				if !previous[identity] {
					conflict = true
					break
				}
				identities[identity] = true
			}
			if conflict {
				break
			}
		}
		if conflict || len(identities) != len(previous) {
			if c.conflictedPods == nil {
				c.conflictedPods = map[[3]string]bool{}
			}
			c.conflictedPods[podKey] = true
			for key := range c.rows {
				if [3]string{key[0], key[1], key[2]} == podKey {
					c.rows[key] = ContainerImage{}
				}
			}
			c.fail(liveFailure("conflicting duplicate Pod container set"), gapLiveRead, "namespace "+p.Namespace)
			return nil
		}
	}
	names := make(map[string]int)
	for _, group := range groups {
		for _, spec := range group.specs {
			if ctx.Err() != nil {
				return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: projection interrupted")
			}
			if spec.Name != "" {
				names[spec.Name]++
			}
		}
	}
	// Tombstone every duplicated name before projection can stop at the first error.
	// Invalidate existing rows first, even if reserving new tombstones will hit
	// the cap. A budget refusal must not leave disputed identities retained.
	for key := range c.rows {
		if key[0] == p.Namespace && key[1] == p.Name && key[2] == string(p.UID) && names[key[4]] > 1 {
			c.rows[key] = ContainerImage{}
		}
	}
	for name, count := range names {
		if count > 1 {
			for _, group := range groups {
				key := [5]string{p.Namespace, p.Name, string(p.UID), string(group.kind), name}
				if _, exists := c.rows[key]; !exists && len(c.rows) >= MaxContainers {
					return newLiveBudgetError("containers")
				}
				c.rows[key] = ContainerImage{}
			}
		}
	}
	seen := make(map[string]bool)
	for _, group := range groups {
		type match struct {
			count   int
			imageID string
		}
		statuses := make(map[string]match, len(group.statuses))
		for _, status := range group.statuses {
			if ctx.Err() != nil {
				return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: status projection interrupted")
			}
			m := statuses[status.Name]
			m.count++
			m.imageID = status.ImageID
			statuses[status.Name] = m
		}
		for _, spec := range group.specs {
			if ctx.Err() != nil {
				return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: projection interrupted")
			}
			if spec.Name != "" && seen[spec.Name] {
				return liveFailure("duplicate container key within Pod")
			}
			if spec.Name == "" || spec.Image == "" {
				return liveFailure("container name or requested image is missing")
			}
			seen[spec.Name] = true
			row := ContainerImage{Namespace: p.Namespace, Pod: p.Name, PodUID: string(p.UID), ContainerType: group.kind, Container: spec.Name, RequestedImage: spec.Image, Node: node, Status: RowStatusMissing}
			m := statuses[spec.Name]
			matches, imageID := m.count, m.imageID
			switch {
			case matches > 1:
				row.Status = RowStatusAmbiguous
			case matches == 1 && imageID == "":
				row.Status = RowImageIDMissing
			case matches == 1:
				row.Status = RowObserved
				row.RuntimeImageID = imageID
				if !isBareImageID(imageID) {
					row.Digest = observedImageDigest(imageID)
				}
			}
			if !liveFields(row.Namespace, row.Pod, row.PodUID, row.Container, row.RequestedImage, row.RuntimeImageID, node.Name, node.UID, node.OS, node.Architecture) {
				return liveFailure("container field exceeds limit")
			}
			key := [5]string{row.Namespace, row.Pod, row.PodUID, string(row.ContainerType), row.Container}
			if old, ok := c.rows[key]; ok {
				if old == (ContainerImage{}) {
					continue
				}
				if old != row {
					// Keep the key as a tombstone so later pages cannot restore it.
					c.rows[key] = ContainerImage{}
					c.fail(liveFailure("conflicting duplicate container row"), gapLiveRead, "namespace "+p.Namespace)
				}
				continue
			}
			if len(c.rows) >= MaxContainers {
				return newLiveBudgetError("containers")
			}
			c.rows[key] = row
		}
	}
	if c.podContainers == nil {
		c.podContainers = map[[3]string]map[[2]string]bool{}
	}
	identities := map[[2]string]bool{}
	for _, group := range groups {
		for _, spec := range group.specs {
			identities[[2]string{string(group.kind), spec.Name}] = true
		}
	}
	c.podContainers[podKey] = identities
	return nil
}

// Proposal: bracket Pod reads with Node lists. This detects identity changes;
// it does not establish an atomic snapshot across Kubernetes resources.
func (c *liveCapture) recheckNodes(ctx context.Context) {
	check := &liveCapture{s: c.s, client: c.client, nodes: map[string]Node{}, conflictedNodes: map[string]bool{}}
	check.list(ctx, "nodes", "")
	if check.cause != nil {
		c.fail(check.cause, gapLiveRead, "node identity recheck")
	}
	changed := map[string]bool{}
	for name, node := range c.nodes {
		if check.nodesComplete && check.nodes[name] == node {
			continue
		}
		changed[name] = true
		if check.cause == nil {
			c.fail(liveFailure("node identity changed or is missing"), gapNodeIdentityChanged, "node identity changed or is missing")
		} else {
			c.gap(gapNodeIdentityChanged, "node identity could not be rechecked")
		}
	}
	for key, row := range c.rows {
		if changed[row.Node.Name] {
			row.Node = Node{Name: row.Node.Name}
			c.rows[key] = row
		}
	}
}

func (c *liveCapture) finish(ctx context.Context, now func() time.Time) (*Snapshot, error) {
	t := now().UTC()
	c.s.CapturedAt = &t
	c.s.Live.DroppedWarnings = c.client.warnings.Load()
	for _, row := range c.rows {
		if row != (ContainerImage{}) {
			c.s.Containers = append(c.s.Containers, row)
			if row.Status != RowObserved {
				c.gap(GapRuntimeIdentityAbsent, runtimeIdentityAbsentDetail)
			} else if row.Digest == "" {
				c.gap(GapRuntimeDigestAbsent, runtimeDigestAbsentDetail)
			}
		}
	}
	for _, n := range c.nodes {
		c.s.Live.Nodes = append(c.s.Live.Nodes, n)
	}
	slices.SortFunc(c.s.Live.Nodes, func(a, b Node) int { return strings.Compare(a.Name, b.Name) })
	sortContainers(c.s.Containers)
	slices.SortFunc(c.s.Live.SelectorMatches, func(a, b PodSelectorMatch) int {
		for _, v := range []int{strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.PodUID, b.PodUID), strings.Compare(a.Selector, b.Selector)} {
			if v != 0 {
				return v
			}
		}
		if a.Matched == b.Matched {
			return 0
		}
		if a.Matched {
			return 1
		}
		return -1
	})
	c.s.Live.SelectorMatches = slices.Compact(c.s.Live.SelectorMatches)
	compareGaps := func(a, b Gap) int {
		if v := strings.Compare(a.Code, b.Code); v != 0 {
			return v
		}
		return strings.Compare(a.Detail, b.Detail)
	}
	slices.SortFunc(c.s.Gaps, compareGaps)
	c.s.Gaps = slices.Compact(c.s.Gaps)
	if err := ctx.Err(); err != nil {
		c.fail(e.Wrap(e.CodeTimeout, err, "observation: collection interrupted"), gapLiveRead, "collection interrupted")
		// Insert the appended gap in order without another finalization sort.
		last := len(c.s.Gaps) - 1
		gap := c.s.Gaps[last]
		c.s.Gaps = c.s.Gaps[:last]
		if i, found := slices.BinarySearchFunc(c.s.Gaps, gap, compareGaps); !found {
			c.s.Gaps = slices.Insert(c.s.Gaps, i, gap)
		}
	}
	switch {
	case c.cause == nil:
		c.s.Coverage = CoverageComplete
	case c.unavailable:
		c.s.Coverage = CoverageUnavailable
	case c.podPages == 0:
		c.s.Coverage = CoverageUnavailable
	case c.limited:
		c.s.Coverage = CoverageLimited
	default:
		c.s.Coverage = CoveragePartial
	}
	return c.s, c.cause
}
