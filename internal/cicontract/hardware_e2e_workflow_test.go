// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// These contracts read the hardware E2E workflow as text. They prove its authored
// boundaries (what can start it, what it may hold, what it runs and what makes it
// fail), not that GitHub accepts it or that the hardware site, Teleport or a registry answer;
// the ADR-18 reconciliation row states what has been exercised.

const hardwareE2EWorkflowFile = ".github/workflows/nvkr-nvke-hardware-e2e.yml"

type hardwareE2EWorkflowStep struct {
	Name             string            `json:"name"`
	ID               string            `json:"id"`
	If               string            `json:"if"`
	Run              string            `json:"run"`
	Uses             string            `json:"uses"`
	WorkingDirectory string            `json:"working-directory"`
	Env              map[string]string `json:"env"`
	With             map[string]any    `json:"with"`
	ContinueOnError  any               `json:"continue-on-error"`
}

type hardwareE2EWorkflowJob struct {
	Name           string            `json:"name"`
	If             string            `json:"if"`
	Needs          json.RawMessage   `json:"needs"`
	RunsOn         string            `json:"runs-on"`
	Environment    string            `json:"environment"`
	TimeoutMinutes any               `json:"timeout-minutes"`
	Permissions    map[string]string `json:"permissions"`
	Env            map[string]string `json:"env"`
	Outputs        map[string]string `json:"outputs"`
	Strategy       struct {
		FailFast    *bool  `json:"fail-fast"`
		MaxParallel int    `json:"max-parallel"`
		Matrix      string `json:"matrix"`
	} `json:"strategy"`
	Steps []hardwareE2EWorkflowStep `json:"steps"`
}

type hardwareE2EWorkflowInput struct {
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Default  any      `json:"default"`
	Options  []string `json:"options"`
}

type hardwareE2EWorkflowDoc struct {
	On          map[string]json.RawMessage `json:"on"`
	Permissions map[string]string          `json:"permissions"`
	Concurrency struct {
		Group            string `json:"group"`
		CancelInProgress *bool  `json:"cancel-in-progress"`
	} `json:"concurrency"`
	Jobs map[string]hardwareE2EWorkflowJob `json:"jobs"`
}

func hardwareE2ELoadWorkflow(t *testing.T) (hardwareE2EWorkflowDoc, string) {
	t.Helper()
	var doc hardwareE2EWorkflowDoc
	// The text first: the return statement would otherwise leave the order of reading doc and filling it open.
	raw := hardwareE2ELoadWorkflowFile(t, hardwareE2EWorkflowFile, &doc)
	return doc, raw
}

// hardwareE2ELoadWorkflowFile parses one workflow into doc and returns its text.
func hardwareE2ELoadWorkflowFile(t *testing.T, file string, doc any) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(hardwareE2ERoot(t), file))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, doc); err != nil {
		t.Fatalf("%s does not parse: %v", file, err)
	}
	return string(raw)
}

func hardwareE2EWorkflowInputs(t *testing.T, doc hardwareE2EWorkflowDoc) map[string]hardwareE2EWorkflowInput {
	t.Helper()
	var dispatch struct {
		Inputs map[string]hardwareE2EWorkflowInput `json:"inputs"`
	}
	if err := json.Unmarshal(doc.On["workflow_dispatch"], &dispatch); err != nil {
		t.Fatalf("workflow_dispatch does not parse: %v", err)
	}
	return dispatch.Inputs
}

func hardwareE2EWorkflowStepNamed(t *testing.T, job hardwareE2EWorkflowJob, name string) (int, hardwareE2EWorkflowStep) {
	t.Helper()
	for index, step := range job.Steps {
		if step.Name == name {
			return index, step
		}
	}
	t.Fatalf("the job has no step named %q", name)
	return -1, hardwareE2EWorkflowStep{}
}

func hardwareE2EWorkflowNeeds(t *testing.T, job hardwareE2EWorkflowJob) []string {
	t.Helper()
	var many []string
	if err := json.Unmarshal(job.Needs, &many); err == nil {
		sort.Strings(many)
		return many
	}
	var one string
	if err := json.Unmarshal(job.Needs, &one); err != nil {
		t.Fatalf("needs is neither a list nor a name: %v", err)
	}
	return []string{one}
}

func TestHardwareE2EWorkflowIsDispatchOnlyAndNeverCancelsALeg(t *testing.T) {
	doc, raw := hardwareE2ELoadWorkflow(t)
	if len(doc.On) != 1 || doc.On["workflow_dispatch"] == nil {
		t.Fatalf("the lane may start only from workflow_dispatch, got triggers %v", doc.On)
	}
	if doc.Permissions == nil || len(doc.Permissions) != 0 {
		t.Fatalf("the workflow must start with no permissions so each job names its own, got %v", doc.Permissions)
	}
	if doc.Concurrency.CancelInProgress == nil || *doc.Concurrency.CancelInProgress {
		t.Fatal("a canceled leg dies before its teardown and leaks its machines; cancel-in-progress must be false")
	}
	for _, want := range []string{"github.ref", "inputs.dry-run"} {
		if !strings.Contains(doc.Concurrency.Group, want) {
			t.Fatalf("the concurrency group must separate refs and dry runs from real runs: missing %q in %q", want, doc.Concurrency.Group)
		}
	}
	leg := doc.Jobs["hardware-e2e"]
	if leg.Strategy.FailFast == nil || *leg.Strategy.FailFast {
		t.Fatal("a failing leg must not cancel its siblings; fail-fast must be false")
	}
	if leg.Strategy.MaxParallel != 1 {
		t.Fatalf("legs share one hardware site that GitHub concurrency cannot count across repositories; max-parallel must be 1, got %d", leg.Strategy.MaxParallel)
	}
	if leg.Strategy.Matrix != "${{ fromJSON(needs.plan.outputs.matrix) }}" {
		t.Fatalf("the matrix must come from the plan job's harness-derived matrix, got %q", leg.Strategy.Matrix)
	}
	for _, forbidden := range []string{"pull_request", "push:", "schedule:", "workflow_run", "secrets: inherit", "cancel-in-progress: true", "self-hosted", "runs-on: ${{"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("the hardware E2E workflow must not contain %q", forbidden)
		}
	}
}

