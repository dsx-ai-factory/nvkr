// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	definitionpkg "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Provider and carrier authentication precede this lifecycle observation. These
// synthetic bytes test rehashing and Run projection without external CI claims.
func TestGitLabDiskRunObservationRehashesRawPayload(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, _ := diskLifecycleFixtureWithProducer(t, "gitlab-disk", true)
	input, environment := prepared.plan.Definition.Clone(), prepared.plan.Environment.Clone()
	environment.RunsOn, environment.GitHubARC = "", ""
	environment.Signing, environment.Publication = nil, nil
	environment.DiskEvidence = ""
	environment.DiskEvidenceOverrides = nil
	environment.DiskInspectionProfiles = nil
	environment.ExecutionClasses[0].RunsOn = ""
	environment.GitLab = &definitionpkg.GitLab{APIURL: "https://gitlab.example.com/api/v4", ProjectID: 7, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token", Runners: map[string]definitionpkg.GitLabRunner{"linux/amd64": {Tags: []string{"native"}, Disk: &definitionpkg.GitLabDiskRunner{Tags: []string{"disk"}}, BootstrapImage: "example.test/go@sha256:" + strings.Repeat("a", 64)}}}
	snapshot := prepared.plan.CatalogSnapshot
	component := snapshot.Components["nvke-node-non-fde"]
	packer := *component.Packer
	packer.AcquisitionArchive = "acquisitions.tar"
	component.Packer = &packer
	snapshot.Components["nvke-node-non-fde"] = component
	stack, err := catalog.ApplyStack(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := factory.Compile(t.Context(), input, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	plan.DefinitionPath, plan.EnvironmentPath = "definition.yaml", "environment.yaml"
	if err := factory.ValidateGitLabPlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	run, err := PrepareRun(input, environment, plan, "gitlab-7-23-31")
	if err != nil {
		t.Fatal(err)
	}
	artifacts := map[string]factory.Artifact{}
	for _, artifact := range plan.Graph.Artifacts {
		artifacts[artifact.ID] = artifact
	}
	expected := plan.LifecycleOutputs[0]
	payload := artifacts[expected.ArtifactID]
	var producer ir.Node
	for _, node := range plan.Builds[0].Graph.Nodes {
		if node.Component == payload.Component && node.Kind == ir.KindBuild {
			producer = node
		}
	}
	rawDisk := make([]byte, 512)
	copy(rawDisk, "QFI\xfb")
	binary.BigEndian.PutUint32(rawDisk[4:8], 3)
	binary.BigEndian.PutUint32(rawDisk[20:24], 9)
	binary.BigEndian.PutUint64(rawDisk[24:32], 1<<20)
	binary.BigEndian.PutUint32(rawDisk[100:104], 104)
	result := pipeline.ArtifactResult{Component: producer.Component, OutputType: factory.PackageDiskImage, Qualification: pipeline.ArtifactUnqualified, Toolchain: producer.Toolchain, BuilderType: producer.BuilderType, EngineClass: producer.BuilderType, InputDigest: "sha256:" + strings.Repeat("b", 64), Path: producer.ArtifactPath, SHA256: pipeline.FileDigest(rawDisk), Size: 512}
	resultRaw, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	resultID := "result/" + expected.Name + "/" + producer.Component
	for path, raw := range map[string][]byte{artifacts[resultID].Path: resultRaw, payload.Path: rawDisk} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	observed, err := observeHostedOutputs(t.Context(), ".nvkr/factory", run.Expected, artifacts, plan)
	if err != nil {
		t.Fatal(err)
	}
	complete, err := bindObserved(run, observed)
	if err != nil {
		t.Fatal(err)
	}
	if complete.Status != RunComplete || complete.Lane != string(factory.TierStaticUnqualified) || len(complete.Observed) != 1 || complete.Observed[0].Disk.EvidenceMode != "" {
		t.Fatalf("Run projection changed build-only scope: %+v", complete)
	}
	complete, err = bindReleaseContent(plan, complete)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeRunRecord(t.Context(), "run.json", complete); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payload.Path, make([]byte, len(rawDisk)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := observeHostedOutputs(t.Context(), ".nvkr/factory", run.Expected, artifacts, plan); err == nil {
		t.Fatal("lifecycle accepted tampered restored raw bytes")
	}
}
