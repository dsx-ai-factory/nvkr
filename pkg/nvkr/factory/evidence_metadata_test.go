// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

func TestMetadataEvidenceGraphSeparatesPayloadAndSigningInputs(t *testing.T) {
	plan := referenceTestPlan(t)
	nodes, artifacts := planIndex(plan)
	for _, route := range plan.Routes {
		if route.Name == "release" {
			continue
		}
		t.Run(route.Name, func(t *testing.T) {
			payload := artifacts[route.Input]
			producer := nodes[payload.Producer]
			attester := nodes[NodeAttestEvidence+"/"+route.Name]
			publisher := nodes[NodePublish+"/"+route.Name]
			if payload.Kind != PackageOCI || producer.Kind != NodePackage ||
				!slices.Equal(producer.Outputs, uniqueSorted([]string{route.Input, preparedEvidenceMetadataID(route.Name)})) {
				t.Fatal("preparation must produce its original payload and bounded controls")
			}
			if !slices.Equal(attester.Inputs, uniqueSorted([]string{preparedEvidenceMetadataID(route.Name), "tool/" + plan.Definition.CosignTool})) ||
				!slices.Equal(attester.Outputs, []string{attestedEvidenceMetadataID(route.Name)}) {
				t.Fatal("SBOM signing still transports a prepared payload")
			}
			if !slices.Equal(publisher.Inputs, uniqueSorted([]string{route.Input, attestedEvidenceMetadataID(route.Name), "tool/" + plan.Definition.CosignTool})) {
				t.Fatal("publisher omits the original payload, signed controls, or pinned verifier")
			}
		})
	}
}

func TestMetadataEvidenceGraphRequiresEachOutputEdge(t *testing.T) {
	plan := referenceTestPlan(t)
	var first, sibling LifecycleOutputPlan
	for i, output := range plan.LifecycleOutputs {
		for _, other := range plan.LifecycleOutputs[i+1:] {
			if first.Name == "" && output.Name != other.Name && output.BuildDigest == other.BuildDigest {
				first, sibling = output, other
			}
		}
	}
	if first.Name == "" || first.BuildDigest == "" {
		t.Fatal("expected two named outputs of the same build")
	}
	checkMetadataEvidenceEdges(t, plan, first.Name, sibling.Name)
}

