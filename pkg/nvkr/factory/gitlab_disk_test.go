// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	provider "github.com/dsx-ai-factory/nvkr/pkg/nvkr/gitlab"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	yaml "go.yaml.in/yaml/v3"
)

func gitlabDiskPlan(t *testing.T, platform string, kvm bool, change func(*authored.Environment, *catalog.Catalog)) *Plan {
	t.Helper()
	base := diskPublicationPlanFixture(t, platform)
	env := base.Environment.Clone()
	env.Runtime.Runtime = "docker"
	env.GitHubARC, env.RunsOn = "", ""
	env.Signing, env.Publication = nil, nil
	env.DiskEvidence = ""
	env.DiskEvidenceOverrides = nil
	env.DiskInspectionProfiles = nil
	for i := range env.ExecutionClasses {
		env.ExecutionClasses[i].RunsOn = ""
		if !kvm {
			env.ExecutionClasses[i].Capabilities = nil
		}
	}
	env.GitLab = &authored.GitLab{APIURL: "https://gitlab.example.com/api/v4", ProjectID: 123, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token", Runners: map[string]authored.GitLabRunner{}}
	for _, host := range []string{"linux/amd64", "linux/arm64"} {
		runner := authored.GitLabRunner{Tags: []string{"ordinary-" + strings.TrimPrefix(host, "linux/")}, BootstrapImage: "example.test/go@sha256:" + strings.Repeat("a", 64)}
		runner.Disk = &authored.GitLabDiskRunner{Tags: []string{"disk-" + strings.TrimPrefix(host, "linux/"), "native-" + strings.TrimPrefix(host, "linux/")}}
		env.GitLab.Runners[host] = runner
	}
	cat := *base.CatalogSnapshot
	cat.Components = make(map[string]catalog.Component)
	for name, component := range base.CatalogSnapshot.Components {
		cat.Components[name] = component
	}
	root := cat.Components["image"]
	root.BuildRequirements = execution.Clone(root.BuildRequirements)
	policy := execution.CapabilityForbidden
	if kvm {
		policy = execution.CapabilityRequired
	}
	root.BuildRequirements.Capabilities = []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: policy}}
	cat.Components["image"] = root
	if change != nil {
		change(&env, &cat)
	}
	stack, err := catalog.ApplyStack(&cat)
	if err != nil {
		t.Fatal(err)
	}
	definition := base.Definition.Clone()
	definition.CosignTool = ""
	plan, err := Compile(t.Context(), definition, env, stack, "dev (unknown)")
	if err != nil {
		t.Fatal(err)
	}
	plan.DefinitionPath, plan.EnvironmentPath = "definition.yaml", "environment.yaml"
	return plan
}

