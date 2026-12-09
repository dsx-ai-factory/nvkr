// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	provider "github.com/dsx-ai-factory/nvkr/pkg/nvkr/gitlab"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
	yaml "go.yaml.in/yaml/v3"
)

func TestGitLabSharedSelectorParity(t *testing.T) {
	for _, scenario := range []string{"same closure", "different vendor", "different repository", "different commit", "different tree", "native platform chain", "reverse native platform chain", "unknown platform", "empty platform", "source preparation"} {
		t.Run(scenario, func(t *testing.T) {
			plan := &Plan{}
			plan.Environment.GitLab = &authored.GitLab{Runners: map[string]authored.GitLabRunner{
				"linux/amd64": {Tags: []string{"amd64"}, BootstrapImage: "registry.example/go@sha256:" + strings.Repeat("a", 64)},
				"linux/arm64": {Tags: []string{"arm64"}, BootstrapImage: "registry.example/go@sha256:" + strings.Repeat("a", 64)},
			}}
			for i, name := range []string{"a", "b", "c"} {
				instruction := ir.Node{ID: "fetch", Kind: ir.KindFetch, Repo: "https://example.invalid/source", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}
				platform := "linux/amd64"
				if scenario == "source preparation" {
					instruction.SourcePreparation = &sourceinput.Preparation{}
				}
				if i > 0 {
					switch scenario {
					case "different vendor":
						instruction.VendorCmd = []string{"vendor"}
						instruction.VendorImage = "registry.example/vendor@sha256:" + strings.Repeat("c", 64)
					case "different repository":
						instruction.Repo = "https://example.invalid/other"
					case "different commit":
						instruction.Commit = strings.Repeat("c", 40)
					case "different tree":
						instruction.TreeHash = strings.Repeat("c", 40)
					case "native platform chain":
						platform = "linux/arm64"
					}
				}
				if scenario == "reverse native platform chain" && i == 0 {
					platform = "linux/arm64"
				}
				if scenario == "unknown platform" {
					platform = "linux/unknown"
				}
				if scenario == "empty platform" {
					platform = ""
				}
				plan.Builds = append(plan.Builds, BuildPlan{Name: name, Graph: &ir.Graph{Platform: platform, Nodes: []ir.Node{instruction, {ID: "build", Kind: ir.KindBuild, Component: "tool", Needs: []string{"fetch"}}}}})
				plan.Graph.Nodes = append(plan.Graph.Nodes, Node{ID: name + "/fetch", Kind: NodeFetch, BuildTarget: name, IRNode: "fetch", Outputs: []string{name + "-source"}})
			}
			ordered, _, err := sourceSchedulingProjection(plan)
			if err != nil {
				t.Fatal(err)
			}
			github, ghErr := githubSourceSeeds(plan, ordered)
			gitlab, glErr := gitlabSourceSeeds(plan)
			wantCode := e.Code("")
			if strings.Contains(scenario, "platform") && (scenario == "unknown platform" || scenario == "empty platform") {
				wantCode = e.CodeEngineCapability
			}
			if factoryErrorCode(glErr) != wantCode || factoryErrorCode(ghErr) != wantCode {
				t.Fatalf("GitLab=%v, GitHub=%v, want %s", glErr, ghErr, wantCode)
			}
			if wantCode != "" {
				return
			}
			if !reflect.DeepEqual(gitlab, github) {
				t.Fatalf("GitLab owners=%v, GitHub=%v", gitlab, github)
			}
			want := map[string]string{"b/fetch": "a/fetch", "c/fetch": "a/fetch"}
			switch scenario {
			case "source preparation":
				want = map[string]string{}
			case "different repository", "different commit", "different tree", "different vendor", "native platform chain", "reverse native platform chain":
				want = map[string]string{"c/fetch": "b/fetch"}
				if scenario == "different vendor" || scenario == "native platform chain" || scenario == "reverse native platform chain" {
					want["b/fetch"] = "a/fetch"
				}
			}
			got := map[string]string{}
			for consumer, owner := range gitlab {
				got[consumer] = owner.ID
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("owners=%v, want %v", got, want)
			}
		})
	}
}

