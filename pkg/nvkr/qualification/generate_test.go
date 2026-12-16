// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualification

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	yaml "go.yaml.in/yaml/v3"
	sigsyaml "sigs.k8s.io/yaml"
)

func generationFixture(t *testing.T) (*factory.Plan, lifecycle.QualificationPolicy) {
	t.Helper()
	plan, err := factory.LoadPlanContext(t.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	policy := workerPolicyFixture()
	policy.Source.Repository = "dsx-ai-factory/nvkr"
	// Generic ownership tests exercise the unnamed layout on an in-memory fixture.
	// The maintained named composite pair has its own production contract test.
	plan.Environment.GitHubBundle = ""
	plan.Environment.QualificationResults = nil
	plan.Environment.Signing.Identity = `^https://github\.com/dsx-ai-factory/nvkr/\.github/workflows/nvkr-run\.yml@refs/heads/main$`
	plan.EnvironmentDigest, err = plan.Environment.Digest()
	if err != nil {
		t.Fatal(err)
	}
	policy.Source.Workflow = factory.GitHubWorkflowPath
	policy.Cosign = lifecycle.QualificationCosignPolicy{Version: "v3.0.2", PlatformDigests: map[string]string{"linux/amd64": "sha256:" + strings.Repeat("a", 64), "linux/arm64": "sha256:" + strings.Repeat("b", 64)}}
	policy.Smoke.Images = map[string]string{"linux/amd64": "ghcr.io/dsx-ai-factory/smoke@sha256:" + strings.Repeat("c", 64), "linux/arm64": "ghcr.io/dsx-ai-factory/smoke@sha256:" + strings.Repeat("d", 64)}
	// Synthetic independent trust pins are test-only. Scope deliberately names
	// the real maintained Plan's exact members; no payload or authority is faked.
	policy.Smoke.Tools = map[string]string{"nvkectl-module-tags": "nvkectl-version-json", "helm-operator": "helm-version", "kubectl-operator": "kubectl-client-version-json"}
	for _, output := range plan.LifecycleOutputs {
		if output.Derived != nil {
			policy.Smoke.NonToolOutputs = append(policy.Smoke.NonToolOutputs, lifecycle.QualificationNonToolOutput{Output: output.Name, Kind: output.Kind, Components: []string{}, Reason: "derived-inventory"})
		} else if output.Kind == lifecycle.OutputBundle {
			policy.Smoke.NonToolOutputs = append(policy.Smoke.NonToolOutputs, lifecycle.QualificationNonToolOutput{Output: output.Name, Kind: output.Kind, Components: append([]string(nil), output.Components...), Reason: "bundle-archive"})
		}
		if output.Kind == lifecycle.OutputOCI {
			policy.Smoke.NonToolOutputs = append(policy.Smoke.NonToolOutputs, lifecycle.QualificationNonToolOutput{Output: output.Name, Kind: output.Kind, Components: append([]string(nil), output.Components...), Reason: "deployment-image"})
		}
	}
	if len(policy.Smoke.NonToolOutputs) == 0 {
		t.Fatal("maintained candidate fixture has no non-tool outputs")
	}
	maintained, err := lifecycle.LoadQualificationPolicy(t.Context(), "../../../inputs/policies/nvke-composite-qualification.yaml")
	if err != nil {
		t.Fatal(err)
	}
	declared := make(map[string]lifecycle.QualificationNonToolOutput)
	for _, output := range maintained.Smoke.NonToolOutputs {
		declared[output.Output] = output
	}
	selected := make(map[string]lifecycle.QualificationNonToolOutput)
	for _, output := range policy.Smoke.NonToolOutputs {
		selected[output.Output] = output
	}
	if !reflect.DeepEqual(selected, declared) {
		t.Fatalf("maintained candidate fixture differs from authored non-tool membership: selected %#v, declared %#v", selected, declared)
	}

	return plan, policy
}

// selectTestSourceCredential keeps generic private-source contracts independent
// of the maintained public-source Environments.
func selectTestSourceCredential(t *testing.T, plan *factory.Plan) {
	t.Helper()
	const repository = "https://github.com/dsx-ai-factory/nvke"
	plan.Environment.SourceAccess = map[string]definition.SourceAccess{
		repository: {Mirror: repository, CredentialRef: "github:TEST_SOURCE_READ_TOKEN"},
	}
	var err error
	plan.EnvironmentDigest, err = plan.Environment.Digest()
	if err != nil {
		t.Fatal(err)
	}
}

func generationBundle(t *testing.T) (*GeneratedWorkflows, lifecycle.QualificationPolicy) {
	t.Helper()
	plan, policy := generationFixture(t)
	bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return bundle, policy
}

type qualificationWorkflowDocument struct {
	Name        string                              `yaml:"name"`
	On          map[string]any                      `yaml:"on"`
	Permissions map[string]string                   `yaml:"permissions"`
	Env         map[string]string                   `yaml:"env"`
	Jobs        map[string]qualificationWorkflowJob `yaml:"jobs"`
}
type qualificationWorkflowJob struct {
	If          string                      `yaml:"if"`
	Name        string                      `yaml:"name"`
	Uses        string                      `yaml:"uses"`
	Needs       []string                    `yaml:"needs"`
	Permissions map[string]string           `yaml:"permissions"`
	Secrets     map[string]string           `yaml:"secrets"`
	Env         map[string]string           `yaml:"env"`
	Outputs     map[string]string           `yaml:"outputs"`
	RunsOn      string                      `yaml:"runs-on"`
	Timeout     int                         `yaml:"timeout-minutes"`
	Steps       []qualificationWorkflowStep `yaml:"steps"`
}
type qualificationWorkflowStep struct {
	ID              string            `yaml:"id"`
	If              string            `yaml:"if"`
	ContinueOnError bool              `yaml:"continue-on-error"`
	Name            string            `yaml:"name"`
	Uses            string            `yaml:"uses"`
	Run             string            `yaml:"run"`
	Timeout         int               `yaml:"timeout-minutes"`
	Env             map[string]string `yaml:"env"`
	With            map[string]string `yaml:"with"`
}

func decodeQualificationWorkflow(t *testing.T, raw []byte) qualificationWorkflowDocument {
	t.Helper()
	var result qualificationWorkflowDocument
	if err := yaml.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestQualificationGeneratedCommandsOwnStepProcess(t *testing.T) {
	for _, tc := range []struct {
		name          string
		privateSource bool
		fixture       func(*testing.T) (*factory.Plan, lifecycle.QualificationPolicy)
	}{
		{"production public source", false, generationFixture},
		{"development public source", false, developmentGenerationFixture},
		{"production private source", true, generationFixture},
		{"development private source", true, developmentGenerationFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, policy := tc.fixture(t)
			if tc.privateSource {
				selectTestSourceCredential(t, plan)
			}
			bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
			if err != nil {
				t.Fatal(err)
			}
			for _, command := range []struct{ workflow, job, name, policyFlag string }{
				{policy.QualificationWorkflow, "qualify", "qualify", "--qualification-policy"},
				{policy.Smoke.Workflow, "native", "smoke-worker", "--policy"},
			} {
				workflow := decodeQualificationWorkflow(t, bundle.files[command.workflow])
				if workflow.Jobs[command.job].Timeout != 90 {
					t.Fatalf("%s does not reserve the complete hosted job budget", command.workflow)
				}
				found := 0
				for _, step := range workflow.Jobs[command.job].Steps {
					if !strings.Contains(step.Run, "./nvkr-exec run "+command.name+" "+command.policyFlag+" ") {
						continue
					}
					found++
					lines := strings.Split(strings.TrimSpace(step.Run), "\n")
					want := "exec ./nvkr-exec run " + command.name + " " + command.policyFlag + " 'qualification.yaml'"
					if !policy.Source.Development && command.name == "qualify" {
						want += ` --issue-manifest --out ".nvkr/qualification-outcome/outcome-${GITHUB_RUN_ATTEMPT}.json"`
					}
					if lines[len(lines)-1] != want {
						t.Fatalf("%s does not replace its shell with the final owner command", command.workflow)
					}
					if lines[0] != "set -euo pipefail" || strings.Contains(step.Run, "[ -n \"${NVKR_PIN_SOURCE_TOKEN_0:-}\" ]") != tc.privateSource || step.Timeout != 60 {
						t.Fatalf("%s changed source admission or its bounded step", command.workflow)
					}
					if time.Duration(step.Timeout)*time.Minute-hostedRuntimeTimeout != time.Minute {
						t.Fatalf("%s does not preserve the one-minute owner cleanup margin before the step deadline", command.workflow)
					}
				}
				if found != 1 {
					t.Fatalf("%s has %d owner commands", command.workflow, found)
				}
			}
		})
	}
}

func TestQualificationGenerationOutcomeUpload(t *testing.T) {
	const file = ".nvkr/qualification-outcome/outcome-${GITHUB_RUN_ATTEMPT}.json"
	for _, tc := range []struct {
		name    string
		fixture func(*testing.T) (*factory.Plan, lifecycle.QualificationPolicy)
	}{
		{"production", generationFixture},
		{"development", developmentGenerationFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, policy := tc.fixture(t)
			if !policy.Source.Development {
				setQualificationResults(t, plan, testQualificationResults())
			}
			bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
			if err != nil {
				t.Fatal(err)
			}
			raw := bundle.files[policy.QualificationWorkflow]
			qualify := decodeQualificationWorkflow(t, raw).Jobs["qualify"]
			if policy.Source.Development {
				if len(qualify.Outputs) != 0 || bytes.Contains(raw, []byte("qualification-outcome")) || bytes.Contains(raw, []byte(" --out ")) {
					t.Fatal("development qualification records a qualification outcome")
				}
				return
			}
			if !reflect.DeepEqual(qualify.Outputs, map[string]string{"outcome-written": "${{ steps.outcome.outputs.written }}", "qualify-attempt": "${{ steps.outcome.outputs.attempt }}"}) {
				t.Fatalf("qualify job outputs are %v", qualify.Outputs)
			}
			owner := -1
			for i, step := range qualify.Steps {
				if strings.Contains(step.Run, "./nvkr-exec run qualify ") {
					owner = i
				}
			}
			if owner < 0 || owner+3 != len(qualify.Steps) {
				t.Fatal("the outcome steps must directly follow the owner command and end the job")
			}
			lines := strings.Split(strings.TrimSpace(qualify.Steps[owner].Run), "\n")
			if lines[len(lines)-1] != `exec ./nvkr-exec run qualify --qualification-policy 'qualification.yaml' --issue-manifest --out "`+file+`"` {
				t.Fatalf("owner command is %q", lines[len(lines)-1])
			}
			presence, upload := qualify.Steps[owner+1], qualify.Steps[owner+2]
			if presence.ID != "outcome" || presence.If != "${{ !cancelled() }}" || presence.Uses != "" || presence.Timeout != 1 || len(presence.Env) != 0 || //nolint:misspell // GitHub status function uses this exact spelling.
				!strings.Contains(presence.Run, `if [ -f "`+file+`" ]; then written=true; fi`) || !strings.Contains(presence.Run, `printf 'written=%s\n' "$written" >> "$GITHUB_OUTPUT"`) ||
				!strings.Contains(presence.Run, `printf 'attempt=%s\n' "$GITHUB_RUN_ATTEMPT" >> "$GITHUB_OUTPUT"`) {
				t.Fatalf("presence step is %#v", presence)
			}
			actions, err := pipeline.ResolveGitHubActions(plan.Actions)
			if err != nil {
				t.Fatal(err)
			}
			with := map[string]string{"name": "nvkr-qualification-outcome-${{ github.run_id }}-${{ github.run_attempt }}", "path": ".nvkr/qualification-outcome/outcome-${{ github.run_attempt }}.json",
				"include-hidden-files": "true", "if-no-files-found": "warn", "retention-days": "7"}
			// Best effort: a failed upload must not fail a job whose qualification passed.
			if upload.If != "${{ !cancelled() }}" || upload.Uses != actions.Upload || upload.Timeout != 5 || !upload.ContinueOnError || len(upload.Env) != 0 || !reflect.DeepEqual(upload.With, with) { //nolint:misspell // GitHub status function uses this exact spelling.
				t.Fatalf("upload step is %#v", upload)
			}
			if !bytes.Contains(raw, []byte("uses: "+actions.Upload+" # "+plan.Actions["upload-artifact"].Version+"\n")) {
				t.Fatal("the outcome upload is not hash-pinned with its version comment")
			}
		})
	}
}