func TestGitLabDiskGeneration(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, required := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/kvm=%t", platform, required), func(t *testing.T) {
				plan := gitlabDiskPlan(t, platform, required, nil)
				if plan.Qualification != TierStaticUnqualified {
					t.Fatalf("evidence lane=%s", plan.Qualification)
				}
				bundle, err := RenderGitLab(t.Context(), plan)
				if err != nil {
					t.Fatal(err)
				}
				again, err := RenderGitLab(t.Context(), plan)
				if err != nil || !reflect.DeepEqual(bundle, again) {
					t.Fatalf("regeneration differs: %v", err)
				}
				if err := ValidateGitLabBundle(t.Context(), plan, bundle); err != nil {
					t.Fatal(err)
				}
				root := t.TempDir()
				if err := os.WriteFile(filepath.Join(root, plan.Environment.GitLab.EffectiveCIConfigPath()), []byte(gitlabTestSingleRoot), 0644); err != nil {
					t.Fatal(err)
				}
				if _, err := Generate(t.Context(), plan, EngineGitLab, root, false); err != nil {
					t.Fatal(err)
				}
				if _, err := Generate(t.Context(), plan, EngineGitLab, root, true); err != nil {
					t.Fatal(err)
				}
				for _, forbidden := range []string{"inspect", "sbom", "attest", "evidence", "installed-packages"} {
					if strings.Contains(strings.ToLower(string(bundle.Files[GitLabWorkflowPath])), forbidden) {
						t.Fatalf("GitLab YAML contains %q", forbidden)
					}
				}
				for _, node := range plan.Graph.Nodes {
					if node.Kind == NodeSBOM || node.Kind == NodeAttestEvidence {
						t.Fatalf("disk Plan contains evidence operation %s", node.ID)
					}
				}
				var document map[string]any
				if err := yaml.Unmarshal(bundle.Files[GitLabWorkflowPath], &document); err != nil {
					t.Fatal(err)
				}
				projection, err := projectGitLabGraph(t.Context(), plan)
				if err != nil {
					t.Fatal(err)
				}
				names, err := GitLabJobNames(t.Context(), plan)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(projection.DiskPlatforms, []string{platform}) {
					t.Fatalf("unexpected disk bootstrap platforms: %v", projection.DiskPlatforms)
				}
				for _, host := range []string{"linux/amd64", "linux/arm64"} {
					name := gitlabDiskBootstrapJob(host)
					_, exists := document[name]
					if exists != (host == platform) || slices.Contains(names, name) != exists {
						t.Fatalf("disk bootstrap inventory mismatch: %s", name)
					}
				}
				finalizer := document[gitlabFinalizerJob].(map[string]any)
				if !reflect.DeepEqual(finalizer["dependencies"], []any{gitlabBootstrapJob(plan.Environment.UtilityPlatform)}) {
					t.Fatal("finalizer lost its ordinary helper")
				}
				bootstrap := document[gitlabDiskBootstrapJob(platform)].(map[string]any)
				ordinary := document[gitlabBootstrapJob(platform)].(map[string]any)
				route := plan.Environment.GitLab.Runners[platform]
				dir := gitlabDiskBootstrapDirectory(platform)
				wantTags := make([]any, len(route.Disk.Tags))
				for i, tag := range route.Disk.Tags {
					wantTags[i] = tag
				}
				if bootstrap["stage"] != "nvkr-bootstrap" || bootstrap["timeout"] != "15 minutes" || bootstrap["allow_failure"] != false || bootstrap["image"] != ordinary["image"] || !reflect.DeepEqual(bootstrap["tags"], wantTags) {
					t.Fatalf("wrong disk bootstrap route: %v", bootstrap)
				}
				if ordinary["tags"].([]any)[0] != route.Tags[0] || ordinary["rules"] != nil {
					t.Fatal("ordinary bootstrap changed placement or rules")
				}
				bootstrapScript := bootstrap["script"].([]any)[0].(string)
				ordinaryScript := ordinary["script"].([]any)[0].(string)
				if bootstrapScript != strings.ReplaceAll(ordinaryScript, gitlabBootstrapDirectory(platform), dir) {
					t.Fatal("disk bootstrap changed helper acquisition")
				}
				settings := bootstrap["artifacts"].(map[string]any)
				if settings["access"] != "developer" || settings["expire_in"] != "1 day" || !reflect.DeepEqual(settings["paths"], []any{dir}) {
					t.Fatal("wrong disk bootstrap artifacts")
				}
				_, artifacts := planIndex(plan)
				groups := 0
				for _, op := range projection.Operations {
					job := document[op.Job].(map[string]any)
					script := job["script"].([]any)[0].(string)
					if op.DiskOutput == "" {
						needs := job["needs"].([]any)
						if needs[0].(map[string]any)["job"] != gitlabBootstrapJob(op.Platform) || !strings.Contains(script, gitlabBootstrapDirectory(op.Platform)+"/nvkr-exec") {
							t.Fatal("ordinary job lost its ordinary bootstrap")
						}
						if strings.Contains(script, "/dev/kvm") {
							t.Fatal("ordinary job probes KVM")
						}
						continue
					}
					groups++
					wantNeeds := []any{map[string]any{"job": gitlabDiskBootstrapJob(platform), "artifacts": true}}
					for _, parent := range op.Needs {
						wantNeeds = append(wantNeeds, map[string]any{"job": parent, "artifacts": false})
					}
					if !reflect.DeepEqual(job["needs"], wantNeeds) {
						t.Fatalf("disk job needs = %v, want %v", job["needs"], wantNeeds)
					}
					if !reflect.DeepEqual(job["rules"], bootstrap["rules"]) || !strings.Contains(script, gitlabRunnerCheck(dir+"/nvkr-exec")) || !strings.Contains(script, shellQuote(dir+"/nvkr-exec")+" factory gitlab run-disk") || strings.Contains(script, gitlabBootstrapDirectory(platform)) {
						t.Fatal("disk helper or protected rules do not match its disk bootstrap")
					}
					if _, exists := job["privileged"]; exists {
						t.Fatal("privileged key emitted")
					}
					if _, exists := job["when"]; exists {
						t.Fatal("disk job combines when and rules")
					}
					rules := job["rules"].([]any)
					if rules[0].(map[string]any)["if"] != `$CI_COMMIT_REF_PROTECTED == "true"` || rules[1].(map[string]any)["when"] != "never" {
						t.Fatal("disk protection missing")
					}
					var seconds int
					if _, err := fmt.Sscanf(job["timeout"].(string), "%d seconds", &seconds); err != nil || seconds > 86400 || seconds <= 900 {
						t.Fatalf("unbounded timeout: %v", job["timeout"])
					}
					if !reflect.DeepEqual(job["tags"], wantTags) {
						t.Fatal("wrong native route")
					}
					if strings.Contains(script, "/dev/kvm") != required || strings.Contains(script, "chmod") || strings.Contains(script, "sudo") {
						t.Fatalf("unexpected device admission: %s", script)
					}
					if required && !strings.Contains(script, "if ! (exec 3<>/dev/kvm) 2>/dev/null; then") {
						t.Fatal("device failure cannot reach coded branch")
					}
					if !strings.Contains(script, "factory gitlab run-disk --plan") {
						t.Fatal("missing grouped runtime")
					}
					artifactSettings := job["artifacts"].(map[string]any)
					if artifactSettings["access"] != "developer" || artifactSettings["expire_in"] != "1 day" {
						t.Fatal("disk carrier retention or access changed")
					}
					payload := artifacts[plan.LifecycleOutputs[0].ArtifactID]
					recordID := diskPublicationProducerResultID(plan.LifecycleOutputs[0], payload)
					var transported []string
					var expected []string
					for _, node := range op.Nodes {
						if node.Kind == NodeFetch || projection.Jobs[node.ID] != op.Job {
							t.Fatal("invalid disk grouping")
						}
						expected = append(expected, gitlabOutcomePath(node.ID))
						for _, id := range gitlabTransportedNodeOutputs(plan, node, artifacts) {
							transported = append(transported, id)
							expected = append(expected, gitlabCarrierPath(node.ID, id))
						}
					}
					if !slices.Equal(uniqueSorted(transported), uniqueSorted([]string{payload.ID, recordID})) {
						t.Fatalf("disk carrier membership=%v", transported)
					}
					paths := job["artifacts"].(map[string]any)["paths"].([]any)
					expected = uniqueSorted(expected)
					if len(paths) != len(expected) {
						t.Fatal("unexpected artifact membership")
					}
					for i, path := range paths {
						if path != expected[i] || strings.HasSuffix(path.(string), ".qcow2") {
							t.Fatal("disk upload is not an exact carrier file")
						}
					}
				}
				if groups != 1 {
					t.Fatalf("disk groups=%d", groups)
				}
				if !strings.Contains(string(bundle.Files[GitLabWorkflowPath]), `$CI_COMMIT_REF_PROTECTED != "true"`) {
					t.Fatal("missing protected workflow rule")
				}
			})
		}
	}
}