func checkMetadataEvidenceEdges(t *testing.T, plan *Plan, output, sibling string) {
	t.Helper()
	for _, selected := range plan.LifecycleOutputs {
		if selected.Name == output || selected.Name == sibling {
			t.Logf("output=%s buildDigest=%s", selected.Name, selected.BuildDigest)
		}
	}
	nodes, artifacts := planIndex(plan)
	publisher := NodePublish + "/" + outputPublicationRoute(output)
	route, ok := preparedEvidenceRoute(plan, nodes[publisher])
	if !ok {
		t.Fatal("missing output-local production route")
	}
	if err := validateMetadataEvidenceGraph(plan, route, nodes, artifacts); err != nil {
		t.Fatal(err)
	}
	other := outputPublicationRoute(sibling)
	payload, otherPayload := route.Input, "package/"+outputPublicationPackage(sibling)
	prepared, otherPrepared := preparedEvidenceMetadataID(route.Name), preparedEvidenceMetadataID(other)
	attested, otherAttested := attestedEvidenceMetadataID(route.Name), attestedEvidenceMetadataID(other)
	producer := artifacts[payload].Producer
	attester := NodeAttestEvidence + "/" + route.Name
	tool := "tool/" + plan.Definition.CosignTool
	t.Logf("output=%s package.outputs=%v attest.inputs=%v attest.outputs=%v publish.inputs=%v",
		output, nodes[producer].Outputs, nodes[attester].Inputs, nodes[attester].Outputs, nodes[publisher].Inputs)
	t.Run("normalized", func(t *testing.T) {
		reversed := make(map[string]Node)
		for _, id := range []string{producer, attester, publisher} {
			node := nodes[id]
			node.Inputs, node.Outputs = slices.Clone(node.Inputs), slices.Clone(node.Outputs)
			slices.Reverse(node.Inputs)
			slices.Reverse(node.Outputs)
			reversed[id] = node
		}
		changed := maps.Clone(nodes)
		for _, node := range mapNodes(reversed) {
			want := nodes[node.ID]
			if !slices.Equal(node.Inputs, want.Inputs) || !slices.Equal(node.Outputs, want.Outputs) {
				t.Fatalf("normalization changed %s edges", node.ID)
			}
			changed[node.ID] = node
		}
		if err := validateMetadataEvidenceGraph(plan, route, changed, artifacts); err != nil {
			t.Fatal(err)
		}
	})
	// Required edges stay present, so only an exact edge set rejects the sibling.
	t.Run("extra publisher input", func(t *testing.T) {
		changed := maps.Clone(nodes)
		node := changed[publisher]
		node.Inputs = uniqueSorted(append(slices.Clone(node.Inputs), otherAttested))
		changed[publisher] = node
		assertFactoryErrorCode(t, validateMetadataEvidenceGraph(plan, route, changed, artifacts), e.CodePipelineDrift)
	})
	for _, tc := range []struct {
		node, edge, substitute, sibling string
		output                          bool
	}{
		{producer, payload, attested, otherPayload, true},
		{producer, prepared, tool, otherPrepared, true},
		{attester, prepared, payload, otherPrepared, false},
		{attester, tool, payload, "", false},
		{attester, attested, prepared, otherAttested, true},
		{publisher, payload, prepared, otherPayload, false},
		{publisher, attested, prepared, otherAttested, false},
		{publisher, tool, prepared, "", false},
	} {
		// Both routes use the same tool, so it has no sibling edge.
		for _, change := range []struct{ name, replacement string }{
			{"delete", ""}, {"substitute", tc.substitute}, {"sibling", tc.sibling},
		} {
			if change.name == "sibling" && change.replacement == "" {
				continue
			}
			t.Run(tc.node+"/"+tc.edge+"/"+change.name, func(t *testing.T) {
				changed := maps.Clone(nodes)
				node := changed[tc.node]
				edges := &node.Inputs
				if tc.output {
					edges = &node.Outputs
				}
				i := slices.Index(*edges, tc.edge)
				if i < 0 {
					t.Fatalf("missing baseline edge %q", tc.edge)
				}
				expected := *edges
				*edges = slices.Delete(slices.Clone(expected), i, i+1)
				if id := change.replacement; id != "" {
					if artifacts[id].ID != id {
						t.Fatalf("replacement %s is not a planned artifact", id)
					}
					*edges = uniqueSorted(append(*edges, id))
				}
				changed[node.ID] = node
				err := validateMetadataEvidenceGraph(plan, route, changed, artifacts)
				missing, added := edgeDifference(expected, *edges), edgeDifference(*edges, expected)
				t.Logf("output=%s node=%s expected=%v observed=%v missing=%q added=%q error=%v",
					output, node.ID, expected, *edges, missing, added, err)
				if missing != tc.edge || added != change.replacement {
					t.Fatal("mutation did not isolate the requested edge")
				}
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			})
		}
	}
}

func edgeDifference(a, b []string) string {
	return strings.Join(slices.DeleteFunc(slices.Clone(a), func(id string) bool { return slices.Contains(b, id) }), ",")
}

