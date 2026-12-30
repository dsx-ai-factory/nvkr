// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"slices"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/inventoryidentity"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
	"sigs.k8s.io/yaml"
)

// LogicalNode is the explicit T1 build-identity DTO. It intentionally cannot carry
// source/artifact/flake transport locators. OCI references are reduced to their
// immutable manifest digest while constructing this value, excluding their transport
// registry/name prefix. Inventory.RepositoryPrefix is a publication namespace, not
// a transport locator, and intentionally participates in logical identity.
type LogicalNode struct {
	ToolchainProducer *RuntimeProducer                   `json:"toolchainProducer,omitempty"`
	Inventory         *inventoryidentity.ProducerBinding `json:"inventory,omitempty"`
	Files             []material.FileTree                `json:"files,omitempty"`
	ImageParentDigest string                             `json:"imageParentDigest,omitempty"`
	ID                string                             `json:"id"`
	Kind              string                             `json:"kind"`
	Needs             []string                           `json:"needs,omitempty"`

	Commit                  string             `json:"commit,omitempty"`
	TreeHash                string             `json:"treeHash,omitempty"`
	Dest                    string             `json:"dest,omitempty"`
	VendorCmd               []string           `json:"vendorCmd,omitempty"`
	VendorImage             string             `json:"vendorImage,omitempty"`
	Digest                  string             `json:"digest,omitempty"`
	ExecutableArchive       *ExecutableArchive `json:"executableArchive,omitempty"`
	Component               string             `json:"component,omitempty"`
	BuilderType             string             `json:"builderType,omitempty"`
	BuildKitProfile         string             `json:"buildKitProfile,omitempty"`
	BuildKitProfileGrant    string             `json:"buildKitProfileGrant,omitempty"`
	Tool                    string             `json:"tool,omitempty"`
	FlakeOutput             string             `json:"flakeOutput,omitempty"`
	FlakeLockDigest         string             `json:"flakeLockDigest,omitempty"`
	Toolchain               string             `json:"toolchain,omitempty"`
	ProducedToolchain       *ProducedToolchain `json:"producedToolchain,omitempty"`
	ToolchainPlatform       string             `json:"toolchainPlatform,omitempty"`
	Platform                string             `json:"platform,omitempty"`
	Network                 string             `json:"network,omitempty"`
	Env                     []EnvVar           `json:"env,omitempty"`
	Patches                 []PatchRef         `json:"patches,omitempty"`
	Command                 []string           `json:"command,omitempty"`
	Workdir                 string             `json:"workdir,omitempty"`
	SourceDest              string             `json:"sourceDest,omitempty"`
	SourceCommit            string             `json:"sourceCommit,omitempty"`
	SourceTreeHash          string             `json:"sourceTreeHash,omitempty"`
	VendorSpecDigest        string             `json:"vendorSpecDigest,omitempty"`
	SourcePreparationDigest string             `json:"sourcePreparationDigest,omitempty"`
	SourceReadOnly          bool               `json:"sourceReadOnly,omitempty"`
	WriteDir                string             `json:"writeDir,omitempty"`
	Disk                    *DiskSpec          `json:"disk,omitempty"`
	Packer                  *PackerConfig      `json:"packer,omitempty"`
	Materials               []MaterialBinding  `json:"materials,omitempty"`
	OutputType              string             `json:"outputType,omitempty"`
	ArtifactPath            string             `json:"artifactPath,omitempty"`
	Version                 string             `json:"version,omitempty"`
}

// LogicalGraph is the native graph shape accepted by build identity computation. The
// transport-bearing Graph is fully validated first and then projected into this
// structurally transport-free DTO.
type LogicalGraph struct {
	SchemaVersion string        `json:"schemaVersion"`
	Platform      string        `json:"platform"`
	Nodes         []LogicalNode `json:"nodes"`
}

type buildIdentityFieldRule uint8

const (
	includeLogicalValueInBuildIdentity buildIdentityFieldRule = iota + 1
	includeContentReferenceInBuildIdentity
	excludeTransportFromBuildIdentity
	excludeExecutionMetadataFromBuildIdentity
)