func TestGitLabDiskSharedNeedsBound(t *testing.T) {
	for _, count := range []int{49, 50} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			op := gitlabOperation{Job: gitlabDiskJob("consumer"), DiskOutput: "consumer"}
			op.Needs = append(op.Needs, gitlabNodeJob("source-owner"), gitlabDiskJob("disk-input"))
			for i := 2; i < count; i++ {
				op.Needs = append(op.Needs, gitlabNodeJob(fmt.Sprintf("other-%d", i)))
			}
			needs, err := gitlabOperationNeeds(op, "linux/amd64")
			if count == 50 {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if needs != nil {
					t.Fatal("oversized disk needs returned partial output")
				}
			} else if err != nil || len(needs) != 50 {
				t.Fatalf("disk bootstrap plus source and disk dependencies=%v: %v", needs, err)
			}
		})
	}
}

func TestGitLabDiskSharedSourceProjection(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			base := gitlabDiskPlan(t, platform, true, nil)
			definition := base.Definition.Clone()
			second := definition.Outputs[0]
			second.Name += "-second"
			definition.Outputs = append(definition.Outputs, second)
			stack, err := catalog.ApplyStack(base.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, base.Environment, stack, base.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = base.DefinitionPath, base.EnvironmentPath
			seeds, err := gitlabSourceSeeds(plan)
			if err != nil || len(seeds) != 1 {
				t.Fatalf("shared disk sources=%v: %v", seeds, err)
			}
			projection, err := projectGitLabGraph(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			inputs, err := GitLabOperationInputs(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			bundle, err := RenderGitLab(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			var document map[string]any
			if err := yaml.Unmarshal(bundle.Files[GitLabWorkflowPath], &document); err != nil {
				t.Fatal(err)
			}
			nodes, artifacts := planIndex(plan)
			for consumer, owner := range seeds {
				op := gitlabProjectedOperation(t, projection.Operations, consumer)
				if op.DiskOutput != "" || !slices.Equal(op.Node.Inputs, gitlabEffectiveInputs(nodes[consumer], seeds)) || !slices.Contains(op.Needs, projection.Jobs[owner.ID]) {
					t.Fatal("disk source consumer lost its separate job or owner closure")
				}
			}
			groups := 0
			for _, op := range projection.Operations {
				if op.DiskOutput == "" {
					continue
				}
				groups++
				needs := document[op.Job].(map[string]any)["needs"].([]any)
				if needs[0].(map[string]any)["job"] != gitlabDiskBootstrapJob(platform) {
					t.Fatal("disk source consumer lost its protected bootstrap")
				}
				for _, node := range op.Nodes {
					if !slices.Equal(inputs[node.ID], gitlabEffectiveInputs(nodes[node.ID], seeds)) {
						t.Fatalf("grouped node %s lost exact inputs", node.ID)
					}
				}
				foundSource := false
				for _, input := range op.Inputs {
					if input.Kind != "source-closure" {
						continue
					}
					foundSource = true
					producer := artifacts[input.ID].Producer
					if !slices.Contains(op.Needs, projection.Jobs[producer]) || projection.Jobs[producer] == op.Job {
						t.Fatal("disk job lost its exact source producer dependency")
					}
				}
				if !foundSource {
					t.Fatal("disk fixture has no source consumer")
				}
			}
			if groups != 2 {
				t.Fatalf("disk groups=%d, want 2", groups)
			}
		})
	}
}

func TestGitLabDiskRefusalsBeforeOutput(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*authored.Environment, *catalog.Catalog)
	}{
		{"podman runtime", func(env *authored.Environment, _ *catalog.Catalog) {
			env.Runtime.Runtime = "podman"
		}},
		{"missing KVM route", func(env *authored.Environment, _ *catalog.Catalog) {
			for p, r := range env.GitLab.Runners {
				r.Disk = nil
				env.GitLab.Runners[p] = r
			}
		}},
		{"merge request source", func(env *authored.Environment, _ *catalog.Catalog) {
			env.GitLab.PipelineSources = []string{"merge_request_event", "push"}
		}},
		{"timeout with allowance", func(env *authored.Environment, cat *catalog.Catalog) {
			r := cat.Components["image"]
			r.BuildRequirements = execution.Clone(r.BuildRequirements)
			r.BuildRequirements.TimeoutSeconds = 85501
			cat.Components["image"] = r
			for i := range env.ExecutionClasses {
				env.ExecutionClasses[i].MaxTimeoutSeconds = 86400
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := gitlabDiskPlan(t, "linux/amd64", true, test.change)
			bundle, err := RenderGitLab(t.Context(), plan)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if bundle != nil {
				t.Fatal("partial bundle returned")
			}
			root := filepath.Join(t.TempDir(), "not-created")
			_, err = Generate(t.Context(), plan, EngineGitLab, root, false)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("partial output: %v", err)
			}
		})
	}
}

