// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	jsonserializer "k8s.io/apimachinery/pkg/runtime/serializer/json"
	kubejson "k8s.io/apimachinery/pkg/util/json"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"
	"k8s.io/klog/v2"
	"sigs.k8s.io/yaml"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// liveKubeconfig mirrors kubeprofile's narrow schema. Only admitted bytes reach it.
// sigs.k8s.io/yaml owns strict kubeconfig decoding, not clientcmd or ambient state.
type liveKubeconfig struct {
	APIVersion  string          `json:"apiVersion"`
	Kind        string          `json:"kind"`
	Current     string          `json:"current-context"`
	Preferences json.RawMessage `json:"preferences"`
	Clusters    []struct {
		Name    string `json:"name"`
		Cluster struct {
			Server  string `json:"server"`
			CA      string `json:"certificate-authority-data"`
			TLSName string `json:"tls-server-name"`
		} `json:"cluster"`
	} `json:"clusters"`
	Users []struct {
		Name string `json:"name"`
		User struct {
			Token       string `json:"token"`
			Certificate string `json:"client-certificate-data"`
			Key         string `json:"client-key-data"`
		} `json:"user"`
	} `json:"users"`
	Contexts []struct {
		Name    string `json:"name"`
		Context struct {
			Cluster   string `json:"cluster"`
			User      string `json:"user"`
			Namespace string `json:"namespace"`
		} `json:"context"`
	} `json:"contexts"`
}

type liveClient struct {
	rest      *rest.RESTClient
	backoff   rest.BackoffManagerWithContext
	transport *http.Transport
	guard     *liveRoundTripper
	warnings  *warningCount
	budgets   LiveBudgets
}

type warningCount struct{ atomic.Int64 }

func (w *warningCount) HandleWarningHeader(_ int, _, _ string) { w.Add(1) }

func newLiveClient(raw []byte, scope LiveScope, budgets LiveBudgets) (*liveClient, error) {
	invalid := func() (*liveClient, error) {
		return nil, e.New(e.CodeVerifyFailed, "observation: unusable admitted Kubernetes TLS configuration")
	}
	var config liveKubeconfig
	if err := yaml.UnmarshalStrict(raw, &config); err != nil {
		return invalid()
	}
	if len(config.Clusters) != 1 || len(config.Users) != 1 {
		return invalid()
	}
	cluster, user := config.Clusters[0].Cluster, config.Users[0].User
	target, err := url.Parse(cluster.Server)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || strings.Contains(cluster.Server, "#") || !liveSafePath(target) {
		return invalid()
	}
	ca, err := base64.StdEncoding.DecodeString(cluster.CA)
	if err != nil {
		return invalid()
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return invalid()
	}
	tlsConfig := &tls.Config{RootCAs: roots, ServerName: cluster.TLSName, MinVersion: tls.VersionTLS12}
	if user.Certificate != "" || user.Key != "" {
		certPEM, err := base64.StdEncoding.DecodeString(user.Certificate)
		if err != nil {
			return invalid()
		}
		keyPEM, err := base64.StdEncoding.DecodeString(user.Key)
		if err != nil {
			return invalid()
		}
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return invalid()
		}
		tlsConfig.Certificates = []tls.Certificate{cert}
	}
	// ADR-29: "trusts only the embedded CA, refuses redirects".
	transport := &http.Transport{
		Proxy: nil, TLSClientConfig: tlsConfig,
		// A fresh connection per attempt prevents transport-internal GET replays.
		DisableKeepAlives: true, DisableCompression: true,
		// Proposal: headers have a fixed 64 KiB ceiling, separate from body bytes.
		MaxResponseHeaderBytes: 64 << 10,
		DialContext:            (&net.Dialer{Timeout: budgets.Timeout}).DialContext,
		TLSHandshakeTimeout:    budgets.Timeout, ResponseHeaderTimeout: budgets.Timeout,
	}
	warnings := &warningCount{}
	guard := &liveRoundTripper{base: transport, host: target.Host, prefix: strings.TrimRight(target.Path, "/"), scope: scope, budgets: budgets, token: user.Token, warnings: warnings}
	httpClient := &http.Client{Transport: guard, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return liveFailure("redirect refused") }}
	scheme := runtime.NewScheme()
	serializer := jsonserializer.NewSerializerWithOptions(jsonserializer.DefaultMetaFactory, scheme, scheme, jsonserializer.SerializerOptions{})
	cfg := &rest.Config{
		Host: cluster.Server, APIPath: "/api",
		ContentConfig: rest.ContentConfig{
			GroupVersion: &corev1.SchemeGroupVersion, ContentType: "application/json", AcceptContentTypes: "application/json",
			NegotiatedSerializer: runtime.NewSimpleNegotiatedSerializer(runtime.SerializerInfo{MediaType: "application/json", MediaTypeType: "application", MediaTypeSubType: "json", EncodesAsText: true, Serializer: serializer}),
		},
		RateLimiter: flowcontrol.NewFakeAlwaysRateLimiter(), WarningHandler: warnings,
	}
	client, err := rest.RESTClientForConfigAndClient(cfg, httpClient)
	if err != nil {
		transport.CloseIdleConnections()
		return invalid()
	}
	return &liveClient{rest: client, backoff: &rest.NoBackoff{}, transport: transport, guard: guard, warnings: warnings, budgets: budgets}, nil
}

