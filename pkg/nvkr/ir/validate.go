// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/packertransport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/prealloc"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/sourceenv"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
)

var (
	canonicalNodeID = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
	exactGitSHA     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	flakeOutput     = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._+-]*[A-Za-z0-9])?$`)
)

var allowedBuildEnv = map[string]bool{
	"SOURCE_DATE_EPOCH":   true,
	"TZ":                  true,
	"LC_ALL":              true,
	"GOTOOLCHAIN":         true,
	"GOOS":                true,
	"GOARCH":              true,
	"GOAMD64":             true,
	"GOARM64":             true,
	"CGO_ENABLED":         true,
	"GOFLAGS":             true,
	"CC":                  true,
	"KUBE_GIT_VERSION":    true,
	"KUBE_GIT_COMMIT":     true,
	"KUBE_GIT_TREE_STATE": true,
	"KUBE_GIT_MAJOR":      true,
	"KUBE_GIT_MINOR":      true,
	"KUBE_OPERATOR_MODE":  true,
	// NVKE CLI (github.com/dsx-ai-factory/nvke) version stamps. Like the KUBE_GIT_* set above these
	// are named explicitly rather than pattern-matched: the allowlist is the guarantee that
	// nothing unreviewed reaches a hermetic build container's environment, so an upstream
	// that wants a stamp adds it here and it is reviewed once.
	"NKECTL_VERSION":      true,
	"NKECTL_COMMIT":       true,
	"NKECTL_DATE":         true,
	"NKECTL_CAPI_VERSION": true,
	"NVKECTL_VERSION":     true,
	"NVKECTL_COMMIT":      true,
	"NVKECTL_DATE":        true,
	// NICoSim source and explicitly patched tree stamps participate in build identity.
	"NICO_SIM_VERSION": true,
	"NICO_SIM_COMMIT":  true,
	"NICO_SIM_TREE":    true,
	// NICo Core/Flow Dockerfile version, revision and commit-date arguments, rendered from the source lock.
	"NICO_VERSION": true,
	"NICO_COMMIT":  true,
	"NICO_DATE":    true,
	// Upstream nvke-controller Dockerfile build arguments, rendered from the source lock.
	"BUILD_VERSION": true,
	"GIT_VERSION":   true,
}

var knownOutputTypes = map[string]bool{
	"host-package": true,
	"oci-image":    true,
	"disk-image":   true,
	"raw":          true,
	"tarball":      true,
}

// Validate is the single semantic authority for executable IR. It deliberately
// validates the full transport-bearing graph before identity code removes transport
// locators: an unsafe caller-composed graph can therefore neither execute nor gain a
// buildDigest merely because its reduced DigestView looks harmless.
func (g *Graph) Validate() error {
	if g == nil {
		return e.New(e.CodeInvalidCatalog, "IR graph is nil")
	}
	if g.SchemaVersion != SchemaVersion {
		return e.New(e.CodeUnsupported,
			"IR graph schemaVersion %q is unsupported; want %q", g.SchemaVersion, SchemaVersion)
	}
	if err := target.ValidateExecutablePlatform(g.Platform); err != nil {
		return err
	}
	if len(g.Nodes) == 0 {
		return e.New(e.CodeInvalidCatalog, "IR graph has no terminal verify node")
	}

	byID := make(map[string]Node, len(g.Nodes))
	producerIDs := make([]string, 0, len(g.Nodes))
	components := make(map[string]string)
	fetchConsumers := make(map[string]int)
	var terminal *Node
	previousID := ""
	for i := range g.Nodes {
		node := g.Nodes[i]
		if i > 0 && node.ID <= previousID {
			return e.New(e.CodeInvalidCatalog,
				"IR nodes must be strictly sorted by unique ID: %q follows %q", node.ID, previousID)
		}
		previousID = node.ID
		if err := node.Validate(); err != nil {
			return err
		}
		if _, duplicate := byID[node.ID]; duplicate {
			return e.New(e.CodeInvalidCatalog, "IR graph repeats node ID %q", node.ID)
		}
		byID[node.ID] = node
		switch node.Kind {
		case KindBuild, KindPull:
			if node.Platform != g.Platform {
				return e.New(e.CodeInvalidCatalog,
					"node %q platform %q does not match build target %q",
					node.ID, node.Platform, g.Platform)
			}
			if prior, duplicate := components[node.Component]; duplicate {
				return e.New(e.CodeInvalidCatalog,
					"artifact component %q is produced by both %q and %q", node.Component, prior, node.ID)
			}
			components[node.Component] = node.ID
			producerIDs = append(producerIDs, node.ID)
		case KindVerify:
			if terminal != nil {
				return e.New(e.CodeInvalidCatalog,
					"IR graph has more than one terminal verify node (%q and %q)", terminal.ID, node.ID)
			}
			copyNode := node
			terminal = &copyNode
		}
	}
	if terminal == nil {
		return e.New(e.CodeInvalidCatalog, "IR graph has no terminal verify node")
	}
	if len(producerIDs) == 0 {
		return e.New(e.CodeInvalidCatalog, "build graph requires at least one artifact producer")
	}

	for _, node := range g.Nodes {
		for _, dependency := range node.Needs {
			if _, ok := byID[dependency]; !ok {
				return e.New(e.CodeInvalidCatalog,
					"node %q depends on unknown node %q", node.ID, dependency)
			}
		}
		if node.Kind != KindBuild {
			continue
		}
		if node.BuilderType == BuilderReleaseInventory {
			continue // Named package edges are checked by the complete Run graph.
		}
		if node.BuilderType == BuilderPinnedTool {
			if err := validateMaterialDependencies(node, byID, ""); err != nil {
				return err
			}
			if err := validatePinnedToolMaterials(node, byID); err != nil {
				return err
			}
			continue
		}
		fetch, err := sourceDependency(node, byID)
		if err != nil {
			return err
		}
		fetchConsumers[fetch.ID]++
		if node.SourceDest != fetch.Dest || node.SourceCommit != fetch.Commit ||
			node.SourceTreeHash != fetch.TreeHash || node.VendorSpecDigest != fetch.VendorSpecDigest ||
			node.SourcePreparationDigest != fetch.SourcePreparationDigest {
			return e.New(e.CodeInvalidCatalog,
				"build node %q source pins do not exactly match dependency %q", node.ID, fetch.ID)
		}
		if err := validateMaterialDependencies(node, byID, fetch.ID); err != nil {
			return err
		}
	}
	for _, node := range g.Nodes {
		if node.Kind == KindFetch && fetchConsumers[node.ID] == 0 {
			return e.New(e.CodeInvalidCatalog,
				"fetch node %q is not consumed by an artifact-producing build", node.ID)
		}
	}
	if len(terminal.Needs) != len(producerIDs) {
		return e.New(e.CodeInvalidCatalog,
			"terminal verify covers %d artifact producers, want %d", len(terminal.Needs), len(producerIDs))
	}
	for i := range producerIDs {
		if terminal.Needs[i] != producerIDs[i] {
			return e.New(e.CodeInvalidCatalog,
				"terminal verify dependency %d is %q, want artifact producer %q",
				i, terminal.Needs[i], producerIDs[i])
		}
	}
	if err := validateAcyclic(g.Nodes, byID); err != nil {
		return err
	}
	return nil
}

// Validate checks the kind-specific semantics that remain meaningful when a CI
// adapter executes one node in isolation. Graph.Validate adds topology, target platform,
// and cross-node pin consistency; both interfaces share these same field checks.
func (n Node) Validate() error {
	if n.BuildKitProfile != "" || n.BuildKitProfileGrant != "" {
		if n.Kind != KindBuild || n.BuilderType != BuilderBuildKit || n.BuildKitProfile == "" ||
			n.BuildKitProfileGrant != "" && n.BuildKitProfileGrant != n.BuildKitProfile {
			return e.New(e.CodeEngineCapability, "nested BuildKit request/grant is incompatible with its producer")
		}
		if err := execution.ValidateNestedBuildRequest(n.BuildKitProfile, n.Component, n.Platform, n.OutputType); err != nil {
			return err
		}
	}
	if n.ToolchainProducer != nil && n.ProducedToolchain != nil {
		return e.New(e.CodeEngineCapability, "producer selects incompatible runtime receipt contracts")
	}
	if !canonicalNodeID.MatchString(n.ID) {
		return e.New(e.CodeInvalidCatalog,
			"IR node ID %q is not a canonical lowercase identifier", n.ID)
	}
	if err := validateNeeds(n); err != nil {
		return err
	}
	if err := n.Requirements.Validate(); err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err,
			"IR node %q has invalid execution requirements", n.ID)
	}
	switch n.Kind {
	case KindFetch:
		return validateFetchNode(n)
	case KindBuild:
		return validateBuildNode(n)
	case KindPull:
		return validatePullNode(n)
	case KindVerify:
		return validateVerifyNode(n)
	default:
		return e.New(e.CodeInvalidCatalog, "IR node %q has unknown kind %q", n.ID, n.Kind)
	}
}

func validateNeeds(n Node) error {
	previous := ""
	for i, dependency := range n.Needs {
		if !canonicalNodeID.MatchString(dependency) {
			return e.New(e.CodeInvalidCatalog,
				"node %q has non-canonical dependency ID %q", n.ID, dependency)
		}
		if dependency == n.ID {
			return e.New(e.CodeInvalidCatalog, "node %q depends on itself", n.ID)
		}
		if i > 0 && dependency <= previous {
			return e.New(e.CodeInvalidCatalog,
				"node %q dependencies must be strictly sorted and unique", n.ID)
		}
		previous = dependency
	}
	return nil
}

func validateFetchNode(n Node) error {
	if err := rejectUnexpectedNodeFields(n, allowFields(
		"repo", "commit", "treeHash", "dest", "vendorCmd", "vendorImage",
		"vendorSpecDigest", "network", "producedToolchain", "toolchainPlatform", "sourcePreparation", "sourcePreparationDigest")); err != nil {
		return err
	}
	if err := ValidateSourcePreparation(n); err != nil {
		return err
	}
	if len(n.Needs) != 0 {
		return e.New(e.CodeInvalidCatalog, "fetch node %q must not have dependencies", n.ID)
	}
	if !safeReference(n.Repo) {
		return e.New(e.CodeUnpinnedSource, "fetch node %q has no canonical source transport", n.ID)
	}
	if !exactGitSHA.MatchString(n.Commit) || !exactGitSHA.MatchString(n.TreeHash) {
		return e.New(e.CodeUnpinnedSource,
			"fetch node %q requires exact lowercase 40-hex commit and tree pins", n.ID)
	}
	if !safeRelativePath(n.Dest) {
		return e.New(e.CodeInvalidCatalog, "fetch node %q destination %q is not a bounded relative path", n.ID, n.Dest)
	}
	if n.Network != NetworkDefault {
		return e.New(e.CodeInvalidCatalog,
			"fetch node %q network mode %q is invalid; fetch requires %q", n.ID, n.Network, NetworkDefault)
	}
	if !canonical.IsDigest(n.VendorSpecDigest) {
		return e.New(e.CodeUnpinnedSource,
			"fetch node %q vendor specification is not pinned by an exact sha256", n.ID)
	}
	wantVendorSpec, err := FetchVendorSpecIdentity(n)
	if err != nil {
		return err
	}
	if n.VendorSpecDigest != wantVendorSpec {
		return e.New(e.CodeUnpinnedSource,
			"fetch node %q vendor specification digest does not match its command and image content", n.ID)
	}
	if len(n.VendorCmd) > 0 {
		if err := validateCommand(n.ID+" vendor", n.VendorCmd); err != nil {
			return err
		}
		if n.VendorImage == "" && n.ProducedToolchain == nil {
			return e.New(e.CodeTagToolchain,
				"fetch node %q has a vendor command without a pinned vendor image", n.ID)
		}
	}
	if n.VendorImage != "" && !exactOCIIdentity(n.VendorImage) {
		return e.New(e.CodeTagToolchain,
			"fetch node %q vendor image %q is not an exact OCI digest pin", n.ID, n.VendorImage)
	}
	if n.ProducedToolchain != nil && (n.VendorImage != "" || len(n.VendorCmd) == 0 || !canonical.IsDigest(n.ProducedToolchain.BuildDigest) || !canonicalNodeID.MatchString(n.ProducedToolchain.Component) || (n.ToolchainPlatform != "linux/amd64" && n.ToolchainPlatform != "linux/arm64")) {
		return e.New(e.CodeEngineCapability, "produced vendor requires an exact native runtime Build without a prebuilt image")
	}
	if n.ProducedToolchain == nil && n.ToolchainPlatform != "" {
		return e.New(e.CodeInvalidCatalog, "vendor platform requires a runtime producer")
	}
	return nil
}

// FetchVendorSpecIdentity binds either a pinned image or the selected in-Run
// runtime Build. Observed config bytes belong to the Run, not this logical input.
func FetchVendorSpecIdentity(node Node) (string, error) {
	if node.ProducedToolchain == nil {
		return VendorSpecIdentity(node.VendorCmd, node.VendorImage)
	}
	return canonical.Digest(canonical.KindVendorSpec, struct {
		Command  []string           `json:"command"`
		Producer *ProducedToolchain `json:"runtimeProducer"`
		Platform string             `json:"platform"`
	}{node.VendorCmd, node.ProducedToolchain, node.ToolchainPlatform})
}

// VendorSpecIdentity is the one transport-independent identity for the networked
// dependency materialization step. Registry names are transport; only the selected
// image's manifest digest and exact argv affect the source closure identity.
func VendorSpecIdentity(command []string, image string) (string, error) {
	imageDigest := ""
	if image != "" {
		if !exactOCIIdentity(image) {
			return "", e.New(e.CodeTagToolchain,
				"vendor image %q is not an exact OCI digest pin", image)
		}
		imageDigest = imageDigestID(image)
	}
	return canonical.Digest(canonical.KindVendorSpec, struct {
		Command []string `json:"command,omitempty"`
		Image   string   `json:"imageDigest,omitempty"`
	}{Command: command, Image: imageDigest})
}

func validateBuildNode(n Node) error {
	if err := ValidateSourcePreparation(n); err != nil {
		return err
	}
	if n.BuilderType == BuilderReleaseInventory {
		return validateInventoryNode(n)
	}
	if n.BuilderType == BuilderVMImage {
		return validateVMImageNode(n)
	}
	if n.BuilderType == BuilderPinnedTool {
		return validatePinnedToolNode(n)
	}
	if err := rejectUnexpectedNodeFields(n, allowFields(
		"requirements", "executionBinding",
		"component", "builderType", "buildKitProfile", "buildKitProfileGrant", "flakeRef", "flakeOutput", "flakeLockDigest",
		"toolchainProducer", "toolchain", "producedToolchain", "toolchainPlatform", "platform", "network", "env", "patches", "command", "workdir",
		"sourceDest", "sourceCommit", "sourceTreeHash", "vendorSpecDigest", "sourcePreparationDigest",
		"sourceReadOnly", "writeDir", "materials", "outputType", "artifactPath", "version")); err != nil {
		return err
	}
	if n.ExecutionBinding != nil {
		if err := n.ExecutionBinding.ValidateFor(n.Requirements); err != nil {
			return e.Wrap(e.CodeInvalidCatalog, err,
				"build node %q has invalid execution binding", n.ID)
		}
	}
	if !canonicalNodeID.MatchString(n.Component) || n.ID != "build-"+n.Component {
		return e.New(e.CodeInvalidCatalog,
			"build node %q must be named build-<canonical component>", n.ID)
	}
	if len(n.Needs) == 0 {
		return e.New(e.CodeInvalidCatalog,
			"build node %q must depend on one pinned fetch", n.ID)
	}
	if n.ToolchainProducer != nil {
		p := n.ToolchainProducer
		if n.BuilderType != BuilderOCIHermetic || n.Network != NetworkNone || n.Toolchain != "" || !canonicalNodeID.MatchString(p.Name) || !canonicalNodeID.MatchString(p.Component) || !canonical.IsDigest(p.BuildDigest) || p.Platform != n.Platform || !strings.HasPrefix(n.Platform, "linux/") {
			return e.New(e.CodeEngineCapability, "source node %q lacks an exact offline native runtime producer", n.ID)
		}
	} else if err := validateBuildToolchain(n); err != nil {
		return err
	}
	if err := target.ValidateExecutablePlatform(n.Platform); err != nil {
		return err
	}
	arch := target.ExecutableArch(n.Platform)
	if n.BuilderType == BuilderNativeGo {
		if n.ToolchainPlatform != n.Platform || n.OutputType != "host-package" || n.Requirements != nil || n.ExecutionBinding != nil || len(n.Materials) != 0 || len(n.Patches) != 0 || len(n.Command) == 0 || n.Command[0] != "go" || !canonical.IsDigest(n.Toolchain) {
			return e.New(e.CodeEngineCapability, "native Go requires a host-matching SDK identity and an unpatched host-package producer")
		}
	} else if n.Platform == "darwin/arm64" {
		if n.ToolchainPlatform != "linux/arm64" || n.BuilderType != BuilderOCIHermetic || (n.OutputType != "host-package" && n.OutputType != "tarball") || n.Requirements != nil || n.ExecutionBinding != nil {
			return e.New(e.CodeEngineCapability, "Mac executable source builds require a plain Linux ARM64 OCI toolchain without execution requirements")
		}
	} else if n.ToolchainPlatform != "" && (n.ProducedToolchain == nil || n.ToolchainPlatform != n.Platform) {
		return e.New(e.CodeInvalidCatalog, "native Linux OCI builds must not override their toolchain platform")
	}
	wantNetwork := NetworkNone
	if n.BuilderType == BuilderBuildKit || n.BuilderType == BuilderNativeGo {
		wantNetwork = NetworkDefault
	}
	if n.Network != wantNetwork {
		return e.New(e.CodeInvalidCatalog,
			"build node %q network mode %q differs from builder mode %q", n.ID, n.Network, wantNetwork)
	}
	if err := validateBuildEnv(n.ID, arch, n.Platform, n.BuilderType, n.Env); err != nil {
		return err
	}
	if err := validatePatches(n); err != nil {
		return err
	}
	if err := validateCommand(n.ID+" build", n.Command); err != nil {
		return err
	}
	if n.Workdir != "/src" {
		return e.New(e.CodeInvalidCatalog,
			"build node %q workdir %q is outside the fixed /src root", n.ID, n.Workdir)
	}
	if n.WriteDir == "" || n.SourceReadOnly != (n.BuilderType != BuilderNativeGo) {
		return e.New(e.CodeEngineCapability,
			"build node %q requires sourceReadOnly=true and a private writeDir", n.ID)
	}
	if !safeRelativePath(n.SourceDest) || !safeRelativePath(n.WriteDir) || !safeRelativePath(n.ArtifactPath) {
		return e.New(e.CodeInvalidCatalog,
			"build node %q source/output paths must be bounded relative paths", n.ID)
	}
	if !strings.HasPrefix(n.ArtifactPath, n.WriteDir+"/") {
		return e.New(e.CodeInvalidCatalog,
			"build node %q artifactPath %q is outside private writeDir %q", n.ID, n.ArtifactPath, n.WriteDir)
	}
	if !exactGitSHA.MatchString(n.SourceCommit) || !exactGitSHA.MatchString(n.SourceTreeHash) ||
		!canonical.IsDigest(n.VendorSpecDigest) {
		return e.New(e.CodeUnpinnedSource,
			"build node %q does not carry exact source/tree/vendor pins", n.ID)
	}
	if !knownOutputTypes[n.OutputType] {
		return e.New(e.CodeInvalidCatalog,
			"build node %q has unknown outputType %q", n.ID, n.OutputType)
	}
	if !safeVersion(n.Version) {
		return e.New(e.CodeInvalidCatalog, "build node %q has no canonical component version", n.ID)
	}
	if err := validateMaterialBindings(n.ID, n.Materials); err != nil {
		return err
	}
	switch n.BuilderType {
	case BuilderBuildKit:
		if err := execution.ValidateBuildKitCommand(n.ID, n.Command, n.BuildKitProfile == execution.RootlessNestedBuildProfile && n.BuildKitProfileGrant == n.BuildKitProfile); err != nil {
			return err
		}
		if len(n.Materials) != 0 {
			return e.New(e.CodeEngineCapability,
				"rootless BuildKit node %q does not support material inputs", n.ID)
		}
		if n.OutputType != "oci-image" && n.BuildKitProfile == "" || n.FlakeRef != "" || n.FlakeOutput != "" || n.FlakeLockDigest != "" {
			return e.New(e.CodeInvalidCatalog, "rootless BuildKit node %q requires an OCI export and build arguments", n.ID)
		}
	case BuilderOCIHermetic, BuilderNativeGo:
		if n.FlakeRef != "" || n.FlakeOutput != "" || n.FlakeLockDigest != "" {
			return e.New(e.CodeInvalidCatalog,
				"OCI build node %q must not carry Nix flake fields", n.ID)
		}
	case BuilderNix:
		if len(n.Materials) != 0 {
			return e.New(e.CodeEngineCapability,
				"Nix build node %q does not support material inputs", n.ID)
		}
		if !safeReference(n.FlakeRef) || !flakeOutput.MatchString(n.FlakeOutput) ||
			!canonical.IsDigest(n.FlakeLockDigest) {
			return e.New(e.CodeUnpinnedSource,
				"Nix build node %q requires exact flake ref/output/closure pins", n.ID)
		}
	default:
		return e.New(e.CodeInvalidCatalog,
			"build node %q has unknown builderType %q", n.ID, n.BuilderType)
	}
	return nil
}

func validateVMImageNode(n Node) error {
	if err := rejectUnexpectedNodeFields(n, allowFields(
		"requirements", "executionBinding", "component", "builderType", "toolchain", "producedToolchain", "toolchainPlatform",
		"platform", "network", "patches", "command", "workdir", "sourceDest",
		"sourceCommit", "sourceTreeHash", "vendorSpecDigest", "sourcePreparationDigest", "disk", "packer",
		"materials", "outputType", "artifactPath", "version")); err != nil {
		return err
	}
	if n.ExecutionBinding != nil {
		if err := n.ExecutionBinding.ValidateFor(n.Requirements); err != nil {
			return e.Wrap(e.CodeInvalidCatalog, err,
				"VM build node %q has invalid execution binding", n.ID)
		}
	}
	if !canonicalNodeID.MatchString(n.Component) || n.ID != "build-"+n.Component {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q must be named build-<canonical component>", n.ID)
	}
	if len(n.Needs) == 0 {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q requires one pinned source dependency", n.ID)
	}
	if err := validateBuildToolchain(n); err != nil {
		return err
	}
	if _, ok := platformArch(n.Platform); !ok {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q platform %q is not linux/amd64 or linux/arm64", n.ID, n.Platform)
	}
	if err := validateVMRequirements(n); err != nil {
		return err
	}
	hostPlatform := execution.HostPlatform(n.ToolchainPlatform)
	if !slices.Contains(n.Requirements.AllowedHostPlatforms, hostPlatform) {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q toolchain platform %q is not an allowed execution host", n.ID, n.ToolchainPlatform)
	}
	if n.ExecutionBinding != nil && n.ExecutionBinding.Class.HostPlatform != hostPlatform {
		return e.New(e.CodeEngineCapability,
			"VM build node %q toolchain platform %q differs from selected execution host %q",
			n.ID, n.ToolchainPlatform, n.ExecutionBinding.Class.HostPlatform)
	}
	if n.Network != NetworkNone && (n.Network != NetworkDefault || n.Packer == nil) {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q has unsupported network mode %q", n.ID, n.Network)
	}
	if err := validatePatches(n); err != nil {
		return err
	}
	if n.Workdir != "/src" || !safeRelativePath(n.SourceDest) || !safeRelativePath(n.ArtifactPath) {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q source and output paths are not bounded beneath their private roots", n.ID)
	}
	if !exactGitSHA.MatchString(n.SourceCommit) || !exactGitSHA.MatchString(n.SourceTreeHash) ||
		!canonical.IsDigest(n.VendorSpecDigest) {
		return e.New(e.CodeUnpinnedSource,
			"VM build node %q does not carry exact source/tree/vendor pins", n.ID)
	}
	if n.OutputType != "disk-image" || n.Disk == nil || n.Disk.Format != "qcow2" ||
		(n.Disk.Encryption != "none" && n.Disk.Encryption != "luks2") {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q requires a qcow2 disk-image with encryption none or luks2", n.ID)
	}
	if !safeVersion(n.Version) {
		return e.New(e.CodeInvalidCatalog, "VM build node %q has no canonical component version", n.ID)
	}
	commandProducer := len(n.Command) != 0
	packerProducer := n.Packer != nil
	if commandProducer == packerProducer {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q requires exactly one command or Packer producer", n.ID)
	}
	if commandProducer {
		if len(n.Materials) != 0 {
			return e.New(e.CodeEngineCapability,
				"VM command node %q has no typed material-manifest handoff", n.ID)
		}
		return validateCommand(n.ID+" VM build", n.Command)
	}
	if err := validateIRPackerConfig(n.ID, n.Packer); err != nil {
		return err
	}
	if n.Packer.AcquisitionArchive != "" && n.Packer.AcquisitionArchive == n.ArtifactPath {
		return e.New(e.CodeInvalidCatalog, "VM build node %q acquisition carrier is its disk payload", n.ID)
	}
	if n.Packer.GuestSBOMFile != "" {
		found := false
		for _, material := range n.Materials {
			found = found || material.Binding == n.Packer.GuestScannerBinding
		}
		if !found || n.Packer.GuestSBOMFile == n.ArtifactPath || n.Packer.GuestSBOMFile == n.Packer.AcquisitionArchive {
			return e.New(e.CodeInvalidCatalog, "guest inventory requires a distinct report and exact scanner material")
		}
	}
	if err := validateMaterialBindings(n.ID, n.Materials); err != nil {
		return err
	}
	bindings := make([]string, 0, len(n.Materials))
	for _, binding := range n.Materials {
		bindings = append(bindings, binding.Binding)
	}
	if err := material.ValidateProjection(n.Packer.MaterialManifest, bindings); err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err,
			"VM build node %q has invalid Packer material manifest projection", n.ID)
	}
	return nil
}

func validateVMRequirements(n Node) error {
	requirements := n.Requirements
	if requirements == nil || requirements.Resources == nil ||
		requirements.Resources.CPUMillis == 0 || requirements.Resources.MemoryMiB == 0 ||
		requirements.Resources.EphemeralStorageMiB == 0 || len(requirements.AllowedHostPlatforms) == 0 ||
		len(requirements.Capabilities) != 1 ||
		(requirements.Capabilities[0].Name != execution.CapabilityKVM && requirements.Capabilities[0].Name != execution.CapabilityHVF) || requirements.TimeoutSeconds == 0 {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q requires complete resources, host platforms, virtualization policy, and timeout", n.ID)
	}
	if requirements.Capabilities[0].Policy == execution.CapabilityRequired {
		expectedHost := n.Platform
		if requirements.Capabilities[0].Name == execution.CapabilityHVF {
			expectedHost = "darwin/" + target.Arch(n.Platform)
		}
		if n.ToolchainPlatform != expectedHost {
			return e.New(e.CodeEngineCapability,
				"VM build node %q requires %s on guest-matching host platform %q", n.ID, requirements.Capabilities[0].Name, expectedHost)
		}
		if n.ExecutionBinding != nil && string(n.ExecutionBinding.Class.HostPlatform) != expectedHost {
			return e.New(e.CodeEngineCapability,
				"VM build node %q requires %s on guest-matching host platform %q", n.ID, requirements.Capabilities[0].Name, expectedHost)
		}
	}
	return nil
}

func validateIRPackerConfig(nodeID string, config *PackerConfig) error {
	if config == nil || !safetext.Valid(config.ProjectPath, 4096, false) ||
		(config.ProjectPath != "." && !safeRelativePath(config.ProjectPath)) || strings.ContainsAny(config.ProjectPath, "{}") {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q has an unsafe Packer project path", nodeID)
	}
	if config.AcquisitionArchive != "" && (!safetext.Valid(config.AcquisitionArchive, 4096, false) ||
		!safeRelativePath(config.AcquisitionArchive) || config.AcquisitionArchive == "." || strings.ContainsAny(config.AcquisitionArchive, "{}")) {
		return e.New(e.CodeInvalidCatalog, "VM build node %q has an unsafe acquisition archive path", nodeID)
	}
	if (config.GuestSBOMFile == "") != (config.GuestScannerBinding == "") || config.GuestSBOMFile != "" && (!safetext.Valid(config.GuestSBOMFile, 4096, false) || !safeRelativePath(config.GuestSBOMFile) || config.GuestSBOMFile == "." || strings.ContainsAny(config.GuestSBOMFile, "{}") || !canonicalNodeID.MatchString(config.GuestScannerBinding)) {
		return e.New(e.CodeInvalidCatalog, "VM build node %q has an invalid guest inventory carrier", nodeID)
	}
	if !safetext.Valid(config.BuildName, 256, false) || strings.ContainsAny(config.BuildName, ",*?[]\\") {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q has an unsafe or inexact Packer build name", nodeID)
	}
	if !safetext.Valid(config.PackerVersion, 64, false) ||
		strings.TrimSpace(config.PackerVersion) != config.PackerVersion ||
		strings.IndexFunc(config.PackerVersion, unicode.IsSpace) >= 0 {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q has no exact bounded Packer version", nodeID)
	}
	public := make([]packertransport.Variable, len(config.Variables))
	previous := ""
	for index, variable := range config.Variables {
		if index > 0 && variable.Name <= previous {
			return e.New(e.CodeInvalidCatalog,
				"VM build node %q Packer variables must be sorted by unique name", nodeID)
		}
		previous = variable.Name
		public[index] = packertransport.Variable{Name: variable.Name, Value: variable.Value}
	}
	reserved := []string{
		config.ArchitectureVariable,
		config.AcceleratorVariable,
		config.MaterialManifestVariable,
		config.OutputDirectoryVariable,
	}
	if (config.SSHPrivateKeyVariable == "") != (config.SSHPublicKeyVariable == "") {
		return e.New(e.CodeInvalidCatalog,
			"VM build node %q must declare both Packer SSH key variables or neither", nodeID)
	}
	if config.SSHPrivateKeyVariable != "" {
		reserved = append(reserved, config.SSHPrivateKeyVariable, config.SSHPublicKeyVariable)
	}
	for _, optional := range []string{
		config.BuildLogDirectoryVariable,
		config.HTTPDirectoryVariable,
	} {
		if optional != "" {
			reserved = append(reserved, optional)
		}
	}
	if err := packertransport.ValidateVariables(reserved, public); err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err,
			"VM build node %q has invalid Packer variable bindings", nodeID)
	}
	return nil
}

func validateMaterialBindings(nodeID string, bindings []MaterialBinding) error {
	components := make(map[string]string, len(bindings))
	producers := make(map[string]string, len(bindings))
	previous := ""
	for index, binding := range bindings {
		if _, err := material.StagingPath(binding.Binding); err != nil {
			return e.Wrap(e.CodeInvalidCatalog, err,
				"build node %q material binding %d", nodeID, index)
		}
		if index > 0 && binding.Binding <= previous {
			return e.New(e.CodeInvalidCatalog,
				"build node %q material bindings must be sorted and unique", nodeID)
		}
		previous = binding.Binding
		if !canonicalNodeID.MatchString(binding.Component) || !canonicalNodeID.MatchString(binding.Producer) {
			return e.New(e.CodeInvalidCatalog,
				"build node %q material %q has a non-canonical component or producer", nodeID, binding.Binding)
		}
		if prior, duplicate := components[binding.Component]; duplicate {
			return e.New(e.CodeInvalidCatalog,
				"build node %q bindings %q and %q select component %q",
				nodeID, prior, binding.Binding, binding.Component)
		}
		if prior, duplicate := producers[binding.Producer]; duplicate {
			return e.New(e.CodeInvalidCatalog,
				"build node %q bindings %q and %q select producer %q",
				nodeID, prior, binding.Binding, binding.Producer)
		}
		components[binding.Component] = binding.Binding
		producers[binding.Producer] = binding.Binding
	}
	return nil
}

func sourceDependency(node Node, byID map[string]Node) (Node, error) {
	var fetch Node
	for _, dependency := range node.Needs {
		candidate := byID[dependency]
		if candidate.Kind != KindFetch {
			continue
		}
		if fetch.ID != "" {
			return Node{}, e.New(e.CodeInvalidCatalog,
				"build node %q depends on more than one source fetch", node.ID)
		}
		fetch = candidate
	}
	if fetch.ID == "" {
		return Node{}, e.New(e.CodeInvalidCatalog,
			"build node %q has no pinned source fetch dependency", node.ID)
	}
	return fetch, nil
}

func validateMaterialDependencies(node Node, byID map[string]Node, fetchID string) error {
	expected := make(map[string]MaterialBinding, len(node.Materials))
	for _, binding := range node.Materials {
		producer, ok := byID[binding.Producer]
		if !ok || (producer.Kind != KindBuild && producer.Kind != KindPull) ||
			producer.Component != binding.Component {
			return e.New(e.CodeInvalidCatalog,
				"build node %q material %q does not bind producer %q for component %q",
				node.ID, binding.Binding, binding.Producer, binding.Component)
		}
		if producer.OutputType == OutputOCILayout {
			return e.New(e.CodeEngineCapability,
				"build node %q material %q binds an OCI layout, which is not one regular file", node.ID, binding.Binding)
		}
		expected[binding.Producer] = binding
	}
	for _, dependency := range node.Needs {
		if dependency == fetchID {
			continue
		}
		if _, ok := expected[dependency]; !ok {
			return e.New(e.CodeInvalidCatalog,
				"build node %q has undeclared material producer dependency %q", node.ID, dependency)
		}
		delete(expected, dependency)
	}
	if len(expected) != 0 {
		return e.New(e.CodeInvalidCatalog,
			"build node %q omits one or more declared material producer dependencies", node.ID)
	}
	return nil
}

func validatePullNode(n Node) error {
	if err := rejectUnexpectedNodeFields(n, allowFields(
		"component", "artifact", "digest", "platform", "network", "env",
		"outputType", "artifactPath", "version", "executableArchive", "imageParentDigest")); err != nil {
		return err
	}
	if !canonicalNodeID.MatchString(n.Component) || n.ID != "pull-"+n.Component {
		return e.New(e.CodeInvalidCatalog,
			"pull node %q must be named pull-<canonical component>", n.ID)
	}
	if len(n.Needs) != 0 {
		return e.New(e.CodeInvalidCatalog, "pull node %q must not have dependencies", n.ID)
	}
	if !safeReference(n.Artifact) || !canonical.IsDigest(n.Digest) {
		return e.New(e.CodeUnpinnedSource,
			"pull node %q requires an artifact transport and exact content digest", n.ID)
	}
	if err := target.ValidateExecutablePlatform(n.Platform); err != nil {
		return err
	}
	if n.Platform == "darwin/arm64" && (n.OutputType != "host-package" || !strings.HasPrefix(n.Artifact, "https://")) {
		return e.New(e.CodeEngineCapability, "native tool acquisition requires an HTTPS host executable")
	}
	if n.Network != NetworkDefault {
		return e.New(e.CodeInvalidCatalog,
			"pull node %q network mode %q is invalid; acquisition requires %q", n.ID, n.Network, NetworkDefault)
	}
	if !safeVersion(n.Version) {
		return e.New(e.CodeInvalidCatalog, "pull node %q has no canonical component version", n.ID)
	}
	if err := validatePullArtifact(n); err != nil {
		return err
	}
	if n.ImageParentDigest != "" && n.OutputType != "oci-image" {
		return e.New(e.CodeInvalidCatalog, "image parent is valid only for OCI image pulls")
	}
	if n.ExecutableArchive != nil {
		if (n.ExecutableArchive.Format != "" && n.ExecutableArchive.Format != "zip") || n.OutputType != "host-package" || !strings.HasPrefix(n.Artifact, "https://") ||
			!safeRelativePath(n.ExecutableArchive.Member) || !canonical.IsDigest(n.ExecutableArchive.Digest) {
			return e.New(e.CodeInvalidCatalog, "release executable %q requires a pinned HTTPS archive and exact regular member", n.ID)
		}
		if err := validateArchiveCompanions(n); err != nil {
			return err
		}
	}
	switch n.OutputType {
	case "oci-image":
		if n.ArtifactPath != "" || len(n.Env) != 0 {
			return e.New(e.CodeInvalidCatalog,
				"OCI pull node %q must not carry a file path or packaging environment", n.ID)
		}
	case "host-package":
		if !safeRelativePath(n.ArtifactPath) {
			return e.New(e.CodeInvalidCatalog,
				"pull node %q artifactPath %q is not bounded and relative", n.ID, n.ArtifactPath)
		}
		if err := validateSourceDateOnly(n.ID, n.Env); err != nil {
			return err
		}
	case "raw", "tarball":
		if !safeRelativePath(n.ArtifactPath) || len(n.Env) != 0 {
			return e.New(e.CodeInvalidCatalog,
				"byte-preserving pull node %q requires a bounded artifactPath and no environment", n.ID)
		}
	default:
		return e.New(e.CodeInvalidCatalog,
			"pull node %q outputType %q is not valid for byte-preserving acquisition", n.ID, n.OutputType)
	}
	return nil
}

func validateVerifyNode(n Node) error {
	if err := rejectUnexpectedNodeFields(n, allowFields()); err != nil {
		return err
	}
	if n.ID != "verify" {
		return e.New(e.CodeInvalidCatalog,
			"terminal verify node must have canonical ID %q, got %q", "verify", n.ID)
	}
	return nil
}

func validateBuildEnv(nodeID, arch, platform, builder string, env []EnvVar) error {
	allowed := make(map[string]bool, prealloc.Hint(len(allowedBuildEnv), len(env)))
	for name, admitted := range allowedBuildEnv {
		allowed[name] = admitted
	}
	for _, variable := range env {
		if sourceenv.ValidName(variable.Name) {
			allowed[variable.Name] = true
		}
	}
	values, err := validateEnv(nodeID, env, allowed)
	if err != nil {
		return err
	}
	osName, _, _ := strings.Cut(platform, "/")
	required := map[string]string{
		"TZ": "UTC", "LC_ALL": "C", "GOTOOLCHAIN": "local", "GOOS": osName,
		"GOARCH": arch, "GOFLAGS": "-trimpath -buildvcs=false",
	}
	for name, want := range required {
		if values[name] != want {
			return e.New(e.CodeInvalidCatalog,
				"build node %q environment %s=%q, want %q", nodeID, name, values[name], want)
		}
	}
	if values["CGO_ENABLED"] != "0" && values["CGO_ENABLED"] != "1" {
		return e.New(e.CodeInvalidCatalog,
			"build node %q environment CGO_ENABLED must be 0 or 1", nodeID)
	}
	if osName == "darwin" && values["CGO_ENABLED"] != "0" && builder != BuilderNativeGo {
		return e.New(e.CodeEngineCapability, "Mac executable cross-compilation requires CGO_ENABLED=0")
	}
	if !positiveEpoch(values["SOURCE_DATE_EPOCH"]) {
		return e.New(e.CodeUnpinnedSource,
			"build node %q requires a positive pinned SOURCE_DATE_EPOCH", nodeID)
	}
	if arch == "amd64" {
		if values["GOAMD64"] != "v1" || values["GOARM64"] != "" {
			return e.New(e.CodeInvalidCatalog,
				"build node %q requires GOAMD64=v1 and no GOARM64", nodeID)
		}
	} else if values["GOARM64"] != "v8.0" || values["GOAMD64"] != "" {
		return e.New(e.CodeInvalidCatalog,
			"build node %q requires GOARM64=v8.0 and no GOAMD64", nodeID)
	}
	if cc, ok := values["CC"]; ok && strings.TrimSpace(cc) == "" {
		return e.New(e.CodeInvalidCatalog, "build node %q carries an empty CC pin", nodeID)
	}
	return nil
}

func validateSourceDateOnly(nodeID string, env []EnvVar) error {
	values, err := validateEnv(nodeID, env, map[string]bool{"SOURCE_DATE_EPOCH": true})
	if err != nil {
		return err
	}
	if len(values) != 1 || !positiveEpoch(values["SOURCE_DATE_EPOCH"]) {
		return e.New(e.CodeUnpinnedSource,
			"pull node %q requires exactly one positive SOURCE_DATE_EPOCH pin", nodeID)
	}
	return nil
}

func validateEnv(nodeID string, env []EnvVar, allowed map[string]bool) (map[string]string, error) {
	values := make(map[string]string, len(env))
	previous := ""
	for i, variable := range env {
		if !allowed[variable.Name] {
			return nil, e.New(e.CodeInvalidCatalog,
				"node %q environment variable %q is not allow-listed", nodeID, variable.Name)
		}
		if i > 0 && variable.Name <= previous {
			return nil, e.New(e.CodeInvalidCatalog,
				"node %q environment must be strictly sorted by unique name", nodeID)
		}
		if strings.ContainsRune(variable.Value, '\x00') {
			return nil, e.New(e.CodeInvalidCatalog,
				"node %q environment variable %q contains NUL", nodeID, variable.Name)
		}
		previous = variable.Name
		values[variable.Name] = variable.Value
	}
	return values, nil
}

func validatePatches(n Node) error {
	seen := make(map[string]bool, len(n.Patches))
	for i, patch := range n.Patches {
		if !safeRelativePath(patch.Name) || seen[patch.Name] {
			return e.New(e.CodeInvalidCatalog,
				"build node %q patch[%d] name %q is unsafe or duplicated", n.ID, i, patch.Name)
		}
		seen[patch.Name] = true
		if !canonical.IsDigest(patch.SHA256) {
			return e.New(e.CodeUnpinnedSource,
				"build node %q patch %q has no exact digest pin", n.ID, patch.Name)
		}
		sum := sha256.Sum256([]byte(patch.Content))
		if "sha256:"+hex.EncodeToString(sum[:]) != patch.SHA256 {
			return e.New(e.CodeUnpinnedSource,
				"build node %q patch %q content does not match its digest", n.ID, patch.Name)
		}
	}
	return nil
}

func validateCommand(label string, command []string) error {
	if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
		return e.New(e.CodeInvalidCatalog, "%s command is empty", label)
	}
	for _, argument := range command {
		if strings.ContainsRune(argument, '\x00') {
			return e.New(e.CodeInvalidCatalog, "%s command contains NUL", label)
		}
	}
	return nil
}

func exactOCIIdentity(reference string) bool {
	if canonical.IsDigest(reference) {
		return true
	}
	prefix, digest, ok := strings.Cut(reference, "@")
	return ok && prefix != "" && !strings.Contains(prefix, "@") && safeReference(prefix) && canonical.IsDigest(digest)
}

func platformArch(platform string) (string, bool) {
	if err := target.ValidatePlatform(platform); err != nil {
		return "", false
	}
	return target.Arch(platform), true
}

// Companions land beside the executable under their base names; every
// delivered name must be distinct and every member exactly pinned.
func validateArchiveCompanions(n Node) error {
	names := map[string]bool{n.Component: true, path.Base(n.ExecutableArchive.Member): true}
	for i, companion := range n.ExecutableArchive.Companions {
		if !safeRelativePath(companion.Member) || !canonical.IsDigest(companion.Digest) ||
			(i > 0 && n.ExecutableArchive.Companions[i-1].Member >= companion.Member) || names[path.Base(companion.Member)] {
			return e.New(e.CodeInvalidCatalog, "release executable %q requires sorted, distinct and pinned companion members", n.ID)
		}
		names[path.Base(companion.Member)] = true
	}
	return nil
}

func safeRelativePath(value string) bool {
	return value != "." && value == strings.TrimSpace(value) && fs.ValidPath(value) &&
		!strings.Contains(value, `\`)
}

func safeReference(value string) bool {
	return value != "" && value == strings.TrimSpace(value) &&
		!strings.ContainsAny(value, "\x00\r\n\t ")
}

func safeVersion(value string) bool {
	return value != "" && value == strings.TrimSpace(value) &&
		!strings.ContainsAny(value, "\x00\r\n\t ")
}

func positiveEpoch(value string) bool {
	epoch, err := strconv.ParseInt(value, 10, 64)
	return err == nil && epoch > 0 && strconv.FormatInt(epoch, 10) == value
}

func validateAcyclic(nodes []Node, byID map[string]Node) error {
	state := make(map[string]uint8, len(nodes))
	var visit func(string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return e.New(e.CodeInvalidCatalog, "IR graph contains a dependency cycle at node %q", id)
		case 2:
			return nil
		}
		state[id] = 1
		for _, dependency := range byID[id].Needs {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for _, node := range nodes {
		if err := visit(node.ID); err != nil {
			return err
		}
	}
	return nil
}

func allowFields(fields ...string) map[string]bool {
	allowed := map[string]bool{"id": true, "kind": true, "needs": true}
	for _, field := range fields {
		allowed[field] = true
	}
	return allowed
}

// rejectUnexpectedNodeFields makes new Node fields fail closed by default. Adding a
// field to the IR therefore requires an explicit semantic decision for every kind,
// rather than silently extending an executable caller-composed document.
func rejectUnexpectedNodeFields(n Node, allowed map[string]bool) error {
	value, typ := reflect.ValueOf(n), reflect.TypeOf(n)
	for i := 0; i < value.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name == "" || name == "-" || allowed[name] || value.Field(i).IsZero() {
			continue
		}
		return e.New(e.CodeInvalidCatalog,
			"%s node %q carries forbidden field %s", n.Kind, n.ID, name)
	}
	return nil
}