func TestQualificationGenerationWorkflowContract(t *testing.T) {
	plan, policy := generationFixture(t)
	// The publish job has its own contract (publish_job_test.go).
	withoutQualificationResults(t, plan)
	bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	if err != nil {
		t.Fatal(err)
	}
	again, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	if err != nil || !reflect.DeepEqual(bundle.Files(), again.Files()) {
		t.Fatalf("nondeterministic generation: %v", err)
	}
	t.Logf("rendered qualifier=%d bytes worker=%d bytes", len(bundle.files[policy.QualificationWorkflow]), len(bundle.files[policy.Smoke.Workflow]))
	top := decodeQualificationWorkflow(t, bundle.files[policy.QualificationWorkflow])
	worker := decodeQualificationWorkflow(t, bundle.files[policy.Smoke.Workflow])
	if len(top.Jobs) != 2 || len(worker.Jobs) != 1 {
		t.Fatal("unexpected job set")
	}
	call := top.Jobs["native-smoke"]
	native := worker.Jobs["native"]
	final := top.Jobs["qualify"]
	if call.Name != "native-smoke" || call.Uses != "./"+policy.Smoke.Workflow || native.Name != "native-${{ matrix.arch }}" || native.RunsOn != "${{ matrix.runner }}" {
		t.Fatal("exact authenticated job or same-commit reusable identity changed")
	}
	if !reflect.DeepEqual(final.Needs, []string{"native-smoke"}) || final.Permissions["packages"] != "" || call.Permissions["packages"] != "" || native.Permissions["packages"] != "" {
		t.Fatal("final publication and read-only worker permissions are not separated")
	}
	if call.Secrets["NVKR_CI_STORAGE_READ_TOKEN"] != "${{ secrets.NVKR_CI_STORAGE_READ_TOKEN }}" ||
		call.Secrets["NVKR_REGISTRY_READ"] != "${{ secrets.NVKR_REGISTRY_READ }}" || len(call.Secrets) != 2 {
		t.Fatalf("unexpected explicit source secrets: %v", call.Secrets)
	}
	contract, ok := worker.On["workflow_call"].(map[string]any)
	if !ok {
		t.Fatal("worker has no reusable workflow contract")
	}
	secrets, ok := contract["secrets"].(map[string]any)
	if !ok {
		t.Fatal("worker has no explicit secret contract")
	}
	readSecret, ok := secrets["NVKR_CI_STORAGE_READ_TOKEN"].(map[string]any)
	if !ok || readSecret["required"] != true {
		t.Fatal("private carrier read credential must be required")
	}
	registryRead, ok := secrets["NVKR_REGISTRY_READ"].(map[string]any)
	if !ok || registryRead["required"] != true {
		t.Fatal("registry reader must be required by the reusable worker")
	}
	for _, tc := range []struct{ name, user, token string }{
		{"Acquire pinned native smoke image", "GHCR_USER", "GHCR_TOKEN"},
		{"Authenticate and smoke exact delivered tool bytes", "NVKR_PULL_REGISTRY_USER", "NVKR_PULL_REGISTRY_PASSWORD"},
	} {
		found := 0
		for _, step := range native.Steps {
			if step.Name == tc.name {
				found++
				if step.Env[tc.user] != "${{ vars.NVKR_REGISTRY_READ_USER }}" || step.Env[tc.token] != "${{ secrets.NVKR_REGISTRY_READ }}" {
					t.Fatalf("%s lost its exact registry reader binding", tc.name)
				}
			}
		}
		if found != 1 {
			t.Fatalf("missing or repeated registry consumer %s", tc.name)
		}
	}
	for _, job := range []qualificationWorkflowJob{native, final} {
		if len(job.Env) != 0 || job.Timeout != 90 {
			t.Fatal("ambient job environment or missing timeout")
		}
		scoped := 0
		storageScoped := 0
		checkouts := 0
		for _, step := range job.Steps {
			if token, ok := step.Env["NVKR_CI_STORAGE_TOKEN"]; ok {
				storageScoped++
				if token != "${{ secrets.NVKR_CI_STORAGE_READ_TOKEN }}" || step.Env["NVKR_CI_STORAGE_USER"] != "${{ vars.NVKR_CI_STORAGE_READ_USER }}" || !strings.Contains(step.Run, "./nvkr-exec run ") {
					t.Fatal("private carrier read credential escaped its owner or gained an ambient fallback")
				}
			}
			if strings.HasPrefix(step.Uses, "actions/checkout@") {
				checkouts++
				if step.With["ref"] != "${{ github.workflow_sha }}" || step.With["persist-credentials"] != "false" {
					t.Fatal("candidate checkout or persisted checkout credential")
				}
			}
			if _, ok := step.Env["NVKR_PIN_SOURCE_TOKEN_0"]; ok {
				scoped++
				if !strings.Contains(step.Run, "./nvkr-exec run ") || !(strings.Contains(step.Run, "run qualify --qualification-policy 'qualification.yaml'") || strings.Contains(step.Run, "run smoke-worker --policy 'qualification.yaml'")) {
					t.Fatal("source credential escaped owner invocation")
				}
				if step.Env["GIT_CONFIG_GLOBAL"] != "/dev/null" || step.Env["GIT_CONFIG_NOSYSTEM"] != "1" {
					t.Fatal("ambient Git config allowed")
				}
			}
		}
		if scoped != 0 || storageScoped != 1 || checkouts != 1 {
			t.Fatal("incorrect credential or checkout scope")
		}
	}
	for _, step := range native.Steps {
		for key := range step.Env {
			if key == "NVKR_REGISTRY" || key == "NVKR_REGISTRY_USER" || key == "NVKR_REGISTRY_PASSWORD" {
				t.Fatal("publication credentials reached smoke worker")
			}
		}
	}
	manifestCalls := 0
	for _, step := range final.Steps {
		if strings.Contains(step.Run, "./nvkr-exec run qualify ") {
			manifestCalls++
			if !strings.Contains(step.Run, "--qualification-policy 'qualification.yaml' --issue-manifest") || step.ContinueOnError {
				t.Fatal("production qualification must require manifest issuance under the same independent policy")
			}
		}
	}
	if manifestCalls != 1 || bytes.Contains(bundle.files[policy.Smoke.Workflow], []byte("--issue-manifest")) {
		t.Fatal("manifest issuance escaped the single final signing job")
	}
	all := string(bundle.files[policy.QualificationWorkflow]) + string(bundle.files[policy.Smoke.Workflow])
	for _, forbidden := range []string{"secrets.NVKR_CI_STORAGE_TOKEN", "secrets.NVKR_CI_STORAGE_WRITE_TOKEN", "secrets: inherit", "refs/pull/", "ref: ${{ github.event.workflow_run.head_sha }}", "--run ", "--results ", "@main", "@v4"} {
		if strings.Contains(all, forbidden) {
			t.Fatalf("unexpected generated surface %q", forbidden)
		}
	}
	for _, required := range []string{"test \"$GITHUB_WORKFLOW_SHA\" = \"$GITHUB_SHA\"", "ubuntu-24.04-arm", "sha256sum --check --strict", "https://github.com/sigstore/cosign/releases/download/$COSIGN_VERSION/cosign-linux-$COSIGN_ARCH", "nvkr-smoke-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.arch }}", "include-hidden-files: true", "if-no-files-found: error"} {
		if !strings.Contains(all, required) {
			t.Fatalf("missing fixed contract %q", required)
		}
	}
	upload := native.Steps[len(native.Steps)-1]
	if upload.With["path"] != ".nvkr/smoke-worker/evidence/worker.json\n.nvkr/smoke-worker/evidence/worker.sig\n.nvkr/smoke-worker/evidence/worker.pem\n.nvkr/smoke-worker/evidence/worker.bundle.json\n" {
		t.Fatal("worker artifact membership changed")
	}
	for name, raw := range bundle.Files() {
		raw[0] = '!'
		if bundle.files[name][0] == '!' {
			t.Fatal("rendered file alias escaped")
		}
	}
}