func TestGitLabSharedSelectorExcludesCredentialedFetches(t *testing.T) {
	plan := &Plan{}
	plan.Environment.GitLab = &authored.GitLab{Runners: map[string]authored.GitLabRunner{
		"linux/amd64": {Tags: []string{"amd64"}},
	}}
	plan.Environment.SourceAccess = map[string]authored.SourceAccess{
		"https://example.invalid/private": {CredentialRef: "github:SYNTHETIC"},
	}
	for _, item := range []struct{ name, repo string }{
		{"private-a", "https://example.invalid/private"},
		{"private-b", "https://example.invalid/private"},
		{"public-a", "https://example.invalid/public"},
		{"public-b", "https://example.invalid/public"},
	} {
		fetch := ir.Node{ID: "fetch", Kind: ir.KindFetch, Repo: item.repo, Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}
		build := ir.Node{ID: "build", Kind: ir.KindBuild, Component: "tool", Needs: []string{"fetch"}}
		plan.Builds = append(plan.Builds, BuildPlan{Name: item.name, Graph: &ir.Graph{Platform: "linux/amd64", Nodes: []ir.Node{fetch, build}}})
		plan.Graph.Nodes = append(plan.Graph.Nodes, Node{ID: item.name + "/fetch", Kind: NodeFetch, BuildTarget: item.name, IRNode: "fetch"})
	}
	seeds, err := gitlabSourceSeeds(plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(seeds) != 1 || seeds["public-b/fetch"].ID != "public-a/fetch" {
		t.Fatalf("unexpected seeds: %v", seeds)
	}
}

func TestGitLabSeedEffectiveInputs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seeded  bool
		want    []string
		seedSet map[string]bool
	}{
		{"seeded", true, []string{"a", "b", "z"}, map[string]bool{"a": true, "b": true}},
		{"ordinary", false, []string{"z", "b", "z"}, map[string]bool{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := Node{ID: "consumer", Inputs: []string{"z", "b", "z"}}
			owner := Node{ID: "owner", Outputs: []string{"b", "a", "a"}}
			_, plan := gitlabFixture(t, 1)
			// The helper only receives a node. Keep the authored Plan as the
			// identity baseline and separately bind the synthetic node bytes.
			nodeBefore, err := canonical.Marshal(node)
			if err != nil {
				t.Fatal(err)
			}
			before, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			seeds := map[string]Node{}
			if tc.seeded {
				seeds[node.ID] = owner
			}
			inputs := gitlabEffectiveInputs(node, seeds)
			if !slices.Equal(inputs, tc.want) || !reflect.DeepEqual(gitlabSeedInputSet(node, seeds), tc.seedSet) {
				t.Fatalf("inputs=%v, seed set=%v", inputs, gitlabSeedInputSet(node, seeds))
			}
			for _, id := range []string{"owner", "consumer", "absent"} {
				if got, want := gitlabSeedOwner(seeds, id), tc.seeded && id == "owner"; got != want {
					t.Fatalf("owner(%s)=%t", id, got)
				}
			}
			inputs[0] = "changed returned slice"
			after, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			afterDigest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			nodeAfter, err := canonical.Marshal(node)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(nodeBefore, nodeAfter) || !bytes.Equal(before, after) || digest != afterDigest || !slices.Equal(node.Inputs, []string{"z", "b", "z"}) {
				t.Fatal("input projection mutated node or Plan")
			}
		})
	}
}