func TestHardwareE2EWorkflowInputsAreExplicit(t *testing.T) {
	doc, raw := hardwareE2ELoadWorkflow(t)
	inputs := hardwareE2EWorkflowInputs(t, doc)
	for name, want := range map[string]hardwareE2EWorkflowInput{
		"subject-commit":  {Type: "string", Required: true, Default: nil},
		"subject-version": {Type: "string", Required: true, Default: nil},
		"release":         {Type: "string", Required: true, Default: nil},
		"targets":         {Type: "string", Required: true, Default: nil},
		"qualification-policy": {
			Type: "string", Default: "inputs/policies/nvke-composite-qualification.yaml",
		},
		// The imagers are declared by the planner's own inputs. A URL here is an optional planner override, so no
		// default may pin one: a default would silently replace what the planner declares.
		"bootloader-amd64-url": {Type: "string", Default: ""},
		"bootloader-arm64-url": {Type: "string", Default: ""},
		"producer-run-id":      {Type: "string", Default: ""},
		"outputs-manifest":     {Type: "string", Default: ""},
		// s3-get is the default because the CDN refuses a hosted runner's address, so http-get cannot pass from one.
		"node-image-check":              {Type: "choice", Default: "s3-get", Options: []string{"s3-get", "http-get"}},
		"stage":                         {Type: "choice", Default: "full", Options: []string{"provision", "bootstrap", "deployment", "full"}},
		"harness-commit":                {Type: "string", Default: ""},
		"node-user":                     {Type: "string", Default: ""},
		"allow-node-image-version-skew": {Type: "boolean", Default: false},
		"dry-run":                       {Type: "boolean", Default: false},
		"keep-site":                     {Type: "boolean", Default: false},
	} {
		got, ok := inputs[name]
		if !ok {
			t.Fatalf("input %q is missing", name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("input %q is %+v, want %+v", name, got, want)
		}
	}
	if len(inputs) != 16 {
		t.Fatalf("the workflow takes exactly sixteen inputs, got %d", len(inputs))
	}
	// The plan names its own artifacts, so no input chooses where the node's software comes from, and the plan
	// is generated in the run, so no input names a committed one.
	if _, ok := inputs["plan"]; ok {
		t.Fatal(`the plan input is retired: the plan is generated in the run and no input names a committed one`)
	}
	for _, retired := range []string{"artifact-source", "verify-plan", "build-subject"} {
		if _, ok := inputs[retired]; ok || strings.Contains(raw, retired) {
			t.Fatalf("%q is retired: the plan decides what each leg stages", retired)
		}
	}
	// A 40-hex literal anywhere authored as a default would pin a subject outside the dispatch.
	if regexp.MustCompile(`default:\s*['"]?[0-9a-f]{40}`).MatchString(raw) {
		t.Fatal("no input may default to a commit; the dispatcher names the subject")
	}
}

func TestHardwareE2EWorkflowJobsUseHostedRunnersAndNamedPermissions(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	want := map[string]struct {
		permissions map[string]string
		environment string
		needs       []string
	}{
		// packages: read pulls the Release root the plan is generated from.
		"plan": {permissions: map[string]string{"contents": "read", "packages": "read"}},
		// The check job runs in the hardware environment because that is the identity the read-only node image
		// role trusts. id-token: write lets it ask for that identity; it holds no hardware site credential.
		"verify-node-images": {
			permissions: map[string]string{"contents": "read", "id-token": "write"},
			environment: "nvke-hardware-e2e",
			needs:       []string{"plan"},
		},
		"hardware-e2e": {
			permissions: map[string]string{"contents": "read", "packages": "read", "id-token": "write"},
			environment: "nvke-hardware-e2e",
			needs:       []string{"plan", "verify-node-images"},
		},
		"summarize": {permissions: map[string]string{"contents": "read"}, needs: []string{"hardware-e2e", "plan", "verify-node-images"}},
	}
	if len(doc.Jobs) != len(want) {
		t.Fatalf("the workflow has jobs %v, want exactly %d", hardwareE2EJobNames(doc), len(want))
	}
	for name, expected := range want {
		job, ok := doc.Jobs[name]
		if !ok {
			t.Fatalf("job %q is missing", name)
		}
		if job.RunsOn != "ubuntu-24.04" {
			t.Fatalf("job %s must run on the generic hosted runner, got %q", name, job.RunsOn)
		}
		if !reflect.DeepEqual(job.Permissions, expected.permissions) {
			t.Fatalf("job %s permissions are %v, want %v", name, job.Permissions, expected.permissions)
		}
		if job.Environment != expected.environment {
			t.Fatalf("job %s environment is %q, want %q: hardware site credentials are scoped to the protected environment", name, job.Environment, expected.environment)
		}
		if name != "plan" && !reflect.DeepEqual(hardwareE2EWorkflowNeeds(t, job), expected.needs) {
			t.Fatalf("job %s needs %v, want %v", name, hardwareE2EWorkflowNeeds(t, job), expected.needs)
		}
		if job.TimeoutMinutes == nil {
			t.Fatalf("job %s needs a timeout", name)
		}
	}
	if doc.Jobs["plan"].If != "github.repository == 'dsx-ai-factory/nvkr'" {
		t.Fatalf("the plan job must run only in the upstream repository, got %q", doc.Jobs["plan"].If)
	}
	if got := doc.Jobs["hardware-e2e"].TimeoutMinutes; got != "${{ matrix.job_timeout_minutes }}" {
		t.Fatalf("a leg's timeout must be the harness matrix's, got %v", got)
	}
	// A skipped node image check is not a passed one, so both jobs name its success.
	for _, name := range []string{"hardware-e2e", "summarize"} {
		condition := doc.Jobs[name].If
		for _, part := range []string{
			"!cancelled()", //nolint:misspell // GitHub expression function spelling.
			"needs.plan.result == 'success'",
			"needs.verify-node-images.result == 'success'",
		} {
			if !strings.Contains(condition, part) {
				t.Fatalf("job %s condition %q lacks %q", name, condition, part)
			}
		}
	}
	if !strings.Contains(doc.Jobs["summarize"].If, "needs.hardware-e2e.result == 'success'") || !strings.Contains(doc.Jobs["summarize"].If, "!inputs.dry-run") {
		t.Fatalf("the summary job must follow a successful real run only, got %q", doc.Jobs["summarize"].If)
	}
	if doc.Jobs["verify-node-images"].If != "" {
		t.Fatalf("the node image checks run on every dispatch, got condition %q", doc.Jobs["verify-node-images"].If)
	}
}

func hardwareE2EJobNames(doc hardwareE2EWorkflowDoc) []string {
	names := make([]string, 0, len(doc.Jobs))
	for name := range doc.Jobs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func TestHardwareE2EWorkflowStepsArePinnedAndKeepNoCredentials(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	pinned := regexp.MustCompile(`^[A-Za-z0-9._/-]+@[0-9a-f]{40}$`)
	for _, name := range hardwareE2EJobNames(doc) {
		for _, step := range doc.Jobs[name].Steps {
			label := name + "/" + step.Name
			if step.Uses == "" {
				continue
			}
			if !pinned.MatchString(step.Uses) {
				t.Fatalf("%s: an action must be pinned by a full commit SHA, got %q", label, step.Uses)
			}
			switch {
			case strings.HasPrefix(step.Uses, "actions/checkout@"):
				if step.With["persist-credentials"] != false {
					t.Fatalf("%s: a checkout must not keep credentials", label)
				}
			case strings.HasPrefix(step.Uses, "actions/setup-go@"):
				if step.With["cache"] != false {
					t.Fatalf("%s: setup-go must set cache: false so no cache is restored into a run that holds hardware site credentials", label)
				}
			case strings.HasPrefix(step.Uses, "actions/upload-artifact@"):
				if step.With["retention-days"] == nil || step.With["if-no-files-found"] == nil {
					t.Fatalf("%s: an upload must bound its retention and say what a missing file means", label)
				}
			}
		}
	}
}

func TestHardwareE2EWorkflowKeepsExpressionsOutOfScripts(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	for _, name := range hardwareE2EJobNames(doc) {
		for _, step := range doc.Jobs[name].Steps {
			if strings.Contains(step.Run, "${{") {
				t.Fatalf("%s/%s: a script must read its values from the environment, never from an expression: %q", name, step.Name, step.Run)
			}
		}
	}
}

// The node image check reads the images through the object store with a read-only role. The role's trust names the
// hardware environment, and the legs run NVKE's harness code in that same environment, so what keeps the role from
// the legs is that no leg step names it, and what keeps the check job read-only is that the role is.
func TestHardwareE2EWorkflowNodeImageCheckAssumesOnlyTheReadRole(t *testing.T) {
	doc, raw := hardwareE2ELoadWorkflow(t)
	check := doc.Jobs["verify-node-images"]

	methodsAt, methods := hardwareE2EWorkflowStepNamed(t, check, "See which node images are read through the object store")
	roleAt, role := hardwareE2EWorkflowStepNamed(t, check, "Assume the node image read role")
	checkAt, each := hardwareE2EWorkflowStepNamed(t, check, "Check each node image")
	if !(methodsAt < roleAt && roleAt < checkAt) {
		t.Fatal("the job learns which images need the role, assumes it, and only then checks the images")
	}
	if methods.ID != "methods" || !strings.Contains(methods.Run, `.verification.method == "s3-get"`) ||
		!strings.Contains(methods.Run, `plan-out/substitutions.json`) {
		t.Fatalf("the role is needed only when the plan's substitution record names s3-get, got %+v", methods)
	}
	if role.If != "steps.methods.outputs.s3-get == 'true'" {
		t.Fatalf("the role is assumed only when an image is read through the object store, got %q", role.If)
	}
	if !strings.HasPrefix(role.Uses, "aws-actions/configure-aws-credentials@") {
		t.Fatalf("the role is assumed by the reviewed AWS credentials action, got %q", role.Uses)
	}
	if role.With["role-to-assume"] != "${{ secrets.NODE_IMAGE_READ_ROLE_ARN }}" || role.With["aws-region"] != "${{ vars.NODE_IMAGE_S3_REGION }}" {
		t.Fatalf("the role ARN is a secret and the region a variable of the hardware environment, got %v", role.With)
	}
	for name := range role.With {
		switch name {
		case "role-to-assume", "aws-region", "role-session-name":
		default:
			t.Fatalf("the credentials step takes only the role, region and session name, got input %q", name)
		}
	}
	// No static key may stand in for the role, in this job or any other.
	for _, forbidden := range []string{"aws-access-key-id", "aws-secret-access-key", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("the workflow must not name %q: access comes from the assumed role only", forbidden)
		}
	}
	if each.Env["NODE_IMAGE_S3_BUCKET"] != "${{ vars.NODE_IMAGE_S3_BUCKET }}" || !strings.Contains(each.Run, `bucket=(--s3-bucket "$NODE_IMAGE_S3_BUCKET")`) {
		t.Fatalf("the check reads the bucket from the hardware environment's variable, got %+v", each)
	}

	// The role reaches this job only. No other job assumes a role, names the role's ARN, or holds the bucket.
	for name, job := range doc.Jobs {
		if name == "verify-node-images" {
			continue
		}
		serialized, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"NODE_IMAGE_READ_ROLE_ARN", "NODE_IMAGE_S3_", "aws-actions/"} {
			if strings.Contains(string(serialized), forbidden) {
				t.Fatalf("job %s must not reach for the node image read role: it names %q", name, forbidden)
			}
		}
	}
}

