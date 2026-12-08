// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/ociclosure"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

const maxProducedImageBytes int64 = 4 << 30

// ProducedImage retains a same-process BuildKit result and its authenticated
// single-image closure. A path, digest or decoded result cannot issue this handle.
// Close revokes every shallow copy. Loading grants no release authorization.
type ProducedImage struct{ state *producedImageState }

type producedImageState struct {
	mu                                           sync.Mutex
	archive                                      *heldfile.File
	build, component, platform, manifest, config string
	loaded                                       *PreparedImage
	loadDiagnostic                               *producedDockerDiagnostic
	runtime                                      string
	result                                       []byte
}

// ProducedImageBinding is descriptive and cannot restore a ProducedImage.
type ProducedImageBinding struct {
	BuildDigest      string `json:"buildDigest"`
	Component        string `json:"component"`
	Platform         string `json:"platform"`
	ArchiveDigest    string `json:"archiveDigest"`
	ManifestDigest   string `json:"manifestDigest"`
	ConfigDigest     string `json:"configDigest"`
	LocalImageDigest string `json:"localImageDigest,omitempty"`
}

func (Local) ExecuteProducedImage(graph *ir.Graph, buildDigest, component string, opts RunOptions) (*ArtifactResult, *ProducedImage, error) {
	session, err := NewNodeSession(opts.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer session.Close()
	return session.ExecuteProducedImage(graph, buildDigest, component, opts)
}

// ExecuteProducedImage uses the existing rootless BuildKit handler. It admits
// the complete producer graph before work and captures only that invocation's
// observed archive, rather than accepting a pre-existing image as a runtime.
func (session *NodeSession) ExecuteProducedImage(graph *ir.Graph, buildDigest, component string, opts RunOptions) (*ArtifactResult, *ProducedImage, error) {
	if err := requireRunContext(opts.Ctx, "runtime image production"); err != nil {
		return nil, nil, err
	}
	if filepath.Base(withDefaults(opts).Runtime) != "docker" {
		return nil, nil, e.New(e.CodeEngineCapability, "runtime image production requires the job's Docker daemon")
	}
	if err := ValidateProducedImageProducer(graph, buildDigest, component); err != nil {
		return nil, nil, err
	}
	if runtime.GOOS != "linux" || graph.Platform != "linux/"+runtime.GOARCH || !opts.Launch || opts.DryRun || opts.Package {
		return nil, nil, e.New(e.CodeEngineCapability, "runtime image production requires launched native Linux BuildKit")
	}
	var producer ir.Node
	for _, node := range graph.Nodes {
		if node.Component == component && node.Kind == ir.KindBuild {
			producer = node
		}
	}
	result, err := session.ExecNode(producer, opts)
	if err != nil {
		return nil, nil, err
	}
	if result == nil {
		return nil, nil, e.New(e.CodeVerifyFailed, "runtime producer returned no artifact")
	}
	image, err := captureProducedImage(opts.Ctx, buildDigest, producer, *result, withDefaults(opts))
	if err != nil {
		return nil, nil, err
	}
	return result, image, nil
}

func ValidateProducedImageProducer(graph *ir.Graph, buildDigest, component string) error {
	if err := validateProducedExecutableGraph(graph, buildDigest); err != nil {
		return err
	}
	count := 0
	for _, node := range graph.Nodes {
		if node.Component != component || (node.Kind != ir.KindBuild && node.Kind != ir.KindPull) {
			continue
		}
		count++
		if node.Kind != ir.KindBuild || node.BuilderType != ir.BuilderBuildKit || node.OutputType != "oci-image" {
			return e.New(e.CodeEngineCapability, "runtime image requires an in-Run rootless BuildKit OCI producer")
		}
	}
	if count != 1 {
		return e.New(e.CodeEngineCapability, "runtime image requires exactly one selected producer")
	}
	return nil
}

func captureProducedImage(ctx context.Context, build string, producer ir.Node, observed ArtifactResult, opts RunOptions) (*ProducedImage, error) {
	result, err := authenticateConsumedResultMetadata(producer, observed)
	if err != nil {
		return nil, err
	}
	if result.AbsPath != artifactHostPath(opts, producer) || result.Size <= 0 || result.Size > maxProducedImageBytes ||
		result.Toolchain != producer.Toolchain || result.BuilderType != producer.BuilderType || result.Component != producer.Component ||
		result.OutputType != producer.OutputType || result.Path != producer.ArtifactPath || result.Ref != "" || result.Packaged {
		return nil, e.New(e.CodeVerifyFailed, "runtime image result differs from its exact producer")
	}
	archive, err := heldfile.OpenContext(ctx, result.AbsPath, heldfile.Options{Label: "produced-runtime-image", MaxBytes: maxProducedImageBytes, ExpectedDigest: result.SHA256})
	if err != nil {
		return nil, mapCancellation(ctx, e.Wrap(e.CodeVerifyFailed, err, "holding produced runtime image"), "runtime image capture")
	}
	if archive.Size() != result.Size {
		_ = archive.Close()
		return nil, e.New(e.CodeVerifyFailed, "runtime image changed size during capture")
	}
	state := &producedImageState{archive: archive, build: build, component: producer.Component, platform: producer.Platform}
	state.result, err = canonical.Marshal(result)
	if err != nil {
		return nil, errors.Join(err, archive.Close())
	}
	err = withProducedImage(ctx, archive, producer.Platform, func(image v1.Image, manifest, config string) error {
		state.manifest, state.config = manifest, config
		return nil
	})
	if err != nil {
		return nil, errors.Join(err, archive.Close())
	}
	return &ProducedImage{state: state}, nil
}

// withProducedImage authenticates the entire OCI closure and requires exactly
// one native image. Index selection, auxiliary attestations and extra blobs are
// rejected; no ambiguous member can be silently discarded before Docker load.
func withProducedImage(ctx context.Context, archive *heldfile.File, platform string, use func(v1.Image, string, string) error) (returnErr error) {
	if err := requireRunContext(ctx, "runtime image closure"); err != nil {
		return err
	}
	if platform != "linux/amd64" && platform != "linux/arm64" {
		return e.New(e.CodeEngineCapability, "unsupported runtime image platform")
	}
	if archive == nil || archive.Size() <= 0 || archive.Size() > maxProducedImageBytes {
		return e.New(e.CodeVerifyFailed, "runtime image archive is absent or exceeds its bound")
	}
	root, err := os.MkdirTemp("", "nvkr-produced-image-")
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "creating runtime image workspace")
	}
	defer func() { returnErr = errors.Join(returnErr, removePrivateTree(root)) }()
	if err := transportarchive.UnpackOpen(ctx, archive.OSFile(), root, []string{"oci-layout", "index.json", "blobs"}); err != nil {
		return err
	}
	index, err := layout.ImageIndexFromPath(root)
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "opening produced runtime image")
	}
	manifest, err := index.IndexManifest()
	if err != nil || len(manifest.Manifests) != 1 {
		return e.New(e.CodeVerifyFailed, "runtime archive requires exactly one OCI image")
	}
	descriptor := manifest.Manifests[0]
	if !descriptor.MediaType.IsImage() || descriptor.Platform != nil && descriptor.Platform.OS+"/"+descriptor.Platform.Architecture != platform {
		return e.New(e.CodeVerifyFailed, "runtime archive descriptor is not its native image")
	}
	want := descriptor.Digest.String()
	if err := ociclosure.VerifyPath(ctx, root, want); err != nil {
		return err
	}
	image, err := index.Image(descriptor.Digest)
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "opening runtime image closure")
	}
	config, err := image.ConfigFile()
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decoding runtime image config")
	}
	if config.OS+"/"+config.Architecture != platform {
		return e.New(e.CodeVerifyFailed, "runtime image config differs from its native platform")
	}
	if len(config.Config.Volumes) != 0 {
		return e.New(e.CodePreflightFailed, "produced runtime image declares inherited writable volumes")
	}
	paths := 0
	for _, entry := range config.Config.Env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key != "PATH" {
			return e.New(e.CodePreflightFailed, "produced runtime image declares environment outside PATH")
		}
		paths++
	}
	if paths > 1 {
		return e.New(e.CodePreflightFailed, "produced runtime image repeats PATH")
	}
	id, err := image.ConfigName()
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "hashing runtime image config")
	}
	if err := use(image, want, id.String()); err != nil {
		return err
	}
	if err := ociclosure.VerifyPath(ctx, root, want); err != nil {
		return err
	}
	if err := archive.AssertUnchangedContext(ctx); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "rechecking original runtime image")
	}
	return nil
}

