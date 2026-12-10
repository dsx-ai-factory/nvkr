// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/containerruntime"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/ociclosure"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// ProducedRuntime retains a concrete native producer's OCI archive and its
// original production receipt. No image ID, pathname or serialized record can
// construct this capability. Copies share revocation. It grants neither
// qualification nor publication authority.
type ProducedRuntime struct{ state *producedRuntimeState }

type producedRuntimeState struct {
	mu                                                 sync.Mutex
	archive                                            *heldfile.File
	prepared                                           *PreparedImage
	receipt                                            producedExecutableReceipt
	buildDigest, component, platform, manifest, config string
}

// ProducedRuntimeBinding is descriptive and cannot restore a capability.
type ProducedRuntimeBinding struct {
	BuildDigest    string `json:"buildDigest"`
	Component      string `json:"component"`
	Platform       string `json:"platform"`
	ArchiveDigest  string `json:"archiveDigest"`
	ManifestDigest string `json:"manifestDigest"`
	ConfigDigest   string `json:"configDigest"`
	TerminalDigest string `json:"terminalDigest"`
}

// ValidateProducedRuntimeProducer admits only source-built OCI exports. A
// prebuilt image, an absent producer or a substituted graph fails before work.
func ValidateProducedRuntimeProducer(graph *ir.Graph, buildDigest, component string) error {
	_, err := selectProducedRuntime(graph, buildDigest, component)
	return err
}

func selectProducedRuntime(graph *ir.Graph, buildDigest, component string) (*ir.Node, error) {
	if err := validateProducedExecutableGraph(graph, buildDigest); err != nil {
		return nil, err
	}
	var selected *ir.Node
	for i := range graph.Nodes {
		node := &graph.Nodes[i]
		if node.Component != component || node.Kind == ir.KindFetch || node.Kind == ir.KindVerify {
			continue
		}
		if selected != nil || node.Kind != ir.KindBuild || node.OutputType != "oci-image" ||
			(node.BuilderType != ir.BuilderOCIHermetic && node.BuilderType != ir.BuilderBuildKit) {
			return nil, e.New(e.CodeEngineCapability, "runtime requires one source-built OCI export")
		}
		selected = node
	}
	if selected == nil {
		return nil, e.New(e.CodeEngineCapability, "runtime producer %q is absent", component)
	}
	return selected, nil
}

// ExecuteProducedRuntime is the only issuing boundary. It executes the exact
// admitted graph producer, then captures and authenticates its complete native
// OCI export. The Run retains the receipt until every consumer has finished.
func (l Local) ExecuteProducedRuntime(graph *ir.Graph, buildDigest, component string, opts RunOptions) (*ArtifactResult, *ProducedRuntime, error) {
	if err := requireRunContext(opts.Ctx, "runtime production"); err != nil {
		return nil, nil, err
	}
	producer, err := selectProducedRuntime(graph, buildDigest, component)
	if err != nil {
		return nil, nil, err
	}
	if !opts.Launch || opts.DryRun || opts.Package || runtime.GOOS != "linux" || graph.Platform != "linux/"+runtime.GOARCH {
		return nil, nil, e.New(e.CodeEngineCapability, "runtime production requires launched native Linux execution")
	}
	result, err := l.ExecNode(*producer, opts)
	if err != nil {
		return nil, nil, err
	}
	if result == nil {
		return nil, nil, e.New(e.CodeVerifyFailed, "runtime producer returned no result")
	}
	produced, err := captureProducedRuntime(opts.Ctx, buildDigest, *producer, *result, withDefaults(opts))
	if err != nil {
		return nil, nil, err
	}
	return result, produced, nil
}