func TestQualificationTriggerExcludesNamedProducerOfSameDefinition(t *testing.T) {
	plan, policy := generationFixture(t)
	qualifier, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	if err != nil {
		t.Fatal(err)
	}
	top := decodeQualificationWorkflow(t, qualifier.files[policy.QualificationWorkflow])
	trigger, ok := top.On["workflow_run"].(map[string]any)
	if !ok {
		t.Fatal("qualifier omits the workflow_run trigger")
	}
	names, ok := trigger["workflows"].([]any)
	if !ok || len(names) != 1 || names[0] != "nvkr-run-"+plan.Name {
		t.Fatalf("qualifier changed its sole default producer selection: %v", trigger)
	}
	for _, name := range []string{plan.Name, "other-project"} {
		t.Run(name, func(t *testing.T) {
			named := *plan
			named.Environment.GitHubBundle = name
			var digestErr error
			named.EnvironmentDigest, digestErr = named.Environment.Digest()
			if digestErr != nil {
				t.Fatal(digestErr)
			}
			producer, renderErr := factory.RenderGitHub(t.Context(), &named)
			if renderErr != nil {
				t.Fatal(renderErr)
			}
			workflow := decodeQualificationWorkflow(t, producer.Files[producer.WorkflowPath])
			if workflow.Name != "nvkr-project-"+name || workflow.Name == names[0] {
				t.Fatalf("named producer can trigger the default qualifier: %q", workflow.Name)
			}
		})
	}
}