// These exhaustive rules are checked reflectively in marshal_test.go.
// They make adding a field to a full graph type a deliberate Build-identity boundary
// decision instead of silently inheriting a serializer's behavior.
var nodeBuildIdentityRules = map[string]buildIdentityFieldRule{
	"ToolchainProducer":       includeLogicalValueInBuildIdentity,
	"Inventory":               includeLogicalValueInBuildIdentity,
	"Files":                   includeLogicalValueInBuildIdentity,
	"ID":                      includeLogicalValueInBuildIdentity,
	"Kind":                    includeLogicalValueInBuildIdentity,
	"Needs":                   includeLogicalValueInBuildIdentity,
	"Requirements":            excludeExecutionMetadataFromBuildIdentity,
	"ExecutionBinding":        excludeExecutionMetadataFromBuildIdentity,
	"Repo":                    excludeTransportFromBuildIdentity,
	"Commit":                  includeLogicalValueInBuildIdentity,
	"TreeHash":                includeLogicalValueInBuildIdentity,
	"Dest":                    includeLogicalValueInBuildIdentity,
	"VendorCmd":               includeLogicalValueInBuildIdentity,
	"VendorImage":             includeContentReferenceInBuildIdentity,
	"Artifact":                excludeTransportFromBuildIdentity,
	"Digest":                  includeLogicalValueInBuildIdentity,
	"ImageParentDigest":       includeLogicalValueInBuildIdentity,
	"ExecutableArchive":       includeLogicalValueInBuildIdentity,
	"Component":               includeLogicalValueInBuildIdentity,
	"BuilderType":             includeLogicalValueInBuildIdentity,
	"BuildKitProfile":         includeLogicalValueInBuildIdentity,
	"BuildKitProfileGrant":    includeLogicalValueInBuildIdentity,
	"Tool":                    includeLogicalValueInBuildIdentity,
	"FlakeRef":                excludeTransportFromBuildIdentity,
	"FlakeOutput":             includeLogicalValueInBuildIdentity,
	"FlakeLockDigest":         includeLogicalValueInBuildIdentity,
	"Toolchain":               includeContentReferenceInBuildIdentity,
	"ProducedToolchain":       includeLogicalValueInBuildIdentity,
	"ToolchainPlatform":       includeLogicalValueInBuildIdentity,
	"Platform":                includeLogicalValueInBuildIdentity,
	"Network":                 includeLogicalValueInBuildIdentity,
	"Env":                     includeLogicalValueInBuildIdentity,
	"Patches":                 includeLogicalValueInBuildIdentity,
	"Command":                 includeLogicalValueInBuildIdentity,
	"Workdir":                 includeLogicalValueInBuildIdentity,
	"SourceDest":              includeLogicalValueInBuildIdentity,
	"SourceCommit":            includeLogicalValueInBuildIdentity,
	"SourceTreeHash":          includeLogicalValueInBuildIdentity,
	"VendorSpecDigest":        includeLogicalValueInBuildIdentity,
	"SourcePreparationDigest": includeLogicalValueInBuildIdentity,
	"SourcePreparation":       excludeTransportFromBuildIdentity,
	"SourceReadOnly":          includeLogicalValueInBuildIdentity,
	"WriteDir":                includeLogicalValueInBuildIdentity,
	"Disk":                    includeLogicalValueInBuildIdentity,
	"Packer":                  includeLogicalValueInBuildIdentity,
	"Materials":               includeLogicalValueInBuildIdentity,
	"OutputType":              includeLogicalValueInBuildIdentity,
	"ArtifactPath":            includeLogicalValueInBuildIdentity,
	"Version":                 includeLogicalValueInBuildIdentity,
}

var graphBuildIdentityRules = map[string]buildIdentityFieldRule{
	"SchemaVersion": includeLogicalValueInBuildIdentity,
	"Platform":      includeLogicalValueInBuildIdentity,
	"Nodes":         includeLogicalValueInBuildIdentity,
}