func TestHardwareE2EWorkflowHoldsCredentialsOnlyWhereTheyAreUsed(t *testing.T) {
	doc, raw := hardwareE2ELoadWorkflow(t)
	secretRef := regexp.MustCompile(`secrets\.([A-Z0-9_]+)`)
	// Integration boundary: the FORGE_* environment names are the pinned NVKE harness's own input
	// names; the repository secrets and variables they are read from are NVKR's HARDWARE_E2E_* names.
	allowed := map[string]bool{
		"GITHUB_TOKEN":                  true,
		"HARDWARE_E2E_API_KEY":          true,
		"HARDWARE_E2E_JUMP_HOST":        true,
		"HARDWARE_E2E_SITE_2_JUMP_HOST": true,
		"NGC_API_KEY":                   true,
		// The ARN of the read-only node image role. Only the node image check's credentials step reads it, which
		// TestHardwareE2EWorkflowNodeImageCheckAssumesOnlyTheReadRole pins.
		"NODE_IMAGE_READ_ROLE_ARN": true,
	}
	if strings.Contains(raw, "vars.FORGE_") || strings.Contains(raw, "secrets.FORGE_") {
		t.Fatal("repository variables and secrets are NVKR's and use HARDWARE_E2E_* names, not the harness's FORGE_* spelling")
	}
	for _, match := range secretRef.FindAllStringSubmatch(raw, -1) {
		if !allowed[match[1]] {
			t.Fatalf("the workflow reads secret %q, which the lane has not admitted", match[1])
		}
	}
	for name, job := range doc.Jobs {
		if name == "hardware-e2e" {
			continue
		}
		serialized, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		text := string(serialized)
		if name == "verify-node-images" {
			// The one admitted exception: the read-only node image role's ARN. It is not a hardware site credential,
			// and the test below pins the one step that reads it.
			text = strings.ReplaceAll(text, "${{ secrets.NODE_IMAGE_READ_ROLE_ARN }}", "")
		}
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.HARDWARE_E2E_") {
			t.Fatalf("job %s must not hold hardware site credentials or secrets; they belong to the protected-environment job", name)
		}
	}
	leg := doc.Jobs["hardware-e2e"]
	// The hardware site's API key reaches the suite's own process and nothing else.
	if _, ok := leg.Env["FORGE_API_KEY"]; ok {
		t.Fatal("FORGE_API_KEY must not be job-level")
	}
	for _, step := range leg.Steps {
		_, has := step.Env["FORGE_API_KEY"]
		if has != strings.HasPrefix(step.Name, "Run the e2e suite") {
			t.Fatalf("FORGE_API_KEY must reach only the suite's run step, found at %q", step.Name)
		}
	}
	// The jump hosts are read by the suite and by the step that redacts its files, and by no third-party
	// action: a step-level secret is masked in the log all the same.
	for name, secret := range map[string]string{
		"FORGE_JUMP_HOST":        "HARDWARE_E2E_JUMP_HOST",
		"FORGE_SITE_2_JUMP_HOST": "HARDWARE_E2E_SITE_2_JUMP_HOST",
	} {
		if _, ok := leg.Env[name]; ok {
			t.Fatalf("%s must not be job-level: only the suite and its redaction need it", name)
		}
		for _, step := range leg.Steps {
			value, has := step.Env[name]
			wants := strings.HasPrefix(step.Name, "Run the e2e suite") || step.Name == "Withhold credentials from the run files"
			if has != wants {
				t.Fatalf("%s must reach only the suite's run step and its redaction, found has=%v at %q", name, has, step.Name)
			}
			if has && value != "${{ secrets."+secret+" }}" {
				t.Fatalf("%s at %q = %q, want the %s secret", name, step.Name, value, secret)
			}
		}
	}
	for _, step := range leg.Steps {
		if strings.Contains(step.Run, "secrets.") || strings.Contains(step.Run, "FORGE_API_KEY") {
			t.Fatalf("step %q must not read a secret in its script", step.Name)
		}
	}
}

func TestHardwareE2EWorkflowUploadsNothingThatCarriesRemoteOutput(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	for _, name := range hardwareE2EJobNames(doc) {
		for _, step := range doc.Jobs[name].Steps {
			if !strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
				continue
			}
			path, _ := step.With["path"].(string)
			for _, forbidden := range []string{"report.json", "e2e-config.yaml", "identity", "tbot.yaml"} {
				if strings.Contains(path, forbidden) {
					t.Fatalf("%s/%s uploads %q, which carries remote command output or a credential", name, step.Name, forbidden)
				}
			}
		}
	}
	// withhold runs after the suite whatever its outcome, before anything is uploaded.
	leg := doc.Jobs["hardware-e2e"]
	firstUpload := len(leg.Steps)
	for index, step := range leg.Steps {
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			firstUpload = index
			break
		}
	}
	index, withhold := hardwareE2EWorkflowStepNamed(t, leg, "Withhold credentials from the run files")
	runIndex, _ := hardwareE2EWorkflowStepNamed(t, leg, "Run the e2e suite${{ inputs.dry-run && ' (dry run)' || '' }}")
	if withhold.If != "always()" || index <= runIndex || index >= firstUpload || withhold.Run != "nvke/release/hack/qualify-e2e.sh withhold" {
		t.Fatal("the run files must be redacted, even after a failure, after the suite and before the first upload")
	}
	// Redaction that fails must not be followed by an upload of what it failed to redact, and no other
	// upload may carry the suite's files around that gate.
	if withhold.ID != "withhold" {
		t.Fatalf("the redaction step must be addressable by id, got %q", withhold.ID)
	}
	const gated = "always() && steps.withhold.outcome == 'success'"
	for _, job := range hardwareE2EJobNames(doc) {
		for _, step := range doc.Jobs[job].Steps {
			if !strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
				continue
			}
			path, _ := step.With["path"].(string)
			if strings.Contains(path, "controller/test/e2e/") && step.If != gated {
				t.Fatalf("%s/%s uploads the suite's files and runs when %q, want %q", job, step.Name, step.If, gated)
			}
		}
	}
	_, upload := hardwareE2EWorkflowStepNamed(t, leg, "Upload the run files")
	if upload.If != gated || !strings.Contains(upload.With["path"].(string), "controller/test/e2e/qualify-e2e.junit.xml") {
		t.Fatalf("the run files upload runs when %q and uploads %v", upload.If, upload.With["path"])
	}
	// Teardown never waits on the redaction: the daemon and its identity are removed whatever happened.
	for _, name := range []string{"Stop the Teleport identity daemon", "Remove the Teleport identity"} {
		if _, step := hardwareE2EWorkflowStepNamed(t, leg, name); step.If != "always()" {
			t.Fatalf("%q must run always, got %q", name, step.If)
		}
	}
}

// A step allowed to fail would let the coverage, summary or redaction checks pass by being ignored.
// Teardown alone may tolerate a missing process, and says so in one named step.
func TestHardwareE2EWorkflowNoStepMayFailQuietly(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	const tolerant = "Stop the Teleport identity daemon"
	masking := regexp.MustCompile(`\|\|\s*(true|:)\b|;\s*(true|:)\s*$|\bset \+e\b`)
	for _, name := range hardwareE2EJobNames(doc) {
		for _, step := range doc.Jobs[name].Steps {
			if step.ContinueOnError != nil {
				t.Fatalf("%s/%s sets continue-on-error (%v); a failing step must fail the job", name, step.Name, step.ContinueOnError)
			}
			if masking.MatchString(step.Run) && step.Name != tolerant {
				t.Fatalf("%s/%s masks a failing command; only %q may tolerate one: %q", name, step.Name, tolerant, step.Run)
			}
		}
	}
	// The evidence checks run under a shell that stops at the first failure.
	leg := doc.Jobs["hardware-e2e"]
	for _, check := range []string{"Check the selected specs fit the stage", "Check the run covered what it selected"} {
		if _, step := hardwareE2EWorkflowStepNamed(t, leg, check); !strings.Contains(step.Run, "set -euo pipefail") {
			t.Fatalf("%q must stop at the first failure", check)
		}
	}
}

// The summary job has no environment, so it cannot see the variable the legs read; it must take the
// account from the legs themselves, and the legs must publish only a plain account name.
func TestHardwareE2EWorkflowSummaryRecordsTheNodeAccountTheLegsUsed(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	leg, summary := doc.Jobs["hardware-e2e"], doc.Jobs["summarize"]
	if leg.Outputs["node-user"] != "${{ steps.node-user.outputs.value }}" {
		t.Fatalf("the leg job must publish the account its steps used, got %v", leg.Outputs)
	}
	if summary.Env["NODE_USER"] != "${{ needs.hardware-e2e.outputs.node-user }}" {
		t.Fatalf("the summary must record the account the legs used, got %q", summary.Env["NODE_USER"])
	}
	serialized, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), "vars.") || strings.Contains(string(serialized), "inputs.node-user") {
		t.Fatalf("the summary job must not read the node account itself: %s", serialized)
	}
	if leg.Env["NODE_USER"] != "${{ inputs.node-user || vars.QUALIFY_E2E_NODE_USER }}" {
		t.Fatalf("the legs' account is the input, then the environment's variable, got %q", leg.Env["NODE_USER"])
	}
	publishIndex, publish := hardwareE2EWorkflowStepNamed(t, leg, "Publish the node account")
	configIndex, _ := hardwareE2EWorkflowStepNamed(t, leg, "Write the e2e config")
	if publish.ID != "node-user" || publishIndex >= configIndex || publish.If != "" {
		t.Fatalf("the account is published, unconditionally, before the config uses it: id %q at %d, config at %d, if %q", publish.ID, publishIndex, configIndex, publish.If)
	}
	for _, want := range []string{`^[A-Za-z0-9._-]*$`, "exit 1", `printf 'value=%s\n' "$NODE_USER" >> "$GITHUB_OUTPUT"`} {
		if !strings.Contains(publish.Run, want) {
			t.Fatalf("the account step lacks %q", want)
		}
	}
}

