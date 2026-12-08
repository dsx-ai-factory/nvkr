// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func inventoryProducerInputs(t *testing.T, platform string) (authored.Definition, authored.Environment, *catalog.Stack) {
	t.Helper()
	d, e, stack := derivedTestInputs(t)
	d.Outputs[1].Derived = nil
	d.Outputs[1].Components = []string{"inventory"}
	d.Outputs[1].Platform = platform
	stack.Catalog.Components["inventory"] = catalog.Component{BuilderType: catalog.BuilderReleaseInventory, Schema: "aicr-inventory-v1",
		Platforms: []string{platform}, OutputType: "file", ArtifactPath: "inventory.yaml", Materials: map[string]string{"chart": "chart"}}
	stack, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	return d, e, stack
}

func TestInventoryProducerExecution(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			plan, artifacts := inventoryProducerWorkspace(t, platform)
			node := planNode(plan, "inventory/build-inventory")
			_, instruction, err := plan.producerInstruction(node)
			if err != nil {
				t.Fatal(err)
			}
			if err := executeInventoryProducer(t.Context(), inventoryFixturePlan(plan, artifacts), node, instruction); err != nil {
				t.Fatal(err)
			}
			payload := artifacts["artifact/inventory/inventory"]
			result, err := observeProducerPayload(t.Context(), plan, payload, artifacts)
			if err != nil {
				t.Fatal(err)
			}
			if result.BuilderType != "release-inventory" {
				t.Fatal("lost inventory result identity")
			}
			if err := executePackage(t.Context(), plan, planNode(plan, "package/inventory"), artifacts, io.Discard); err != nil {
				t.Fatal(err)
			}
			_, archive, err := delivery.ReadArtifact(t.Context(), artifacts["package/inventory"].Path)
			if err != nil {
				t.Fatal(err)
			}
			raw, _, err := projectInventoryProducer(t.Context(), plan, instruction.Inventory, artifacts)
			if err != nil {
				t.Fatal(err)
			}
			if err := derivedoutput.ValidateInventoryArchive(t.Context(), archive, raw); err != nil {
				t.Fatal(err)
			}
			if _, err := ObserveLifecyclePayload(t.Context(), plan, plan.LifecycleOutputs[1], artifacts); err != nil {
				t.Fatal(err)
			}
			if err := writeFactoryFile(t.Context(), payload.Path, []byte("tampered"), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err = observeProducerPayload(t.Context(), plan, payload, artifacts)
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func inventoryProducerWorkspace(t *testing.T, platform string, edit ...func(*authored.Definition, *authored.Environment, *catalog.Catalog)) (*Plan, map[string]Artifact) {
	t.Helper()
	_, siblings := derivedInventoryWorkspace(t)
	d, environment, stack := inventoryProducerInputs(t, platform)
	for _, change := range edit {
		change(&d, &environment, stack.Catalog)
	}
	stack, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), d, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	_, artifacts := planIndex(plan)
	for id, artifact := range artifacts {
		if old, ok := siblings[artifact.ID]; ok {
			artifact.Path = old.Path
		} else {
			artifact.Path = filepath.Join(root, artifact.Path)
		}
		artifacts[id] = artifact
	}
	return plan, artifacts
}

func inventoryFixturePlan(plan *Plan, artifacts map[string]Artifact) *Plan {
	copy := *plan
	copy.Graph.Artifacts = nil
	for _, id := range sortedKeys(artifacts) {
		copy.Graph.Artifacts = append(copy.Graph.Artifacts, artifacts[id])
	}
	return &copy
}

func TestInventoryProducerPlan(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			d, environment, stack := inventoryProducerInputs(t, platform)
			plan, err := Compile(t.Context(), d, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			node := planNode(plan, "inventory/build-inventory")
			if !containsString(node.Inputs, "package/chart") || !containsString(node.Inputs, "result/chart/containerd") {
				t.Fatalf("inventory lacks authenticated package edges: %#v", node)
			}
			environment.Publication.RepositoryPrefix = "localhost:5000/other"
			changed, err := Compile(t.Context(), d, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if plan.Builds[0].BuildDigest != changed.Builds[0].BuildDigest || plan.Builds[1].BuildDigest == changed.Builds[1].BuildDigest {
				t.Fatal("publication namespace must affect only inventory-containing builds")
			}
		})
	}
}

func TestInventoryProducerAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*authored.Definition, *authored.Environment, *catalog.Catalog)
		code e.Code
	}{
		{"build only", func(_ *authored.Definition, env *authored.Environment, _ *catalog.Catalog) {
			env.Publication = nil
			env.Signing = nil
		}, e.CodeEngineCapability},
		{"development relocation", func(_ *authored.Definition, env *authored.Environment, _ *catalog.Catalog) {
			env.GitHubDevelopment = true
		}, e.CodeEngineCapability},
		{"missing output", func(_ *authored.Definition, _ *authored.Environment, cat *catalog.Catalog) {
			cat.Components["inventory"].Materials["chart"] = "missing"
		}, e.CodeInvalidCatalog},
		{"self cycle", func(_ *authored.Definition, _ *authored.Environment, cat *catalog.Catalog) {
			cat.Components["inventory"].Materials["chart"] = "inventory"
		}, e.CodeInvalidCatalog},
		{"unsupported sibling kind", func(d *authored.Definition, _ *authored.Environment, _ *catalog.Catalog) {
			d.Outputs[0].Format = authored.OutputBundle
		}, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, env, stack := inventoryProducerInputs(t, "linux/amd64")
			tc.edit(&d, &env, stack.Catalog)
			_, err := Compile(t.Context(), d, env, stack, "test")
			assertFactoryErrorCode(t, err, tc.code)
		})
	}
}

func TestInventoryProducerRetiresAuthoredDerived(t *testing.T) {
	d, environment, stack := derivedTestInputs(t)
	_, err := Compile(t.Context(), d, environment, stack, "test")
	assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
	_, err = CompileDocuments(t.Context(), "definition.yaml", d, "environment.yaml", environment, "test")
	assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
}

func TestInventoryProducerRejectsDiskOutputs(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			d, environment, stack := inventoryProducerInputs(t, platform)
			d.Outputs[1].Format = authored.OutputDiskImage
			if err := d.ValidateAuthored(); err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), d, environment, stack, "test")
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
			if plan != nil || !strings.Contains(err.Error(), "inventory component closure requires bundle-oci") {
				t.Fatalf("disk inventory must fail at format admission before returning a Plan: %v", err)
			}
		})
	}
}