func (c *liveClient) close()                          { c.transport.CloseIdleConnections() }
func (c *liveClient) pageSize() string                { return strconv.FormatInt(c.budgets.PageSize, 10) }
func (c *liveClient) ready(ctx context.Context) error { return c.guard.ready(ctx) }

// klog may ignore context loggers when an embedding host disables contextual
// logging. Refuse that configuration unless the effective logger discards all
// output; changing the host's global logger is outside this client's authority.
func liveLoggingContext(ctx context.Context) (context.Context, error) {
	ctx = klog.NewContext(ctx, logr.Discard())
	if !klog.FromContext(ctx).IsZero() {
		return nil, e.New(e.CodeEngineCapability, "observation: request-local log suppression is unavailable")
	}
	return ctx, nil
}

func (c *liveClient) get(ctx context.Context, path string, query map[string]string, kind string, out any) error {
	ctx, err := liveLoggingContext(ctx)
	if err != nil {
		return err
	}
	c.guard.mu.Lock()
	c.guard.status = 0
	c.guard.mu.Unlock()
	if err := c.ready(ctx); err != nil {
		return err
	}
	req := c.rest.Get().AbsPath(path).BackOffWithContext(c.backoff).MaxRetries(c.budgets.MaxRequests)
	for key, value := range query {
		req = req.Param(key, value)
	}
	req.SetHeader("Accept", "application/json")
	req.SetHeader("Content-Type", "application/json")
	// The transport owns content-type validation and request-local warnings.
	raw, err := req.DoRaw(ctx)
	if err != nil {
		// Retry-After can consume the deadline without another transport call.
		// Check spent budgets only for an interruption or an actual guard refusal.
		failure := c.guard.failed()
		if failure == nil && (ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			failure = c.guard.ready(ctx)
		}
		if failure != nil && !e.Retryable(failure) {
			return failure
		}
		var budget *liveBudgetError
		if errors.As(err, &budget) {
			return err
		}
		c.guard.mu.Lock()
		status := c.guard.status
		c.guard.mu.Unlock()
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return e.New(e.CodeObservationDenied, "observation: API read denied")
		case http.StatusNotFound:
			return e.New(e.CodeObservationNotFound, "observation: API resource not found")
		}
		var coded *e.Error
		if errors.As(err, &coded) {
			return coded
		}
		if ctx.Err() != nil {
			return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: live read interrupted")
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return e.New(e.CodeTimeout, "observation: live read timed out")
		}
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return e.New(e.CodeTimeout, "observation: live read timed out")
		}
		c.guard.mu.Lock()
		status = c.guard.status
		c.guard.mu.Unlock()
		if status >= 500 {
			return e.New(e.CodeUnavailable, "observation: API service unavailable")
		}
		if status >= 300 {
			return liveFailure("API read refused")
		}
		var certError *tls.CertificateVerificationError
		if errors.As(err, &certError) {
			return liveFailure("API TLS verification failed")
		}
		return e.New(e.CodeUnavailable, "observation: API connection interrupted")
	}
	c.guard.mu.Lock()
	status := c.guard.status
	c.guard.mu.Unlock()
	if status != http.StatusOK {
		return liveFailure("API read did not return 200")
	}
	// The transport has validated these exact bytes on every attempt.
	var head struct {
		APIVersion string          `json:"apiVersion"`
		Kind       string          `json:"kind"`
		Items      json.RawMessage `json:"items"`
	}
	if err = kubejson.Unmarshal(raw, &head); err != nil || head.Kind != kind || head.APIVersion != "v1" {
		return liveFailure("unexpected API response kind or version")
	}
	if kind != "Namespace" && (len(head.Items) == 0 || head.Items[0] != '[') {
		return liveFailure("API list has no items array")
	}
	if kind != "Namespace" {
		// Kubernetes may ignore the outgoing limit. Walk with the standard JSON
		// decoder before allocating full core objects (notably empty Pods).
		items := json.NewDecoder(bytes.NewReader(head.Items))
		if _, err = items.Token(); err != nil {
			return liveFailure("malformed API items")
		}
		for count := 0; items.More(); count++ {
			if count >= maxLivePageItems {
				return newLiveBudgetError("list items")
			}
			if ctx.Err() != nil {
				return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: list admission interrupted")
			}
			var item json.RawMessage
			if err = items.Decode(&item); err != nil {
				return liveFailure("malformed API item")
			}
		}
	}
	if err = kubejson.Unmarshal(raw, out); err != nil {
		return liveFailure("malformed API object")
	}
	if ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: response decoding interrupted")
	}
	return nil
}

type liveBudgetError struct{ error }

func newLiveBudgetError(which string) error {
	return &liveBudgetError{e.New(e.CodeObservationBudgetExceeded, "observation: %s budget exhausted", which)}
}
func (b *liveBudgetError) Unwrap() error { return b.error }