// The pinned harness refuses to run when a setting it reads is unset, and empty is accepted. The lane
// does not call the harness steps that would give these, so the leg sets each to the value that means
// "none". Every name the run step reads and no step the lane calls gives is pinned here.
func TestHardwareE2EWorkflowLegSetsWhatTheHarnessReadsAndTheLaneDoesNotUse(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	leg := doc.Jobs["hardware-e2e"]
	for name, want := range map[string]string{
		"QUALIFY_E2E_SITE_CONTROLLER_VERSION": "",
		"SITE_DEPLOY_PATH_REF":                "",
		"NVKE_CONTROLLER_NAMESPACE":           "",
		"NVKE_CONTROLLER_SERVICE":             "",
		"TENANT_GPU_RUNTIME":                  "false",
		"KEEP_TENANT":                         "false",
		"NODE_KEY_DIR":                        "",
		"NGC_API_KEY":                         "",
		"E2E_KAPS_BENCH_DIR":                  "",
		"E2E_KAPS_BENCH_RECIPES_ROOT":         "",
	} {
		got, ok := leg.Env[name]
		if !ok {
			t.Errorf("the leg must set %s: the harness refuses to run when it is unset", name)
			continue
		}
		if got != want {
			t.Errorf("%s = %q, want %q: the lane uses none of what it names", name, got, want)
		}
	}
	// The recipes themselves come from the stream the harness resolves, which the plan intake keeps empty.
	if _, ok := leg.Env["E2E_KAPS_BENCH_RECIPES"]; ok {
		t.Error("E2E_KAPS_BENCH_RECIPES comes from the stream; the leg must not set it")
	}
}

// actions/download-artifact extracts a lone matching artifact into the path itself, so a run of one target has
// no leg directory under it. The summary step must not look for one with a glob; the script reads both layouts.
func TestHardwareE2EWorkflowSummaryReadsLegsThroughTheScriptNotAGlob(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	_, write := hardwareE2EWorkflowStepNamed(t, doc.Jobs["summarize"], "Write the run summary")
	if !strings.Contains(write.Run, "--legs-root legs") {
		t.Fatalf("the summary step must pass the download root to the script, got:\n%s", write.Run)
	}
	if strings.Contains(write.Run, "legs/*/") || strings.Contains(write.Run, "--leg ") {
		t.Fatalf("the summary step must not assume a directory per leg:\n%s", write.Run)
	}
	_, download := hardwareE2EWorkflowStepNamed(t, doc.Jobs["summarize"], "Download the leg evidence")
	if download.With["path"] != "legs" || download.With["merge-multiple"] != nil {
		t.Fatalf("the leg evidence must download to legs without merging, got %v", download.With)
	}
}

// The account pattern is the only thing between an input and the job's output file, so run it: a
// newline must not slip past the anchors and start a second output line.
func TestHardwareE2EWorkflowNodeAccountPatternRefusesWhatCouldForgeAnOutput(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	_, publish := hardwareE2EWorkflowStepNamed(t, doc.Jobs["hardware-e2e"], "Publish the node account")
	for value, admitted := range map[string]bool{
		"":                    true,
		"ubuntu":              true,
		"node.user_1-a":       true,
		"ubuntu\nmatrix=evil": false,
		"ubuntu\n":            false,
		"a b":                 false,
		"a=b":                 false,
		"$(id)":               false,
		"a;b":                 false,
	} {
		cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+
			publish.Run[strings.Index(publish.Run, "if [["):strings.Index(publish.Run, "printf")]+"echo admitted")
		cmd.Env = append(os.Environ(), "NODE_USER="+value)
		out, err := cmd.CombinedOutput()
		if got := err == nil && strings.Contains(string(out), "admitted"); got != admitted {
			t.Errorf("NODE_USER %q admitted = %v, want %v:\n%s", value, got, admitted, out)
		}
	}
}

func TestHardwareE2EWorkflowAdmitsOnlyARealRunFromMainAndItsFirstAttempt(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	plan := doc.Jobs["plan"]
	_, admit := hardwareE2EWorkflowStepNamed(t, plan, "Admit the dispatch")
	if plan.Steps[0].Name != "Admit the dispatch" {
		t.Fatal("everything that can be refused before a checkout or a machine is refused first")
	}
	for _, want := range []string{
		`[ "$REF" = refs/heads/main ]`,
		`[ "$RUN_ATTEMPT" = 1 ]`,
		`if [ "$DRY_RUN" != true ]; then`,
		`[[ "$RELEASE" =~ ^ghcr\.io/dsx-ai-factory/nvkr/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*@sha256:[0-9a-f]{64}$ ]]`,
		`[[ "$POLICY" =~ ^inputs/policies/[A-Za-z0-9._-]+\.yaml$ ]]`,
		`[[ "$TARGETS" =~ ^e2e/[A-Za-z0-9._-]+(,e2e/[A-Za-z0-9._-]+)*$ ]]`,
		`[[ "$MANIFEST" =~ ^inputs/qualification/[A-Za-z0-9._-]+\.json$ ]]`,
		`[[ "$PRODUCER_RUN_ID" =~ ^[1-9][0-9]{0,19}$ ]]`,
	} {
		if !strings.Contains(admit.Run, want) {
			t.Fatalf("the admission step lacks %q", want)
		}
	}
	if admit.Env["REF"] != "${{ github.ref }}" || admit.Env["RUN_ATTEMPT"] != "${{ github.run_attempt }}" {
		t.Fatalf("the admission step must read the ref and attempt from the run, got %v", admit.Env)
	}
	// Main is the only ref a real run starts from. A branch of the pull request mirror, or any second ref
	// compared against $REF, is a standing exception to that rule and has to be a reviewed change.
	if strings.Contains(admit.Run, "refs/heads/pull-request") || strings.Count(admit.Run, `"$REF" =`) != 1 {
		t.Fatal("the admission step must compare the ref against refs/heads/main alone")
	}
	// The harness refuses a real run from any other ref; the workflow refuses before the harness does.
	_, commits := hardwareE2EWorkflowStepNamed(t, plan, "Resolve the subject and harness commits")
	if !strings.Contains(commits.Run, `[[ "$harness" =~ ^[0-9a-f]{40}$ ]]`) {
		t.Fatal("the commit step must refuse a harness commit that is not a full commit")
	}
	for _, want := range []string{
		`[[ "$SUBJECT_COMMIT_INPUT" =~ ^[0-9a-f]{40}$ ]]`,
		`[[ "$SUBJECT_VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]`,
	} {
		if !strings.Contains(admit.Run, want) {
			t.Fatalf("the admission step lacks %q: the dispatch's subject is refused before a checkout", want)
		}
	}
	for _, want := range []string{
		`subject="$SUBJECT_COMMIT_INPUT"`,
		`harness="${HARNESS_INPUT:-$subject}"`,
	} {
		if !strings.Contains(commits.Run, want) {
			t.Fatalf("the commit step lacks %q", want)
		}
	}
	for name, want := range map[string]string{
		"SUBJECT_COMMIT_INPUT": "${{ inputs.subject-commit }}",
		"SUBJECT_VERSION":      "${{ inputs.subject-version }}",
		"HARNESS_INPUT":        "${{ inputs.harness-commit }}",
		"RELEASE":              "${{ inputs.release }}",
		"POLICY":               "${{ inputs.qualification-policy }}",
		"TARGETS":              "${{ inputs.targets }}",
		"BOOTLOADER_AMD64":     "${{ inputs.bootloader-amd64-url }}",
		"BOOTLOADER_ARM64":     "${{ inputs.bootloader-arm64-url }}",
		"PRODUCER_RUN_ID":      "${{ inputs.producer-run-id }}",
		"MANIFEST":             "${{ inputs.outputs-manifest }}",
		"NODE_IMAGE_CHECK":     "${{ inputs.node-image-check }}",
	} {
		if plan.Env[name] != want {
			t.Fatalf("the plan job's %s = %q, want %q", name, plan.Env[name], want)
		}
	}
	_, nvke := hardwareE2EWorkflowStepNamed(t, plan, "Check out the NVKE harness")
	if nvke.With["repository"] != "dsx-ai-factory/nvke" || nvke.With["ref"] != "${{ steps.commits.outputs.harness }}" ||
		nvke.With["fetch-depth"] != float64(0) || nvke.With["fetch-tags"] != true {
		t.Fatalf("the harness checkout must be NVKE at the resolved commit with its whole history and tags, got %v", nvke.With)
	}
}

