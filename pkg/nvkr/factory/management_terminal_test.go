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

// Replay the checked bundle's execute-node call, stopping before payload I/O.
// The job ID and part number can change as the maintained composition evolves.
func replayManagementTerminal(t *testing.T, plan *Plan, bundle *GeneratedBundle, workflow githubWorkflowDocument) {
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
	if !slices.Equal(ids, node.Inputs) {
		t.Fatalf("reproduction inputs differ from %s", node.ID)
	}
	bundleNode := nodes[visible[selected[0].ArtifactID].Producer]
	if bundleNode.PackageKind != PackageBundle {
		t.Fatalf("%s must reproduce a bundle", node.ID)
	}
	if _, err := packageInputs(plan, bundleNode, visible); err != nil {
		t.Fatal(err)
	}
	checkMetadataEvidenceEdges(t, plan, output, "management-nktp")

	// The failing utility replaced the Plan's artifact index with these inputs
	// before rechecking an acquired inventory image. That check must fail
	// during Plan validation, before any image bytes are needed.
	t.Run("inputs-as-graph", func(t *testing.T) {
		missing := []string{route.Input, preparedEvidenceMetadataID(route.Name), attestedEvidenceMetadataID(route.Name)}
		for _, id := range missing {
			if _, found := visible[id]; found {
				t.Fatalf("unexpected downstream artifact %s in %s", id, node.ID)
			}
		}
		reduced := *plan
		reduced.Graph.Artifacts = mapArtifacts(visible)
		for _, id := range ids {
			input := visible[id]
			if input.Kind == "oci-image" && nodes[input.Producer].Kind == NodeAcquire {
				_, err := authenticateAcquiredImagePayload(t.Context(), &reduced, input, visible)
				t.Logf("output=%s acquired=%s missing=%v error=%v", output, id, missing, err)
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				assertFactoryErrorCode(t, validateMetadataEvidenceGraph(&reduced, route, nodes, visible), e.CodePipelineDrift)
				return
			}
		}
		t.Fatal("management inventory has no acquired image to recheck")
	})
}