func TestGitLabSharedProjectionAndRender(t *testing.T) {
	for _, credentialed := range []bool{false, true} {
		t.Run(fmt.Sprintf("credentialed=%t", credentialed), func(t *testing.T) {
			root, definition, environment := snapshotFixture(t)
			// The stock selections use kubectl and containerd, so explicitly
			// select kubectl twice to exercise the same exact source pin.
			definition.Outputs[1].Components = slices.Clone(definition.Outputs[0].Components)
			environment.RunsOn = ""
			environment.GitLab = &authored.GitLab{APIURL: "https://gitlab.example.com/api/v4", ProjectID: 123, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token", Runners: map[string]authored.GitLabRunner{"linux/amd64": {Tags: []string{"native"}, BootstrapImage: "registry.example/go@sha256:" + strings.Repeat("a", 64)}}}
			writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
			writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
			plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "v0.0.0 (test)")
			if err != nil {
				t.Fatal(err)
			}
			if credentialed {
				environment := plan.Environment.Clone()
				repo := plan.Builds[0].Graph.Nodes[0].Repo
				for _, instruction := range plan.Builds[0].Graph.Nodes {
					if instruction.Kind == ir.KindFetch {
						repo = instruction.Repo
						break
					}
				}
				environment.SourceAccess = map[string]authored.SourceAccess{repo: {Mirror: "https://mirror.example.invalid/source", CredentialRef: "github:SOURCE"}}
				writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
				var err error
				plan, _, err = CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "v0.0.0 (test)")
				if err != nil {
					t.Fatal(err)
				}
			}
			before, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			projection, err := projectGitLabGraph(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			seeds, err := gitlabSourceSeeds(plan)
			if err != nil {
				t.Fatal(err)
			}
			if credentialed && len(seeds) != 0 || !credentialed && len(seeds) == 0 {
				t.Fatalf("credentialed=%t: unexpected seeds %v", credentialed, seeds)
			}
			bundle, err := RenderGitLab(t.Context(), plan)
			if credentialed {
				if factoryErrorCode(err) != e.CodeEngineCapability || bundle != nil {
					t.Fatalf("credentialed render=%v, %v", bundle, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var document map[string]any
				if err := yaml.Unmarshal(bundle.Files[GitLabWorkflowPath], &document); err != nil {
					t.Fatal(err)
				}
				for consumer, owner := range seeds {
					op := gitlabProjectedOperation(t, projection.Operations, consumer)
					if !slices.Contains(op.Needs, gitlabNodeJob(owner.ID)) {
						t.Fatal("projection lost owner edge")
					}
					job := document[gitlabNodeJob(consumer)].(map[string]any)
					found := false
					for _, entry := range job["needs"].([]any) {
						need := entry.(map[string]any)
						if need["job"] == gitlabNodeJob(owner.ID) {
							found = true
							if need["artifacts"] != false {
								t.Fatal("owner edge must schedule without implicit artifacts")
							}
						}
					}
					if !found {
						t.Fatal("render lost owner edge")
					}
					ownerJob := document[gitlabNodeJob(owner.ID)].(map[string]any)
					if ownerJob["artifacts"].(map[string]any)["expire_in"] != "1 day" {
						t.Fatal("owner retention changed")
					}
					seed, err := gitlabSourceSeed(plan, consumer)
					if err != nil || seed == nil || seed.FailureCode != e.CodeVerifyFailed {
						t.Fatalf("seed description=%+v: %v", seed, err)
					}
				}
				again, err := RenderGitLab(t.Context(), plan)
				if err != nil || !reflect.DeepEqual(bundle, again) {
					t.Fatalf("nondeterministic render: %v", err)
				}
				if err := ValidateGitLabBundle(t.Context(), plan, bundle); err != nil {
					t.Fatal(err)
				}
			}
			after, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			afterDigest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) || digest != afterDigest {
				t.Fatal("projection/render mutated Plan")
			}
		})
	}
}

func TestGitLabSeedProducerOutcomeMembership(t *testing.T) {
	owner := Node{ID: "owner", Outputs: []string{"a", "b"}}
	consumer := Node{ID: "consumer", Outputs: []string{"result"}}
	nodes := map[string]Node{owner.ID: owner, consumer.ID: consumer}
	artifacts := map[string]Artifact{"a": {ID: "a", Producer: owner.ID}, "b": {ID: "b", Producer: owner.ID}}
	seeds := map[string]Node{consumer.ID: owner}
	projection := &gitlabGraph{Jobs: map[string]string{owner.ID: gitlabNodeJob(owner.ID), consumer.ID: gitlabNodeJob(consumer.ID)}, Outputs: map[string][]string{owner.ID: owner.Outputs, consumer.ID: consumer.Outputs}}
	jobs := map[string]provider.Job{gitlabNodeJob(owner.ID): {ID: 9, Name: gitlabNodeJob(owner.ID), Status: "success"}}
	identity := provider.Identity{APIURL: "https://gitlab.example/api/v4", ProjectID: 123, PipelineID: 2, Commit: strings.Repeat("a", 40), Ref: "main", Source: "push"}
	for _, scenario := range []string{"intact", "omitted seed", "substituted owner job", "reordered membership"} {
		t.Run(scenario, func(t *testing.T) {
			outcome := gitlabOutcome{Schema: "nvkr.dev/gitlab-operation/v1", APIURL: identity.APIURL, ProjectID: 123, PipelineID: 2, JobID: 10, Commit: identity.Commit, Ref: identity.Ref, Source: identity.Source, Plan: "fixture-plan", Node: consumer.ID, Status: "success", Inputs: []gitlabInput{{Artifact: "a", ProducerJobID: 9}, {Artifact: "b", ProducerJobID: 9}}, Carriers: []gitlabCarrier{{Artifact: "result", Digest: pipeline.FileDigest([]byte("payload")), Bytes: 7}}}
			want := e.CodeProvenanceMissing
			switch scenario {
			case "intact":
				want = ""
			case "omitted seed":
				outcome.Inputs = outcome.Inputs[:1]
			case "substituted owner job":
				outcome.Inputs[0].ProducerJobID = 99
			case "reordered membership":
				slices.Reverse(outcome.Inputs)
			}
			raw, err := canonical.Marshal(outcome)
			if err != nil {
				t.Fatal(err)
			}
			carriers, err := validateGitLabProducerOutcome(raw, identity, "fixture-plan", 10, consumer.ID, nodes, artifacts, jobs, projection, seeds)
			if factoryErrorCode(err) != want {
				t.Fatalf("outcome=%v, want %s", err, want)
			}
			if want == "" && carriers["result"] != outcome.Carriers[0] {
				t.Fatal("accepted outcome lost carrier")
			}
		})
	}
}

func TestGitLabSharedSourceConsumerProducerBindings(t *testing.T) {
	root, definition, environment := snapshotFixture(t)
	definition.Outputs[1].Components = slices.Clone(definition.Outputs[0].Components)
	environment.RunsOn = ""
	environment.GitLab = &authored.GitLab{APIURL: "https://gitlab.example.com/api/v4", ProjectID: 123, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token", Runners: map[string]authored.GitLabRunner{"linux/amd64": {Tags: []string{"native"}, BootstrapImage: "registry.example/go@sha256:" + strings.Repeat("a", 64)}}}
	writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	shared, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "snapshot-test")
	if err != nil {
		t.Fatal(err)
	}
	seeds, err := gitlabSourceSeeds(shared)
	if err != nil || len(seeds) != 1 {
		t.Fatalf("expected one shared fetch: %v, %v", seeds, err)
	}
	var fetch, owner Node
	for id, seed := range seeds {
		fetch = planNode(shared, id)
		owner = seed
	}
	definition.Outputs = slices.DeleteFunc(definition.Outputs, func(output authored.DefinitionOutput) bool { return output.Name != fetch.BuildTarget })
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	independent, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "snapshot-test")
	if err != nil {
		t.Fatal(err)
	}
	var consumer Node
	for _, node := range independent.Graph.Nodes {
		if node.Kind == NodeBuild && slices.Contains(node.Inputs, fetch.Outputs[0]) {
			consumer = node
			break
		}
	}
	if consumer.ID == "" {
		t.Fatal("fixture lacks a build consuming the selected fetch")
	}
	identity := provider.Identity{APIURL: environment.GitLab.APIURL, ProjectID: 123, PipelineID: 2, Commit: strings.Repeat("a", 40), Ref: "main", Source: "push"}
	jobs := map[string]provider.Job{
		gitlabNodeJob(fetch.ID): {ID: 9, Name: gitlabNodeJob(fetch.ID), Status: "success"},
		gitlabNodeJob(owner.ID): {ID: 99, Name: gitlabNodeJob(owner.ID), Status: "success"},
	}
	want := make([]gitlabInput, 0, len(fetch.Outputs))
	for _, id := range fetch.Outputs {
		want = append(want, gitlabInput{Artifact: id, ProducerJobID: 9})
	}
	for _, scenario := range []struct {
		name string
		plan *Plan
	}{{"independent", independent}, {"shared", shared}} {
		t.Run(scenario.name, func(t *testing.T) {
			plan := scenario.plan
			seeds, err := gitlabSourceSeeds(plan)
			if err != nil {
				t.Fatal(err)
			}
			projection, err := projectGitLabGraph(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			nodes, artifacts := planIndex(plan)
			op := gitlabProjectedOperation(t, projection.Operations, consumer.ID)
			bindings := gitlabOutcomeInputs(op.Node.Inputs, artifacts, jobs, projection.Jobs)
			if !reflect.DeepEqual(bindings, want) || len(bindings) == 0 || bindings[0].ProducerJobID != 9 {
				t.Fatalf("consumer bindings=%v, independent fetch=%v", bindings, want)
			}
			digest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			outcome := gitlabOutcome{Schema: "nvkr.dev/gitlab-operation/v1", APIURL: identity.APIURL, ProjectID: 123, PipelineID: 2, JobID: 10, Commit: identity.Commit, Ref: "main", Source: "push", Plan: digest, Node: consumer.ID, Status: "success", Inputs: bindings}
			for _, id := range consumer.Outputs {
				outcome.Carriers = append(outcome.Carriers, gitlabCarrier{Artifact: id, Digest: pipeline.FileDigest([]byte("same payload")), Bytes: 12})
			}
			for _, mutation := range []string{"intact", "omitted", "rebound to owner"} {
				t.Run(mutation, func(t *testing.T) {
					candidate := outcome
					candidate.Inputs = slices.Clone(bindings)
					wantCode := e.CodeProvenanceMissing
					switch mutation {
					case "intact":
						wantCode = ""
					case "omitted":
						candidate.Inputs = nil
					case "rebound to owner":
						candidate.Inputs[0].ProducerJobID = 99
					}
					raw, err := canonical.Marshal(candidate)
					if err != nil {
						t.Fatal(err)
					}
					_, err = validateGitLabProducerOutcome(raw, identity, digest, 10, consumer.ID, nodes, artifacts, jobs, projection, seeds)
					if factoryErrorCode(err) != wantCode {
						t.Fatalf("outcome validation=%v, want %s", err, wantCode)
					}
				})
			}
		})
	}
}

// This harness uses the same real TLS client/current-job snapshot contract as
// gitlab_retry_test.go, without a subprocess, Git clone or provider deployment.
func TestGitLabSeedRestoreInputsFailureCodes(t *testing.T) {
	for _, seeded := range []bool{false, true} {
		t.Run(fmt.Sprintf("seed=%t", seeded), func(t *testing.T) {
			for _, scenario := range []string{"missing carrier", "substituted carrier", "duplicate carrier", "malformed digest", "zero bytes", "negative bytes", "oversized", "HTTP 404", "HTTP 500", "outcome 404", "size mismatch", "digest mismatch", "non archive", "expired context", "carrier canceled", "carrier timeout", "outcome timeout", "outcome body timeout", "malformed outcome", "wrong owner job", "wrong owner plan", "wrong owner node", "wrong owner inputs", "failed owner", "retry owner", "retry unrelated"} {
				t.Run(scenario, func(t *testing.T) {
					t.Chdir(t.TempDir())
					payload := []byte("not an archive, but digest matches")
					if strings.HasPrefix(scenario, "retry ") {
						if err := os.WriteFile("source", []byte("fixture"), 0600); err != nil {
							t.Fatal(err)
						}
						if err := transportarchive.Pack(t.Context(), "payload.tar", ".", []string{"source"}); err != nil {
							t.Fatal(err)
						}
						var err error
						payload, err = os.ReadFile("payload.tar")
						if err != nil {
							t.Fatal(err)
						}
						if err := os.Remove("source"); err != nil {
							t.Fatal(err)
						}
					}
					owner := Node{ID: "owner", Kind: NodeFetch, Outputs: []string{"source"}}
					plan := &Plan{Graph: ArtifactGraph{Nodes: []Node{owner}, Artifacts: []Artifact{{ID: "source", Producer: owner.ID, Path: "source"}}}}
					_, artifacts := planIndex(plan)
					name := gitlabNodeJob(owner.ID)
					identity := provider.Identity{ProjectID: 123, PipelineID: 2, JobID: 3, Commit: strings.Repeat("a", 40), Ref: "main", Source: "push"}
					outcome := gitlabOutcome{Schema: "nvkr.dev/gitlab-operation/v1", ProjectID: 123, PipelineID: 2, JobID: 9, Commit: identity.Commit, Ref: "main", Source: "push", Plan: "fixture-plan", Node: owner.ID, Status: "success", Inputs: []gitlabInput{}, Carriers: []gitlabCarrier{{Artifact: "source", Digest: pipeline.FileDigest(payload), Bytes: int64(len(payload))}}}
					switch scenario {
					case "wrong owner job":
						outcome.JobID++
					case "wrong owner plan":
						outcome.Plan = "other-plan"
					case "wrong owner node":
						outcome.Node = "other-node"
					case "wrong owner inputs":
						outcome.Inputs = []gitlabInput{{Artifact: "unexpected", ProducerJobID: 10}}
					case "missing carrier":
						outcome.Carriers = nil
					case "substituted carrier":
						outcome.Carriers[0].Artifact = "substitute"
					case "duplicate carrier":
						outcome.Carriers = append(outcome.Carriers, outcome.Carriers[0])
					case "malformed digest":
						outcome.Carriers[0].Digest = "malformed"
					case "zero bytes":
						outcome.Carriers[0].Bytes = 0
					case "negative bytes":
						outcome.Carriers[0].Bytes = -1
					case "oversized":
						outcome.Carriers[0].Bytes = transportarchive.MaxArchiveBytes + 1
					case "size mismatch":
						outcome.Carriers[0].Bytes++
					case "digest mismatch":
						outcome.Carriers[0].Digest = pipeline.FileDigest([]byte("different"))
					}
					jobJSON := func(id uint64, jobName, status string) map[string]any {
						if scenario == "failed owner" && id == 9 {
							status = "failed"
						}
						return map[string]any{"id": id, "name": jobName, "status": status, "tag": false, "ref": "main", "commit": map[string]any{"id": identity.Commit}, "pipeline": map[string]any{"id": 2, "project_id": 123, "sha": identity.Commit, "ref": "main", "source": "push"}}
					}
					var outcomeRaw []byte
					var outcomeReads, carrierReads, jobReads atomic.Int64
					transferCtx, cancelTransfer := context.WithCancel(t.Context())
					defer cancelTransfer()
					server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						switch r.URL.Path {
						case "/api/v4/projects/123":
							_, _ = w.Write([]byte(`{"id":123,"ci_config_path":null,"default_branch":"main"}`))
						case "/api/v4/projects/123/pipelines/2":
							_ = json.NewEncoder(w).Encode(map[string]any{"id": 2, "project_id": 123, "sha": identity.Commit, "ref": "main", "source": "push"})
						case "/api/v4/job":
							_ = json.NewEncoder(w).Encode(jobJSON(3, gitlabFinalizerJob, "running"))
						case "/api/v4/projects/123/pipelines/2/jobs":
							w.Header().Set("X-Next-Page", "")
							count := jobReads.Add(1)
							ownerID, otherID := uint64(9), uint64(10)
							if count > 1 && scenario == "retry owner" {
								ownerID = 19
							}
							if count > 1 && scenario == "retry unrelated" {
								otherID = 20
							}
							rows := []any{jobJSON(3, gitlabFinalizerJob, "running"), jobJSON(ownerID, name, "success")}
							if scenario == "retry unrelated" {
								rows = append(rows, jobJSON(otherID, "nvkr:other", "success"))
							}
							_ = json.NewEncoder(w).Encode(rows)
						case "/api/v4/projects/123/jobs/9/artifacts/" + gitlabOutcomePath(owner.ID):
							outcomeReads.Add(1)
							if scenario == "outcome timeout" || scenario == "outcome body timeout" {
								if scenario == "outcome body timeout" {
									w.WriteHeader(http.StatusOK)
									w.(http.Flusher).Flush()
								}
								<-r.Context().Done()
								return
							}
							if scenario == "outcome 404" {
								w.WriteHeader(404)
								return
							}
							_, _ = w.Write(outcomeRaw)
						case "/api/v4/projects/123/jobs/9/artifacts/" + gitlabCarrierPath(owner.ID, "source"):
							carrierReads.Add(1)
							if scenario == "carrier timeout" {
								w.WriteHeader(http.StatusOK)
								return
							}
							if scenario == "carrier canceled" {
								cancelTransfer()
								<-r.Context().Done()
								return
							}
							switch scenario {
							case "HTTP 404":
								w.WriteHeader(404)
							case "HTTP 500":
								w.WriteHeader(500)
							default:
								_, _ = w.Write(payload)
							}
						default:
							t.Errorf("unexpected artifact request %s", r.URL.Path)
							http.NotFound(w, r)
						}
					}))
					defer server.Close()
					identity.APIURL = server.URL + "/api/v4"
					outcome.APIURL = identity.APIURL
					var err error
					outcomeRaw, err = canonical.Marshal(outcome)
					if scenario == "malformed outcome" {
						outcomeRaw = []byte("invalid JSON")
					}
					if err != nil {
						t.Fatal(err)
					}
					config := provider.Config{APIURL: identity.APIURL, ProjectID: 123, JobToken: "synthetic-job", ReadCredential: "synthetic-read", ReadCredentialKind: "private-token", CertificateAuthority: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))}
					client, err := provider.New(t.Context(), config)
					if err != nil {
						t.Fatal(err)
					}
					defer client.Close()
					state := &gitlabAdmission{projection: &gitlabGraph{Jobs: map[string]string{owner.ID: name}, Outputs: map[string][]string{owner.ID: owner.Outputs}}, lifetime: t.Context(), client: client, config: config, identity: identity, names: []string{name, gitlabFinalizerJob}, digest: "fixture-plan", defaultBranch: "main", pipelineSources: []string{"push", "web"}, acquired: map[string]provider.Job{}}
					if scenario == "retry unrelated" {
						state.names = append(state.names, "nvkr:other")
						state.acquired["nvkr:other"] = provider.Job{ID: 10, Name: "nvkr:other", Status: "success"}
					}
					defer func() {
						if state.transport != nil {
							state.transport.CloseIdleConnections()
						}
					}()
					if scenario == "carrier timeout" {
						state.httpClient = server.Client()
						state.httpClient.Transport = gitlabTimeoutBodyTransport{base: state.httpClient.Transport}
					} else if strings.HasSuffix(scenario, "timeout") {
						state.httpClient = server.Client()
						state.httpClient.Timeout = 2 * time.Second
					}
					ctx := transferCtx
					want := e.CodeVerifyFailed
					if scenario == "carrier canceled" || strings.HasSuffix(scenario, "timeout") {
						want = e.CodeTimeout
					}
					if scenario == "retry unrelated" || scenario == "retry owner" && !seeded {
						want = e.CodeProvenanceMissing
					}
					if !seeded {
						switch scenario {
						case "missing carrier", "substituted carrier", "duplicate carrier", "malformed digest", "zero bytes", "negative bytes", "oversized":
							want = e.CodeProvenanceMissing
						case "malformed outcome", "wrong owner job", "wrong owner plan", "wrong owner node", "wrong owner inputs":
							want = e.CodeProvenanceMissing
						case "failed owner":
							want = e.CodeReleaseIncomplete
						case "HTTP 404", "HTTP 500", "outcome 404", "outcome timeout", "outcome body timeout":
							want = e.CodeFetchFailed
						case "carrier timeout":
							want = e.CodeVerifyFailed
						}
					}
					if scenario == "expired context" {
						var cancel context.CancelFunc
						ctx, cancel = context.WithCancel(ctx)
						cancel()
						want = e.CodeTimeout
					}
					var seeds map[string]Node
					if seeded {
						seeds = map[string]Node{"consumer": owner}
					}
					err = state.restoreInputs(ctx, plan, []string{"source"}, artifacts, seeds, map[string]bool{"source": seeded})
					if factoryErrorCode(err) != want {
						t.Fatalf("restore=%v, code=%s, want %s", err, factoryErrorCode(err), want)
					}
					wantOutcomes, wantCarriers := 1, 1
					switch scenario {
					case "missing carrier", "substituted carrier", "duplicate carrier", "malformed digest", "zero bytes", "negative bytes", "oversized":
						wantCarriers = 0
					case "failed owner":
						wantOutcomes, wantCarriers = 0, 0
					case "outcome 404", "outcome timeout", "outcome body timeout", "malformed outcome", "wrong owner job", "wrong owner plan", "wrong owner node", "wrong owner inputs":
						wantCarriers = 0
					case "expired context":
						wantOutcomes, wantCarriers = 0, 0
					}
					if outcomeReads.Load() != int64(wantOutcomes) || carrierReads.Load() != int64(wantCarriers) {
						t.Fatalf("requests: outcomes=%d carriers=%d, want %d/%d", outcomeReads.Load(), carrierReads.Load(), wantOutcomes, wantCarriers)
					}
				})
			}
		})
	}
}