// The explicit status function defeats GitHub's implicit success() dependency
// gate. The exact allowlist excludes skipped, canceled and unknown worker states;
// repeating every source guard keeps failure diagnostics inside the trusted trigger.
func TestQualificationGenerationFinalReportsWorkerFailure(t *testing.T) {
	bundle, _ := generationBundle(t)
	top := decodeQualificationWorkflow(t, bundle.files[bundle.manifest.QualificationWorkflow])
	source := "github.event_name == 'workflow_run' && github.event.workflow_run.conclusion == 'success' && github.repository == 'dsx-ai-factory/nvkr' && github.event.workflow_run.head_branch == 'main' && github.event.workflow_run.repository.full_name == github.repository && github.event.workflow_run.head_repository.full_name == github.repository"
	for _, tc := range []struct {
		job  string
		want string
	}{
		{"native-smoke", "${{ " + source + " }}"},
		{"qualify", "${{ !cancelled() && (needs.native-smoke.result == 'success' || needs.native-smoke.result == 'failure') && " + source + " }}"}, //nolint:misspell // GitHub status function uses this exact spelling.
	} {
		t.Run(tc.job, func(t *testing.T) {
			if got := top.Jobs[tc.job].If; got != tc.want {
				t.Fatalf("trusted source and worker-result admission changed:\nwant %s\n got %s", tc.want, got)
			}
		})
	}
	worker := decodeQualificationWorkflow(t, bundle.files[bundle.manifest.SmokeWorkflow])
	for _, step := range worker.Jobs["native"].Steps {
		if step.If != "" || step.ContinueOnError {
			t.Fatalf("worker step %q no longer stops on failure", step.Name)
		}
	}
}

