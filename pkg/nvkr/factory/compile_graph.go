// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// compileArtifactGraph is the single derivation of executable scheduler nodes,
// artifacts and their exact edges from admitted inputs and resolved producers.
// It ignores the supplied Graph and never mutates the caller's Plan.
func compileArtifactGraph(plan Plan, tools map[string]catalog.ToolPin, packageSpecs []packageSpec) (ArtifactGraph, error) {
	if err := plan.Environment.ValidateDiskEvidenceOutputs(plan.Definition); err != nil {
		return ArtifactGraph{}, err
	}
	definition, delivery := plan.Definition, plan.Environment
	runsOn := defaultUtilityRunner(delivery)
	plan.Graph = ArtifactGraph{SchemaVersion: ArtifactGraphSchema}
	tools, err := withProducerTools(tools, plan.Builds)
	if err != nil {
		return ArtifactGraph{}, err
	}
	artifacts := map[string]Artifact{}
	nodes := map[string]Node{}
	for _, name := range sortedKeys(tools) {
		node, artifact := compileToolOperation(name, tools[name], runsOn)
		if delivery.UtilityContainers != nil {
			node.Platform = tools[name].Platform
			node.RunsOn = nativeUtilityRunner(delivery, node.Platform, runsOn)
		}
		nodes[node.ID] = node
		artifacts[artifact.ID] = artifact
	}
	builds := make(map[string]BuildPlan, len(plan.Builds))
	for _, build := range plan.Builds {
		builds[build.Name] = build
	}
	for _, tool := range definition.InternalTools {
		selection := internalToolSelection(tool)
		build, ok := builds[selection.Name]
		if !ok || build.Graph == nil {
			return ArtifactGraph{}, e.New(e.CodePipelineDrift, "internal tool %q has no producer graph", tool.Name)
		}
		selected := make(map[string]bool, len(build.Components))
		for _, name := range build.Components {
			selected[name] = true
		}
		container := delivery.UtilityContainer
		if delivery.UtilityContainers != nil {
			var err error
			container, _, err = delivery.OutputUtility(tool.Platform)
			if err != nil {
				return ArtifactGraph{}, err
			}
		}
		if err := addBuildDataflow(selection, nativeUtilityRunner(delivery, tool.Platform, runsOn), build.Graph, selected, container, tool.Platform, false, nodes, artifacts); err != nil {
			return ArtifactGraph{}, err
		}
	}
	for _, output := range definition.Outputs {
		if output.Derived != nil {
			continue
		}
		for _, target := range nativeOutputSelections(output) {
			build, ok := builds[target.Name]
			if !ok || build.Graph == nil {
				return ArtifactGraph{}, e.New(e.CodePipelineDrift, "output %q has no resolved producer graph", target.Name)
			}
			selected := make(map[string]bool, len(build.Components))
			for _, name := range build.Components {
				selected[name] = true
			}
			container, platform, err := delivery.OutputUtility(target.Platform)
			if err != nil {
				return ArtifactGraph{}, err
			}
			if err := addBuildDataflow(target, nativeUtilityRunner(delivery, platform, runsOn), build.Graph, selected, container, platform, delivery.Publication != nil, nodes, artifacts); err != nil {
				return ArtifactGraph{}, err
			}
			if target.Format == "disk-image" && (delivery.Publication != nil || delivery.GitLab != nil) {
				if err := admitDiskPublicationProducer(build, delivery.Publication != nil); err != nil {
					return ArtifactGraph{}, err
				}
				// GitLab retains the raw disk only for in-process observation.
				// It has no disk evidence or inspection operation.
				if delivery.GitLab != nil {
					continue
				}
				for _, producer := range build.Graph.Nodes {
					if producer.Disk != nil {
						if err := admitDiskPublicationEncryption(&plan, target.Name, producer); err != nil {
							return ArtifactGraph{}, err
						}
					}
				}
				if diskBuildProvenance(&plan, target.Name) {
					continue
				}
				host, profile, err := diskPublicationInspectionProfile(build, delivery)
				if err != nil {
					return ArtifactGraph{}, err
				}
				node := nodes[target.Name+"/sbom"]
				node.Container, node.Platform = profile.Image, host
				node.RunsOn = nativeUtilityRunner(delivery, host, runsOn)
				nodes[node.ID] = node
			}
		}
	}
	toolPlan := plan
	toolPlan.Graph.Nodes = mapNodes(nodes)
	for _, output := range definition.Outputs {
		if !plan.debianPublicationTarget(output.Name) || definition.SBOMTool == "" {
			continue
		}
		profile, err := debianPublicationInspectionProfile(&toolPlan)
		if err != nil {
			return ArtifactGraph{}, err
		}
		node := nodes[output.Name+"/sbom"]
		node.Container, node.Platform = profile.Image, delivery.UtilityPlatform
		nodes[node.ID] = node
	}
	for id, node := range nodes {
		if node.Kind != NodeSBOM {
			continue
		}
		disk := plan.hasCompiledDiskTarget(node.BuildTarget, artifacts)
		bundle := plan.hasBundleTarget(node.BuildTarget)
		scanner := sbomToolName(&plan, node)
		if !disk && !bundle && scanner == "" {
			continue
		}
		components := map[string]bool{}
		for _, input := range node.Inputs {
			if artifacts[input].Kind == "producer-result" {
				components[artifacts[input].Component] = true
			}
		}
		for _, artifact := range artifacts {
			if artifact.BuildTarget == node.BuildTarget && components[artifact.Component] && strings.HasPrefix(artifact.ID, "artifact/") {
				node.Inputs = append(node.Inputs, artifact.ID)
			}
		}
		if !disk && scanner != "" {
			if _, ok := tools[scanner]; !ok {
				return ArtifactGraph{}, e.New(e.CodeProvenanceMissing, "SBOM scanner is not a pinned tool")
			}
			node.Inputs = append(node.Inputs, "tool/"+scanner)
		}
		node.Inputs = uniqueSorted(node.Inputs)
		nodes[id] = node
	}

	if err := bindInternalToolUses(plan, nodes, artifacts); err != nil {
		return ArtifactGraph{}, err
	}

	packages, err := orderPackageSpecs(packageSpecs)
	if err != nil {
		return ArtifactGraph{}, err
	}
	for _, spec := range packages {
		inputs, err := expandSelectors(spec.Inputs, artifacts)
		if err != nil {
			return ArtifactGraph{}, e.Wrap(e.CodeInvalidCatalog, err, "factory package %q", spec.Name)
		}
		if err := validatePackageInputs(spec, inputs, artifacts); err != nil {
			return ArtifactGraph{}, err
		}
		if spec.Kind == PackageBinaryBundle {
			inputs = append(inputs, releaseCompanionInputs(inputs, nodes, artifacts)...)
		}
		if spec.Kind == PackageImage {
			for _, inputID := range append([]string(nil), inputs...) {
				input := artifacts[inputID]
				switch nodes[input.Producer].Kind {
				case NodeBuild:
				case NodeAcquire:
					inputs = append(inputs, "result/"+input.BuildTarget+"/"+input.Component)
				default:
					return ArtifactGraph{}, e.New(e.CodeEngineCapability, "image package %q requires a build or acquired-image producer", spec.Name)
				}
			}
		}
		if spec.Kind == PackageHelm {
			for _, id := range inputs {
				input := artifacts[id]
				producer := nodes[input.Producer]
				if input.Kind == "raw" && producer.Kind != NodeAcquire {
					return ArtifactGraph{}, e.New(e.CodeInvalidCatalog, "Helm package %q requires acquired chart bytes for raw input", spec.Name)
				}
				if input.Kind == "tarball" && producer.Kind != NodeBuild {
					return ArtifactGraph{}, e.New(e.CodeInvalidCatalog, "Helm package %q requires a source build for repackaging or image binding", spec.Name)
				}
			}
			// Acquired packaging authenticates its exact producer result before
			// creating output. Transport it explicitly on every execution engine.
			if artifacts[inputs[0]].Kind == "raw" {
				input := artifacts[inputs[0]]
				inputs = append(inputs, "result/"+input.BuildTarget+"/"+input.Component)
			}
		}
		if (spec.Kind == PackageBundle && spec.Derived == nil) || spec.Kind == PackageDebian {
			for _, id := range append([]string(nil), inputs...) {
				input := artifacts[id]
				if nodes[input.Producer].Kind != NodeBuild && !(spec.Kind == PackageBundle && nodes[input.Producer].Kind == NodeAcquire) {
					return ArtifactGraph{}, e.New(e.CodeInvalidCatalog, "bundle package %q requires build producers", spec.Name)
				}
				inputs = append(inputs, "result/"+input.BuildTarget+"/"+input.Component)
			}
		}
		// Packaging is explicitly gated by each target's terminal observation as a
		// separate input, rather than hiding the policy edge in scheduler needs.
		inputs = append(inputs, observationInputs(inputs, artifacts)...)
		if spec.Kind == PackageDiskImage {
			inputs = append(inputs, "sbom/"+spec.Name)
			// Every contributing material subject/record remains explicit. Root
			// reconciliation does not waive its independent build-output slots.
			for id, artifact := range artifacts {
				if artifact.BuildTarget == spec.Name && (artifact.Kind == "producer-result" || strings.HasPrefix(id, "artifact/")) {
					inputs = append(inputs, id)
				}
			}
		}
		if spec.ImageIndex != nil {
			for _, child := range spec.ImageIndex.Children {
				inputs = append(inputs, child.ResultArtifactID, child.SBOMArtifactID)
			}
		}
		if spec.ExecutableIndex != nil {
			for _, child := range spec.ExecutableIndex.Children {
				inputs = append(inputs, "sbom/"+child.BuildTarget)
				for _, component := range child.Components {
					inputs = append(inputs, "result/"+child.BuildTarget+"/"+component)
				}
			}
		}
		if spec.Kind == PackageOCI || spec.Derived != nil {
			inputs = append(inputs, packageProducerResults(inputs, nodes, artifacts)...)
		}
		if spec.Kind == PackageOCI || spec.Kind == PackageDiskImage {
			inputs = append(inputs, publicationSBOMInputs(inputs, nodes, artifacts)...)
		}
		inputs = uniqueSorted(inputs)
		container, platform, err := packageUtility(plan, spec.Name)
		if err != nil {
			return ArtifactGraph{}, err
		}
		nodeID := "package/" + spec.Name
		artifactID := "package/" + spec.Name
		nodes[nodeID] = Node{ID: nodeID, Kind: NodePackage, PackageKind: spec.Kind,
			Derived:         spec.Derived.Clone(),
			HelmImage:       spec.HelmImage,
			ImageIndex:      spec.ImageIndex.Clone(),
			ExecutableIndex: spec.ExecutableIndex.Clone(),
			Distribution:    spec.Distribution, PackageComponent: spec.Component,
			Inputs: inputs, Outputs: []string{artifactID}, Network: ir.NetworkNone, RunsOn: nativeUtilityRunner(delivery, platform, runsOn),
			Container: container, Platform: platform}
		artifacts[artifactID] = Artifact{ID: artifactID, Name: spec.Name, Kind: spec.Kind,
			MediaType: packageSpecMediaType(spec), Path: filepath.ToSlash(filepath.Join(".nvkr", "factory", "packages", spec.Name)), Producer: nodeID}
	}

	if err := bindInventoryPackageEdges(plan, nodes, artifacts); err != nil {
		return ArtifactGraph{}, err
	}
	routes := append([]Route(nil), plan.Routes...)
	sort.Slice(routes, func(i, j int) bool { return routes[i].Name < routes[j].Name })
	for _, route := range routes {
		inputs, err := expandSelectors([]string{route.Input}, artifacts)
		if err != nil {
			return ArtifactGraph{}, e.Wrap(e.CodeInvalidCatalog, err, "delivery route %q", route.Name)
		}
		if len(inputs) != 1 {
			return ArtifactGraph{}, e.New(e.CodeInvalidCatalog, "delivery route %q must select exactly one artifact, got %d", route.Name, len(inputs))
		}
		target := plan.Targets[route.Target]
		if err := validateRouteCompatibility(route, target, artifacts[inputs[0]]); err != nil {
			return ArtifactGraph{}, err
		}
		nodeID := "publish/" + route.Name
		outputID := "publication/" + route.Name
		nodes[nodeID] = Node{ID: nodeID, Kind: NodePublish, Target: route.Target,
			Inputs: inputs, Outputs: []string{outputID}, Network: ir.NetworkDefault, RunsOn: runsOn}
		artifacts[outputID] = Artifact{ID: outputID, Name: route.Name, Kind: "published-reference",
			Producer: nodeID, Target: route.Target,
			Path: filepath.ToSlash(filepath.Join(".nvkr", "factory", "publications", route.Name+".txt"))}
		if err := addSigningDataflow(&plan, runsOn, route, inputs[0], outputID, nodes, artifacts); err != nil {
			return ArtifactGraph{}, err
		}
	}

	if err := bindReferenceReleaseGraph(&plan, nodes, artifacts); err != nil {
		return ArtifactGraph{}, err
	}
	plan.Graph.Nodes = mapNodes(nodes)
	plan.Graph.Artifacts = mapArtifacts(artifacts)
	if err := bindEvidenceAttestation(&plan); err != nil {
		return ArtifactGraph{}, err
	}
	if err := addObjectPublicationDataflow(&plan, runsOn); err != nil {
		return ArtifactGraph{}, err
	}
	bindInventoryContexts(&plan)
	return plan.Graph, nil
}