// The plan job generates the NVKR validation plan from an authenticated Release, selects the targets the
// dispatch names and reads the result; it commits and reads no stored plan. These pins fix what it may read
// and may be told, so a changed default or a secret cannot quietly change what the legs run.
func TestHardwareE2EWorkflowGeneratesItsPlanAndBuildsTheMatrixFromIt(t *testing.T) {
	doc, raw := hardwareE2ELoadWorkflow(t)
	plan := doc.Jobs["plan"]

	for _, retired := range []string{
		"PLAN_FIXTURE", "PLAN_PROVENANCE", "Build qualify", "qualify-bin",
		"hardware-e2e-substitute-plan.sh", "hardware-e2e-build-subject.sh", "--amd64-only", "oras", "ORAS",
	} {
		if strings.Contains(raw, retired) {
			t.Fatalf("the workflow still names %q, but the plan comes from nvkr release validation-plan and the legs pull by digest", retired)
		}
	}

	// The order is the contract: the checkout that holds the subject exists before the plan is read, the
	// plan is validated before a matrix is built from it, and the executable the legs share is built and
	// handed on with the plan.
	order := []string{
		"Admit the dispatch",
		"Check out NVKR",
		"Resolve the subject and harness commits",
		"Check out the NVKE harness",
		"Check the harness checkout holds the subject commit",
		"Check the subject tag and the harness commit",
		"Set up Go",
		"Build nvkr",
		"Install independently pinned cosign",
		"Generate the validation plan",
		"Select the targets to run",
		"Read the plan",
		"Build the matrix",
		"Upload the plan",
		"Upload the generated plan",
	}
	if len(plan.Steps) != len(order) {
		t.Fatalf("the plan job has %d steps, want exactly %d: %v", len(plan.Steps), len(order), order)
	}
	for index, name := range order {
		if plan.Steps[index].Name != name {
			t.Fatalf("plan step %d is %q, want %q", index, plan.Steps[index].Name, name)
		}
	}

	// The plan job reads no secret and no variable: nothing in it can put one into a plan or an artifact. The
	// registry login is the run's own token, which the job's permissions limit to reading packages.
	serialized, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"secrets.", "vars."} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("the plan job must not read %q", forbidden)
		}
	}

	_, build := hardwareE2EWorkflowStepNamed(t, plan, "Build nvkr")
	if build.ID != "nvkr" || build.WorkingDirectory != "nvkr" || build.Env["GOTOOLCHAIN"] != "local" || build.Env["CGO_ENABLED"] != "0" {
		t.Fatalf("nvkr must build in its checkout with the pinned local toolchain and no cgo, got %+v", build)
	}
	if !strings.Contains(build.Run, `go build -trimpath -buildvcs=false`) || !strings.Contains(build.Run, `./cmd/nvkr`) ||
		!strings.Contains(build.Run, `printf 'sha256=%s\n'`) {
		t.Fatalf("the build must write the executable and its digest for the legs, got %q", build.Run)
	}
	if plan.Outputs["nvkr-sha256"] != "${{ steps.nvkr.outputs.sha256 }}" {
		t.Fatalf("the plan job must publish the digest of the executable it built, got %v", plan.Outputs)
	}

	// The plan is generated by nvkr itself from the Release the dispatch named, authenticated under the policy
	// the dispatch named, with the planners directory this checkout holds, and a dispatched bootloader URL arrives
	// as a planner override, so the plan records it with origin override.
	_, cosign := hardwareE2EWorkflowStepNamed(t, plan, "Install independently pinned cosign")
	for _, want := range []string{`sha256sum --check --strict -`, `--proto '=https' --tlsv1.2`, `chmod 0500 "$tools/cosign"`, `>> "$GITHUB_PATH"`} {
		if !strings.Contains(cosign.Run, want) {
			t.Fatalf("the cosign install lacks %q:\n%s", want, cosign.Run)
		}
	}
	if cosign.Env["COSIGN_VERSION"] != "v3.1.6" || cosign.Env["COSIGN_DIGEST"] != "sha256:318a99ade4156a0c4113aa983b46c0a0830fa7896a096c63121ee47b610a94c6" {
		t.Fatalf("cosign must be the version and digest the qualification policy pins, got %v", cosign.Env)
	}
	_, generate := hardwareE2EWorkflowStepNamed(t, plan, "Generate the validation plan")
	for name, want := range map[string]string{
		"NVKR_GITHUB_TOKEN":      "${{ github.token }}",
		"NVKR_REGISTRY":          "ghcr.io",
		"NVKR_REGISTRY_USER":     "${{ github.actor }}",
		"NVKR_REGISTRY_PASSWORD": "${{ github.token }}",
	} {
		if generate.Env[name] != want {
			t.Fatalf("the plan generation's %s = %q, want %q", name, generate.Env[name], want)
		}
	}
	for _, want := range []string{
		`release validation-plan`,
		`--reference "$RELEASE"`,
		`--qualification-policy "nvkr/$POLICY"`,
		`--planners nvkr/inputs/testing/planners`,
		`os-image-bootloader-amd64=$BOOTLOADER_AMD64`,
		`os-image-bootloader-arm64=$BOOTLOADER_ARM64`,
		`--planner-var "nvke-qualify.overrides=$joined"`,
		`--plan-out generated/validation-plan.json`,
	} {
		if !strings.Contains(generate.Run, want) {
			t.Fatalf("the plan generation lacks %q:\n%s", want, generate.Run)
		}
	}
	_, selectStep := hardwareE2EWorkflowStepNamed(t, plan, "Select the targets to run")
	if !strings.Contains(selectStep.Run, `hardware-e2e-select.sh generated/validation-plan.json "$TARGETS" generated/selected-plan.json`) {
		t.Fatalf("the selection must read the generated plan and write a fresh one, got %q", selectStep.Run)
	}

	// The intake takes the selected plan and the manifest as the dispatch named them, and the subject the
	// dispatch named: the plan does not bind the commit, so this is the only place it is compared.
	_, read := hardwareE2EWorkflowStepNamed(t, plan, "Read the plan")
	if read.Env["SUBJECT"] != "${{ steps.commits.outputs.subject }}" || read.Env["HARNESS"] != "${{ steps.commits.outputs.harness }}" || read.If != "" {
		t.Fatalf("the intake reads the resolved subject and harness commits and always runs, got %+v", read)
	}
	for _, want := range []string{
		`nvkr/scripts/hardware-e2e-plan.sh`,
		`--subject-commit "$SUBJECT" --harness-commit "$HARNESS" --subject-version "$SUBJECT_VERSION"`,
		`generated/selected-plan.json "$manifest" plan-out`,
		`manifest="nvkr/$MANIFEST"`,
		`flags+=(--producer-run-id "$PRODUCER_RUN_ID" --node-image-check "$NODE_IMAGE_CHECK")`,
		`if [ "$SKEW" = true ]; then flags+=(--allow-node-image-version-skew); fi`,
		`${flags[@]+"${flags[@]}"}`,
	} {
		if !strings.Contains(read.Run, want) {
			t.Fatalf("the plan intake lacks %q:\n%s", want, read.Run)
		}
	}

	_, matrix := hardwareE2EWorkflowStepNamed(t, plan, "Build the matrix")
	for _, want := range []string{
		`nvkr/scripts/hardware-e2e-matrix.sh "$GITHUB_WORKSPACE/nvke/release/hack/qualify-e2e.sh"`,
		`"$GITHUB_WORKSPACE/plan-out/harness-plan.json" "$GITHUB_WORKSPACE/plan-out/plan.json"`,
		`printf 'matrix=%s\n' "$matrix" >> "$GITHUB_OUTPUT"`,
	} {
		if !strings.Contains(matrix.Run, want) {
			t.Fatalf("the matrix step lacks %q:\n%s", want, matrix.Run)
		}
	}
	if matrix.ID != "matrix" || matrix.If != "" || len(matrix.Env) != 0 {
		t.Fatalf("the matrix step is addressable, always runs and reads nothing of its own, got %+v", matrix)
	}
	if plan.Outputs["matrix"] != "${{ steps.matrix.outputs.matrix }}" {
		t.Fatalf("the legs' matrix is the matrix step's output, got %v", plan.Outputs)
	}

	// The plan is the legs' one source of truth. It is uploaded as the intake's JSON files only: the
	// repository's upload guard admits no bare directory in a public artifact.
	_, upload := hardwareE2EWorkflowStepNamed(t, plan, "Upload the plan")
	if upload.With["name"] != "nvkr-hardware-e2e-plan-${{ github.run_id }}" || upload.With["path"] != "plan-out/*.json" ||
		upload.With["if-no-files-found"] != "error" {
		t.Fatalf("the plan the legs run is uploaded from the intake's output, got %v", upload.With)
	}

	// No job passes the executable as an artifact, and nothing uploads the directory it is built in.
	for _, name := range hardwareE2EJobNames(doc) {
		for _, step := range doc.Jobs[name].Steps {
			path, _ := step.With["path"].(string)
			artifact, _ := step.With["name"].(string)
			if (strings.HasPrefix(step.Uses, "actions/upload-artifact@") || strings.HasPrefix(step.Uses, "actions/download-artifact@")) &&
				(strings.Contains(path, "nvkr-bin") || strings.Contains(artifact, "-nvkr-")) {
				t.Fatalf("%s/%s moves the nvkr executable between jobs as an artifact: %v", name, step.Name, step.With)
			}
		}
	}

	// Each leg builds the executable again, from its own checkout with the pinned toolchain and the plan
	// job's flags, and runs it only if it is byte for byte the executable the plan job measured.
	leg := doc.Jobs["hardware-e2e"]
	buildAt, legBuild := hardwareE2EWorkflowStepNamed(t, leg, "Build nvkr")
	checkAt, check := hardwareE2EWorkflowStepNamed(t, leg, "Check the leg is what the plan job prepared")
	stageAt, _ := hardwareE2EWorkflowStepNamed(t, leg, "Stage the NVKR-built inputs")
	if legBuild.WorkingDirectory != "nvkr" || legBuild.Env["GOTOOLCHAIN"] != "local" || legBuild.Env["CGO_ENABLED"] != "0" {
		t.Fatalf("a leg must build nvkr in its checkout with the pinned local toolchain and no cgo, got %+v", legBuild)
	}
	goBuild := func(run string) string {
		for line := range strings.SplitSeq(run, "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "go build ") {
				return line
			}
		}
		return ""
	}
	if goBuild(legBuild.Run) == "" || goBuild(legBuild.Run) != goBuild(build.Run) {
		t.Fatalf("a leg must build nvkr with the plan job's exact go build command, so the digests can match:\nleg:  %q\nplan: %q",
			goBuild(legBuild.Run), goBuild(build.Run))
	}
	if !(buildAt < checkAt && checkAt < stageAt) {
		t.Fatal("a leg checks the executable's digest after building it and before staging with it")
	}
	if leg.Env["NVKR_SHA256"] != "${{ needs.plan.outputs.nvkr-sha256 }}" ||
		!strings.Contains(check.Run, `[ "$have" = "$NVKR_SHA256" ]`) {
		t.Fatalf("the leg must compare the executable with the plan job's digest, got %q", check.Run)
	}
}