func TestGitLabSharedNeedsBound(t *testing.T) {
	shapes := map[string]syntheticGitlabCondition{"owner": {kind: NodeFetch}}
	var parents []string
	for i := range 49 {
		id := fmt.Sprintf("other-%02d", i)
		shapes[id] = syntheticGitlabCondition{kind: NodeBuild}
		parents = append(parents, id)
	}
	shapes["consumer"] = syntheticGitlabCondition{kind: NodeFetch, parents: parents}
	operations, err := syntheticGitlabProjection(t, shapes)
	if err != nil {
		t.Fatal(err)
	}
	consumer := gitlabProjectedOperation(t, operations, "consumer")
	needs, err := gitlabOperationNeeds(consumer, "linux/amd64")
	if err != nil || len(needs) != 50 {
		t.Fatalf("consumer needs=%d, error=%v; want 50", len(needs), err)
	}
	shapes["consumer"] = syntheticGitlabCondition{kind: NodeFetch, parents: append(parents, "owner")}
	operations, err = syntheticGitlabProjection(t, shapes)
	if err != nil {
		t.Fatal(err)
	}
	consumer = gitlabProjectedOperation(t, operations, "consumer")
	if len(consumer.Needs) != 50 || !slices.Contains(consumer.Needs, gitlabNodeJob("owner")) {
		t.Fatalf("consumer projected needs=%v", consumer.Needs)
	}
	needs, err = gitlabOperationNeeds(consumer, "linux/amd64")
	if needs != nil || factoryErrorCode(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), consumer.Job) {
		t.Fatalf("consumer needs=%v, error=%v", needs, err)
	}
}