// liveRoundTripper sees every client-go attempt. Its underlying transport has
// keep-alives disabled, so it cannot replay a GET on a reused connection.
type liveRoundTripper struct {
	base     http.RoundTripper
	host     string
	prefix   string
	scope    LiveScope
	budgets  LiveBudgets
	token    string
	warnings *warningCount
	mu       sync.Mutex
	requests int
	bytes    int64
	failure  error
	status   int
}

func (g *liveRoundTripper) failed() error { g.mu.Lock(); defer g.mu.Unlock(); return g.failure }

func (g *liveRoundTripper) ready(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure != nil {
		return g.failure
	}
	if g.requests >= g.budgets.MaxRequests {
		return newLiveBudgetError("requests")
	}
	if g.bytes >= g.budgets.MaxBytes {
		g.failure = newLiveBudgetError("bytes")
		return g.failure
	}
	if ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, ctx.Err(), "observation: live read interrupted")
	}
	return nil
}

func liveSafePath(u *url.URL) bool {
	// Refuse encoded or repeated slashes and dot segments before matching the exact path.
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") || strings.Contains(u.Path, `\`) || strings.Contains(u.Path, "//") {
		return false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func (g *liveRoundTripper) allowed(req *http.Request) bool {
	u := req.URL
	if req.Method != http.MethodGet || u.Scheme != "https" || u.Host != g.host || u.User != nil || u.Fragment != "" || !liveSafePath(u) {
		return false
	}
	path, ok := strings.CutPrefix(u.Path, g.prefix)
	if !ok {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	if path == "/api/v1/namespaces/kube-system" {
		return u.RawQuery == ""
	}
	pods := false
	if path != "/api/v1/nodes" {
		for _, ns := range g.scope.Namespaces {
			if path == "/api/v1/namespaces/"+ns+"/pods" {
				pods = true
				break
			}
		}
		if !pods {
			return false
		}
	}
	for key, values := range q {
		if len(values) != 1 {
			return false
		}
		switch key {
		case "limit", "continue":
		case "labelSelector":
			if !pods || g.scope.PodLabelSelector == "" || values[0] != g.scope.PodLabelSelector {
				return false
			}
		default:
			return false
		}
	}
	limit, err := strconv.ParseInt(q.Get("limit"), 10, 64)
	if err != nil || limit <= 0 || limit > g.budgets.PageSize {
		return false
	}
	if pods && g.scope.PodLabelSelector != "" && q.Get("labelSelector") != g.scope.PodLabelSelector {
		return false
	}
	return true
}

func (g *liveRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if !g.allowed(req) {
		return nil, liveFailure("request is outside the frozen allowlist")
	}
	if err := g.ready(req.Context()); err != nil {
		return nil, err
	}
	g.mu.Lock()
	// Reserve atomically even if the transport is called concurrently.
	if g.requests >= g.budgets.MaxRequests {
		g.mu.Unlock()
		return nil, newLiveBudgetError("requests")
	}
	g.requests++
	g.status = 0
	g.mu.Unlock()
	wire := req.Clone(req.Context())
	if g.token != "" {
		wire.Header.Set("Authorization", "Bearer "+g.token)
	}
	resp, err := g.base.RoundTrip(wire)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.status = resp.StatusCode
	g.mu.Unlock()
	warnings, _ := utilnet.ParseWarningHeaders(resp.Header.Values("Warning"))
	for _, w := range warnings {
		g.warnings.HandleWarningHeader(w.Code, w.Agent, w.Text)
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		_ = resp.Body.Close()
		if resp.StatusCode >= http.StatusInternalServerError {
			return nil, errors.New("API response is not application/json")
		}
		return nil, liveFailure("API response is not application/json")
	}
	// Validate every attempt, including a response client-go will retry.
	body := &liveBody{ReadCloser: resp.Body, guard: g}
	raw, err := io.ReadAll(body)
	_ = body.Close()
	if err != nil {
		if (resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices) && g.failed() == nil {
			// Hide EOF from client-go so a refused read cannot be retried into
			// success. get maps this read's status after checking its deadline.
			err = errors.New("API response body interrupted")
		}
		return nil, err
	}
	if err = canonical.ValidateJSONDocument(raw); err != nil {
		return nil, liveFailure("malformed API JSON")
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp, nil
}

type liveBody struct {
	io.ReadCloser
	guard *liveRoundTripper
}

func (b *liveBody) Read(p []byte) (int, error) {
	g := b.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure != nil {
		return 0, g.failure
	}
	// Read at most one byte beyond the remaining budget to distinguish EOF
	// at the exact boundary from a body that exceeds the budget.
	remaining := g.budgets.MaxBytes - g.bytes
	if int64(len(p)) > remaining+1 {
		p = p[:remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	g.bytes += int64(n)
	if g.bytes > g.budgets.MaxBytes {
		g.failure = newLiveBudgetError("bytes")
		return n, g.failure
	}
	return n, err
}