func TestGitLabDiskKVMFailureBranch(t *testing.T) {
	for _, kind := range []string{"missing", "regular", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "kvm")
			if kind == "regular" {
				if err := os.WriteFile(path, []byte("not a device"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "symlink" {
				if err := os.Symlink("/dev/null", path); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(gitlabKVMAccessCheck(), "/dev/kvm", path)
			cmd := exec.Command("/bin/sh", "-c", "set -eu\n"+script+"\nexit 0")
			err := cmd.Run()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != e.ExitCode(e.New(e.CodeEngineCapability, "")) {
				t.Fatalf("device refusal=%v", err)
			}
		})
	}
}

func TestGitLabDiskOutcomeMembership(t *testing.T) {
	plan := gitlabDiskPlan(t, "linux/amd64", true, nil)
	projection, err := projectGitLabGraph(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	nodes, artifacts := planIndex(plan)
	identity := provider.Identity{APIURL: plan.Environment.GitLab.APIURL, ProjectID: 123, PipelineID: 2, Commit: strings.Repeat("a", 40), Ref: "main", Source: "push"}
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	jobs := map[string]provider.Job{}
	for _, op := range projection.Operations {
		jobs[op.Job] = provider.Job{ID: uint64(len(jobs) + 10), Name: op.Job, Status: "success"}
	}
	for _, platform := range projection.DiskPlatforms {
		name := gitlabDiskBootstrapJob(platform)
		jobs[name] = provider.Job{ID: uint64(len(jobs) + 10), Name: name, Status: "success"}
		name = gitlabBootstrapJob(platform)
		jobs[name] = provider.Job{ID: uint64(len(jobs) + 10), Name: name, Status: "success"}
	}
	for _, op := range projection.Operations {
		if op.DiskOutput == "" {
			continue
		}
		for _, node := range op.Nodes {
			good := gitlabOutcome{Schema: "nvkr.dev/gitlab-operation/v1", APIURL: identity.APIURL, ProjectID: 123, PipelineID: 2, JobID: jobs[op.Job].ID, Commit: identity.Commit, Ref: "main", Source: "push", Plan: digest, Node: node.ID, Status: "success", Carriers: []gitlabCarrier{}, Inputs: []gitlabInput{}}
			good.DiskBootstrapJobID = jobs[gitlabDiskBootstrapJob(op.Platform)].ID
			for _, id := range node.Inputs {
				good.Inputs = append(good.Inputs, gitlabInput{Artifact: id, ProducerJobID: jobs[projection.Jobs[artifacts[id].Producer]].ID})
			}
			for _, id := range gitlabTransportedNodeOutputs(plan, node, artifacts) {
				good.Carriers = append(good.Carriers, gitlabCarrier{Artifact: id, Digest: "sha256:" + strings.Repeat("b", 64), Bytes: 128})
			}
			for _, tc := range []struct {
				name   string
				change func(*gitlabOutcome)
				valid  bool
			}{
				{"valid", func(*gitlabOutcome) {}, true},
				{"extra raw carrier", func(o *gitlabOutcome) {
					o.Carriers = append(o.Carriers, gitlabCarrier{Artifact: plan.LifecycleOutputs[0].ArtifactID, Digest: "sha256:" + strings.Repeat("c", 64), Bytes: 128})
				}, false},
				{"missing carrier", func(o *gitlabOutcome) { o.Carriers = nil }, len(good.Carriers) == 0},
				{"different grouped job", func(o *gitlabOutcome) { o.JobID++ }, false},
				{"missing disk bootstrap", func(o *gitlabOutcome) { o.DiskBootstrapJobID = 0 }, false},
				{"superseded disk bootstrap", func(o *gitlabOutcome) { o.DiskBootstrapJobID += 10000 }, false},
				{"ordinary bootstrap", func(o *gitlabOutcome) { o.DiskBootstrapJobID = jobs[gitlabBootstrapJob(op.Platform)].ID }, false},
				{"missing outcome", func(o *gitlabOutcome) { o.Node = "" }, false},
			} {
				t.Run(node.ID+"/"+tc.name, func(t *testing.T) {
					o := good
					o.Carriers = slices.Clone(o.Carriers)
					o.Inputs = slices.Clone(o.Inputs)
					tc.change(&o)
					raw, err := canonical.Marshal(o)
					if err != nil {
						t.Fatal(err)
					}
					_, err = validateGitLabProducerOutcome(raw, identity, digest, jobs[op.Job].ID, node.ID, nodes, artifacts, jobs, projection, nil)
					if tc.valid {
						if err != nil {
							t.Fatal(err)
						}
					} else {
						assertFactoryErrorCode(t, err, e.CodeProvenanceMissing)
					}
				})
			}
		}
	}
}

func TestGitLabDiskBudgetIncludesAllowance(t *testing.T) {
	plan := gitlabDiskPlan(t, "linux/amd64", false, nil)
	projection, err := projectGitLabGraph(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range projection.Operations {
		if op.DiskOutput != "" {
			budget, err := gitlabDiskExecutionBudget(plan, op)
			if err != nil || budget+15*time.Minute > 24*time.Hour {
				t.Fatalf("budget=%s: %v", budget, err)
			}
		}
	}
}

func TestGitLabDiskFinalizerRehashesRawPayload(t *testing.T) {
	for _, test := range []struct {
		name string
		want e.Code
	}{
		{"valid", ""},
		{"missing raw carrier", e.CodePipelineDrift},
		{"missing raw file", e.CodeVerifyFailed},
		{"tampered raw bytes", e.CodeVerifyFailed},
		{"wrong size", e.CodeVerifyFailed},
		{"invalid QCOW2", e.CodeVerifyFailed},
		{"missing producer result", e.CodePipelineDrift},
		{"changed producer", e.CodeVerifyFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := gitlabDiskPlan(t, "linux/amd64", true, nil)
			owner := githubDiskBuildOwner(t, plan)
			t.Chdir(t.TempDir())
			expected := plan.LifecycleOutputs[0]
			_, artifacts := planIndex(plan)
			if err := completeGitLabDiskBuild(t.Context(), plan, expected.Name, owner); err != nil {
				t.Fatal(err)
			}
			payload := artifacts[expected.ArtifactID]
			recordID := diskPublicationProducerResultID(expected, payload)
			result := owner.diskCompletions[0].Result
			replace := func(path string, raw []byte) {
				t.Helper()
				if err := os.Rename(path, path+".original"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch test.name {
			case "missing raw carrier":
				delete(artifacts, payload.ID)
			case "missing raw file":
				if err := os.Rename(payload.Path, payload.Path+".missing"); err != nil {
					t.Fatal(err)
				}
			case "tampered raw bytes":
				raw := testQCOW2HeaderPayload()
				raw[len(raw)-1] ^= 1
				replace(payload.Path, raw)
			case "wrong size":
				result.Size++
			case "invalid QCOW2":
				raw := bytes.Repeat([]byte{0}, 512)
				binary.BigEndian.PutUint32(raw[4:8], 3)
				result.SHA256 = pipeline.FileDigest(raw)
				replace(payload.Path, raw)
			case "missing producer result":
				delete(artifacts, recordID)
			case "changed producer":
				result.Toolchain = "example.test/other@sha256:" + strings.Repeat("e", 64)
			}
			if test.name == "wrong size" || test.name == "invalid QCOW2" || test.name == "changed producer" {
				raw, err := canonical.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				replace(artifacts[recordID].Path, raw)
			}
			observed, err := ObserveGitLabDisk(t.Context(), plan, expected, artifacts)
			if test.want != "" {
				assertFactoryErrorCode(t, err, test.want)
				return
			}
			if err != nil || observed.Digest != result.SHA256 || observed.Size != result.Size {
				t.Fatalf("disk observation=%+v: %v", observed, err)
			}
			if err := validateHostedOutcomes(t.Context(), ".nvkr/factory", plan); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(artifacts["observation/"+expected.Name].Path); !os.IsNotExist(err) {
				t.Fatalf("finalizer needed group-local observation: %v", err)
			}
		})
	}
}

func TestGitLabDiskEvidenceAndProducerRefusals(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*authored.Environment, *catalog.Catalog)
	}{
		{"build provenance", func(env *authored.Environment, _ *catalog.Catalog) { env.DiskEvidence = "build-provenance-v1" }},
		{"installed packages", func(env *authored.Environment, _ *catalog.Catalog) { env.DiskEvidence = "installed-packages-v1" }},
		{"unknown mode", func(env *authored.Environment, _ *catalog.Catalog) { env.DiskEvidence = "unknown" }},
		{"override", func(env *authored.Environment, _ *catalog.Catalog) {
			env.DiskEvidenceOverrides = map[string]string{"image": "build-provenance-v1"}
		}},
		{"empty override", func(env *authored.Environment, _ *catalog.Catalog) {
			env.DiskEvidenceOverrides = map[string]string{"image": ""}
		}},
		{"command producer", func(_ *authored.Environment, cat *catalog.Catalog) {
			r := cat.Components["image"]
			r.Packer = nil
			r.BuildCommand = []string{"make", "image"}
			cat.Components["image"] = r
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := gitlabDiskPlan(t, "linux/amd64", true, nil)
			env := base.Environment.Clone()
			cat := *base.CatalogSnapshot
			cat.Components = maps.Clone(cat.Components)
			test.change(&env, &cat)
			stack, err := catalog.ApplyStack(&cat)
			if err != nil {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				return
			}
			plan, err := Compile(t.Context(), base.Definition, env, stack, base.GeneratorVersion)
			root := filepath.Join(t.TempDir(), "not-created")
			if err == nil {
				plan.DefinitionPath, plan.EnvironmentPath = base.DefinitionPath, base.EnvironmentPath
				_, err = Generate(t.Context(), plan, EngineGitLab, root, false)
			}
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("partial output: %v", err)
			}
			// A caller-mutated Plan must fail factory admission too, before
			// graph validation or generation can write any output.
			if env.DiskEvidence != "" || len(env.DiskEvidenceOverrides) != 0 {
				base.Environment = env
				assertFactoryErrorCode(t, ValidateGitLabPlan(t.Context(), base), e.CodeEngineCapability)
				_, err := Generate(t.Context(), base, EngineGitLab, root, false)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if _, err := os.Stat(root); !os.IsNotExist(err) {
					t.Fatalf("partial output from mutated Plan: %v", err)
				}
			}
		})
	}
}

func TestGitLabDiskBuildOnlyWithoutInspectionOrScanner(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			base := gitlabDiskPlan(t, platform, false, nil)
			definition := base.Definition.Clone()
			definition.SBOMTool = "unavailable-scanner"
			stack, err := catalog.ApplyStack(base.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, base.Environment, stack, base.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = base.DefinitionPath, base.EnvironmentPath
			bundle, err := RenderGitLab(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(bundle.Files[GitLabWorkflowPath]), "/dev/kvm") {
				t.Fatal("non-KVM build gained KVM check")
			}
			for _, forbidden := range []string{"inspect", "scanner", "sbom", "attest", "evidence"} {
				if strings.Contains(strings.ToLower(string(bundle.Files[GitLabWorkflowPath])), forbidden) {
					t.Fatalf("build-only YAML contains %q", forbidden)
				}
			}
		})
	}
}

