// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package conformance runs an explicitly requested, pinned upstream suite on an
// existing cluster. Its API observations describe what that cluster reported;
// they are not authenticated installed-byte or qualification receipts.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/kubeprofile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

const maxToolBytes = 256 << 20
const maxAPIBytes = 16 << 20
const maxDiagnosticBytes = 1 << 20

type Tool struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}
type Options struct {
	Hydrophone        ExecutableSelector              `json:"hydrophone"`
	Kubectl           ExecutableSelector              `json:"kubectl"`
	Kubeconfig        Tool                            `json:"kubeconfig"`
	Context           string                          `json:"context"`
	CNINamespace      string                          `json:"cniNamespace,omitempty"`
	CNISelector       string                          `json:"cniSelector"`
	Image             string                          `json:"-"`
	ConformanceImage  ImageSelector                   `json:"conformanceImage"`
	ImageVersion      string                          `json:"imageVersion"`
	BusyboxImage      string                          `json:"-"`
	Busybox           ImageSelector                   `json:"busybox"`
	SuiteName         string                          `json:"suiteName"`
	Role              string                          `json:"role"`
	WorkspaceRoot     string                          `json:"-"`
	Environment       []string                        `json:"environment"`
	RunTimeout        time.Duration                   `json:"-"`
	CommandTimeout    time.Duration                   `json:"-"`
	CleanupTimeout    time.Duration                   `json:"-"`
	StartupTimeout    time.Duration                   `json:"-"`
	DisposableCluster bool                            `json:"disposableCluster"`
	ToolArtifacts     *lifecycle.ArtifactCheckReceipt `json:"-"`
	Artifacts         *lifecycle.ArtifactCheckReceipt `json:"-"`
	Targets           []DeploymentTarget              `json:"targets"`
	localImageAliases map[string]string
	localDiagnostic   bool
}

type admitted struct {
	options             Options
	hydrophone, kubectl *heldfile.File
	kubeconfig          *kubeprofile.Admission
	kubeBytes           []byte
	native              nativeExecution
}

func failure(reason string) error { return e.New(e.CodeVerifyFailed, "conformance: %s", reason) }

// Capture cancellation keeps its lifecycle code and wrapped cause at every I/O boundary.
func captureFailure(ctx context.Context, err error, code e.Code, message string) error {
	if ctx != nil && ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, ctx.Err(), "%s", message)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return e.Wrap(e.CodeTimeout, err, "%s", message)
	}
	return e.Wrap(code, err, "%s", message)
}

// Darwin snapshots are restricted to captured local diagnostics. Published,
// signing and qualification execution retain Linux held-descriptor admission.
func requireExecutionSupport(local bool) error {
	if local && runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		return nil
	}
	return heldfile.RequireExecutableSupport()
}

func capability(err error) error {
	return e.Wrap(e.CodeEngineCapability, err, "conformance requires held Linux executable support")
}
func admit(ctx context.Context, o Options) (*admitted, error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "conformance requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "conformance canceled before admission")
	}
	validated, err := validateOptions(o)
	if err != nil {
		return nil, err
	}
	o = validated
	if err = requireExecutionSupport(o.localDiagnostic); err != nil {
		return nil, capability(err)
	}
	a := &admitted{options: o}
	complete := false
	defer func() {
		if !complete {
			a.close()
		}
	}()
	a.kubeconfig, err = kubeprofile.Admit(ctx, o.Kubeconfig.Path, o.Kubeconfig.Digest, o.Context)
	if err != nil {
		return nil, kubeconfigAdmissionFailure(ctx, err)
	}
	a.kubeBytes = a.kubeconfig.Bytes()
	if ctx.Err() != nil {
		return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "conformance canceled after capture")
	}
	complete = true
	return a, nil
}

func (a *admitted) close() {
	for _, f := range []*heldfile.File{a.hydrophone, a.kubectl} {
		if f != nil {
			_ = f.Close()
		}
	}
	_ = a.kubeconfig.Close()
}

func (a *admitted) closeNative() error { return a.native.close() }