func TestMetadataEvidenceGraphRejectsMissingAndPayloadEdges(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(Route, map[string]Node, map[string]Artifact)
	}{
		{name: "payload sent to attester", edit: func(route Route, nodes map[string]Node, _ map[string]Artifact) {
			node := nodes[NodeAttestEvidence+"/"+route.Name]
			node.Inputs = uniqueSorted(append(node.Inputs, route.Input))
			nodes[node.ID] = node
		}},
		{name: "publisher omits controls", edit: func(route Route, nodes map[string]Node, _ map[string]Artifact) {
			node := nodes[NodePublish+"/"+route.Name]
			node.Inputs = []string{route.Input}
			nodes[node.ID] = node
		}},
		{name: "control from another producer", edit: func(route Route, _ map[string]Node, artifacts map[string]Artifact) {
			id := preparedEvidenceMetadataID(route.Name)
			artifact := artifacts[id]
			artifact.Producer = "foreign-producer"
			artifacts[id] = artifact
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := referenceTestPlan(t)
			nodes, artifacts := planIndex(plan)
			for _, route := range plan.Routes {
				if route.Name != "release" {
					tc.edit(route, nodes, artifacts)
					assertFactoryErrorCode(t, validateMetadataEvidenceGraph(plan, route, nodes, artifacts), e.CodePipelineDrift)
					break
				}
			}
		})
	}
}

func TestMetadataEvidenceAttestationNeedsNoPayloadPath(t *testing.T) {
	plan, original, signer := referenceMetadataFixture(t)
	nodes, _ := planIndex(plan)
	for _, route := range plan.Routes {
		if route.Name == "release" {
			continue
		}
		t.Run(route.Name, func(t *testing.T) {
			artifacts := maps.Clone(original)
			payload := artifacts[route.Input]
			payload.Path = filepath.Join(t.TempDir(), "absent-payload")
			artifacts[payload.ID] = payload
			out := artifacts[attestedEvidenceMetadataID(route.Name)]
			out.Path = filepath.Join(t.TempDir(), "attested-controls")
			artifacts[out.ID] = out
			if err := executeAttestEvidence(t.Context(), plan, nodes[NodeAttestEvidence+"/"+route.Name], artifacts, referenceSignerFactory(signer), io.Discard); err != nil {
				t.Fatal(err)
			}
			inspection, err := delivery.InspectMetadata(t.Context(), out.Path)
			if err != nil {
				t.Fatal(err)
			}
			if err := delivery.RequireAttestedEvidence(inspection); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMetadataEvidenceRejectsForeignControlsBeforeSigner(t *testing.T) {
	plan, original, signer := referenceMetadataFixture(t)
	for _, tc := range []struct {
		name        string
		foreignRun  bool
		foreignName bool
	}{
		{name: "other output", foreignName: true},
		{name: "other run", foreignRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artifacts := maps.Clone(original)
			routeName := outputPublicationRoute(plan.LifecycleOutputs[0].Name)
			node := planNode(plan, NodeAttestEvidence+"/"+routeName)
			if tc.foreignName {
				input := artifacts[preparedEvidenceMetadataID(routeName)]
				other := artifacts[preparedEvidenceMetadataID(outputPublicationRoute(plan.LifecycleOutputs[1].Name))]
				input.Path = other.Path
				artifacts[input.ID] = input
			}
			if tc.foreignRun {
				t.Setenv("GITHUB_RUN_ID", "99999")
			}
			output := artifacts[attestedEvidenceMetadataID(routeName)]
			output.Path = filepath.Join(t.TempDir(), "rejected-controls")
			artifacts[output.ID] = output
			called := false
			factory := referenceSignerFactory(signer)
			newSigner := func(ctx context.Context, plan *Plan, node Node, artifacts map[string]Artifact) (sign.OCISigner, error) {
				called = true
				return factory(ctx, plan, node, artifacts)
			}
			assertFactoryErrorCode(t, executeAttestEvidence(t.Context(), plan, node, artifacts, newSigner, io.Discard), e.CodeVerifyFailed)
			if called {
				t.Fatal("foreign controls reached signer construction")
			}
			if _, err := os.Lstat(output.Path); !os.IsNotExist(err) {
				t.Fatalf("rejected controls created output: %v", err)
			}
		})
	}
}