func TestGitLabUnsupportedDiskFormatBeforeOutput(t *testing.T) {
	for _, format := range []string{"raw", "iso"} {
		t.Run(format, func(t *testing.T) {
			plan := gitlabDiskPlan(t, "linux/amd64", true, nil)
			for i := range plan.Builds[0].Graph.Nodes {
				node := &plan.Builds[0].Graph.Nodes[i]
				if node.Disk != nil {
					disk := *node.Disk
					disk.Format = format
					node.Disk = &disk
				}
			}
			root := filepath.Join(t.TempDir(), "not-created")
			_, err := Generate(t.Context(), plan, EngineGitLab, root, false)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("partial output: %v", err)
			}
		})
	}
}

func TestGitLabKVMOpenFailureUsesCodedBranch(t *testing.T) {
	script := strings.ReplaceAll(gitlabKVMAccessCheck(), "/dev/kvm", "/dev/null")
	script = strings.ReplaceAll(script, "exec 3<>/dev/null", "exec 3<>"+shellQuote(filepath.Join(t.TempDir(), "missing", "device")))
	cmd := exec.Command("/bin/sh", "-c", "set -eu\n"+script+"\nexit 0")
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != e.ExitCode(e.New(e.CodeEngineCapability, "")) {
		t.Fatalf("open failure bypassed coded branch: %v", err)
	}
}