// Normalize enforces a canonical ordering on the graph: nodes by ID, and within
// each node the Needs and Env slices sorted. Serialization is only deterministic
// if the in-memory graph is canonical first (NVKR-FR-RC-017).
func (g *Graph) Normalize() {
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID })
	for i := range g.Nodes {
		n := &g.Nodes[i]
		sort.Strings(n.Needs)
		sort.Slice(n.Env, func(a, b int) bool { return n.Env[a].Name < n.Env[b].Name })
		sort.Slice(n.Materials, func(a, b int) bool { return n.Materials[a].Binding < n.Materials[b].Binding })
		if n.Packer != nil {
			sort.Slice(n.Packer.Variables, func(a, b int) bool {
				return n.Packer.Variables[a].Name < n.Packer.Variables[b].Name
			})
		}
	}
}

// normalizedCopy returns a defensive copy after the public boundary has required
// canonical authoring order. It does not make unsorted caller input acceptable;
// Graph.Validate rejects that input before serialization or identity computation.
func (g Graph) normalizedCopy() Graph {
	c := g
	c.Nodes = append([]Node(nil), g.Nodes...)
	for i := range c.Nodes {
		c.Nodes[i].Inventory = g.Nodes[i].Inventory.Clone()
		c.Nodes[i].Files = material.CloneFileTrees(g.Nodes[i].Files)
		c.Nodes[i].Needs = append([]string(nil), g.Nodes[i].Needs...)
		c.Nodes[i].Env = append([]EnvVar(nil), g.Nodes[i].Env...)
		c.Nodes[i].Requirements = execution.Clone(g.Nodes[i].Requirements)
		c.Nodes[i].SourcePreparation = sourceinput.Clone(g.Nodes[i].SourcePreparation)
		c.Nodes[i].ExecutionBinding = execution.CloneBinding(g.Nodes[i].ExecutionBinding)
		if g.Nodes[i].Disk != nil {
			disk := *g.Nodes[i].Disk
			c.Nodes[i].Disk = &disk
		}
		c.Nodes[i].Packer = clonePackerConfig(g.Nodes[i].Packer)
		c.Nodes[i].ProducedToolchain = g.Nodes[i].ProducedToolchain.Clone()
		c.Nodes[i].Materials = append([]MaterialBinding(nil), g.Nodes[i].Materials...)
		c.Nodes[i].ExecutableArchive = cloneExecutableArchive(g.Nodes[i].ExecutableArchive)
		c.Nodes[i].ToolchainProducer = cloneRuntimeProducer(g.Nodes[i].ToolchainProducer)
	}
	c.Normalize()
	return c
}

// MarshalDeterministic renders an already-normalized graph to YAML with stable key
// ordering and no runtime-varying fields (NVKR-FR-RC-017). Unsorted input is rejected;
// callers constructing a graph directly must call Normalize before this authority
// boundary. This is the human-readable DISPLAY form (ADR-01 §4, the "--pretty"
// view); Digest uses the canonical JCS codec.
func (g Graph) MarshalDeterministic() ([]byte, error) {
	if err := (&g).Validate(); err != nil {
		return nil, err
	}
	c := g.normalizedCopy()
	// sigs.k8s.io/yaml marshals via encoding/json (stable struct field order,
	// sorted map keys) then to YAML (sorted keys) — deterministic on both hops.
	b, err := yaml.Marshal(c)
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "serializing build IR")
	}
	return b, nil
}