func TestQualificationProductionRegistryCredentialAdmission(t *testing.T) {
	for _, tc := range []struct {
		name        string
		publication bool
		target      bool
	}{
		{"dedicated writer", false, false},
		{"legacy publication", true, false},
		{"legacy target", false, true},
		{"legacy publication and target", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, policy := generationFixture(t)
			if tc.publication {
				plan.Environment.Publication.CredentialRef = "github:GITHUB_TOKEN"
			}
			if tc.target {
				if len(plan.Targets) == 0 {
					t.Fatal("fixture has no publication targets")
				}
				for name, target := range plan.Targets {
					target.CredentialRef = "github:GITHUB_TOKEN"
					plan.Targets[name] = target
				}
			}
			err := admitQualificationRegistry(plan, policy)
			if tc.publication || tc.target {
				requireCode(t, err, e.CodeEngineCapability)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestQualificationGenerationAdmission(t *testing.T) {
	imageRule := func(p *lifecycle.QualificationPolicy) int {
		for i, scope := range p.Smoke.NonToolOutputs {
			if scope.Kind == lifecycle.OutputOCI {
				return i
			}
		}
		t.Fatal("fixture has no deployment image rule")
		return -1
	}
	for _, tc := range []struct {
		name string
		edit func(*factory.Plan, *lifecycle.QualificationPolicy, *string)
		code e.Code
	}{
		{"valid", func(*factory.Plan, *lifecycle.QualificationPolicy, *string) {}, ""},
		{"missing version", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) { p.Cosign.Version = "" }, e.CodeUnpinnedInput},
		{"mutable version", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) { p.Cosign.Version = "latest" }, e.CodeUnpinnedInput},
		{"missing selected architecture", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) {
			delete(p.Smoke.Images, "linux/arm64")
		}, e.CodeReleaseIncomplete},
		{"missing tool", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) {
			delete(p.Smoke.Tools, "kubectl-operator")
		}, e.CodeGateUnmet},
		{"extra tool", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) {
			p.Smoke.Tools["unselected"] = "helm-version"
		}, e.CodeReleaseIncomplete},
		{"missing image exemption", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) {
			i := imageRule(p)
			p.Smoke.NonToolOutputs = append(p.Smoke.NonToolOutputs[:i], p.Smoke.NonToolOutputs[i+1:]...)
		}, e.CodeGateUnmet},
		{"wrong image membership", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) {
			p.Smoke.NonToolOutputs[imageRule(p)].Components = []string{"unselected"}
		}, e.CodeGateUnmet},
		{"extra image exemption", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) {
			p.Smoke.NonToolOutputs = append(p.Smoke.NonToolOutputs, lifecycle.QualificationNonToolOutput{Output: "unselected", Kind: lifecycle.OutputOCI, Components: []string{"image"}, Reason: "deployment-image"})
		}, e.CodeReleaseIncomplete},
		{"producer path", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) {
			p.Source.Workflow = ".github/workflows/other.yml"
		}, e.CodeEngineCapability},
		{"other namespace", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, _ *string) { p.Source.Repository = "other/nvkr" }, e.CodeEngineCapability},
		{"policy traversal", func(_ *factory.Plan, _ *lifecycle.QualificationPolicy, p *string) { *p = "../policy.yaml" }, e.CodeUsage},
		{"policy absolute", func(_ *factory.Plan, _ *lifecycle.QualificationPolicy, p *string) { *p = "/policy.yaml" }, e.CodeUsage},
		{"policy overlap", func(_ *factory.Plan, p *lifecycle.QualificationPolicy, path *string) { *path = p.Smoke.Workflow }, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, policy := generationFixture(t)
			name := "qualification.yaml"
			tc.edit(plan, &policy, &name)
			bundle, err := RenderWorkflows(t.Context(), plan, policy, name)
			if tc.code == "" {
				if err != nil || bundle == nil {
					t.Fatal(err)
				}
			} else {
				requireCode(t, err, tc.code)
				if bundle != nil {
					t.Fatal("invalid generation emitted bytes")
				}
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := GenerateFiles(ctx, "missing", "missing", "missing", "invalid", "github", "missing", false)
	requireCode(t, err, e.CodeTimeout)
}

func generationOperatorToolsFixture(t *testing.T, publicationMode string) (*factory.Plan, lifecycle.QualificationPolicy) {
	t.Helper()
	maintained, policy := generationFixture(t)
	var selected factory.BuildPlan
	for _, build := range maintained.Builds {
		if build.Name == "operator-tools/linux/amd64" {
			selected = build
		}
	}
	if selected.CatalogSnapshot == nil {
		t.Fatal("missing maintained operator-tools catalog")
	}
	inputs := maintained.Definition.Clone()
	// This synthetic fixture acquires operator tools from one captured stack.
	// It has no consumers of the maintained chart or disk runtimes.
	inputs.InternalTools = nil
	inputs.Catalogs = nil
	for _, output := range inputs.Outputs {
		if output.Name == "operator-tools" {
			output.Catalog = nil
			// Keep this fixture native: these tests isolate publication mode and worker scope.
			output.Platform, output.Platforms = selected.Platform, nil
			inputs.Outputs = []lifecycle.DefinitionOutput{output}
			break
		}
	}
	base := *selected.CatalogSnapshot
	base.Tools = maps.Clone(base.Tools)
	for name, pin := range maintained.CatalogSnapshot.Tools {
		base.Tools[name] = pin
	}
	base.ToolPlatforms = maps.Clone(maintained.CatalogSnapshot.ToolPlatforms)
	base.Sources = maps.Clone(base.Sources)
	for name := range base.ToolPlatforms {
		delete(base.Tools, name)
		base.Sources[name] = maintained.CatalogSnapshot.Sources[name]
	}
	base.Actions = maps.Clone(maintained.Actions)
	stack, err := catalog.ApplyStack(&base)
	if err != nil {
		t.Fatal(err)
	}
	environment := maintained.Environment.Clone()
	environment.Publication.Mode = publicationMode
	// This selected fixture only acquires prebuilt tools, so no source fetch credential is applicable.
	environment.SourceAccess = nil
	// Compiled without a Definition path, so it has no results coordinates to publish under.
	environment.QualificationResults = nil
	plan, err := factory.Compile(t.Context(), inputs, environment, stack, maintained.GeneratorVersion)
	if err != nil {
		t.Fatal(err)
	}
	policy.Smoke.Tools = map[string]string{"helm-operator": "helm-version", "kubectl-operator": "kubectl-client-version-json"}
	policy.Smoke.NonToolOutputs = nil
	delete(policy.Smoke.Images, "linux/arm64")
	delete(policy.Cosign.PlatformDigests, "linux/arm64")
	return plan, policy
}

func TestQualificationGenerateFilesRequiresPerOutputHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, publicationMode       string
		code                        e.Code
		exports, check, missingPlan bool
	}{
		{name: "legacy aggregate", code: e.CodeEngineCapability},
		{name: "per-output publication", publicationMode: "per-output-v1"},
		{name: "exports write fetches", exports: true, code: e.CodeFetchFailed},
		{name: "offline exports check", exports: true, check: true},
		{name: "missing producer exports write fetches", exports: true, missingPlan: true, code: e.CodeFetchFailed},
		{name: "missing producer exports check", exports: true, check: true, missingPlan: true, code: e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.exports {
				plan := qualificationExportGenerationFixture(t, !tc.missingPlan)
				// Rewrite the synthetic HTTPS repository to an absent local path:
				// write mode must attempt a fetch, but this test never uses network.
				t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
				t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
				t.Setenv("GIT_CONFIG_COUNT", "1")
				t.Setenv("GIT_CONFIG_KEY_0", "url."+filepath.Join(t.TempDir(), "absent")+".insteadOf")
				t.Setenv("GIT_CONFIG_VALUE_0", "https://unreachable.invalid/export-owner")
				got, err := GenerateFiles(t.Context(), plan.DefinitionPath, plan.EnvironmentPath, "qualification.yaml", plan.GeneratorVersion, factory.EngineGitHub, ".", tc.check)
				if tc.code != "" {
					requireCode(t, err, tc.code)
					return
				}
				want, digestErr := plan.Digest()
				if err != nil || digestErr != nil || got != want {
					t.Fatalf("offline qualification generation changed Plan: %s / %s: %v / %v", got, want, err, digestErr)
				}
				return
			}
			// Compile each supported producer mode from its authored inputs. The
			// legacy Plan is valid for production; only qualification is unsupported.
			plan, policy := generationOperatorToolsFixture(t, tc.publicationMode)
			if err := plan.Validate(); err != nil {
				t.Fatalf("producer Plan is invalid: %v", err)
			}
			bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
			if tc.code != "" {
				requireCode(t, err, tc.code)
				if bundle != nil {
					t.Fatal("unsupported qualification handoff emitted workflow bytes")
				}
				return
			}
			if err != nil || bundle == nil || len(bundle.Files()) != 2 {
				t.Fatalf("supported per-output Plan did not emit the workflow pair: %v", err)
			}
		})
	}
}