func TestHardwareE2EWorkflowReferencesScriptsThatExist(t *testing.T) {
	_, raw := hardwareE2ELoadWorkflow(t)
	root := hardwareE2ERoot(t)
	// The two checks are not scripts: they are subcommands of one Go binary, pinned by
	// TestHardwareE2EWorkflowBuildsItsChecksWithNVKRsOwnToolchain.
	reference := regexp.MustCompile(`scripts/(hardware-e2e-[a-z-]+\.sh)`)
	seen := map[string]bool{}
	for _, match := range reference.FindAllStringSubmatch(raw, -1) {
		seen[match[1]] = true
	}
	for _, want := range []string{
		"hardware-e2e-plan.sh", "hardware-e2e-matrix.sh", "hardware-e2e-stage-inputs.sh", "hardware-e2e-summary.sh",
	} {
		if !seen[want] {
			t.Fatalf("the workflow does not use %s", want)
		}
	}
	for script := range seen {
		info, err := os.Stat(filepath.Join(root, "scripts", script))
		if err != nil {
			t.Fatalf("the workflow names a script that does not exist: %v", err)
		}
		if strings.HasSuffix(script, ".sh") && info.Mode()&0o111 == 0 {
			t.Fatalf("scripts/%s is run directly and must be executable", script)
		}
	}
}

// The node image check and the JUnit check are NVKR's own Go, one binary built from the checkout with its
// pinned toolchain. A leg builds it before the NVKE harness's Go takes the path, so neither an interpreter
// nor another project's toolchain stands between a job and what it checks.
func TestHardwareE2EWorkflowBuildsItsChecksWithNVKRsOwnToolchain(t *testing.T) {
	doc, raw := hardwareE2ELoadWorkflow(t)
	if strings.Contains(raw, "python") {
		t.Fatal("the workflow runs no interpreter: its checks are one Go binary")
	}
	if _, err := os.Stat(filepath.Join(hardwareE2ERoot(t), "internal", "hwe2e", "main.go")); err != nil {
		t.Fatalf("the workflow builds a package that does not exist: %v", err)
	}
	const binary = `"$GITHUB_WORKSPACE/hwe2e-bin/hwe2e"`
	for _, tc := range []struct{ job, use string }{
		{"verify-node-images", binary + " check-node-image"},
		{"hardware-e2e", binary + " check-junit"},
	} {
		job := doc.Jobs[tc.job]
		setupAt, setup := hardwareE2EWorkflowStepNamed(t, job, "Set up Go for the NVKR checks")
		if !strings.HasPrefix(setup.Uses, "actions/setup-go@") || setup.With["go-version-file"] != "nvkr/.go-version" || setup.With["cache"] != false {
			t.Fatalf("%s: Go for the checks must come from NVKR's pin, uncached, got %q %v", tc.job, setup.Uses, setup.With)
		}
		buildAt, build := hardwareE2EWorkflowStepNamed(t, job, "Build the NVKR checks")
		if build.WorkingDirectory != "nvkr" || build.Env["GOTOOLCHAIN"] != "local" || build.Env["CGO_ENABLED"] != "0" {
			t.Fatalf("%s: the checks must build in the NVKR checkout with the pinned local toolchain and no cgo, got %q %v", tc.job, build.WorkingDirectory, build.Env)
		}
		if !strings.Contains(build.Run, `go build -trimpath -o "$GITHUB_WORKSPACE/hwe2e-bin/hwe2e" ./internal/hwe2e`) {
			t.Fatalf("%s: the build must write the binary the checks name, got %q", tc.job, build.Run)
		}
		if setupAt >= buildAt {
			t.Fatalf("%s: Go is set up at step %d, after the build at step %d", tc.job, setupAt, buildAt)
		}
		used := false
		for index, step := range job.Steps {
			if !strings.Contains(step.Run, tc.use) {
				continue
			}
			used = true
			if index <= buildAt {
				t.Fatalf("%s: step %q runs the checks at step %d, before they are built at step %d", tc.job, step.Name, index, buildAt)
			}
		}
		if !used {
			t.Fatalf("%s never runs %s", tc.job, tc.use)
		}
	}
	// A leg's checks are built before NVKE's Go replaces the toolchain they were built with.
	leg := doc.Jobs["hardware-e2e"]
	buildAt, _ := hardwareE2EWorkflowStepNamed(t, leg, "Build the NVKR checks")
	if nvkeGoAt, _ := hardwareE2EWorkflowStepNamed(t, leg, "Set up Go"); buildAt >= nvkeGoAt {
		t.Fatalf("a leg builds its checks at step %d, after the NVKE harness's Go at step %d", buildAt, nvkeGoAt)
	}
}

func TestHardwareE2EWorkflowCallsOnlyTheHarnessStepsItIsMeantTo(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	call := regexp.MustCompile(`qualify-e2e\.sh\s+([a-z-]+)`)
	// matrix, controller-image, site-inputs and artifacts are NVKE's: the first is replaced by
	// hardware-e2e-matrix.sh and the others would build or pull what this lane stages itself.
	allowed := map[string]bool{"stream-env": true, "resolve": true, "config": true, "run": true, "withhold": true}
	used := map[string]bool{}
	for _, name := range hardwareE2EJobNames(doc) {
		for _, step := range doc.Jobs[name].Steps {
			for _, match := range call.FindAllStringSubmatch(step.Run, -1) {
				if !allowed[match[1]] {
					t.Fatalf("%s/%s calls the harness step %q, which this lane does not use", name, step.Name, match[1])
				}
				used[match[1]] = true
			}
		}
	}
	for step := range allowed {
		if !used[step] {
			t.Fatalf("the lane never calls the harness step %q it needs", step)
		}
	}
}

func TestHardwareE2EWorkflowStagesThePlansInputsBeforeAnyMachine(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	leg := doc.Jobs["hardware-e2e"]
	// Every step is resolved by name first, so a renamed or removed step fails here and cannot be read as
	// position zero and pass an order check by accident.
	at := func(name string) int {
		t.Helper()
		index, _ := hardwareE2EWorkflowStepNamed(t, leg, name)
		return index
	}
	// Staging and the registry login run on every leg, a dry run included: the plan decides what is
	// staged, so no input can choose another source and no leg can skip the pull.
	want := map[string]string{
		"Stage the NVKR-built inputs":            "",
		"Log in to GHCR":                         "",
		"Install tsh and tbot":                   "env.DRY_RUN != 'true'",
		"Start the Teleport identity daemon":     "env.DRY_RUN != 'true'",
		"Check the run covered what it selected": "always() && env.DRY_RUN != 'true'",
		"Check the selected specs fit the stage": "",
	}
	for name, condition := range want {
		_, step := hardwareE2EWorkflowStepNamed(t, leg, name)
		if step.If != condition {
			t.Fatalf("step %q runs when %q, want %q", name, step.If, condition)
		}
	}
	// The plan's reference is the only source: no step builds an input from the subject commit, pulls
	// with another client, or asks the registry for a tag.
	for _, step := range leg.Steps {
		for _, forbidden := range []string{"oras ", "docker pull", "docker build", "build-subject", "controller-image", "site-inputs", "artifacts"} {
			if strings.Contains(step.Run, forbidden) {
				t.Fatalf("step %q contains %q; the staging script owns every pull", step.Name, forbidden)
			}
		}
	}
	_, login := hardwareE2EWorkflowStepNamed(t, leg, "Log in to GHCR")
	if login.With["registry"] != "ghcr.io" || login.With["password"] != "${{ secrets.GITHUB_TOKEN }}" {
		t.Fatalf("the registry login must use the run's own token for ghcr.io, got %v", login.With)
	}
	if at("Log in to GHCR") >= at("Stage the NVKR-built inputs") {
		t.Fatal("the registry login must precede the pull")
	}
	_, stage := hardwareE2EWorkflowStepNamed(t, leg, "Stage the NVKR-built inputs")
	for _, want := range []string{
		`nvkr/scripts/hardware-e2e-stage-inputs.sh`,
		`--harness "$GITHUB_WORKSPACE/nvke"`,
		`--plan plan-out/plan.json --target "$TARGET"`,
		`--substitutions plan-out/substitutions.json`,
		`--nvkr nvkr-bin/nvkr`,
		`--inputs "$SITE_INPUTS" --staged leg/staged.json --step-env "$GITHUB_ENV"`,
	} {
		if !strings.Contains(stage.Run, want) {
			t.Fatalf("the staging step lacks %q:\n%s", want, stage.Run)
		}
	}
	run := at("Run the e2e suite${{ inputs.dry-run && ' (dry run)' || '' }}")
	for _, name := range []string{
		"Stage the NVKR-built inputs", "Start the Teleport identity daemon",
		"Write the e2e config", "List the specs the run selects", "Check the selected specs fit the stage",
		"Resolve the stream", "Check the leg is what the plan job prepared",
	} {
		if at(name) >= run {
			t.Fatalf("step %q must run before the suite takes a machine", name)
		}
	}
	// The stamp precedes every step that takes time, so the recorded start belongs to the leg.
	if at("Admit a GitHub-hosted AMD64 runner and the first attempt") != 0 || at("Check out NVKR") != 1 || at("Stamp the leg") != 2 {
		t.Fatal("a leg must admit its runner, fetch NVKR's scripts and stamp its start before it does any other work")
	}
	// "Re-run failed jobs" does not run the plan job again, so the plan job's own attempt check cannot
	// stop a leg from running a second time beside the first attempt's legs.
	_, admit := hardwareE2EWorkflowStepNamed(t, leg, "Admit a GitHub-hosted AMD64 runner and the first attempt")
	for _, want := range []string{
		`test "$RUNNER_ENVIRONMENT" = github-hosted`,
		`test "$(uname -s)/$(uname -m)" = Linux/x86_64`,
		`if [ "$DRY_RUN" != true ] && [ "$GITHUB_RUN_ATTEMPT" != 1 ]; then`,
		"exit 1",
	} {
		if !strings.Contains(admit.Run, want) {
			t.Fatalf("a leg's admission lacks %q", want)
		}
	}
	// Both staging steps run for the versions the stream resolved, and the config names what they staged.
	if at("Stage the NVKR-built inputs") <= at("Resolve the stream") {
		t.Fatal("staging follows the stream's resolution, which it reads")
	}
	if at("Write the e2e config") <= at("Stage the NVKR-built inputs") {
		t.Fatal("the e2e config names the staged images, so it is written after staging")
	}
	_, list := hardwareE2EWorkflowStepNamed(t, leg, "List the specs the run selects")
	const filter = `"site-controller && !${SITE_TENANT_EXCLUDE}"`
	for _, flag := range []string{
		"-ginkgo.dry-run", "-ginkgo.label-filter=" + filter,
		`-ginkgo.junit-report="$GITHUB_WORKSPACE/leg/dry-run.junit.xml"`, `-e2e.site-stage="${SITE_STAGE}"`,
		"-e2e.capabilities=",
	} {
		if !strings.Contains(list.Run, flag) {
			t.Fatalf("the spec list must use the real run's selection; it lacks %q", flag)
		}
	}
	// The dry report is validated before any machine, against the stage and the filter this lane expects;
	// the real run's check repeats the filter, so a run cannot be judged against a different selection.
	if at("Check the selected specs fit the stage") <= at("List the specs the run selects") {
		t.Fatal("the dry report is validated after it is written")
	}
	_, dry := hardwareE2EWorkflowStepNamed(t, leg, "Check the selected specs fit the stage")
	_, covered := hardwareE2EWorkflowStepNamed(t, leg, "Check the run covered what it selected")
	for name, step := range map[string]hardwareE2EWorkflowStep{"dry validation": dry, "coverage check": covered} {
		for _, flag := range []string{`"$GITHUB_WORKSPACE/hwe2e-bin/hwe2e" check-junit`, "--dry leg/dry-run.junit.xml", `--stage "$SITE_STAGE"`, "--label-filter " + filter} {
			if !strings.Contains(step.Run, flag) {
				t.Fatalf("the %s lacks %q", name, flag)
			}
		}
	}
	if !strings.Contains(dry.Run, "--dry-only") || strings.Contains(dry.Run, "--real") {
		t.Fatalf("the pre-run validation reads the dry report only, got %q", dry.Run)
	}
	if !strings.Contains(covered.Run, "--real nvke/controller/test/e2e/qualify-e2e.junit.xml") || strings.Contains(covered.Run, "--dry-only") {
		t.Fatalf("the post-run check reads the real report, got %q", covered.Run)
	}
}

