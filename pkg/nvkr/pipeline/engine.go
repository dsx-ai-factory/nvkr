// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package pipeline executes exact producer instructions and observes their results.
// ExecNode executes one referenced instruction.
// This package owns source snapshots, process lifetimes, and producer observations.
// Whole-Run scheduling and hosted generation belong to factory.
package pipeline

import (
	"context"
	"io"
	"net/http"
	"os"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// RunOptions parameterize a local run.
type RunOptions struct {
	// Ctx carries cancellation into every subprocess (ADR-17 §2). Subprocesses get
	// bounded SIGTERM→SIGKILL reaping, and the cleanup registry makes a separately
	// bounded force-removal attempt for every possibly-live container. It is required
	// by the public ExecNode entry point; nil fails admission.
	Ctx        context.Context
	reap       *reaper // cleanup registry (set by producer execution; force-removes started containers on cancel)
	SourceRoot string  // where fetch nodes check out sources (default .nvkr/work/src)
	// SourceWorkspace grants descriptor-relative access for a source-only fetch.
	// HoldSourceWorkspace issues the handle; Close cancels and joins its fetches.
	// It confers no build authority and exposes no directory descriptor.
	// SourceRoot must be relative to this directory. Held Git execution is Linux-only.
	SourceWorkspace *SourceWorkspace
	// SourceSeed describes same-Run source bytes to authenticate before copying.
	// It is admitted only by the held source-fetch route, after runtime admission.
	SourceSeed *SourceSeed
	// SourceGitEnvironment describes the factory-admitted source-only child
	// environment. Credentials apply only to held SourceWorkspace fetches.
	// Preparation retains its PATH for public child acquisition, export and
	// patching. Nil selects the fixed public-source baseline, not ambient secrets.
	SourceGitEnvironment []string
	Jobs                 int  // number of concurrent producers sharing the host CPU budget
	DryRun               bool // print the docker invocations instead of executing
	// Launch selects ADR-18 §8 for a single exec-node: instead of running the
	// build DIRECTLY (assuming the engine placed the job inside the toolchain container),
	// the helper ORCHESTRATES the pinned toolchain container itself — the same code path as
	// the local factory executor — so a generic CI runner needs only a container runtime plus this helper.
	Launch     bool
	Package    bool   // assemble each artifact into its outputType (oci-image/.deb) and record that digest
	PackageDir string // where packaged artifacts are written (default .nvkr/work/packages)
	Runtime    string // container runtime binary (default "docker"; e.g. docker | podman)
	// BuildAsCaller runs a launched, isolated OCI build as the non-root caller.
	// Bind mounts require rootful Docker without user namespace remapping.
	// Admission refuses other runtimes and daemons whose security options report
	// rootless mode or user namespace remapping, before any source or toolchain work.
	BuildAsCaller bool
	// ImageAccess is the factory-admitted route description, when supplied. It
	// never proves availability: launched consumers authenticate bytes before
	// source/output work. Omission retains the standalone unqualified runner API;
	// factory consumers always supply their selected image route.
	ImageAccess   ImageAccess
	preparedImage *PreparedImage
	OCI           OCITransport // daemonless OCI registry/layout adapter (default: anonymous registry client)
	Stdout        io.Writer    // build log sink
	Stderr        io.Writer
	progress      *progressSink // concurrency-safe live lifecycle output; node logs remain buffered
	// sources is a run-owned single-flight cache for exact prepared source inputs.
	// It is intentionally private: authority and lifetime cannot cross a Run call.
	sources    *preparedSourceCache
	localSeeds *localSourceSeeds // issued only by the local Run's NodeSession
	// fetchDirectory is the current fetch owner's held checkout, not a caller path.
	fetchDirectory        *os.File
	fetchGitDirectory     *os.File
	fetchRepository       string
	fetchReceiptDirectory *os.File
	fetchWorkspace        *os.File
	fetchInstruction      *ir.Node
	preparedSourceChild   bool // Normalize checkout modes only within an explicit prepared closure.
	// Private transport seam for acquisition contract tests; production retains
	// the default HTTPS transport and the owning redirect policy.
	releaseExecutableTransport http.RoundTripper
	// BuildMaterials is a process-local capability over the exact manifest and
	// producer bytes selected by the factory Plan. It is required for a build node
	// with material bindings and rejected by every other node.
	BuildMaterials *BuildMaterials
	// ToolExecutable is the planned tool/<name> acquisition a pinned-tool build runs.
	// It is a path, not authority: the executor re-hashes it against the node's
	// executable digest before launch and rejects it for every other node.
	ToolExecutable string
	// RuntimeTool is issued only by concrete same-Run source production.
	RuntimeTool *ProducedRuntime
	// NativeGo is a process-local receipt over installed SDK/compiler bytes.
	// It admits only explicitly declared local native-go producers.
	NativeGo *NativeGoToolchain
	// NestedBuild binds the explicit imager profile to native namespace admission.
	NestedBuild *NestedBuildAdmission
	// CollectImagerInventory requests the same-container mkosi report for an
	// admitted nested build. The request itself grants no execution authority.
	CollectImagerInventory bool
	// RuntimeImage is the original, loaded in-Run image capability selected by
	// ProducedToolchain. A digest or decoded observation cannot replace it.
	RuntimeImage *ProducedImage
}

func requireRunContext(ctx context.Context, operation string) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "%s requires a non-nil context", operation)
	}
	return nil
}