// Production reconciliation consumes the original held Packer capability.
// Generic VM command builds remain supported as local raw diagnostics only.
func admitDiskPublicationProducer(build BuildPlan, publication bool) error {
	root, err := buildgraph.DiskRootName(build.ResolvedComponents)
	if err != nil {
		return err
	}
	if build.Graph == nil {
		return e.New(e.CodeEngineCapability, "disk publication has no resolved producer graph")
	}
	for _, node := range build.Graph.Nodes {
		if node.Component == root && node.Kind == ir.KindBuild && node.OutputType == PackageDiskImage {
			if node.BuilderType == ir.BuilderVMImage && node.Packer != nil {
				if publication && node.Packer.AcquisitionArchive == "" {
					return e.New(e.CodeEngineCapability, "disk publication requires a declared producer-owned package acquisition carrier")
				}
				return nil
			}
			return e.New(e.CodeEngineCapability, "disk publication requires an original direct-Packer producer capability")
		}
	}
	return e.New(e.CodeEngineCapability, "disk publication has no supported direct-Packer producer")
}

func mapNodes(values map[string]Node) []Node {
	keys := sortedKeys(values)
	out := make([]Node, 0, len(keys))
	for _, key := range keys {
		node := values[key]
		node.Inputs = uniqueSorted(node.Inputs)
		node.Outputs = uniqueSorted(node.Outputs)
		out = append(out, node)
	}
	return out
}