func (image *ProducedImage) BindingContext(ctx context.Context) (ProducedImageBinding, error) {
	if err := requireRunContext(ctx, "produced image binding"); err != nil {
		return ProducedImageBinding{}, err
	}
	if image == nil || image.state == nil {
		return ProducedImageBinding{}, e.New(e.CodeVerifyFailed, "produced image receipt is absent")
	}
	s := image.state
	if err := lockProducerOwner(ctx, &s.mu); err != nil {
		return ProducedImageBinding{}, err
	}
	defer s.mu.Unlock()
	if s.archive == nil {
		return ProducedImageBinding{}, e.New(e.CodeVerifyFailed, "produced image receipt is closed")
	}
	if err := s.archive.AssertUnchangedContext(ctx); err != nil {
		return ProducedImageBinding{}, e.Wrap(e.CodeVerifyFailed, err, "rechecking produced image")
	}
	binding := ProducedImageBinding{BuildDigest: s.build, Component: s.component, Platform: s.platform, ArchiveDigest: s.archive.Digest(), ManifestDigest: s.manifest, ConfigDigest: s.config}
	if s.loaded != nil {
		binding.LocalImageDigest = s.loaded.subject
	}
	return binding, nil
}

// Load imports the captured image into this job's Docker daemon. Docker's image
// ID is the config digest on classic stores and the original OCI manifest on
// containerd stores. Both bind the authenticated config and layers through the
// original produced capability; a load's stdout is no proof.
func (image *ProducedImage) Load(ctx context.Context, runtimeBinary string) (receipt *PreparedImage, returnErr error) {
	if _, err := image.BindingContext(ctx); err != nil {
		return nil, err
	}
	if filepath.Base(runtimeBinary) != "docker" {
		return nil, e.New(e.CodeEngineCapability, "produced runtime image loading requires Docker")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	s := image.state
	if err := lockProducerOwner(ctx, &s.mu); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	if s.archive == nil {
		return nil, e.New(e.CodeVerifyFailed, "produced image receipt is closed")
	}
	if s.loaded != nil {
		if runtimeBinary != s.runtime {
			return nil, e.New(e.CodeVerifyFailed, "produced image changes its loaded daemon")
		}
		if err := s.requireLoaded(ctx, runtimeBinary); err != nil {
			return nil, err
		}
		return s.loaded, nil
	}
	diagnostic := &producedDockerDiagnostic{}
	output := func(ctx context.Context, args ...string) ([]byte, error) {
		return diagnostic.output(ctx, runtimeBinary, args...)
	}
	defer func() {
		if returnErr != nil {
			returnErr = diagnostic.failure(ctx, runtimeBinary, returnErr, s.config, s.manifest)
		}
	}()
	identity, err := containerImageRuntimeIdentity(ctx, runtimeBinary, s.platform, output)
	if err != nil {
		return nil, err
	}
	store := diagnostic.store
	containerd := diagnostic.containerdStore()
	if store.Driver == "" {
		return nil, e.New(e.CodeEngineCapability, "Docker omitted its image storage driver")
	}
	localDigest := s.config
	if containerd {
		localDigest = s.manifest
	}
	err = withProducedImage(ctx, s.archive, s.platform, func(oci v1.Image, manifest, config string) error {
		if manifest != s.manifest || config != s.config {
			return e.New(e.CodeVerifyFailed, "produced image changed before load")
		}
		// A disk-backed projection avoids holding a second expanded archive in
		// memory. The private file is unlinked while held and supplied by stdin.
		file, err := os.CreateTemp("", "nvkr-docker-load-")
		if err != nil {
			return e.Wrap(e.CodeInternal, err, "creating Docker load projection")
		}
		defer file.Close()
		if err := os.Remove(file.Name()); err != nil {
			return e.Wrap(e.CodeInternal, err, "unlinking Docker load projection")
		}
		writer := &producedImageWriter{ctx: ctx, destination: file, remaining: maxProducedImageBytes}
		if containerd {
			// Containerd addresses the manifest, not the config. Preserve the
			// original OCI manifest whose config and complete closure we just
			// authenticated. A Docker-format conversion would change that ID.
			if _, err := s.archive.WriteToContext(ctx, writer); err != nil {
				return e.Wrap(e.CodeVerifyFailed, err, "copying authenticated OCI image")
			}
		} else {
			// Classic stores address the unchanged config in a Docker archive.
			// Neither route imports or authorizes a mutable tag.
			reference, err := name.NewDigest("nvkr.invalid/runtime@"+manifest, name.StrictValidation)
			if err != nil {
				return e.Wrap(e.CodeVerifyFailed, err, "addressing produced image manifest")
			}
			if err := tarball.Write(reference, oci, writer); err != nil {
				return mapCancellation(ctx, e.Wrap(e.CodeVerifyFailed, err, "projecting Docker image archive"), "Docker load projection")
			}
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return e.Wrap(e.CodeInternal, err, "rewinding Docker load projection")
		}
		command := execCmd(RunOptions{Ctx: ctx}, runtimeBinary, "image", "load", "--quiet")
		command.Stdin = file
		command.Stdout, command.Stderr = &diagnostic.load, &diagnostic.load
		if err := runOwnedCommand(ctx, command); err != nil {
			return mapCancellation(ctx, e.Wrap(e.CodeBuildFailed, err, "loading produced runtime image"), "Docker load")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	current, err := containerImageRuntimeIdentity(ctx, runtimeBinary, s.platform, output)
	if err != nil {
		return nil, err
	}
	if current != identity || store.Driver != diagnostic.store.Driver || containerd != diagnostic.containerdStore() {
		return nil, e.New(e.CodeVerifyFailed, "Docker daemon changed during runtime image load")
	}
	loaded, err := admitContainerImage(ctx, localDigest, s.platform, ImagePreparedOnly, identity, output)
	if err != nil {
		return nil, err
	}
	s.loaded, s.runtime = loaded, runtimeBinary
	s.loadDiagnostic = diagnostic
	return loaded, nil
}

// AuthenticateResultContext checks the original producer metadata in addition
// to the held bytes. Recorded paths never select a replacement runtime image.
func (image *ProducedImage) AuthenticateResultContext(ctx context.Context, result ArtifactResult) error {
	if _, err := image.BindingContext(ctx); err != nil {
		return err
	}
	raw, err := canonical.Marshal(result)
	if err != nil {
		return err
	}
	s := image.state
	if err := lockProducerOwner(ctx, &s.mu); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if s.archive == nil || string(raw) != string(s.result) {
		return e.New(e.CodeVerifyFailed, "runtime image result changed after production")
	}
	return nil
}

// Use runs an admitted utility against the original produced image. Loading,
// daemon authentication and revocation ownership cover the complete callback;
// the config address alone cannot recreate this capability in another job.
func (image *ProducedImage) Use(ctx context.Context, runtimeBinary, platform string, use func(string) error) error {
	if use == nil {
		return e.New(e.CodeUsage, "produced runtime use requires an operation")
	}
	binding, err := image.BindingContext(ctx)
	if err != nil {
		return err
	}
	if binding.Platform != platform {
		return e.New(e.CodeVerifyFailed, "produced utility runtime changes its native platform")
	}
	if _, err := image.Load(ctx, runtimeBinary); err != nil {
		return err
	}
	node, _, release, err := image.acquireToolchain(ctx, ir.Node{Kind: ir.KindBuild,
		ToolchainPlatform: platform, ProducedToolchain: &ir.ProducedToolchain{BuildDigest: binding.BuildDigest, Component: binding.Component}})
	if err != nil {
		return err
	}
	defer release()
	return use(node.Toolchain)
}

// acquireToolchain holds revocation through the consumer's complete execution.
// The returned node is an execution projection, never a new logical Build.
func (image *ProducedImage) acquireToolchain(ctx context.Context, node ir.Node) (ir.Node, ProducedImageBinding, func(), error) {
	var binding ProducedImageBinding
	if err := requireRunContext(ctx, "produced toolchain use"); err != nil {
		return node, binding, nil, err
	}
	if image == nil || image.state == nil || node.ProducedToolchain == nil {
		return node, binding, nil, e.New(e.CodeEngineCapability, "produced toolchain requires its original image capability")
	}
	s := image.state
	if err := lockProducerOwner(ctx, &s.mu); err != nil {
		return node, binding, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			s.mu.Unlock()
		}
	}()
	if s.archive == nil || s.loaded == nil || node.Toolchain != "" || node.ProducedToolchain.BuildDigest != s.build || node.ProducedToolchain.Component != s.component || node.ToolchainPlatform != s.platform {
		return node, binding, nil, e.New(e.CodeVerifyFailed, "produced toolchain is absent, closed, unloaded or belongs to another producer")
	}
	if err := s.archive.AssertUnchangedContext(ctx); err != nil {
		return node, binding, nil, e.Wrap(e.CodeVerifyFailed, err, "rechecking produced runtime")
	}
	if err := s.requireLoaded(ctx, s.runtime); err != nil {
		return node, binding, nil, err
	}
	binding = ProducedImageBinding{BuildDigest: s.build, Component: s.component, Platform: s.platform, ArchiveDigest: s.archive.Digest(), ManifestDigest: s.manifest, ConfigDigest: s.config, LocalImageDigest: s.loaded.subject}
	if node.Kind == ir.KindFetch {
		node.VendorImage = s.loaded.subject
	} else {
		node.Toolchain, node.ProducedToolchain = s.loaded.subject, nil
		if node.BuilderType == ir.BuilderOCIHermetic {
			node.ToolchainPlatform = ""
		}
	}
	ok = true
	return node, binding, s.mu.Unlock, nil
}

// ValidateRuntimeImageObservation validates descriptive metadata only. It does
// not authorize execution; that requires acquireToolchain's live capability.
func ValidateRuntimeImageObservation(node ir.Node, result ArtifactResult) error {
	if node.ProducedToolchain == nil {
		if result.RuntimeImage != nil {
			return e.New(e.CodeVerifyFailed, "producer records an undeclared runtime image")
		}
		return nil
	}
	b := result.RuntimeImage
	if b == nil || b.BuildDigest != node.ProducedToolchain.BuildDigest || b.Component != node.ProducedToolchain.Component || b.Platform != node.ToolchainPlatform || !canonical.IsDigest(b.ArchiveDigest) || !canonical.IsDigest(b.ManifestDigest) || !canonical.IsDigest(b.ConfigDigest) || b.LocalImageDigest == "" || !b.validLocalImageDigest() {
		return e.New(e.CodeVerifyFailed, "producer runtime observation differs from its selected runtime Build")
	}
	return nil
}

// ValidateProducedImageArchive checks transported descriptive bindings against
// the complete archive. It issues no runtime capability and never loads Docker.
func ValidateProducedImageArchive(ctx context.Context, path string, binding ProducedImageBinding) (returnErr error) {
	if !canonical.IsDigest(binding.ArchiveDigest) || !canonical.IsDigest(binding.ManifestDigest) || !canonical.IsDigest(binding.ConfigDigest) || !binding.validLocalImageDigest() {
		return e.New(e.CodeVerifyFailed, "runtime archive lacks exact byte bindings")
	}
	archive, err := heldfile.OpenContext(ctx, path, heldfile.Options{Label: "transported runtime archive", ExpectedDigest: binding.ArchiveDigest, MaxBytes: maxProducedImageBytes})
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "hold transported runtime archive")
	}
	defer func() {
		if err := archive.Close(); err != nil {
			returnErr = errors.Join(returnErr, e.Wrap(e.CodeVerifyFailed, err, "close transported runtime archive"))
		}
	}()
	return withProducedImage(ctx, archive, binding.Platform, func(_ v1.Image, manifest, config string) error {
		if manifest != binding.ManifestDigest || config != binding.ConfigDigest {
			return e.New(e.CodeVerifyFailed, "runtime archive changes its manifest or config")
		}
		return nil
	})
}

type producedImageWriter struct {
	ctx         context.Context
	destination io.Writer
	remaining   int64
}

func (w *producedImageWriter) Write(raw []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(raw)) > w.remaining {
		return 0, e.New(e.CodeEngineCapability, "Docker load projection exceeds its byte bound")
	}
	n, err := w.destination.Write(raw)
	w.remaining -= int64(n)
	return n, err
}

// Close revokes the producer capability and releases its held archive. Loaded
// content-addressed images remain in the daemon: loading does not establish
// exclusive ownership, and post-Run diagnostics still use the observed image ID.
// Ephemeral job daemons are disposed by the runner owner. Persistent daemon
// operators must collect unused images after all Runs and diagnostics finish.
func (image *ProducedImage) Close() error {
	if image == nil || image.state == nil {
		return nil
	}
	s := image.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.archive == nil {
		return nil
	}
	err := s.archive.Close()
	s.archive = nil
	return err
}