func captureProducedRuntime(ctx context.Context, buildDigest string, producer ir.Node, result ArtifactResult, opts RunOptions) (*ProducedRuntime, error) {
	if err := requireRunContext(ctx, "runtime capture"); err != nil {
		return nil, err
	}
	if _, err := authenticateConsumedResultMetadata(producer, result); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "holding produced runtime")
	}
	root, relative, err := producedExecutableLocation(producer, result, opts)
	if err != nil {
		return nil, err
	}
	source, info, err := openRegularBeneath(root, relative)
	if err != nil {
		return nil, mapCancellation(ctx, e.Wrap(e.CodeVerifyFailed, err, "opening produced runtime"), "opening produced runtime")
	}
	defer source.Close()
	// Enforce the archive bound before receipt capture hashes the producer file.
	if info.Size() < 0 || info.Size() > ociclosure.MaxRuntimeArchiveBytes {
		return nil, e.Wrap(e.CodeVerifyFailed, heldfile.ErrTooLarge, "produced runtime size %d bytes exceeds its %d-byte bound", info.Size(), ociclosure.MaxRuntimeArchiveBytes)
	}
	archive, err := heldfile.FromReaderContext(ctx, source, heldfile.Options{Label: "produced runtime", MaxBytes: ociclosure.MaxRuntimeArchiveBytes, ExpectedDigest: result.SHA256})
	if err != nil {
		return nil, mapCancellation(ctx, e.Wrap(e.CodeVerifyFailed, err, "holding produced runtime"), "holding produced runtime")
	}
	accepted := false
	defer func() {
		if !accepted {
			_ = archive.Close()
		}
	}()
	receipt, err := captureBoundedProducedExecutableReceipt(ctx, buildDigest, producer, result, opts, ociclosure.MaxRuntimeArchiveBytes)
	if err != nil {
		return nil, err
	}
	image, err := ociclosure.InspectRuntimeArchive(ctx, io.NewSectionReader(archive, 0, archive.Size()), producer.Platform)
	if err != nil {
		return nil, err
	}
	if err := receipt.require(ctx); err != nil {
		return nil, err
	}
	accepted = true
	return &ProducedRuntime{state: &producedRuntimeState{archive: archive, receipt: receipt, buildDigest: buildDigest,
		component: producer.Component, platform: producer.Platform, manifest: image.Manifest, config: image.Config}}, nil
}

func (produced *ProducedRuntime) BindingContext(ctx context.Context) (ProducedRuntimeBinding, error) {
	if err := requireRunContext(ctx, "produced runtime binding"); err != nil {
		return ProducedRuntimeBinding{}, err
	}
	if produced == nil || produced.state == nil {
		return ProducedRuntimeBinding{}, e.New(e.CodeVerifyFailed, "produced runtime receipt is absent")
	}
	s := produced.state
	if err := lockDiskInspection(ctx, &s.mu); err != nil {
		return ProducedRuntimeBinding{}, err
	}
	defer s.mu.Unlock()
	if err := s.require(ctx); err != nil {
		return ProducedRuntimeBinding{}, err
	}
	return ProducedRuntimeBinding{BuildDigest: s.buildDigest, Component: s.component, Platform: s.platform,
		ArchiveDigest: s.archive.Digest(), ManifestDigest: s.manifest, ConfigDigest: s.config, TerminalDigest: s.receipt.binding}, nil
}

func (s *producedRuntimeState) require(ctx context.Context) error {
	if s.archive == nil {
		return e.New(e.CodeVerifyFailed, "produced runtime receipt is closed")
	}
	if err := s.receipt.require(ctx); err != nil {
		return err
	}
	if err := s.archive.AssertUnchangedContext(ctx); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "produced runtime archive changed")
	}
	return nil
}

