// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestInventoryProducerPublication(t *testing.T) {
	plan, artifacts := inventoryProducerWorkspace(t, "linux/amd64")
	node := planNode(plan, "inventory/build-inventory")
	_, instruction, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	if err := executeInventoryProducer(t.Context(), inventoryFixturePlan(plan, artifacts), node, instruction); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"chart/sbom", "inventory/sbom"} {
		if err := executeSBOM(t.Context(), plan, planNode(plan, id), artifacts, io.Discard); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	for _, id := range []string{"package/inventory", "package/release"} {
		if err := executePackage(t.Context(), plan, planNode(plan, id), artifacts, io.Discard); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	// Signing has a separate final artifact; this test authenticates the bytes
	// produced by packaging before the attestation step.
	prepared, err := signNodeOutput(planNode(plan, "package/release"), artifacts, PackageOCI)
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := delivery.Inspect(t.Context(), prepared.Path)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := delivery.OpenPublication(t.Context(), prepared.Path, inspection.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = publication.Close() }()
	description, err := publication.Description("localhost:5000/nvkr/releases@" + inspection.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, output := range description.Outputs {
		if output.Name != "inventory" {
			continue
		}
		found = true
		if output.Derived != nil || len(output.BuildSubjects) != 1 || output.BuildSubjects[0].Component != "inventory" {
			t.Fatal("inventory lost ordinary producer membership")
		}
		expected, err := observeInventoryEvidence(t.Context(), plan, "inventory", artifacts)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(output.InventoryProducers, expected) {
			t.Fatal("publication lost inventory package subjects")
		}
		if err := ValidateInventoryProducerBindings(plan, output.Name, output.InventoryProducers); err != nil {
			t.Fatal(err)
		}
	}
	if !found {
		t.Fatal("inventory missing from publication")
	}
	raw, _, err := projectInventoryProducer(t.Context(), plan, instruction.Inventory, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	if err := publication.CompareDerivedInventory(t.Context(), "inventory", raw); err != nil {
		t.Fatal(err)
	}
	assertFactoryErrorCode(t, publication.CompareDerivedInventory(t.Context(), "inventory", []byte("changed")), e.CodeVerifyFailed)
	dependencies, err := publicationDerivedDependencies(inspection)
	if err != nil {
		t.Fatal(err)
	}
	if len(dependencies) != 1 {
		t.Fatalf("got %d package provenance dependencies", len(dependencies))
	}
}