// Keep conformance's existing codes and messages at each admission boundary.
func kubeconfigAdmissionFailure(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var admission *kubeprofile.AdmissionError
	if errors.As(err, &admission) {
		switch admission.Stage {
		case kubeprofile.StageOpen:
			return captureFailure(ctx, kubeconfigFailure(admission.Err), e.CodeUnpinnedInput, "holding private kubeconfig")
		case kubeprofile.StageRead:
			return captureFailure(ctx, admission.Err, e.CodeVerifyFailed, "reading held kubeconfig")
		case kubeprofile.StageProfile:
			return kubeconfigFailure(admission.Err)
		}
	}
	return captureFailure(ctx, err, e.CodeVerifyFailed, "reading held kubeconfig")
}

func kubeconfigFailure(err error) error {
	var refusal *kubeprofile.Refusal
	if errors.As(err, &refusal) {
		if refusal == kubeprofile.ErrUnsupportedPlatform {
			return e.New(e.CodeEngineCapability, "%s", refusal.Reason)
		}
		return failure(refusal.Reason)
	}
	return err
}

func decodeAPI(raw []byte, out any) error {
	if len(raw) == 0 || len(raw) > maxAPIBytes {
		return failure("cluster API response byte budget")
	}
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return failure("ambiguous cluster API JSON")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return failure("invalid cluster API JSON")
	}
	return nil
}

func validateOptions(o Options) (Options, error) {
	if err := validateTargetShape(o.Targets); err != nil {
		return Options{}, err
	}
	o.Targets = append([]DeploymentTarget(nil), o.Targets...)
	if o.Role != "local" {
		return Options{}, e.New(e.CodeEngineCapability, "conformance execution is admitted only for local diagnostic clusters; upstream name-based automatic cleanup prevents site and tenant admission")
	}
	if !o.DisposableCluster {
		return Options{}, e.New(e.CodeUsage, "conformance requires explicit disposable-cluster acknowledgement")
	}
	if len(o.Environment) != 0 {
		return Options{}, e.New(e.CodeUnsupported, "conformance profile does not admit caller environment overrides; configure the supported tool flags and embedded kubeconfig")
	}
	if !safetext.Valid(o.SuiteName, 256, false) || strings.TrimSpace(o.SuiteName) != o.SuiteName || !safetext.Valid(o.WorkspaceRoot, 4096, false) {
		return Options{}, e.New(e.CodeUsage, "conformance requires named suite and private workspace root")
	}
	if o.CNINamespace == "" {
		o.CNINamespace = "kube-system"
	}
	if !safetext.Valid(o.CNINamespace, 256, false) || strings.ContainsAny(o.CNINamespace, "/ \t") {
		return Options{}, e.New(e.CodeUsage, "conformance requires a valid explicit CNI namespace")
	}
	if o.Context == "" || len(o.Context) > 4096 || strings.ContainsAny(o.Context, "\x00\r\n") || o.CNISelector == "" || len(o.CNISelector) > 4096 || strings.ContainsAny(o.CNISelector, "\x00\r\n") {
		return Options{}, e.New(e.CodeUsage, "conformance: explicit private context and CNI selector required")
	}
	if o.StartupTimeout == 0 {
		o.StartupTimeout = 5 * time.Minute
	}
	if o.StartupTimeout <= 0 || o.StartupTimeout > 12*time.Hour {
		return Options{}, e.New(e.CodeUsage, "conformance: startup timeout must be positive and at most 12 hours")
	}
	if o.RunTimeout <= 0 || o.RunTimeout > 12*time.Hour || o.CommandTimeout <= 0 || o.CommandTimeout > 5*time.Minute || o.CleanupTimeout <= 0 || o.CleanupTimeout > 10*time.Minute {
		return Options{}, e.New(e.CodeUsage, "conformance: positive bounded timeouts required")
	}
	if o.Kubeconfig.Path == "" || !canonical.IsDigest(o.Kubeconfig.Digest) {
		return Options{}, e.New(e.CodeUnpinnedInput, "conformance requires an exact kubeconfig access pin")
	}
	for _, selector := range []ExecutableSelector{o.Hydrophone, o.Kubectl} {
		if err := validateExecutableSelectorFor(selector, o.localDiagnostic); err != nil {
			return Options{}, err
		}
	}
	for _, selector := range []ImageSelector{o.ConformanceImage, o.Busybox} {
		if err := validateImageSelector(selector); err != nil {
			return Options{}, err
		}
	}
	version, err := semver.StrictNewVersion(strings.TrimPrefix(o.ImageVersion, "v"))
	if err != nil || version.Prerelease() != "" || version.Metadata() != "" {
		return Options{}, e.New(e.CodeUsage, "conformance: stable declared image version required")
	}

	return o, nil
}