// logicalGraph projects a previously validated execution graph into a distinct DTO
// that omits acquisition transport. Inventory publication prefixes are explicit
// content inputs because they determine the emitted inventory bytes. This split
// prevents acquisition fields from entering identity through an omitted sanitizer.
// Validation already requires canonical
// ordering, so clone the retained fields directly without copying the full graph.
func (g Graph) logicalGraph() LogicalGraph {
	logical := LogicalGraph{
		SchemaVersion: g.SchemaVersion,
		Platform:      g.Platform,
		Nodes:         make([]LogicalNode, 0, len(g.Nodes)),
	}
	for _, node := range g.Nodes {
		logical.Nodes = append(logical.Nodes, LogicalNode{
			ToolchainProducer: cloneRuntimeProducer(node.ToolchainProducer),
			Inventory:         node.Inventory.Clone(),
			Files:             material.FileManifest(node.Files),
			ID:                node.ID, Kind: node.Kind, Needs: append([]string(nil), node.Needs...),
			Commit: node.Commit, TreeHash: node.TreeHash, Dest: node.Dest,
			VendorCmd:   append([]string(nil), node.VendorCmd...),
			VendorImage: imageDigestID(node.VendorImage), Digest: node.Digest, ImageParentDigest: node.ImageParentDigest,
			ExecutableArchive: cloneExecutableArchive(node.ExecutableArchive),
			Component:         node.Component, BuilderType: node.BuilderType, Tool: node.Tool,
			BuildKitProfile: node.BuildKitProfile, BuildKitProfileGrant: node.BuildKitProfileGrant,
			FlakeOutput: node.FlakeOutput, FlakeLockDigest: node.FlakeLockDigest,
			Toolchain: imageDigestID(node.Toolchain), ToolchainPlatform: node.ToolchainPlatform,
			ProducedToolchain: node.ProducedToolchain.Clone(),
			Platform:          node.Platform,
			Network:           node.Network, Env: append([]EnvVar(nil), node.Env...),
			Patches: append([]PatchRef(nil), node.Patches...),
			Command: append([]string(nil), node.Command...), Workdir: node.Workdir,
			SourceDest: node.SourceDest, SourceCommit: node.SourceCommit,
			SourceTreeHash: node.SourceTreeHash, VendorSpecDigest: node.VendorSpecDigest,
			SourcePreparationDigest: node.SourcePreparationDigest,
			SourceReadOnly:          node.SourceReadOnly, WriteDir: node.WriteDir,
			Disk: cloneDiskSpec(node.Disk), Packer: clonePackerConfig(node.Packer),
			Materials:  append([]MaterialBinding(nil), node.Materials...),
			OutputType: node.OutputType, ArtifactPath: node.ArtifactPath, Version: node.Version,
		})
	}
	return logical
}

func cloneExecutableArchive(archive *ExecutableArchive) *ExecutableArchive {
	if archive == nil {
		return nil
	}
	clone := *archive
	clone.Companions = slices.Clone(archive.Companions)
	return &clone
}

func cloneDiskSpec(spec *DiskSpec) *DiskSpec {
	if spec == nil {
		return nil
	}
	clone := *spec
	return &clone
}

func clonePackerConfig(config *PackerConfig) *PackerConfig {
	if config == nil {
		return nil
	}
	clone := *config
	clone.Variables = append([]PackerVariable(nil), config.Variables...)
	clone.MaterialManifest = material.CloneProjection(config.MaterialManifest)
	return &clone
}

// imageDigestID reduces an image ref to its content-address: the "sha256:…" suffix of
// a repo@sha256: ref, or the ref unchanged if it is already a bare digest / empty.
func imageDigestID(ref string) string {
	if i := strings.LastIndex(ref, "@sha256:"); i >= 0 {
		return ref[i+1:]
	}
	return ref
}

// DigestView exposes the structurally transport-free content identity only after the
// complete transport-bearing graph passes semantic validation. Callers can marshal
// this value to inspect the exact canonical object hashed by Digest (ADR-01 §4).
func (g Graph) DigestView() (LogicalGraph, error) {
	if err := (&g).Validate(); err != nil {
		return LogicalGraph{}, err
	}
	return g.logicalGraph(), nil
}

// CanonicalJSON is the FULL, already-normalized graph in canonical JSON — every execution field
// (repo, commit, toolchain, command, env, …), not the identity-only DigestView. It is
// the committed nodes.json the from-source runner reads to execute each node (ADR-18
// §2). Deterministic (sorted) so the pipeline provably corresponds to one IR.
func (g Graph) CanonicalJSON() ([]byte, error) {
	if err := (&g).Validate(); err != nil {
		return nil, err
	}
	return canonical.Marshal(g.normalizedCopy())
}

// Digest computes buildDigest via the one canonical codec (ADR-01): a
// domain-separated sha256 over the RFC-8785 canonical-JSON form of the graph's content
// identity (digestView), "sha256:"+hex (NVKR-FR-RC-018). There is no grandfathered YAML
// exception — the build identity uses the same codec as every other digest-addressed
// object, so an auditor can recompute it in any language.
func (g Graph) Digest() (string, error) {
	if err := (&g).Validate(); err != nil {
		return "", err
	}
	return canonical.Digest(canonical.KindBuild, g.logicalGraph())
}