// One leg runs for each target of the plan, and the legs and the summary read the one matrix the plan
// job printed, so a target left out of it is not dispatched and the summary compares the legs with the
// same list.
func TestHardwareE2EWorkflowRunsOneLegForEachTargetOfThePlan(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	leg := doc.Jobs["hardware-e2e"]
	if got := leg.Strategy.Matrix; got != "${{ fromJSON(needs.plan.outputs.matrix) }}" {
		t.Errorf("the legs' matrix = %q, want the plan job's output", got)
	}
	if got := doc.Jobs["summarize"].Env["MATRIX"]; got != "${{ needs.plan.outputs.matrix }}" {
		t.Errorf("the summary's MATRIX = %q, want the plan job's output", got)
	}
	if got := leg.Name; got != "${{ matrix.target }}${{ inputs.dry-run && ' (dry run)' || '' }}" {
		t.Errorf("a leg is named for its target, got %q", got)
	}
	// A leg takes its target, stream, combination and architecture from its matrix entry and nowhere
	// else, so the entry the harness derived is the entry the leg runs.
	for name, want := range map[string]string{
		"TARGET":      "${{ matrix.target }}",
		"COMBINATION": "${{ matrix.combination }}",
		"STREAM":      "${{ matrix.stream }}",
		"MATRIX_ARCH": "${{ matrix.arch }}",
	} {
		if leg.Env[name] != want {
			t.Errorf("the leg's %s = %q, want %q", name, leg.Env[name], want)
		}
	}
	_, stamp := hardwareE2EWorkflowStepNamed(t, leg, "Stamp the leg")
	if !strings.Contains(stamp.Run, `hardware-e2e-summary.sh leg leg "$TARGET" "$MATRIX_ARCH"`) {
		t.Errorf("the stamp must record the target and its architecture, got %q", stamp.Run)
	}
	_, stream := hardwareE2EWorkflowStepNamed(t, leg, "Read the stream from the plan")
	if !strings.Contains(stream.Run, `stream-env "$GITHUB_WORKSPACE/plan-out/harness-plan.json" "$COMBINATION" "$STREAM"`) {
		t.Errorf("the stream must be read from the plan the plan job derived, got %q", stream.Run)
	}
}

func TestHardwareE2EWorkflowSummaryIsWrittenAndCheckedBeforeTheRunPasses(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	job := doc.Jobs["summarize"]
	write, writeStep := hardwareE2EWorkflowStepNamed(t, job, "Write the run summary")
	check, checkStep := hardwareE2EWorkflowStepNamed(t, job, "Check the run summary")
	upload, uploadStep := hardwareE2EWorkflowStepNamed(t, job, "Upload the run summary")
	if !(write < check && check < upload) {
		t.Fatal("the summary is written, then checked from its bytes, then published")
	}
	for _, want := range []string{
		`--stage "$SITE_STAGE"`, `--harness-commit "$HARNESS_COMMIT"`,
		`--orchestrator-commit "$ORCHESTRATOR_COMMIT"`, `--orchestrator-run "$ORCHESTRATOR_RUN"`,
		"--plan plan-out/plan.json", "--substitutions plan-out/substitutions.json", "--matrix matrix.json",
		`--node-image-check "$check"`, "--legs-root legs", `scripts/hardware-e2e-summary.sh "${args[@]}"`,
	} {
		if !strings.Contains(writeStep.Run, want) {
			t.Fatalf("the summary write lacks %q", want)
		}
	}
	// Every dispatch checks its node images, so every summary is given them.
	if strings.Contains(writeStep.Run, "SOURCE") || strings.Contains(writeStep.Run, "--artifact-source") {
		t.Fatal("the summary has no artifact source: the plan names every artifact")
	}
	if checkStep.Run != "scripts/hardware-e2e-summary.sh assert run-summary.json" {
		t.Fatalf("the check must run the contract over the file on disk, got %q", checkStep.Run)
	}
	if uploadStep.With["path"] != "run-summary.json" || uploadStep.With["if-no-files-found"] != "error" {
		t.Fatal("the summary upload must require the summary")
	}
	// A failed check must fail the run: nothing after it may mask the result.
	for _, step := range job.Steps[check+1:] {
		if step.If != "" || strings.Contains(step.Run, "|| true") {
			t.Fatalf("step %q after the check must not mask its result", step.Name)
		}
	}
	if checkStep.If != "" || writeStep.If != "" {
		t.Fatal("the summary write and check run unconditionally once the job runs")
	}
	if job.Env["SITE_STAGE"] != "${{ inputs.stage }}" {
		t.Fatalf("the summary reads the dispatched stage, got %v", job.Env)
	}
}

func TestHardwareE2EWorkflowChecksEachNodeImageByTheMethodItsOutputNamed(t *testing.T) {
	doc, raw := hardwareE2ELoadWorkflow(t)
	job := doc.Jobs["verify-node-images"]
	var check *hardwareE2EWorkflowStep
	for index := range job.Steps {
		if job.Steps[index].Name == "Check each node image" {
			check = &job.Steps[index]
		}
	}
	if check == nil {
		t.Fatal("verify-node-images has no step that checks each node image")
	}
	for _, want := range []string{
		"set -euo pipefail",
		"for slot in os-image-amd64 os-image-arm64; do",
		`"$GITHUB_WORKSPACE/hwe2e-bin/hwe2e" check-node-image --slot "$slot" --substitutions plan-out/substitutions.json ${bucket[@]+"${bucket[@]}"} --out "checks/$slot.json"`,
	} {
		if !strings.Contains(check.Run, want) {
			t.Fatalf("the node image check lacks %q", want)
		}
	}
	// The method and the bytes come from the substituted plan's record, which the outputs manifest
	// wrote. A URL or a digest assembled here would let the workflow pick a method for itself.
	for _, forbidden := range []string{"--url", "--sha256", "curl", "wget", "jq "} {
		if strings.Contains(check.Run, forbidden) {
			t.Fatalf("the node image check must take everything from the substitution record, not %q", forbidden)
		}
	}
	// The lane never holds a static object store credential, never names the publishing role, and runs no aws command
	// of its own: the publication workflow owns writes. The one thing it does is read, through the read-only node
	// image role, once, in the check job. TestHardwareE2EWorkflowNodeImageCheckAssumesOnlyTheReadRole pins that step.
	for _, forbidden := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "S3_PUBLISH", "aws s3"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("the hardware E2E workflow must not contain %q: the publication workflow owns the object store", forbidden)
		}
	}
	for _, once := range []string{"configure-aws-credentials", "role-to-assume"} {
		if got := strings.Count(raw, once); got != 1 {
			t.Fatalf("the hardware E2E workflow names %q %d times, want exactly once, for the read-only node image role", once, got)
		}
	}
}

