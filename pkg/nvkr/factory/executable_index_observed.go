// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/google/go-containerregistry/pkg/name"
)

// prepareExecutableIndex joins every native result and SBOM before packaging.
// The captured file records are compared again after capture, so a changed path
// cannot substitute bytes between producer observation and layer assembly.
func prepareExecutableIndex(ctx context.Context, plan *Plan, outputName string, required *ExecutableIndexPlan, artifacts map[string]Artifact) (*delivery.ExecutableIndex, *delivery.ExecutableIndexBinding, error) {
	if ctx == nil || plan == nil {
		return nil, nil, e.New(e.CodeUsage, "executable packaging requires a context and Plan")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, e.Wrap(e.CodeTimeout, err, "executable packaging canceled")
	}
	if err := required.ValidateFor(outputName, "", nil); err != nil {
		return nil, nil, err
	}
	identity, err := executableIndexIdentity(plan, outputName, required)
	if err != nil {
		return nil, nil, err
	}
	request := delivery.ExecutableIndexRequest{Identity: identity, RequiredPlatforms: slices.Clone(required.RequiredPlatforms)}
	binding := &delivery.ExecutableIndexBinding{}
	expectedFiles := make([]map[string]string, len(required.Children))
	for i, child := range required.Children {
		input := delivery.ExecutableIndexChildInput{Platform: child.Platform}
		build := delivery.ExecutableIndexBuildBinding{Platform: child.Platform, BuildDigest: child.BuildDigest}
		expectedFiles[i] = map[string]string{}
		appendFile := func(artifact Artifact, digest string, mode uint32) error {
			if _, exists := expectedFiles[i][artifact.Name]; exists {
				return e.New(e.CodeVerifyFailed, "executable child repeats delivered file %q", artifact.Name)
			}
			expectedFiles[i][artifact.Name] = digest
			input.Files = append(input.Files, delivery.BinaryFileInput{Name: artifact.Name, Path: artifact.Path, InstallPath: "/usr/local/bin/" + artifact.Name, Mode: mode})
			return nil
		}
		for _, component := range child.Components {
			id := "artifact/" + child.BuildTarget + "/" + component
			artifact, ok := artifacts[id]
			if !ok || artifact.ID != id || artifact.BuildTarget != child.BuildTarget || artifact.Component != component || artifact.Name != component {
				return nil, nil, e.New(e.CodeReleaseIncomplete, "executable index omits exact native payload %q", id)
			}
			resultID := "result/" + child.BuildTarget + "/" + component
			record, ok := artifacts[resultID]
			if !ok || record.ID != resultID || record.Kind != "producer-result" || record.BuildTarget != child.BuildTarget || record.Component != component || record.Producer != artifact.Producer {
				return nil, nil, e.New(e.CodeReleaseIncomplete, "executable index omits exact native result %q", resultID)
			}
			result, err := observeProducerPayload(ctx, plan, artifact, artifacts)
			if err != nil {
				return nil, nil, err
			}
			mode := uint32(0o755)
			if artifact.Kind == "tarball" || artifact.Kind == ir.OutputFile {
				mode = 0o644
			} else {
				input.Executables = append(input.Executables, artifact.Name)
			}
			if err := appendFile(artifact, result.SHA256, mode); err != nil {
				return nil, nil, err
			}
			build.BuildSubjects = append(build.BuildSubjects, delivery.BuildSubject{Component: component, Digest: result.SHA256})
			companions, err := observeReleaseCompanions(ctx, plan, artifact, artifacts)
			if err != nil {
				return nil, nil, err
			}
			for _, companion := range sortedKeys(companions) {
				member := artifacts[releaseCompanionID(child.BuildTarget, component, companion)]
				if member.Name != companion {
					return nil, nil, e.New(e.CodeVerifyFailed, "companion name differs from its exact pinned member")
				}
				if err := appendFile(member, companions[companion], 0o644); err != nil {
					return nil, nil, err
				}
			}
		}
		setID := "sbom/" + child.BuildTarget
		evidence, ok := artifacts[setID]
		if !ok || evidence.ID != setID || evidence.Kind != "sbom-set" || evidence.BuildTarget != child.BuildTarget {
			return nil, nil, e.New(e.CodeProvenanceMissing, "executable index omits native evidence %q", setID)
		}
		if _, err := sbomPublicationObjects(ctx, plan, evidence, artifacts, func(path string) (string, error) { return path, nil }); err != nil {
			return nil, nil, err
		}
		sort.Slice(input.Files, func(i, j int) bool { return input.Files[i].Name < input.Files[j].Name })
		request.Children = append(request.Children, input)
		binding.Builds = append(binding.Builds, build)
	}
	index, err := delivery.BuildExecutableIndex(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	description, err := index.Description()
	if err != nil {
		_ = index.Close()
		return nil, nil, err
	}
	for i, child := range description.Children {
		if len(child.Record.Entries) != len(expectedFiles[i]) {
			_ = index.Close()
			return nil, nil, e.New(e.CodeVerifyFailed, "captured executable file membership changed")
		}
		for _, entry := range child.Record.Entries {
			if expectedFiles[i][entry.Name] != entry.SHA256 {
				_ = index.Close()
				return nil, nil, e.New(e.CodeVerifyFailed, "captured executable differs from authenticated producer or companion")
			}
		}
	}
	binding.Description = description
	if err := binding.Validate(); err != nil {
		_ = index.Close()
		return nil, nil, err
	}
	return index, binding, nil
}

func executableIndexIdentity(plan *Plan, outputName string, required *ExecutableIndexPlan) (delivery.ExecutableIndexIdentity, error) {
	identity := delivery.ExecutableIndexIdentity{Purpose: outputName, SourcePolicy: delivery.ExecutableSourceIncluded}
	if publication := plan.Environment.Publication; publication != nil {
		repository, err := name.NewRepository(publication.RepositoryPrefix, name.StrictValidation)
		if err != nil {
			return identity, e.Wrap(e.CodeInvalidCatalog, err, "invalid executable publication repository")
		}
		if repository.RegistryStr() == "ghcr.io" && publication.CredentialRef != "github:GITHUB_TOKEN" {
			identity.SourcePolicy = delivery.ExecutableSourceOmitted
		}
	}
	sources := map[string]delivery.ExecutableSourceIdentity{}
	for _, child := range required.Children {
		matches := 0
		for _, build := range plan.Builds {
			if build.Name != child.BuildTarget {
				continue
			}
			matches++
			if build.Platform != child.Platform || build.BuildDigest != child.BuildDigest || !slices.Equal(build.Components, child.Components) {
				return identity, e.New(e.CodeVerifyFailed, "executable source selection differs from native build")
			}
			for _, selected := range child.Components {
				found := 0
				for _, component := range build.ResolvedComponents {
					if component.Name != selected {
						continue
					}
					found++
					// Catalog admission forbids a pinned-tool producer from declaring a source,
					// so its bound file companion makes the selection's sources mixed (ADR-28).
					if component.BuilderType == catalog.BuilderPinnedTool {
						identity.UnpinnedProducers = true
						continue
					}
					source := delivery.ExecutableSourceIdentity{Repository: component.Repo, Tag: component.Tag, Commit: component.Commit, SourceDateEpoch: component.SourceDate}
					raw, err := canonical.Marshal(source)
					if err != nil {
						return identity, e.Wrap(e.CodeInternal, err, "encoding executable source")
					}
					sources[string(raw)] = source
				}
				if found != 1 {
					return identity, e.New(e.CodeVerifyFailed, "executable producer lacks one exact pinned source")
				}
			}
		}
		if matches != 1 {
			return identity, e.New(e.CodeVerifyFailed, "executable child lacks one exact native build")
		}
	}
	for _, key := range sortedKeys(sources) {
		identity.Sources = append(identity.Sources, sources[key])
	}
	return identity, nil
}

func executeExecutableIndexPackage(ctx context.Context, plan *Plan, node Node, output Artifact, artifacts map[string]Artifact) error {
	index, _, err := prepareExecutableIndex(ctx, plan, output.Name, node.ExecutableIndex, artifacts)
	if err != nil {
		return err
	}
	defer func() { _ = index.Close() }()
	if err := os.MkdirAll(filepath.Dir(output.Path), 0o755); err != nil {
		return e.Wrap(e.CodeInternal, err, "creating executable index parent")
	}
	return index.WriteLayout(ctx, output.Path)
}

func observeExecutableIndex(ctx context.Context, plan *Plan, expected LifecycleOutputPlan, artifact Artifact, artifacts map[string]Artifact) (LifecyclePayloadObservation, error) {
	if err := expected.ExecutableIndex.ValidateFor(expected.Name, expected.BuildDigest, expected.Components); err != nil {
		return LifecyclePayloadObservation{}, err
	}
	if artifact.Kind != PackageBinaryBundle || !reflect.DeepEqual(planNode(plan, artifact.Producer).ExecutableIndex, expected.ExecutableIndex) {
		return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "executable index differs from its exact package operation")
	}
	reproduced, binding, err := prepareExecutableIndex(ctx, plan, expected.Name, expected.ExecutableIndex, artifacts)
	if err != nil {
		return LifecyclePayloadObservation{}, err
	}
	defer func() { _ = reproduced.Close() }()
	actual, err := delivery.OpenExecutableIndex(ctx, artifact.Path, binding.Description)
	if err != nil {
		return LifecyclePayloadObservation{}, err
	}
	defer func() { _ = actual.Close() }()
	return LifecyclePayloadObservation{Digest: binding.Description.Digest, SemanticDigest: binding.Description.Digest, Components: slices.Clone(expected.Components), ExecutableIndex: binding}, nil
}