// prepare loads only held production bytes, never a reference supplied by the
// caller. Runtime inspection binds the exact config (including layer diff IDs)
// and native platform. Consumers reauthenticate this receipt before every use.
func (produced *ProducedRuntime) prepare(ctx context.Context, runtimeBinary, buildDigest, component, platform string) (*PreparedImage, error) {
	if err := requireRunContext(ctx, "produced runtime preparation"); err != nil {
		return nil, err
	}
	if err := containerruntime.Validate(containerruntime.Default(runtimeBinary)); err != nil {
		return nil, e.New(e.CodeEngineCapability, "runtime preparation requires Docker or Podman")
	}
	if produced == nil || produced.state == nil {
		return nil, e.New(e.CodeVerifyFailed, "produced runtime receipt is absent")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	s := produced.state
	if err := lockDiskInspection(ctx, &s.mu); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	if s.buildDigest != buildDigest || s.component != component || s.platform != platform {
		return nil, e.New(e.CodeVerifyFailed, "runtime receipt differs from selected producer")
	}
	if runtime.GOOS != "linux" || platform != "linux/"+runtime.GOARCH {
		return nil, e.New(e.CodeEngineCapability, "runtime consumption requires its native Linux host")
	}
	if err := s.require(ctx); err != nil {
		return nil, err
	}
	if s.prepared != nil {
		if err := s.prepared.RequireFor(ctx, runtimeBinary, s.prepared.subject, s.platform); err != nil {
			return nil, err
		}
		return s.prepared, nil
	}
	opts := withDefaults(RunOptions{Ctx: ctx, Runtime: runtimeBinary})
	ociLoaded := true
	if ociErr := loadProducedRuntimeArchive(ctx, opts, io.NewSectionReader(s.archive, 0, s.archive.Size()), "OCI"); ociErr != nil {
		var refused *exec.ExitError
		if ctx.Err() != nil || !errors.As(ociErr, &refused) {
			return nil, ociErr
		}
		// Classic stores reject OCI archives. Derive a Docker transport only
		// after that refusal, retaining the original production receipt.
		if err := s.require(ctx); err != nil {
			return nil, err
		}
		transport, image, err := ociclosure.DockerRuntimeArchive(ctx, io.NewSectionReader(s.archive, 0, s.archive.Size()), s.platform)
		if err != nil {
			return nil, err
		}
		if image.Manifest != s.manifest || image.Config != s.config {
			return nil, e.New(e.CodeVerifyFailed, "runtime load transport differs from the held production")
		}
		if err := s.require(ctx); err != nil {
			return nil, err
		}
		if err := loadProducedRuntimeArchive(ctx, opts, bytes.NewReader(transport), "Docker fallback"); err != nil {
			return nil, mapCancellation(ctx, errors.Join(ociErr, err), "loading produced runtime")
		}
		ociLoaded = false
	}
	if err := s.require(ctx); err != nil {
		return nil, err
	}
	prepared, err := PrepareContainerImage(ctx, opts.Runtime, s.config, s.platform, ImagePreparedOnly)
	// OCI-capable stores may address the unchanged image by its original
	// manifest, which binds the verified config descriptor and layer closure.
	// Derived Docker imports must resolve the original config, never a
	// daemon-synthesized manifest. An observed mismatch never retries.
	if ociLoaded && errors.Is(err, errPreparedImageUnavailable) {
		prepared, err = PrepareContainerImage(ctx, opts.Runtime, s.manifest, s.platform, ImagePreparedOnly)
	}
	if err != nil {
		return nil, err
	}
	s.prepared = prepared
	return prepared, nil
}

func loadProducedRuntimeArchive(ctx context.Context, opts RunOptions, archive io.Reader, transport string) error {
	cmd := execCmd(opts, opts.Runtime, "load")
	cmd.Stdin = archive
	var diagnostic containerPlatformBuffer
	cmd.Stdout, cmd.Stderr = io.Discard, &diagnostic
	if err := runOwnedCommand(ctx, cmd); err != nil {
		// Bound raw stderr bytes; quoted diagnostics can expand escape sequences.
		prefix := diagnostic.buffer.Bytes()
		truncated := diagnostic.overflow || len(prefix) > 8<<10
		prefix = prefix[:min(len(prefix), 8<<10)]
		return mapCancellation(ctx, e.Wrap(e.CodeEngineCapability, err,
			"loading produced runtime %s (stderr prefix, truncated=%t): %q", transport, truncated, prefix), "loading produced runtime")
	}
	return nil
}

func (produced *ProducedRuntime) Close() error {
	if produced == nil || produced.state == nil {
		return nil
	}
	s := produced.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.archive == nil {
		return nil
	}
	err := s.archive.Close()
	s.archive = nil
	return err
}

func prepareProducedRuntime(node ir.Node, opts RunOptions) (*PreparedImage, error) {
	if opts.Package {
		return nil, e.New(e.CodeEngineCapability, "Run-built runtime consumers require separate factory packaging")
	}
	producer := node.ToolchainProducer
	if producer == nil || opts.RuntimeTool == nil || opts.ImageAccess != "" || opts.DryRun {
		return nil, e.New(e.CodeEngineCapability, "produced runtime requires original production and no image override")
	}
	return opts.RuntimeTool.prepare(opts.ctx(), opts.Runtime, producer.BuildDigest, producer.Component, producer.Platform)
}

// AuthenticateResultContext rejects substituted recorded production metadata.
func (produced *ProducedRuntime) AuthenticateResultContext(ctx context.Context, result ArtifactResult) error {
	if _, err := produced.BindingContext(ctx); err != nil {
		return err
	}
	s := produced.state
	if err := lockDiskInspection(ctx, &s.mu); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if err := s.require(ctx); err != nil {
		return err
	}
	want, err := canonical.Marshal(s.receipt.result)
	if err != nil {
		return err
	}
	got, err := canonical.Marshal(result)
	if err != nil {
		return err
	}
	if !bytes.Equal(want, got) {
		return e.New(e.CodeVerifyFailed, "runtime result differs from original production")
	}
	return nil
}
