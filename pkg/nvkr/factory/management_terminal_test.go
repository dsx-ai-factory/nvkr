// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Replay the production bundle's execute-node selector, stopping before payload I/O.
// The job ID and part number can change as the maintained composition evolves.
func replayManagementTerminal(t *testing.T, plan *Plan, bundle *GeneratedBundle, workflow githubWorkflowDocument) {
	t.Helper()
	const output = "management-site-capnico"
	nodes, artifacts := planIndex(plan)
	route, ok := preparedEvidenceRoute(plan, nodes[NodePublish+"/"+outputPublicationRoute(output)])
	if !ok {
		t.Fatal("missing management publication route")
	}
	producer := artifacts[route.Input].Producer
	_, jobs, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	job := jobs[producer]
	data := sharedGitHubActionData(t, bundle)
	var parameters map[string]string
	for _, step := range workflow.Jobs[job].Steps {
		if !strings.HasSuffix(step.Uses, "/shared/execute-node") {
			continue
		}
		part := githubInterfaceParameters(t, data, job, step)
		if part["execute_selector"] == producer {
			if parameters != nil {
				t.Fatalf("duplicate %s in %s", producer, job)
			}
			parameters = part
			t.Logf("output=%s plan=%s job=%s actionData=%s %s=%s", output, bundle.PlanDigest, job,
				pipeline.FileDigest(mustCanonical(t, data.Entries[job].Values)), step.Name, pipeline.FileDigest(mustCanonical(t, part)))
		}
	}
	if parameters == nil {
		t.Fatalf("job %q does not execute %s", job, producer)
	}
	node, err := plan.GitHubExecutionFor(nodes[parameters["execute_selector"]])
	if err != nil {
		t.Fatal(err)
	}
	selected := selectedPublicationOutputs(plan, node)
	if len(selected) != 1 || selected[0].Name != output {
		t.Fatalf("%s must select only %s", node.ID, output)
	}
	visible, err := publicationPayloadInputs(node, selected[0], artifacts)
	if err != nil {
		t.Fatal(err)
	}
	ids := sortedKeys(visible)
	t.Logf("node=%s artifacts=%d visible=%d inputIDs=%s", node.ID, len(artifacts), len(ids), pipeline.FileDigest(mustCanonical(t, ids)))
	if len(plan.Graph.Artifacts) != len(artifacts) || len(ids) >= len(artifacts) || !slices.Equal(ids, node.Inputs) {
		t.Fatalf("%s must retain the full Plan and read only its declared inputs", node.ID)
	}
	bundleNode := nodes[visible[selected[0].ArtifactID].Producer]
	if bundleNode.PackageKind != PackageBundle {
		t.Fatalf("%s must reproduce a bundle", node.ID)
	}
	if _, err := packageInputs(plan, bundleNode, visible); err != nil {
		t.Fatal(err)
	}
	for _, id := range bundleNode.InventoryInputs {
		if visible[id].ID != id || visible[id] != artifacts[id] {
			t.Fatalf("missing or substituted inventory input %s", id)
		}
	}
	var acquired Artifact
	for _, id := range bundleNode.InventoryInputs {
		input := visible[id]
		if input.Kind == "oci-image" && nodes[input.Producer].Kind == NodeAcquire {
			record := "result/" + input.BuildTarget + "/" + input.Component
			if visible[record].ID != record || visible[record] != artifacts[record] {
				t.Fatalf("missing or substituted acquired image result %s", record)
			}
			acquired = input
		}
	}
	if acquired.ID == "" {
		t.Fatal("management inventory has no acquired image to recheck")
	}
	// The maintained outputs have distinct Build Digests. The compiled pair in
	// TestMetadataEvidenceGraphRequiresEachOutputEdge covers equal digests.
	checkMetadataEvidenceEdges(t, plan, output, "management-seed-provisioned")

	// Characterize the old failure before image I/O. The full Plan check may
	// reject another route first. TestBundleInventoryPublicationReproduction
	// exercises the actual packaging path with image bytes.
	t.Run("historical-inputs-as-graph", func(t *testing.T) {
		missing := []string{route.Input, preparedEvidenceMetadataID(route.Name), attestedEvidenceMetadataID(route.Name)}
		for _, id := range missing {
			if _, found := visible[id]; found {
				t.Fatalf("unexpected downstream artifact %s in %s", id, node.ID)
			}
		}
		reduced := *plan
		reduced.Graph.Artifacts = mapArtifacts(visible)
		_, err := authenticateAcquiredImagePayload(t.Context(), &reduced, acquired, visible)
		t.Logf("output=%s acquired=%s missing=%v planError=%v", output, acquired.ID, missing, err)
		assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	})
}