func TestGitLabNonRequiredKVMHasNoDeviceRoute(t *testing.T) {
	for _, policy := range []execution.CapabilityPolicy{execution.CapabilityPreferred, execution.CapabilityForbidden} {
		t.Run(string(policy), func(t *testing.T) {
			plan := gitlabDiskPlan(t, "linux/amd64", false, func(_ *authored.Environment, cat *catalog.Catalog) {
				root := cat.Components["image"]
				root.BuildRequirements = execution.Clone(root.BuildRequirements)
				root.BuildRequirements.Capabilities = nil
				if policy != "" {
					root.BuildRequirements.Capabilities = []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: policy}}
				}
				cat.Components["image"] = root
			})
			bundle, err := RenderGitLab(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(bundle.Files[GitLabWorkflowPath]), "/dev/kvm") {
				t.Fatal("non-required KVM became a device dependency")
			}
		})
	}
	_, ordinary := gitlabFixture(t, 1)
	bundle, err := RenderGitLab(t.Context(), ordinary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bundle.Files[GitLabWorkflowPath]), "/dev/kvm") {
		t.Fatal("software build gained a device check")
	}
}

func TestGitLabDiskNodesCannotUseSingleNodeExecutor(t *testing.T) {
	plan := gitlabDiskPlan(t, "linux/amd64", true, nil)
	root, _, err := gitlabDiskRoot(plan, plan.LifecycleOutputs[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	assertFactoryErrorCode(t, RunGitLabNode(t.Context(), plan, root.ID, GitLabNodeOptions{}), e.CodeEngineCapability)
	assertFactoryErrorCode(t, RunGitLabDisk(t.Context(), plan, "unknown", GitLabDiskOptions{}), e.CodeEngineCapability)
}

func TestGitLabEveryDiskRequiresDiskRoute(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprint(required), func(t *testing.T) {
			plan := gitlabDiskPlan(t, "linux/amd64", required, func(env *authored.Environment, _ *catalog.Catalog) {
				for platform, runner := range env.GitLab.Runners {
					runner.Disk = nil
					env.GitLab.Runners[platform] = runner
				}
			})
			root := filepath.Join(t.TempDir(), "absent")
			_, err := Generate(t.Context(), plan, EngineGitLab, root, false)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("partial output: %v", err)
			}
		})
	}
}

