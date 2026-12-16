// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestStandaloneIdentityRefusesGrantedNestedBuild(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			ctx := t.Context()
			name, platform := "qcow-imager-"+arch, "linux/"+arch
			dir, build := grantedImagerBuild(t, name, platform)
			if !slices.ContainsFunc(build.Graph.Nodes, func(n ir.Node) bool {
				return n.Kind == ir.KindBuild && n.Component == name && n.Platform == platform &&
					n.BuildKitProfile == execution.RootlessNestedBuildProfile && n.BuildKitProfileGrant == n.BuildKitProfile
			}) {
				t.Fatal("Plan lacks the requested and granted nested build")
			}

			output := &graphOutput{}
			sdk := client.New(client.WithCatalogDir(dir), client.WithAtomicOutput(output))
			result, err := sdk.ResolveBuild(ctx, client.ResolveRequest{
				Components: []string{name}, Platform: platform,
				OutputFormat: definition.OutputExecutable, OutputName: "graph.json",
			})
			if !isBuildKitProfileRefusal(err) || result != nil || output.commits != 0 {
				var digest string
				if result != nil {
					digest = result.BuildDigest
				}
				t.Errorf("ResolveBuild: returned result=%t digest=%q commits=%d err=%v; want BuildKit profile refusal only",
					result != nil, digest, output.commits, err)
			}

			// The factory supplies the granted digest to PerArtifact. The
			// diagnostics below recompile without the Environment.
			resolved := &buildgraph.Resolved{Platform: build.Platform, Components: build.ResolvedComponents}
			hashes := map[string]string{name: "sha256:" + strings.Repeat("a", 64)}
			_, index, err := sbom.PerArtifact(resolved, build.BuildDigest, hashes)
			if err != nil || index == nil || index.BuildDigest != build.BuildDigest {
				t.Fatalf("PerArtifact did not retain granted digest %s: index=%v err=%v", build.BuildDigest, index, err)
			}
			if len(index.Entries) != 1 || index.Entries[0].Artifact != name || index.Entries[0].ArtifactSHA != hashes[name] {
				t.Fatalf("unexpected imager index entries: %+v", index.Entries)
			}
			set, err := sbom.BuildVerified(ctx, resolved, build.BuildDigest, hashes, nil, nil)
			if !isBuildKitProfileRefusal(err) || set != nil {
				t.Errorf("BuildVerified: returned set=%t err=%v; want BuildKit profile refusal only", set != nil, err)
			}
			set, err = sbom.BuildDiagnosticSelected(ctx, resolved, build.BuildDigest, hashes, nil, nil)
			if !isBuildKitProfileRefusal(err) || set != nil {
				t.Errorf("BuildDiagnosticSelected: returned set=%t err=%v; want BuildKit profile refusal only", set != nil, err)
			}
		})
	}
}

func isBuildKitProfileRefusal(err error) bool {
	var coded *nvkrerr.Error
	return errors.As(err, &coded) && coded.Code == nvkrerr.CodeEngineCapability && strings.Contains(err.Error(), "BuildKit profile")
}

type graphOutput struct{ commits int }

func (out *graphOutput) Commit(context.Context, string, []byte) error {
	out.commits++
	return nil
}

func grantedImagerBuild(t *testing.T, name, platform string) (string, factory.BuildPlan) {
	t.Helper()
	dir := t.TempDir()
	registry := fmt.Sprintf(`apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
metadata: {name: imager}
sources:
  imager:
    repo: https://example.test/imager.git
    toolchainImage: moby/buildkit@sha256:%s
components:
  %s:
    source: imager
    fromSource: true
    platforms: [%s]
    builderType: buildkit-rootless
    buildKitProfile: rootless-nested-build-v1
    buildCommand: [buildctl-daemonless.sh, build]
    outputType: host-package
    writeDir: out
    artifactPath: out/qcow-imager.efi
`, strings.Repeat("b", 64), name, platform)
	lock := fmt.Sprintf(`apiVersion: nvkr.dev/lock/v1
kind: PinLock
pins:
  imager:
    tag: v1.0.0
    commit: %s
    treeHash: %s
    sourceDateEpoch: 1
`, strings.Repeat("c", 40), strings.Repeat("d", 40))
	if err := os.WriteFile(filepath.Join(dir, catalog.RegistryFile), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, catalog.LockFile), []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	base, err := catalog.LoadContext(t.Context(), catalog.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	stack, err := catalog.ApplyStack(base)
	if err != nil {
		t.Fatal(err)
	}
	doc := definition.Definition{
		APIVersion: definition.DefinitionAPIVersion, Kind: definition.DefinitionKind,
		Metadata: definition.Metadata{Name: "imager"}, Catalog: definition.Catalog{Base: "catalog"},
		Outputs: []definition.DefinitionOutput{{
			Name: name, Platform: platform, Format: definition.OutputExecutable, Components: []string{name},
		}},
	}
	env := definition.Environment{
		APIVersion: definition.EnvironmentAPIVersion, Kind: definition.EnvironmentKind,
		Metadata: definition.Metadata{Name: "fixture"}, UtilityPlatform: platform,
		UtilityContainer: "example.test/utility@sha256:" + strings.Repeat("e", 64),
		ToolchainAccess:  &definition.ToolchainAccess{PublicRoots: []string{"docker.io/moby/buildkit"}},
		Runtime:          definition.Runtime{BuildKitProfiles: []string{execution.RootlessNestedBuildProfile}},
	}
	plan, err := factory.Compile(t.Context(), doc, env, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	return dir, plan.Builds[0]
}
