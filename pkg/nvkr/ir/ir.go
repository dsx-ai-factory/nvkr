// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package ir defines nvkr's engine-neutral pipeline IR: the fully-pinned build
// DAG that is the single source of truth for emission, build, and verification
// (SRD §4.5, §5.1). The full IR may carry compiler-selected Environment metadata,
// but contains no runtime-observed host, clock, or random values. Build identity
// is derived from the deterministic content view defined in marshal.go.
package ir

import (
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/inventoryidentity"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

// SchemaVersion identifies the IR shape; it participates in the digest so a schema
// change is a pin change.
const SchemaVersion = "nvkr.dev/ir/v4"

// Node kinds.
const (
	KindFetch  = "fetch"  // acquire pinned source (network-permitted)
	KindBuild  = "build"  // hermetic from-source compile in a pinned toolchain container
	KindPull   = "pull"   // acquire a pinned prebuilt artifact by content digest (network-permitted; the no-compile lane)
	KindVerify = "verify" // unconditional terminal node: re-hash each artifact against its recorded digest
)

// Network modes for a node.
const (
	NetworkNone    = "none"    // hermetic build sandbox (NVKR-FR-BLD-011)
	NetworkDefault = "default" // explicitly admitted acquisition or wrapped-build networking
)

// Builder types (ADR-10) refine the from-source lane. The builder type is a
// build-semantic input carried in the IR, so it is part of buildDigest: switching
// a component's builder is a NEW build identity, never a variant (ADR-10 §4).
const (
	BuilderOCIHermetic = "oci-hermetic"      // hermetic compile in a pinned toolchain container (the default)
	BuilderNix         = "nix"               // produced from a locked flake in a pinned nix container
	BuilderBuildKit    = "buildkit-rootless" // networked wrapped Dockerfile build; not qualified execution
	BuilderVMImage     = "vm-image"          // source-owned command or Packer project producing one disk image
	BuilderNativeGo    = "native-go"         // local, unqualified compilation with an observed installed SDK
	BuilderPinnedTool  = "pinned-tool"       // one pinned release executable run offline, with no source fetch (ADR-27)
)

// DiskSpec is the exact disk payload contract carried by a VM build node.
type DiskSpec struct {
	Format     string `json:"format"`
	Encryption string `json:"encryption"`
}

// PackerVariable is one public literal passed to a source-owned Packer project.
// Variables are sorted by Name and are ordinary logical build inputs, never a
// credential channel.
type PackerVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// PackerConfig is the typed direct-Packer producer declaration. Runtime paths
// are deliberately absent; the admitted executor derives those from held source,
// material, toolchain, and workspace capabilities.
type PackerConfig struct {
	ProjectPath               string               `json:"projectPath"`
	PackerVersion             string               `json:"packerVersion"`
	BuildName                 string               `json:"buildName"`
	ArchitectureVariable      string               `json:"architectureVariable"`
	AcceleratorVariable       string               `json:"acceleratorVariable"`
	MaterialManifestVariable  string               `json:"materialManifestVariable"`
	MaterialManifest          *material.Projection `json:"materialManifest,omitempty"`
	OutputDirectoryVariable   string               `json:"outputDirectoryVariable"`
	SSHPrivateKeyVariable     string               `json:"sshPrivateKeyVariable,omitempty"`
	SSHPublicKeyVariable      string               `json:"sshPublicKeyVariable,omitempty"`
	BuildLogDirectoryVariable string               `json:"buildLogDirectoryVariable,omitempty"`
	HTTPDirectoryVariable     string               `json:"httpDirectoryVariable,omitempty"`
	AcquisitionArchive        string               `json:"acquisitionArchive,omitempty"`
	GuestSBOMFile             string               `json:"guestSBOMFile,omitempty"`
	GuestScannerBinding       string               `json:"guestScannerBinding,omitempty"`
	Variables                 []PackerVariable     `json:"variables,omitempty"`
}

// MaterialBinding ties one source-owned input name to one exact producer node.
// Producer is redundant with the graph edge by design: Graph.Validate checks
// both representations so a caller cannot relabel a dependency without changing
// the producer it actually waits for.
type MaterialBinding struct {
	Binding   string `json:"binding"`
	Component string `json:"component"`
	Producer  string `json:"producer"`
}

// Fixed pinned-tool sandbox paths (ADR-27 §1, §3). The compiler renders typed tool
// tokens only into these paths and the executor stages exactly these paths, so a
// rendered argument vector is identity-bearing and names no host path.
const (
	PinnedToolInputsRoot = "/nvkr/inputs"
	PinnedToolOutputDir  = "/nvkr/output"
	// PinnedToolLayoutDir is the absent child an oci-layout producer creates: layout
	// writers may refuse an existing directory, even an empty one.
	PinnedToolLayoutDir = "/nvkr/output/layout"
	PinnedToolWorkdir   = "/nvkr/work"
)

// Pinned-tool output forms (ADR-27 §5).
const (
	OutputFile      = "file"
	OutputOCILayout = "oci-layout"
)

// Engine classes (ADR-07 §1) are the OBSERVED build substrate a component was
// actually built under — recorded in the detached build record and verified equal to
// the builder the producer declared. Because it is an observation, it never enters the
// build identity.
const (
	EngineOCIHermetic     = "oci-hermetic"
	EngineNix             = "nix"
	EnginePrebuiltAcquire = "prebuilt-acquire" // the no-compile lane
)

// EnvVar is one allowlisted, pinned environment variable (NVKR-FR-BLD-012).
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// PatchRef is one content-addressed patch applied to the source before build.
// Order is significant (patches apply in sequence), so it is never sorted; it is
// part of the digest so an altered patch set changes buildDigest (NVKR-FR-RC-022).
type PatchRef struct {
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Content string `json:"content"`
}

// ExecutableArchive binds the release transport separately from the selected
// executable's Node.Digest. Neither digest can substitute for the other.
type ExecutableArchive struct {
	// Format is empty for the original tar-gzip encoding, or zip. A pinned-tool
	// build always names its format explicitly: raw, tar-gzip or zip.
	Format string `json:"format,omitempty"`
	Digest string `json:"digest"`
	Member string `json:"member"`
	// Companions are further exact members delivered beside the executable.
	Companions []ArchiveMember `json:"companions,omitempty"`
}

// ArchiveMember pins one regular member selected from an ExecutableArchive.
type ArchiveMember struct {
	Member string `json:"member"`
	Digest string `json:"digest"`
}

// Node is one vertex of the build DAG. Field presence depends on Kind; unused
// fields are omitted from serialization so the digest stays tight.
type Node struct {
	ToolchainProducer *RuntimeProducer                   `json:"toolchainProducer,omitempty"`
	Inventory         *inventoryidentity.ProducerBinding `json:"inventory,omitempty"`
	Files             []material.FileTree                `json:"files,omitempty"`
	ImageParentDigest string                             `json:"imageParentDigest,omitempty"`
	ID                string                             `json:"id"`
	Kind              string                             `json:"kind"`
	Needs             []string                           `json:"needs,omitempty"` // upstream node IDs (sorted)
	// Requirements is the deterministic runner request for this step. Build nodes are
	// the currently admitted kind; other kinds fail closed until their compiler
	// projection exists. It travels with executable bytes but is excluded from
	// buildDigest because it does not describe the content produced by the graph.
	Requirements *execution.Requirements `json:"requirements,omitempty"`
	// ExecutionBinding is the exact Environment execution class selected by the
	// factory compiler. It is executable Plan metadata and is excluded from Build
	// identity. An unbound graph remains valid before Environment compilation.
	ExecutionBinding *execution.Binding `json:"executionBinding,omitempty"`

	// fetch
	Repo        string   `json:"repo,omitempty"`
	Commit      string   `json:"commit,omitempty"`      // full 40-hex SHA (authoritative pin)
	TreeHash    string   `json:"treeHash,omitempty"`    // expected source tree hash
	Dest        string   `json:"dest,omitempty"`        // checkout dir, relative to the source root
	VendorCmd   []string `json:"vendorCmd,omitempty"`   // optional: vendor deps here (network) so the build stays hermetic
	VendorImage string   `json:"vendorImage,omitempty"` // toolchain image the vendor step runs in

	// pull (the prebuilt-acquire lane — NVKR-FR-BLD-050): download a pinned artifact
	// instead of building it. The reproducibility pin moves from "same inputs rebuild
	// the same bytes" to "these exact content-addressed bytes": Digest is the expected
	// sha256 of the acquired artifact and is part of buildDigest (a repin is a build identity
	// change, exactly as a source-commit bump is). Fail-closed: acquisition verifies the
	// bytes against Digest and refuses a mismatch — no from-source guarantee is claimed.
	Artifact          string             `json:"artifact,omitempty"` // HTTPS file URL, OCI image name, or oci-blob://repository@digest; transport only
	Digest            string             `json:"digest,omitempty"`   // pinned expected content digest, sha256:<64-hex>
	ExecutableArchive *ExecutableArchive `json:"executableArchive,omitempty"`

	// build
	Component string `json:"component,omitempty"`
	// BuilderType selects the from-source build substrate (oci-hermetic | nix,
	// ADR-10). It is a build-semantic input, so it participates in buildDigest; the
	// runner dispatches on it and records the observed engineClass for verify.
	BuilderType     string `json:"builderType,omitempty"`
	BuildKitProfile string `json:"buildKitProfile,omitempty"`
	// BuildKitProfileGrant is the compiler's matched Environment policy. Both
	// request and grant enter Build identity; neither substitutes for a probe.
	BuildKitProfileGrant string `json:"buildKitProfileGrant,omitempty"`
	// Tool names the catalog tool a pinned-tool build runs. Artifact carries its
	// release URL as transport, Digest its executable digest and ExecutableArchive
	// its archive digest and member; together they bind the shared tool/<name>
	// acquisition. Empty for every other builder.
	Tool string `json:"tool,omitempty"`
	// FlakeRef / FlakeOutput / FlakeLockDigest pin a nix build's locked flake, output
	// attribute, and transitive-closure lock digest (ADR-10 §2); empty for an
	// oci-hermetic build. FlakeRef is transport (not in buildDigest); FlakeLockDigest
	// and FlakeOutput are the nix content identity. The closure is pre-realized in the
	// fetch step and the build runs offline against it.
	FlakeRef        string `json:"flakeRef,omitempty"`
	FlakeOutput     string `json:"flakeOutput,omitempty"`
	FlakeLockDigest string `json:"flakeLockDigest,omitempty"`
	Toolchain       string `json:"toolchain,omitempty"` // OCI image pinned by @sha256: digest
	// ProducedToolchain replaces a prebuilt image with a separately selected
	// logical Build. Its observed image digest belongs to Run evidence only.
	ProducedToolchain *ProducedToolchain `json:"producedToolchain,omitempty"`
	// ToolchainPlatform is the identity-bearing host platform used to select a
	// VM toolchain or the explicit local Mac executable cross-build toolchain.
	// It is distinct from Platform, which describes the guest/output payload.
	ToolchainPlatform string `json:"toolchainPlatform,omitempty"`
	// Platform is the declared payload target. Ordinary Linux producers use its
	// matching native toolchain container; the explicitly admitted local Mac
	// executable route records a distinct Linux ToolchainPlatform. It remains part
	// of the build identity regardless of the execution host.
	Platform   string     `json:"platform,omitempty"`
	Network    string     `json:"network,omitempty"`
	Env        []EnvVar   `json:"env,omitempty"`     // sorted by Name
	Patches    []PatchRef `json:"patches,omitempty"` // ordered; applied before build (not sorted)
	Command    []string   `json:"command,omitempty"`
	Workdir    string     `json:"workdir,omitempty"`    // working dir inside the container
	SourceDest string     `json:"sourceDest,omitempty"` // source dir to mount (relative to source root)
	// SourceCommit/SourceTreeHash/VendorSpecDigest let an independently executed
	// build node authenticate the fetch receipt it consumes. They duplicate the
	// upstream fetch node's pins deliberately: exec-node is a self-contained module
	// boundary and must not trust whichever bytes happen to occupy SourceDest.
	SourceCommit     string `json:"sourceCommit,omitempty"`
	SourceTreeHash   string `json:"sourceTreeHash,omitempty"`
	VendorSpecDigest string `json:"vendorSpecDigest,omitempty"`
	// SourcePreparation is the fetch-only transport description. Its digest
	// binds both fetch and build to the exact child pins and ordered patches.
	SourcePreparation       *sourceinput.Preparation `json:"sourcePreparation,omitempty"`
	SourcePreparationDigest string                   `json:"sourcePreparationDigest,omitempty"`
	// Isolation contract that makes independent build nodes safe to run in
	// parallel: the shared source is mounted read-only, and each build gets its
	// own fresh writable WriteDir (a subdir of Workdir, e.g. _output) so concurrent
	// builds never clobber each other's outputs (NVKR-FR-BLD-011 hermeticity).
	SourceReadOnly bool   `json:"sourceReadOnly,omitempty"`
	WriteDir       string `json:"writeDir,omitempty"`
	// Disk and Packer are present only for a vm-image build. Command selects the
	// alternative exact-argv VM producer. Materials are sorted by Binding and each
	// entry is also represented by an exact producer dependency in Needs.
	Disk         *DiskSpec         `json:"disk,omitempty"`
	Packer       *PackerConfig     `json:"packer,omitempty"`
	Materials    []MaterialBinding `json:"materials,omitempty"`
	OutputType   string            `json:"outputType,omitempty"`   // host-package | oci-image | ...
	ArtifactPath string            `json:"artifactPath,omitempty"` // built artifact, relative to Workdir
	Version      string            `json:"version,omitempty"`      // component version (from the pin tag), for packaging
}

// RuntimeProducer binds a consumer's logical identity to an exact internal build.
// The execution owner must separately authenticate its original production receipt.
type RuntimeProducer struct {
	Name        string `json:"name"`
	BuildDigest string `json:"buildDigest"`
	Component   string `json:"component"`
	Platform    string `json:"platform"`
}

func cloneRuntimeProducer(producer *RuntimeProducer) *RuntimeProducer {
	if producer == nil {
		return nil
	}
	copy := *producer
	return &copy
}

// Graph is the whole resolved pipeline IR.
type Graph struct {
	SchemaVersion string `json:"schemaVersion"`
	Platform      string `json:"platform"`
	Nodes         []Node `json:"nodes"` // sorted by ID
}