func TestGitLabSeedOwnerCarrierChoice(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"source/.git/objects/ab/cdef", "source/.git/shallow", "source/.git/HEAD", "source/.git/index", "source/.git/config", "source/.git/hooks/x", "source/closure"} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name      string
		kind      string
		seedOwner bool
		unplanned bool
		cancel    bool
		code      e.Code
	}{
		{name: "seed source", kind: "source-closure", seedOwner: true},
		{name: "non-seed source", kind: "source-closure"},
		{name: "other output", kind: "source-receipt", seedOwner: true},
		{name: "unplanned non-seed source", kind: "source-closure", unplanned: true, code: e.CodePipelineDrift},
		{name: "canceled non-seed source", kind: "source-closure", cancel: true, code: e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artifact := Artifact{ID: "source", Producer: "fixture/fetch", Kind: tc.kind, Path: "source"}
			plan := &Plan{
				Builds: []BuildPlan{{Name: "fixture", Graph: &ir.Graph{Nodes: []ir.Node{{ID: "fetch", Kind: ir.KindFetch}}}}},
				Graph: ArtifactGraph{
					Nodes:     []Node{{ID: "fixture/fetch", Kind: NodeFetch, BuildTarget: "fixture", IRNode: "fetch"}},
					Artifacts: []Artifact{artifact},
				},
			}
			if tc.unplanned {
				artifact.ID = "unplanned"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			path := "carrier-" + shortStableName(tc.name) + ".tar"
			err := gitlabPackOutput(ctx, plan, artifact, path, tc.seedOwner)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("refused carrier left output: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			members := map[string]bool{}
			reader := tar.NewReader(file)
			for {
				header, err := reader.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				members[strings.TrimSuffix(header.Name, "/")] = true
			}
			if !members["source/closure"] {
				t.Fatal("closure file missing")
			}
			for _, name := range []string{"source/.git/objects/ab/cdef", "source/.git/shallow"} {
				want := tc.seedOwner && tc.kind == "source-closure"
				if members[name] != want {
					t.Errorf("member %s present=%t, want %t", name, members[name], want)
				}
			}
			for name := range members {
				if strings.HasPrefix(name, "source/.git") && (!tc.seedOwner || tc.kind != "source-closure" || name == "source/.git/HEAD" || name == "source/.git/index" || name == "source/.git/config" || strings.HasPrefix(name, "source/.git/hooks")) {
					t.Errorf("unexpected Git member %s", name)
				}
			}
		})
	}
}

func TestGitLabSeedRestorePreservesWrappedTimeout(t *testing.T) {
	for _, cause := range []error{e.New(e.CodeTimeout, "synthetic transport deadline"), context.DeadlineExceeded, context.Canceled} {
		t.Run(cause.Error(), func(t *testing.T) {
			wrapped := e.Wrap(e.CodeVerifyFailed, cause, "synthetic disk staging failure")
			assertFactoryErrorCode(t, gitlabSeedRestoreError(t.Context(), wrapped), e.CodeTimeout)
		})
	}
}

// Inject a timeout only after the carrier response headers are available.
type gitlabTimeoutBodyTransport struct{ base http.RoundTripper }

func (tr gitlabTimeoutBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := tr.base.RoundTrip(req)
	if err == nil && strings.HasSuffix(req.URL.Path, ".tar") {
		response.Body = gitlabTimeoutBody{ReadCloser: response.Body}
	}
	return response, err
}

type gitlabTimeoutBody struct{ io.ReadCloser }

func (gitlabTimeoutBody) Read([]byte) (int, error) { return 0, context.DeadlineExceeded }