func qualificationExportGenerationFixture(t *testing.T, committed bool) *factory.Plan {
	t.Helper()
	// Select only independent tool/action pins. Loading the maintained release
	// catalog here would validate unrelated pin sets through Git acquisition.
	read := func(name string, value any) {
		t.Helper()
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := sigsyaml.UnmarshalStrict(raw, value); err != nil {
			t.Fatal(err)
		}
	}
	var toolsRegistry map[string]any
	read("../../../inputs/catalogs/tools/registry.yaml", &toolsRegistry)
	nvkeSources, err := catalog.ReadSourcesContext(t.Context(), catalog.Dir("../../../inputs/catalogs/nvke"))
	if err != nil {
		t.Fatal(err)
	}
	toolsSources, err := catalog.ReadSourcesContext(t.Context(), catalog.Dir("../../../inputs/catalogs/tools"))
	if err != nil {
		t.Fatal(err)
	}

	var nvkeLock, toolsLock catalog.PinLock
	read("../../../inputs/catalogs/nvke/pins.lock.yaml", &nvkeLock)
	read("../../../inputs/catalogs/tools/pins.lock.yaml", &toolsLock)
	environment, err := definition.LoadEnvironment(t.Context(), "../../../inputs/environments/github-nvke.yaml")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]catalog.Source{}
	lock := catalog.PinLock{APIVersion: nvkeLock.APIVersion, Kind: nvkeLock.Kind, Pins: map[string]catalog.Pin{}}
	for _, name := range []string{"checkout", "setup-go", "download-artifact", "upload-artifact", "cosign-module-tags", "syft-module-tags", "helm-operator", "kubectl-operator"} {
		source, pin := nvkeSources[name], nvkeLock.Pins[name]
		if source.Repo == "" {
			source, pin = toolsSources[name], toolsLock.Pins[name]
		}

		if source.Repo == "" || source.PinSet != nil || source.PinnedBy != "" || pin.DerivedFrom != "" {
			t.Fatalf("fixture requires an independent local pin for %s", name)
		}
		sources[name], lock.Pins[name] = source, pin
	}
	const repository = "https://unreachable.invalid/export-owner"
	sources["export-owner"] = catalog.Source{Repo: repository}
	lock.Pins["export-owner"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1}
	registry := map[string]any{"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry", "sources": sources,
		"components": map[string]any{"helm-operator": toolsRegistry["components"].(map[string]any)["helm-operator"], "kubectl-operator": toolsRegistry["components"].(map[string]any)["kubectl-operator"]}}
	root := t.TempDir()
	t.Chdir(root)
	write := func(name string, value any) {
		t.Helper()
		raw, err := canonical.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		writeQualificationTestFile(t, root, name, raw)
	}
	lock.ExportFiles = map[string]catalog.ExportFilePin{}
	capture := factory.ExportPlan{Name: "install"}
	for _, row := range []struct {
		name   string
		data   []byte
		target *factory.ExportFilePlan
	}{
		{"install-spec", []byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: install\nschema: {pin: install-schema}\noutput: {format: yaml}\ntemplate: {digest: {$from: /outputs/operator-tools/digest}}\n"), &capture.Spec},
		{"install-schema", []byte(`{"$schema":"` + releaseexport.SchemaDialect + `","type":"object"}`), &capture.Schema},
	} {
		pin := catalog.ExportFilePin{Type: "export-file/v1", Source: "export-owner", Commit: lock.Pins["export-owner"].Commit, Path: row.name + ".yaml", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256(row.data))}
		lock.ExportFiles[row.name] = pin
		*row.target = factory.ExportFilePlan{Pin: row.name, Source: pin.Source, Repository: repository, Commit: pin.Commit, Path: pin.Path, SHA256: pin.SHA256, Data: row.data}
	}
	registry["exportFiles"] = map[string]catalog.ExportFileDeclaration{
		capture.Spec.Pin:   {Source: capture.Spec.Source, Path: capture.Spec.Path},
		capture.Schema.Pin: {Source: capture.Schema.Source, Path: capture.Schema.Path},
	}
	write("catalog/"+catalog.RegistryFile, registry)
	write("catalog/"+catalog.LockFile, lock)
	member := definition.Definition{APIVersion: definition.DefinitionAPIVersion, Kind: definition.DefinitionKind,
		Metadata: definition.Metadata{Name: "export-tools"}, Catalog: definition.Catalog{Base: "catalog"},
		CosignTool: "cosign-module-tags", SBOMTool: "syft-module-tags",
		Outputs: []definition.DefinitionOutput{{Name: "operator-tools", Format: definition.OutputExecutable, Platform: "linux/amd64", Components: []string{"helm-operator", "kubectl-operator"}}}}
	memberDigest, err := member.Digest()
	if err != nil {
		t.Fatal(err)
	}
	write("member.json", member)
	write("definition.json", definition.CompositeDefinition{APIVersion: definition.CompositeAPIVersion, Kind: definition.CompositeKind, Metadata: member.Metadata,
		Members: []definition.CompositeMember{{Name: member.Metadata.Name, Definition: "member.json", Digest: memberDigest}},
		Exports: []definition.Export{{Name: "install", Spec: definition.ExportFileRef{Pin: "install-spec"}}}})
	environment.GitHubBundle, environment.GitHubARC, environment.DiskEvidence = "", "", ""
	environment.ExecutionClasses, environment.SourceAccess = nil, nil
	// This synthetic export fixture has no results coordinates or publisher.
	environment.QualificationResults = nil
	environment.Signing.Identity = `^https://github\.com/dsx-ai-factory/nvkr/\.github/workflows/nvkr-run\.yml@refs/heads/main$`
	write("environment.json", environment)
	policy := workerPolicyFixture()
	policy.Source.Repository, policy.Source.Workflow = "dsx-ai-factory/nvkr", factory.GitHubWorkflowPath
	policy.Cosign = lifecycle.QualificationCosignPolicy{Version: "v3.0.2", PlatformDigests: map[string]string{"linux/amd64": "sha256:" + strings.Repeat("a", 64)}}
	policy.Smoke.Tools = map[string]string{"helm-operator": "helm-version", "kubectl-operator": "kubectl-client-version-json"}
	write("qualification.yaml", policy)
	plan, _, err := factory.CaptureCompileFiles(t.Context(), ".", "definition.json", "environment.json", "test (deadbeef)", factory.CompileOptions{Exports: []factory.ExportPlan{capture}})
	if err != nil {
		t.Fatal(err)
	}
	if committed {
		if _, err := factory.Generate(t.Context(), plan, factory.EngineGitHub, ".", false); err != nil {
			t.Fatal(err)
		}
		bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteWorkflows(t.Context(), ".", bundle); err != nil {
			t.Fatal(err)
		}
	}
	return plan
}