// The checks only count if the summary job receives exactly what the check job wrote, and the check
// job reads the substitution record the plan job wrote. A renamed or moved artifact would leave a
// run green with the checks missing or the wrong plan checked.
func TestHardwareE2EWorkflowHandsTheNodeImageChecksToTheSummary(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	const (
		plan   = "nvkr-hardware-e2e-plan-${{ github.run_id }}"
		checks = "nvkr-hardware-e2e-node-image-checks-${{ github.run_id }}"
	)
	only := func(job, uses, name string) hardwareE2EWorkflowStep {
		t.Helper()
		var found []hardwareE2EWorkflowStep
		for _, step := range doc.Jobs[job].Steps {
			if strings.HasPrefix(step.Uses, uses+"@") && step.With["name"] == name {
				found = append(found, step)
			}
		}
		if len(found) != 1 {
			t.Fatalf("job %s has %d steps using %s for artifact %q, want exactly one", job, len(found), uses, name)
		}
		return found[0]
	}
	download := only("verify-node-images", "actions/download-artifact", plan)
	if download.With["path"] != "plan-out" {
		t.Fatalf("the check job must download the plan into plan-out, where the check reads substitutions.json, got %v", download.With["path"])
	}
	upload := only("verify-node-images", "actions/upload-artifact", checks)
	if upload.With["path"] != "checks/*.json" || upload.With["if-no-files-found"] != "error" {
		t.Fatalf("the check job must upload the check records and fail when it has none, got path %v and if-no-files-found %v", upload.With["path"], upload.With["if-no-files-found"])
	}
	summary := only("summarize", "actions/download-artifact", checks)
	if summary.With["path"] != "checks" || summary.If != "" {
		t.Fatalf("the summary job must always download the checks into checks, got path %v if %q", summary.With["path"], summary.If)
	}
}

func TestHardwareE2EWorkflowNamesNoQualificationOrReleaseAuthority(t *testing.T) {
	_, raw := hardwareE2ELoadWorkflow(t)
	// The lane informs and gates nothing: no step signs, pushes, publishes or tags, and the
	// qualify tool's result stays in the run's own artifacts.
	for _, forbidden := range []string{
		"cosign sign", "cosign attest", "cosign verify", "cosign copy", "docker push", "oras push", "gh release", "git tag", "git push", "testgrid", "TESTGRID",
		"qualify publish", "qualify gate", "release publish", "--publish",
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("the hardware E2E workflow must not contain %q: it publishes and gates nothing", forbidden)
		}
	}
	// cosign is installed once, in the plan job, so nvkr can authenticate the Release the plan is generated from.
	// No leg and no other job holds it, and the workflow never calls it itself.
	doc, _ := hardwareE2ELoadWorkflow(t)
	for name, job := range doc.Jobs {
		serialized, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		if has := strings.Contains(string(serialized), "cosign"); has != (name == "plan") {
			t.Fatalf("job %s mentions cosign = %v: only the plan job installs it, for nvkr to authenticate the Release", name, has)
		}
	}
	// The qualify tool is not used at all: the plan comes from NVKR and a leg's record is its own stamp,
	// staged record and coverage, keyed by target. Nothing here can produce a qualify result.
	for _, forbidden := range []string{"qualify result", "qualify verify", "qualify plan", "qualify-bin", "qualification-result"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("the hardware E2E workflow must not contain %q", forbidden)
		}
	}
	// The authority field is the summary script's contract, covered by its own tests; the workflow's
	// part is to run that contract over the written summary at the end.
	if want := "scripts/hardware-e2e-summary.sh assert run-summary.json"; !strings.Contains(raw, want) {
		t.Fatalf("the workflow lacks %q", want)
	}
}

// Code from the harness commit runs in the legs with the hardware site's credentials, a dry leg included, so
// every run admits only a harness commit NVKE's main branch holds or the subject commit that its own version
// tag names, in the plan job and again in each leg.
func TestHardwareE2EWorkflowAdmitsOnlyAHarnessCommitFromNVKEMainOrTheSubjectsTag(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	plan := doc.Jobs["plan"]
	checkoutAt, _ := hardwareE2EWorkflowStepNamed(t, plan, "Check out the NVKE harness")
	admitAt, admit := hardwareE2EWorkflowStepNamed(t, plan, "Check the subject tag and the harness commit")
	readAt, _ := hardwareE2EWorkflowStepNamed(t, plan, "Read the plan")
	if !(checkoutAt < admitAt && admitAt < readAt) {
		t.Fatal("the harness commit is admitted after it is checked out and before any of its code is read or run")
	}
	if admit.If != "" || strings.Contains(admit.Run, "DRY_RUN") {
		t.Fatalf("a dry run is admitted like a real one, got if %q:\n%s", admit.If, admit.Run)
	}
	if admit.Env["HARNESS"] != "${{ steps.commits.outputs.harness }}" || admit.Env["SUBJECT"] != "${{ steps.commits.outputs.subject }}" {
		t.Fatalf("the plan job admits the resolved commits, got %+v", admit.Env)
	}
	for _, want := range []string{
		`git -C nvke rev-parse --verify "refs/tags/${SUBJECT_VERSION}^{commit}"`,
		`[ "$tagged" = "$SUBJECT" ]`,
		`git -C nvke merge-base --is-ancestor "$HARNESS" refs/remotes/origin/main`,
		`[ "$HARNESS" = "$SUBJECT" ]`,
		"exit 1",
	} {
		if !strings.Contains(admit.Run, want) {
			t.Fatalf("the plan job's harness admission lacks %q:\n%s", want, admit.Run)
		}
	}
	// Any tag on the harness commit is not enough: NVKE protects only its release tag families.
	if strings.Contains(admit.Run, "tag --points-at") {
		t.Fatalf("the admission must name the subject's own version tag, not any tag:\n%s", admit.Run)
	}
	// A leg holds the credentials and repeats the check before it runs a line of the harness.
	leg := doc.Jobs["hardware-e2e"]
	checkAt, check := hardwareE2EWorkflowStepNamed(t, leg, "Check the leg is what the plan job prepared")
	streamAt, _ := hardwareE2EWorkflowStepNamed(t, leg, "Read the stream from the plan")
	if checkAt >= streamAt {
		t.Fatal("the leg checks the harness commit before it runs the harness")
	}
	if leg.Env["SUBJECT_VERSION"] != "${{ inputs.subject-version }}" {
		t.Fatalf("the leg reads the subject's version tag from the dispatch, got %q", leg.Env["SUBJECT_VERSION"])
	}
	for _, want := range []string{
		`git -C nvke rev-parse --verify "refs/tags/${SUBJECT_VERSION}^{commit}"`,
		`[ "$tagged" = "$SUBJECT_COMMIT" ]`,
		`git -C nvke merge-base --is-ancestor "$HARNESS_COMMIT" refs/remotes/origin/main`,
		`[ "$HARNESS_COMMIT" != "$SUBJECT_COMMIT" ]`,
	} {
		if !strings.Contains(check.Run, want) {
			t.Fatalf("the leg's harness admission lacks %q:\n%s", want, check.Run)
		}
	}
	for _, forbidden := range []string{`if [ "$DRY_RUN" != true ]; then
            if ! git`, "tag --points-at"} {
		if strings.Contains(check.Run, forbidden) {
			t.Fatalf("the leg's admission must not skip dry runs or accept any tag, found %q", forbidden)
		}
	}
	// The make and go steps the harness's own code drives come after that check.
	makeAt, _ := hardwareE2EWorkflowStepNamed(t, leg, "Install tsh and tbot")
	if checkAt >= makeAt {
		t.Fatal("the leg admits the harness commit before make reads the Teleport pin from it")
	}
}

// Two targets in different combinations can share a stream name, and the target id never repeats, so
// the artifacts that carry a leg's evidence are named by the target.
func TestHardwareE2EWorkflowNamesEachLegsArtifactsByItsTarget(t *testing.T) {
	doc, _ := hardwareE2ELoadWorkflow(t)
	leg := doc.Jobs["hardware-e2e"]
	for name, want := range map[string]string{
		"Upload the leg evidence": "nvkr-hardware-e2e-leg-${{ matrix.slug }}-${{ github.run_id }}",
		"Upload the run files":    "nvkr-hardware-e2e-run-${{ inputs.stage }}-${{ matrix.slug }}-${{ github.run_id }}",
	} {
		if _, step := hardwareE2EWorkflowStepNamed(t, leg, name); step.With["name"] != want {
			t.Errorf("%s uploads as %q, want %q", name, step.With["name"], want)
		}
	}
	for _, step := range leg.Steps {
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			if name, _ := step.With["name"].(string); strings.Contains(name, "matrix.stream") {
				t.Errorf("%s names its artifact by stream, which two targets can share: %q", step.Name, name)
			}
		}
	}
}