func TestGitLabDiskCleanupPreservesPackedCarriers(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			plan := gitlabDiskPlan(t, "linux/amd64", false, nil)
			owner := githubDiskBuildOwner(t, plan)
			t.Chdir(t.TempDir())
			projection, err := projectGitLabGraph(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			var op gitlabOperation
			for _, candidate := range projection.Operations {
				if candidate.DiskOutput != "" {
					op = candidate
				}
			}
			// Existing input directories belong to restoration, not this job.
			input := ".nvkr/factory/" + op.DiskOutput + "/src/preserved"
			if err := os.MkdirAll(filepath.Dir(input), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(input, []byte("input"), 0600); err != nil {
				t.Fatal(err)
			}
			cleanup, err := gitlabDiskOutputCleanup(t.Context(), plan, op)
			if err != nil {
				t.Fatal(err)
			}
			expected := plan.LifecycleOutputs[0]
			_, artifacts := planIndex(plan)
			if err := completeGitLabDiskBuild(t.Context(), plan, expected.Name, owner); err != nil {
				t.Fatal(err)
			}
			var carriers []string
			for _, node := range op.Nodes {
				for _, id := range projection.Outputs[node.ID] {
					path := gitlabCarrierPath(node.ID, id)
					if err := transportarchive.Pack(t.Context(), path, ".", []string{artifacts[id].Path}); err != nil {
						t.Fatal(err)
					}
					carriers = append(carriers, path)
					if failed {
						break
					}
				}
				if failed && len(carriers) != 0 {
					break
				}
			}
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
			for _, path := range carriers {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("carrier removed: %v", err)
				}
			}
			for _, path := range []string{artifacts[expected.ArtifactID].Path, ".nvkr/factory/" + op.DiskOutput + "/out", ".nvkr/factory/" + op.DiskOutput + "/results"} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("build output survived: %s: %v", path, err)
				}
			}
			if _, err := os.Stat(input); err != nil {
				t.Fatalf("restored input removed: %v", err)
			}
		})
	}
}