// ArtifactQualification is an explicit producer-side authority label. It is not
// itself trusted: consumers recheck metadata and artifact bytes. The reserved
// qualified-execution value is rejected by current consumption boundaries.
type ArtifactQualification string

const (
	ArtifactUnqualified            ArtifactQualification = "unqualified"
	ArtifactQualifiedExecution     ArtifactQualification = "qualified-execution"
	ArtifactProfileFreeAcquisition ArtifactQualification = "profile-free-acquisition"
)

// ArtifactResult records one built artifact and its content digest — the seed for
// the expected-digests manifest (SRD §6.3).
type ArtifactResult struct {
	// ImagerInventory carries the EFI checksum line and mkosi manifest together
	// from one collection to its caller. It describes producer-reported packages,
	// not a scan of the final file. It is never serialized: the opening Run's owner
	// holds it, so a producer result file cannot supply or replace it.
	ImagerInventory string                  `json:"-"`
	Runtime         *ProducedRuntimeBinding `json:"runtime,omitempty"`
	AICRValidation  *AICRValidation         `json:"aicrValidation,omitempty"`
	Component       string                  `json:"component"`
	OutputType      string                  `json:"outputType"`
	Qualification   ArtifactQualification   `json:"qualification"`
	Toolchain       string                  `json:"toolchain,omitempty"` // digest-pinned toolchain image that produced it (provenance)
	RuntimeImage    *ProducedImageBinding   `json:"runtimeImage,omitempty"`
	// InputDigest identifies the exact post-vendor, post-patch source snapshot that
	// entered this build. It is observed by the runner, not copied from a declaration.
	InputDigest string `json:"inputDigest,omitempty"`
	// MaterialManifestDigest identifies the exact canonical manifest staged for
	// this producer. It is present iff the producer consumed material bindings.
	MaterialManifestDigest string `json:"materialManifestDigest,omitempty"`
	// BuilderType is the DECLARED from-source substrate (from the IR node). EngineClass
	// is the OBSERVED substrate the runner actually used. Verify fails closed if they
	// diverge — a producer that declares nix but whose artifact came off a native lane is
	// a different build, not a sanctioned variant (ADR-07 §1).
	BuilderType string `json:"builderType,omitempty"`
	EngineClass string `json:"engineClass,omitempty"`
	// ProfileDigest and ExecutionBinding are reserved legacy wire fields. Current
	// consumers reject these unauthenticated execution claims.
	ProfileDigest    string `json:"profileDigest,omitempty"`
	ExecutionBinding string `json:"executionBinding,omitempty"`
	Path             string `json:"path"`
	SHA256           string `json:"sha256"`
	Size             int64  `json:"size"`
	Packaged         bool   `json:"packaged,omitempty"`
	// Ref is set for a pulled, content-addressed OCI image (the no-compile lane):
	// "name@sha256:<digest>". Such an image has no single local file, so verify
	// re-confirms it is present in the local store by this digest (offline) rather than
	// re-hashing a file. Empty for from-source and binary/.deb artifacts.
	Ref string `json:"ref,omitempty"`
	// TransportPath is a non-identity carrier used between isolated CI jobs (for
	// example a docker-save archive for a digest-pinned OCI image). Verification
	// imports it offline and then re-checks Ref by manifest digest.
	TransportPath string `json:"transportPath,omitempty"`
	// AbsPath is the host file whose sha256 equals SHA256 (the binary, the .deb, or
	// the OCI manifest blob), used by verify to re-check. Not serialized. Empty for a
	// pulled image (use Ref instead).
	AbsPath string `json:"-"`
}