func TestQualificationGenerationSelectsExactWorkerPlatforms(t *testing.T) {
	plan, policy := generationOperatorToolsFixture(t, "per-output-v1")
	bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	if err != nil {
		t.Fatal(err)
	}
	worker := string(bundle.files[policy.Smoke.Workflow])
	if !strings.Contains(worker, "- arch: amd64") || strings.Contains(worker, "- arch: arm64") || strings.Contains(worker, "ubuntu-24.04-arm") {
		t.Fatal("worker matrix is not the exact single-platform scope")
	}
	// An otherwise pinned extra architecture cannot silently become an unused job.
	policy.Cosign.PlatformDigests["linux/arm64"] = "sha256:" + strings.Repeat("b", 64)
	policy.Smoke.Images["linux/arm64"] = "ghcr.io/dsx-ai-factory/smoke@sha256:" + strings.Repeat("d", 64)
	rejected, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	requireCode(t, err, e.CodeReleaseIncomplete)
	if rejected != nil {
		t.Fatal("incompatible policy emitted workflow bytes")
	}
}

func TestQualificationGeneratedYAMLLints(t *testing.T) {
	bundle, _ := generationBundle(t)
	root := t.TempDir()
	if err := WriteWorkflows(t.Context(), root, bundle); err != nil {
		t.Fatal(err)
	}
	names := qualificationNames(bundle.files)
	for _, tool := range []string{"actionlint", "yamllint"} {
		t.Run(tool, func(t *testing.T) {
			binary, err := exec.LookPath(tool)
			if err != nil {
				t.Skip(tool + " is unavailable")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			args := append([]string{}, names...)
			if tool == "actionlint" {
				args = append([]string{"-color"}, args...)
			} else {
				args = append([]string{"-d", "{extends: default, rules: {line-length: disable, document-start: disable, truthy: disable}}"}, args...)
			}
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Dir = root
			raw, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v\n%s", tool, err, raw)
			}
		})
	}
}