func TestGitLabDiskCarrierFailureRemovesPackedCarrier(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("disk.qcow2", []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	first := gitlabCarrierPath("node", "disk")
	second := gitlabCarrierPath("node", "result")
	carriers, err := newGitLabDiskCarriers()
	if err != nil {
		t.Fatal(err)
	}
	if err := carriers.pack(t.Context(), first, "disk.qcow2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatalf("first carrier was not packed: %v", err)
	}
	err = carriers.pack(t.Context(), second, "missing-result.json")
	if err == nil {
		t.Fatal("expected second pack to fail")
	}
	if err := carriers.close(err); err == nil {
		t.Fatal("failure was lost")
	}
	for _, path := range []string{first, second} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("carrier remains at %s: %v", path, err)
		}
	}
}

func TestGitLabDiskBuildOnlyGates(t *testing.T) {
	plan := gitlabDiskPlan(t, "linux/amd64", true, nil)
	if !GitLabDiskBuildOnly(plan) || GitHubDiskBuildOnly(plan) {
		t.Fatal("hosted gates conflate providers")
	}
	assertFactoryErrorCode(t, completeGitHubDiskBuild(t.Context(), plan, plan.LifecycleOutputs[0], githubDiskBuildOwner(t, plan)), e.CodeEngineCapability)
	for _, mutate := range []func(*Plan){
		func(p *Plan) { p.Environment.Signing = &authored.Signing{} },
		func(p *Plan) { p.Environment.Publication = &authored.Publication{} },
		func(p *Plan) { p.Qualification = TierPipelineAttested },
		func(p *Plan) { p.Environment.DiskEvidence = "build-provenance-v1" },
		func(p *Plan) { p.Environment.DiskEvidenceOverrides = map[string]string{"image": ""} },
		func(p *Plan) {
			p.Environment.DiskInspectionProfiles = map[string]authored.DiskInspectionProfile{"linux/amd64": {}}
		},
	} {
		copy := *plan
		copy.Environment = plan.Environment.Clone()
		mutate(&copy)
		if GitLabDiskBuildOnly(&copy) {
			t.Fatal("unsupported build-only gate admitted")
		}
	}
}

func TestGitLabDiskBuildOnlyWithoutAcquisitionArchive(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			plan := gitlabDiskPlan(t, platform, false, func(_ *authored.Environment, cat *catalog.Catalog) {
				root := cat.Components["image"]
				packer := *root.Packer
				packer.AcquisitionArchive = ""
				root.Packer = &packer
				cat.Components["image"] = root
			})
			if _, instruction, err := gitlabDiskRoot(plan, plan.LifecycleOutputs[0].Name); err != nil || instruction.Packer.AcquisitionArchive != "" {
				t.Fatalf("fixture did not omit acquisition archive: %v", err)
			}
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, plan.Environment.GitLab.EffectiveCIConfigPath()), []byte(gitlabTestSingleRoot), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := Generate(t.Context(), plan, EngineGitLab, root, false); err != nil {
				t.Fatal(err)
			}
			if _, err := Generate(t.Context(), plan, EngineGitLab, root, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDiskPublicationStillRequiresAcquisitionArchive(t *testing.T) {
	base := diskPublicationPlanFixture(t, "linux/amd64")
	cat := *base.CatalogSnapshot
	cat.Components = maps.Clone(cat.Components)
	root := cat.Components["image"]
	packer := *root.Packer
	packer.AcquisitionArchive = ""
	root.Packer = &packer
	cat.Components["image"] = root
	stack, err := catalog.ApplyStack(&cat)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Compile(t.Context(), base.Definition, base.Environment, stack, base.GeneratorVersion)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "acquisition carrier") {
		t.Fatalf("unexpected refusal: %v", err)
	}
}