func mapArtifacts(values map[string]Artifact) []Artifact {
	keys := sortedKeys(values)
	out := make([]Artifact, 0, len(keys))
	for _, key := range keys {
		out = append(out, values[key])
	}
	return out
}

func uniqueSorted(values []string) []string {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return sortedKeys(set)
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// deriveCompiledGraph is shared by tree reconstruction and graph validation.
// Its caller must first authenticate the inputs with validateGraphInputs.
func (plan Plan) deriveCompiledGraph(packages []packageSpec) (ArtifactGraph, error) {
	for _, build := range plan.Builds {
		selection, ok := plan.selectionForBuild(build.Name)
		if !ok {
			return ArtifactGraph{}, e.New(e.CodeUnverifiedRef, "build %q has no Definition selection", build.Name)
		}
		if selection.Catalog == nil && len(plan.Definition.Catalogs) == 0 && build.CatalogDigest != plan.CatalogDigest {
			return ArtifactGraph{}, e.New(e.CodeUnverifiedRef, "output %q substitutes the Definition catalog", build.Name)
		}
	}
	tools, err := selectedTools(plan.Definition, plan.Environment, plan.CatalogSnapshot, plan.Builds)
	if err != nil {
		return ArtifactGraph{}, err
	}
	return compileArtifactGraph(plan, tools, packages)
}

// validateCompiledGraph checks the complete compiler-owned operation set after
// authenticating the authored inputs, catalog snapshots and producer selections.
func (plan Plan) validateCompiledGraph(packages []packageSpec) error {
	expected, err := plan.deriveCompiledGraph(packages)
	if err != nil {
		return err
	}
	if len(plan.Graph.Nodes) != len(expected.Nodes) || len(plan.Graph.Artifacts) != len(expected.Artifacts) {
		return e.New(e.CodePipelineDrift, "run plan operation or artifact set differs from its compiler-derived graph")
	}
	for i, want := range expected.Nodes {
		actual := plan.Graph.Nodes[i]
		// Omitted empty inputs can be nil after decoding. All nonempty edges and
		// their canonical ordering remain exact; graph validation rejects duplicates.
		if len(actual.Inputs) == 0 {
			actual.Inputs = nil
		}
		if len(want.Inputs) == 0 {
			want.Inputs = nil
		}
		if !reflect.DeepEqual(actual, want) {
			return e.New(e.CodePipelineDrift, "operation %q differs from compiler-derived operation %q", actual.ID, want.ID)
		}
	}
	var executableMediaType string
	for i, want := range expected.Artifacts {
		actual := plan.Graph.Artifacts[i]
		if plan.workspace != "" {
			path, err := relocatedFactoryPath(want.Path, plan.workspace)
			if err != nil {
				return err
			}
			want.Path = filepath.ToSlash(path)
		}
		if want.Kind == "host-package" && want.MediaType == delivery.MediaOctetStream {
			// Older Plans used the Debian media type for every raw executable.
			// Accept that complete encoding without admitting mixed encodings
			// or relaxing any other compiler-derived artifact field.
			legacyMediaType := artifactMediaType(want.Kind, "")
			if executableMediaType == "" {
				executableMediaType = actual.MediaType
			}
			if executableMediaType == legacyMediaType {
				want.MediaType = legacyMediaType
			}
		}
		if actual != want {
			return e.New(e.CodePipelineDrift, "artifact %q differs from compiler-derived artifact %q", actual.ID, want.ID)
		}
	}
	return nil
}