func TestQualificationSourceCredentialContext(t *testing.T) {
	plan, _ := generationFixture(t)
	selectTestSourceCredential(t, plan)
	auth, err := qualificationSourceAuthentication(plan)
	if err != nil {
		t.Fatal(err)
	}
	// Ambient credentials must never fill an unrelated repository, including a
	// different repository on the same origin and a textual prefix collision.
	for _, tc := range []struct {
		url     string
		allowed bool
	}{
		{"https://github.com/dsx-ai-factory/nvke", true},
		{"https://github.com/dsx-ai-factory/nvke-other", false},
		{"https://github.com/dsx-ai-factory/other", false},
		{"https://other.example/dsx-ai-factory/nvke", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "git", "credential", "fill")
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "LC_ALL=C"}
			for key, value := range auth.environment {
				if strings.HasPrefix(key, "NVKR_PIN_SOURCE_TOKEN_") {
					value = "fake-scoped-token"
				}
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			cmd.Stdin = strings.NewReader("url=" + tc.url + "\n\n")
			raw, err := cmd.CombinedOutput()
			if tc.allowed {
				if err != nil || !bytes.Contains(raw, []byte("password=fake-scoped-token")) {
					t.Fatalf("selected credential context failed: %v", err)
				}
			} else if err == nil || bytes.Contains(raw, []byte("fake-scoped-token")) {
				t.Fatal("credential escaped selected repository context")
			}
		})
	}
	// The pure factory projection must be byte-for-byte identical to the worker's
	// environment, with no candidate environment input or reconstruction.
	expected, err := factory.GitHubCatalogSourceEnvironment(plan)
	if err != nil || !reflect.DeepEqual(expected, auth.environment) {
		t.Fatal("factory source environment drift")
	}
}

func writeQualificationTestFile(t *testing.T, root, name string, raw []byte) {
	t.Helper()
	full := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A named producer requires a matching independent policy, never the default
// producer policy. Reject a mismatch before either owner writes.
func TestQualificationGenerationMismatchedProducerRefusesWithoutOutput(t *testing.T) {
	plan, policy := generationFixture(t)
	plan.Environment = plan.Environment.Clone()
	plan.Environment.GitHubBundle = "nightly"
	var err error
	plan.EnvironmentDigest, err = plan.Environment.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(); err != nil {
		t.Fatalf("named producer Plan must remain valid: %v", err)
	}
	bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	requireCode(t, err, e.CodeEngineCapability)
	if bundle != nil {
		t.Fatal("mismatched qualification policy emitted a bundle")
	}
	inputs := t.TempDir()
	environment := plan.Environment.Clone()
	// YAML marshaling does not honor the JSON omission tag on Transports.
	// Select OCI explicitly so the authored fixture reaches namespace admission.
	environment.Publication.Transports = []string{definition.PublicationTransportOCI}
	environmentPath := filepath.Join(inputs, "environment.yaml")
	for name, value := range map[string]any{"environment.yaml": environment, "qualification.yaml": policy} {
		raw, err := yaml.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(inputs, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(inputs)
	for _, check := range []bool{false, true} {
		t.Run(map[bool]string{false: "write", true: "check"}[check], func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "uncreated")
			digest, err := GenerateFiles(t.Context(), "unavailable-definition.yaml", environmentPath, "qualification.yaml", plan.GeneratorVersion, "github", output, check)
			requireCode(t, err, e.CodeEngineCapability)
			if digest != "" {
				t.Fatal("unsupported qualification returned a Plan digest", digest)
			}
			if _, err := os.Lstat(output); !os.IsNotExist(err) {
				t.Fatal("unsupported qualification created output or ownership manifests", err)
			}
		})
	}
}
