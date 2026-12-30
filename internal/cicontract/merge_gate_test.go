// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

type mergeGateStep struct {
	TimeoutMinutes int `json:"timeout-minutes"`
	storageWorkflowStep
	ID    string `json:"id"`
	Shell string `json:"shell"`
}

type mergeGateJob struct {
	TimeoutMinutes int               `json:"timeout-minutes"`
	If             string            `json:"if"`
	Needs          []string          `json:"needs"`
	Outputs        map[string]string `json:"outputs"`
	Steps          []mergeGateStep   `json:"steps"`
	Strategy       struct {
		FailFast *bool `json:"fail-fast"`
		Matrix   any   `json:"matrix"` // an expression string, or an inline matrix
	} `json:"strategy"`
}

type mergeGateWorkflow struct {
	On map[string]struct {
		Types    []string `json:"types"`
		Branches []string `json:"branches"`
	} `json:"on"`
	Concurrency struct {
		Group            string `json:"group"`
		CancelInProgress string `json:"cancel-in-progress"`
	} `json:"concurrency"`
	Jobs map[string]mergeGateJob `json:"jobs"`
}

var mergeGateCategories = []string{"management", "demo", "code", "actions", "pipeline", "pins", "notices", "docs"}

func TestMergeGateQueueAdmission(t *testing.T) {
	workflow := readMergeGateWorkflow(t)
	if !slices.Equal(workflow.On["merge_group"].Types, []string{"checks_requested"}) {
		t.Fatal("required gate must run when the merge queue requests checks")
	}
	if _, ok := workflow.On["workflow_dispatch"]; !ok {
		t.Fatal("manual full-gate dispatch must remain available")
	}
	for _, event := range []string{"pull_request", "push", "merge_group"} {
		t.Run(event, func(t *testing.T) {
			if !slices.Equal(workflow.On[event].Branches, []string{"main"}) {
				t.Fatalf("%s must retain its trigger targeting main", event)
			}
		})
	}
	if workflow.Concurrency.Group != "${{ github.workflow }}-${{ github.event.pull_request.number || github.sha }}" ||
		workflow.Concurrency.CancelInProgress != "${{ github.event_name == 'pull_request' }}" {
		t.Fatal("queue runs must be keyed by commit and must not cancel earlier queue checks")
	}
	classifier := workflow.Jobs["check-paths"]
	changes := slices.IndexFunc(classifier.Steps, func(step mergeGateStep) bool { return step.ID == "changes" })
	if changes < 0 || classifier.Steps[changes].If != "github.event_name == 'pull_request'" {
		t.Fatal("merge groups must not invoke PR path filtering")
	}
	raw, _ := classifier.Steps[changes].With["filters"].(string)
	var filters map[string][]string
	if err := yaml.Unmarshal([]byte(raw), &filters); err != nil {
		t.Fatal(err)
	}
	categories := slices.Sorted(slices.Values(mergeGateCategories))
	if got := slices.Sorted(maps.Keys(filters)); !slices.Equal(got, categories) {
		t.Fatalf("path filters = %v, want %v", got, categories)
	}
	for _, path := range []string{"inputs/**", "internal/**", "pkg/**", "scripts/**", "toolchains/**",
		"Makefile", "go.mod", "go.sum", ".go-version", ".github/workflows/merge-gate.yaml"} {
		if !slices.Contains(filters["pins"], path) {
			t.Errorf("upstream-pins must watch %s", path)
		}
	}
	outputs := append(categories, "test-matrix")
	slices.Sort(outputs)
	if got := slices.Sorted(maps.Keys(classifier.Outputs)); !slices.Equal(got, outputs) {
		t.Fatalf("check-paths outputs = %v, want %v", got, outputs)
	}
	for _, category := range mergeGateCategories {
		t.Run(category, func(t *testing.T) {
			want := "${{ github.event_name != 'pull_request' && 'true' || steps.changes.outputs." + category + " }}"
			if classifier.Outputs[category] != want {
				t.Fatalf("%s classification = %q, want %q", category, classifier.Outputs[category], want)
			}
		})
	}
}

func TestMergeGateUpstreamPins(t *testing.T) {
	job := readMergeGateJobs(t)["upstream-pins"]
	fetch := mergeGateStepByID(t, job, "fetch-pins")
	check := mergeGateStepByID(t, job, "check-pins")
	if job.TimeoutMinutes != 10 || fetch.TimeoutMinutes != 5 || check.TimeoutMinutes != 5 ||
		check.Run != "make test-upstream-pins" || check.Env["GIT_ALLOW_PROTOCOL"] != "file" {
		t.Fatal("expected bounded prefetch followed by the file-only upstream comparison")
	}
	for key, want := range map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
		"GIT_CONFIG_COUNT": "0", "GIT_TERMINAL_PROMPT": "0",
	} {
		if got := fetch.Env[key]; got != want {
			t.Errorf("fetch-pins %s = %q, want %q", key, got, want)
		}
	}
	pin := strings.Repeat("a", 40)
	deploy, runtime := strings.Repeat("b", 40), strings.Repeat("c", 40)
	for _, tc := range []struct {
		name, pin, diagnostic string
		status                int
		persistent            bool
		calls, exit           int
	}{
		{"success", pin, "", 0, false, 2, 0},
		{"transient", pin, "connection reset", 128, false, 3, 0},
		{"persistent transient", pin, "connection reset", 128, true, 2, 128},
		{"timeout without diagnostic", pin, "", 124, false, 3, 0},
		{"persistent timeout", pin, "", 124, true, 2, 124},
		{"permanent", pin, "not our ref", 128, false, 1, 128},
		{"invalid pin", "--upload-pack", "", 0, false, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for tool, script := range map[string]string{
				// Each selection gets its own commit, so a wrong key or lock file is visible.
				"yq": `case "$*" in
  "-er .pins.nvke.commit inputs/catalogs/nvke/pins.lock.yaml") echo "$PIN" ;;
  "-er .pins.\"nvke-deploy\".commit inputs/catalogs/nvke/pins.lock.yaml") echo "$DEPLOY_PIN" ;;
  "-er .pins.\"nvkr-runtime\".commit inputs/catalogs/tools/packer-runtime/pins.lock.yaml") echo "$RUNTIME_PIN" ;;
  *) exit 99 ;;
esac`,
				"git": `[ "$1" = init ] || exit 99`,
				"timeout": `
[ "$1 $2" = "--kill-after=5s 60s" ] || exit 99
echo "$*" >>calls
if [ "$PERSISTENT" = true ] || [ "$(wc -l <calls)" -eq 1 ]; then
  printf %s "$DIAGNOSTIC" >&2
  exit "$STATUS"
fi`,
			} {
				if err := os.WriteFile(filepath.Join(root, tool), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			out, code := runMergeGateStep(t, fetch, root, []string{
				"PIN=" + tc.pin, "DEPLOY_PIN=" + deploy, "RUNTIME_PIN=" + runtime, "DIAGNOSTIC=" + tc.diagnostic,
				fmt.Sprintf("STATUS=%d", tc.status), fmt.Sprintf("PERSISTENT=%t", tc.persistent),
			})
			raw, err := os.ReadFile(filepath.Join(root, "calls"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if code != tc.exit || strings.Count(string(raw), "\n") != tc.calls {
				t.Fatalf("exit %d, calls %s: %s", code, raw, out)
			}
			if code == 0 && (!strings.Contains(string(raw), "nvke.git "+tc.pin+":refs/heads/nvke "+deploy+":refs/heads/nvke-deploy") ||
				!strings.Contains(string(raw), "nvkr.git "+runtime+"\n")) {
				t.Fatalf("wrong source selection: %s", raw)
			}
		})
	}
}

func TestNightlyPreflightOutsideMergeGate(t *testing.T) {
	for name, job := range readMergeGateJobs(t) {
		for _, step := range job.Steps {
			if strings.Contains(step.Run, "nightly-preflight") {
				t.Fatalf("merge gate job %s must not run nightly preflight", name)
			}
		}
	}
	if slices.Contains(makePrerequisites(t)["ci-check"], "nightly-preflight") {
		t.Fatal("nightly-preflight must stay outside ci-check")
	}
	for _, tc := range []struct {
		os, want string
		status   int
	}{
		{"Linux", "NVKR_NIGHTLY_PREFLIGHT=1 \"bin/nvke-demo.test\" -test.run '^TestNightlyPreflight$' -test.v -test.timeout=80m", 0},
		{"Darwin", "ERROR: nightly-preflight", 2},
	} {
		t.Run(tc.os, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "uname"), []byte("#!/bin/sh\necho "+tc.os+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			args := []string{"-C", "../.."}
			if tc.os == "Linux" {
				// Only print the Linux recipe, which would build and start Docker.
				args = append(args, "-n")
			}
			// Seed the inherited settings Make reads, so the resets and removal below are exercised.
			injected := filepath.Join(root, "injected.mk")
			if err := os.WriteFile(injected, []byte("$(error unexpected include)\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("MAKEFILES", injected)
			t.Setenv("MAKEFLAGS", "-n")
			t.Setenv("GNUMAKEFLAGS", "-n")
			t.Setenv("DEMO_TEST_BIN", "bin/injected.test")
			cmd := exec.CommandContext(ctx, "make", append(args, "nightly-preflight")...)
			cmd.Env = append(cmd.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"), "MAKEFLAGS=", "MFLAGS=", "GNUMAKEFLAGS=", "MAKEFILES=")
			// Drop a developer override so the dry run prints the Makefile default binary path.
			cmd.Env = slices.DeleteFunc(cmd.Env, func(v string) bool { return strings.HasPrefix(v, "DEMO_TEST_BIN=") })
			raw, err := cmd.CombinedOutput()
			status := 0
			if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
				status = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if status != tc.status || !strings.Contains(string(raw), tc.want) {
				t.Fatalf("make nightly-preflight exited %d, want %d with %q:\n%s", status, tc.status, tc.want, raw)
			}
		})
	}
}

func TestZizmorDiagnosticTimeoutBudget(t *testing.T) {
	job := readMergeGateJobs(t)["actionlint"]
	budget := 5 // Original required-check budget must remain available.
	for name, timeout := range map[string]int{
		"zizmor report (offline)":             3,
		"Retain zizmor diagnostics":           1,
		"Report incomplete zizmor collection": 1,
	} {
		found := false
		for _, step := range job.Steps {
			if step.Name != name {
				continue
			}
			found = true
			if step.TimeoutMinutes != timeout || step.ContinueOnError != true {
				t.Fatalf("%s must have a %d-minute non-blocking timeout", name, timeout)
			}
			budget += timeout
		}
		if !found {
			t.Fatalf("missing diagnostic step %s", name)
		}
	}
	if job.TimeoutMinutes <= budget {
		t.Fatalf("job timeout %d must exceed required and diagnostic budgets %d", job.TimeoutMinutes, budget)
	}
}

func readMergeGateJobs(t *testing.T) map[string]mergeGateJob {
	t.Helper()
	return readMergeGateWorkflow(t).Jobs
}

func readMergeGateWorkflow(t *testing.T) mergeGateWorkflow {
	t.Helper()
	raw, err := os.ReadFile("../../.github/workflows/merge-gate.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow mergeGateWorkflow
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow
}

// mergeGatePairs is the aggregate gate's inventory: each check and its skip
// companion, the check-paths output that selects the check and whether a fork
// pull request deselects it.
var mergeGatePairs = []struct {
	skip, output string
	jobs         []string
	forkExempt   bool
}{
	{"management-catalog-skip", "management", []string{"management-catalog"}, false},
	{"check-skip", "code", []string{"check", "lint", "vulnerabilities", "tests", "hello", "boot-s3", "file-sbom"}, false},
	{"demo-skip", "demo", []string{"demo"}, false},
	{"actionlint-skip", "actions", []string{"actionlint"}, false},
	{"workflows-regen-skip", "pipeline", []string{"workflows-regen"}, false},
	{"upstream-pins-skip", "pins", []string{"upstream-pins"}, false},
	{"notices-regen-skip", "notices", []string{"notices-regen"}, false},
	{"docs-skip", "docs", []string{"docs"}, false},
	{"analyze-skip", "code", []string{"analyze"}, true},
}

// mergeGateInputs is one observed gate run: classifier outputs, event origin,
// and per-job results. A result of "missing" omits the job from needs.
type mergeGateInputs struct {
	checkPaths string
	outputs    map[string]string
	fork       bool
	results    map[string]string
}

// newMergeGateInputs returns the consistent gate run for the given
// classifier outputs: each selected check succeeds and its companion is skipped.
func newMergeGateInputs(outputs map[string]string, fork bool) mergeGateInputs {
	// A fixture may select only the categories it exercises. Supply explicit
	// false values for the rest; preserve malformed values for rejection tests.
	outputs = maps.Clone(outputs)
	for _, category := range mergeGateCategories {
		if _, ok := outputs[category]; !ok {
			outputs[category] = "false"
		}
	}
	in := mergeGateInputs{checkPaths: "success", outputs: outputs, fork: fork, results: map[string]string{}}
	for _, pair := range mergeGatePairs {
		jobResult, skipResult := "skipped", "success"
		if outputs[pair.output] == "true" && !(fork && pair.forkExempt) {
			jobResult, skipResult = "success", "skipped"
		}
		for _, job := range pair.jobs {
			in.results[job] = jobResult
		}
		in.results[pair.skip] = skipResult
	}
	return in
}

func (in mergeGateInputs) env(t *testing.T) []string {
	t.Helper()
	needs := map[string]any{"check-paths": map[string]any{"result": in.checkPaths, "outputs": in.outputs}}
	for job, result := range in.results {
		if result != "missing" {
			needs[job] = map[string]string{"result": result}
		}
	}
	encoded, err := json.Marshal(needs)
	if err != nil {
		t.Fatal(err)
	}
	return []string{
		"NEEDS=" + string(encoded),
		fmt.Sprintf("FORK_PULL_REQUEST=%t", in.fork),
	}
}

func TestMergeGateRequiresCompleteCheckPairs(t *testing.T) {
	jobs := readMergeGateJobs(t)
	gate := jobs["gate"]
	if gate.If != "always()" {
		t.Fatal("aggregate gate must always run, including after failed or skipped dependencies")
	}
	inventory := []string{"check-paths"}
	for _, pair := range mergeGatePairs {
		if _, ok := jobs["check-paths"].Outputs[pair.output]; !ok {
			t.Fatalf("%s pair must name a declared check-paths output, got %q", pair.skip, pair.output)
		}
		inventory = append(append(inventory, pair.skip), pair.jobs...)
	}
	slices.Sort(inventory)
	var defined []string
	for name := range jobs {
		if name != "gate" {
			defined = append(defined, name)
		}
	}
	slices.Sort(defined)
	needs := slices.Sorted(slices.Values(gate.Needs))
	if !slices.Equal(needs, inventory) || !slices.Equal(defined, inventory) {
		t.Fatalf("every job must be a gate dependency in a check/skip pair:\ninventory %v\ngate needs %v\nworkflow jobs %v", inventory, needs, defined)
	}
	if len(gate.Steps) != 1 || gate.Steps[0].Run == "" {
		t.Fatal("missing executable aggregate gate")
	}
	step := gate.Steps[0]
	for name, want := range map[string]string{
		"NEEDS":             "${{ toJSON(needs) }}",
		"FORK_PULL_REQUEST": "${{ github.event.pull_request.head.repo.fork == true }}",
	} {
		if step.Env[name] != want {
			t.Fatalf("%s must bind to %s, got %q", name, want, step.Env[name])
		}
	}

	allTrue := func(overrides map[string]string) map[string]string {
		outputs := make(map[string]string, len(mergeGateCategories))
		for _, name := range mergeGateCategories {
			outputs[name] = "true"
		}
		for name, value := range overrides {
			outputs[name] = value
		}
		return outputs
	}
	type gateCase struct {
		name        string
		in          mergeGateInputs
		wantSuccess bool
	}
	cases := []gateCase{
		{"every check selected", newMergeGateInputs(allTrue(nil), false), true},
		{"fork pull request skips exempt checks", newMergeGateInputs(allTrue(nil), true), true},
	}
	with := func(in mergeGateInputs, job, result string) mergeGateInputs {
		in.results = maps.Clone(in.results)
		in.results[job] = result
		return in
	}
	results := []string{"success", "skipped", "failure", "cancelled", "neutral", "missing"}
	for _, pair := range mergeGatePairs {
		modes := map[string]mergeGateInputs{
			"selected":   newMergeGateInputs(allTrue(nil), false),
			"unselected": newMergeGateInputs(allTrue(map[string]string{pair.output: "false"}), false),
		}
		if pair.output == "pipeline" {
			modes["fork pull request unselected"] = newMergeGateInputs(allTrue(map[string]string{pair.output: "false"}), true)
		}
		if pair.forkExempt || pair.output == "pipeline" {
			modes["fork pull request"] = newMergeGateInputs(allTrue(nil), true)
		}
		for mode, consistent := range modes {
			mode = pair.skip + " pair " + mode
			cases = append(cases, gateCase{mode, consistent, true})
			opposite := with(consistent, pair.skip, consistent.results[pair.jobs[0]])
			for _, job := range pair.jobs {
				opposite = with(opposite, job, consistent.results[pair.skip])
			}
			cases = append(cases, gateCase{mode + "/opposite complementary pair", opposite, false})
			// Any other result on either side of the pair, including both
			// skipped or both successful, means the selected work did not run.
			for _, job := range append(slices.Clone(pair.jobs), pair.skip) {
				for _, result := range results {
					if result != consistent.results[job] {
						cases = append(cases, gateCase{mode + "/" + job + " " + result, with(consistent, job, result), false})
					}
				}
			}
		}
	}
	for _, output := range mergeGateCategories {
		cases = append(cases, gateCase{"unknown " + output + " classification", newMergeGateInputs(allTrue(map[string]string{output: ""}), false), false})
	}
	for _, result := range []string{"failure", "cancelled", "skipped"} {
		in := newMergeGateInputs(allTrue(nil), false)
		in.checkPaths = result
		cases = append(cases, gateCase{"classifier " + result, in, false})
	}
	cases = append(cases, gateCase{"unclassified dependency", with(newMergeGateInputs(allTrue(nil), false), "new-check", "success"), false})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			output, code := runMergeGateStep(t, step, t.TempDir(), tc.in.env(t))
			if (code == 0) != tc.wantSuccess {
				t.Fatalf("gate exit %d, want success=%t:\n%s", code, tc.wantSuccess, output)
			}
		})
	}
	for _, env := range []string{"FORK_PULL_REQUEST="} {
		t.Run("unknown event "+strings.TrimSuffix(env, "="), func(t *testing.T) {
			t.Parallel()
			output, code := runMergeGateStep(t, step, t.TempDir(), append(newMergeGateInputs(allTrue(nil), false).env(t), env))
			if code == 0 {
				t.Fatalf("gate accepted an unknown event origin:\n%s", output)
			}
		})
	}
}

// The real job `if:` conditions and the gate's event predicates are evaluated
// together for every event origin, so a job condition that drifts from the
// gate's pair table fails the gate. jq evaluates the expressions after
// substituting the known contexts; any other context or function errors.
func TestMergeGateJobConditionsMatchGate(t *testing.T) {
	jobs := readMergeGateJobs(t)
	step := jobs["gate"].Steps[0]
	events := []struct {
		name, eventName, fork string
	}{
		{"push", `"push"`, "null"},
		{"merge group", `"merge_group"`, "null"},
		{"manual dispatch", `"workflow_dispatch"`, "null"},
		{"same-repository pull request", `"pull_request"`, "false"},
		{"fork pull request", `"pull_request"`, "true"},
	}
	for _, event := range events {
		selections := []map[string]string{{}}
		for _, output := range mergeGateCategories {
			selections = append(selections, map[string]string{output: "false"})
		}
		for _, overrides := range selections {
			outputs := map[string]string{}
			replacements := []string{
				"github.event.pull_request.head.repo.fork", event.fork,
				"github.event_name", event.eventName,
				"&&", " and ", "||", " or ", "'", `"`,
			}
			for _, output := range mergeGateCategories {
				outputs[output] = "true"
				if value, ok := overrides[output]; ok {
					outputs[output] = value
				}
				replacements = append(replacements, "needs.check-paths.outputs."+output, `"`+outputs[output]+`"`)
			}
			evaluate := strings.NewReplacer(replacements...)
			expressions := map[string]string{}
			for name, job := range jobs {
				if name != "check-paths" && name != "gate" {
					expressions[name] = job.If
				}
			}
			for _, name := range []string{"FORK_PULL_REQUEST"} {
				expressions[name] = strings.TrimSuffix(strings.TrimPrefix(step.Env[name], "${{ "), " }}")
			}
			var program []string
			for _, name := range slices.Sorted(maps.Keys(expressions)) {
				program = append(program, fmt.Sprintf("%q: (%s)", name, evaluate.Replace(expressions[name])))
			}
			t.Run(fmt.Sprintf("%s %v", event.name, overrides), func(t *testing.T) {
				t.Parallel()
				raw, err := exec.CommandContext(t.Context(), "jq", "-cn", "{"+strings.Join(program, ", ")+"}").Output()
				if err != nil {
					t.Fatalf("job conditions must use only known contexts and operators: %v\n%s", err, program)
				}
				var selected map[string]bool
				if err := json.Unmarshal(raw, &selected); err != nil {
					t.Fatal(err)
				}
				if event.name == "merge group" && len(overrides) == 0 {
					expected := newMergeGateInputs(outputs, false)
					for name, result := range expected.results {
						if run, ok := selected[name]; !ok || run != (result == "success") {
							t.Fatalf("merge group job %s must have result %s, selected=%v (present=%v)", name, result, run, ok)
						}
					}
				}
				in := mergeGateInputs{checkPaths: "success", outputs: outputs, results: map[string]string{}}
				env := []string{}
				for name, run := range selected {
					switch {
					case name == "FORK_PULL_REQUEST":
						env = append(env, fmt.Sprintf("%s=%t", name, run))
					case run:
						in.results[name] = "success"
					default:
						in.results[name] = "skipped"
					}
				}
				output, code := runMergeGateStep(t, step, t.TempDir(), append(in.env(t), env...))
				if code != 0 {
					t.Fatalf("job conditions disagree with the gate (selected %v):\n%s", selected, output)
				}
			})
		}
	}
}

func TestMergeGateTestMatrix(t *testing.T) {
	jobs := readMergeGateJobs(t)
	producer, tests := jobs["check-paths"], jobs["tests"]
	if producer.Outputs["test-matrix"] != "${{ steps.test-matrix.outputs.matrix }}" {
		t.Fatal("check-paths must expose the matrix producer's output")
	}
	if !slices.Contains(tests.Needs, "check-paths") ||
		tests.Strategy.Matrix != "${{ fromJSON(needs.check-paths.outputs.test-matrix) }}" {
		t.Fatal("test strategy must consume the complete producer matrix")
	}
	if tests.Strategy.FailFast == nil || *tests.Strategy.FailFast {
		t.Fatal("test matrix must explicitly disable fail-fast to retain every shard's diagnostics")
	}
	step := mergeGateStepByID(t, producer, "test-matrix")
	const matrix = `{"include":[{"group":"factory","index":2}]}`
	for _, tc := range []struct {
		name      string
		exit      string
		buildExit string
		code      int
	}{
		{"success", "0", "0", 0},
		{"producer failure", "23", "0", 23},
		{"build failure", "0", "29", 29},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			fake := `#!/bin/sh
[ "$*" = "build -o $RUNNER_TEMP/ci-test-shard ./internal/citestshard" ] || exit 99
[ "$FAKE_BUILD_EXIT" = 0 ] || exit "$FAKE_BUILD_EXIT"
cat > "$RUNNER_TEMP/ci-test-shard" <<'SCRIPT'
#!/bin/sh
[ "$*" = '--matrix' ] || exit 99
printf '%s\n' "$FAKE_MATRIX"
exit "$FAKE_EXIT"
SCRIPT
chmod +x "$RUNNER_TEMP/ci-test-shard"
`
			if err := os.WriteFile(filepath.Join(root, "go"), []byte(fake), 0o700); err != nil {
				t.Fatal(err)
			}
			outputPath := filepath.Join(root, "outputs")
			output, code := runMergeGateStep(t, step, root, []string{
				"GITHUB_OUTPUT=" + outputPath, "RUNNER_TEMP=" + root, "FAKE_MATRIX=" + matrix, "FAKE_EXIT=" + tc.exit, "FAKE_BUILD_EXIT=" + tc.buildExit,
			})
			if code != tc.code {
				t.Fatalf("matrix step exited %d, want %d: %s", code, tc.code, output)
			}
			raw, err := os.ReadFile(outputPath)
			if tc.code != 0 {
				if !os.IsNotExist(err) {
					t.Fatalf("failed producer published a matrix: %s (read error: %v)", raw, err)
				}
				return
			}
			if err != nil || string(raw) != "matrix="+matrix+"\n" {
				t.Fatalf("matrix output changed: %s (read error: %v)", raw, err)
			}
		})
	}
}

func TestMergeGateShardPipeline(t *testing.T) {
	step := mergeGateStepByID(t, readMergeGateJobs(t)["tests"], "tests")
	if step.Shell != "bash" {
		t.Fatal("shard pipeline requires explicit bash to enable GitHub's pipefail behavior")
	}
	for name, want := range map[string]string{
		"TEST_SHARD_GROUP": "${{ matrix.group }}",
		"TEST_SHARD_INDEX": "${{ matrix.index }}",
		"TMPDIR":           "${{ runner.temp }}",
	} {
		if step.Env[name] != want {
			t.Fatalf("%s must bind to %s, got %q", name, want, step.Env[name])
		}
	}
	const diagnostic = `{"Action":"output","Package":"fixture","Output":"partial diagnostic\n"}` + "\n"
	for _, tc := range []struct {
		name string
		exit string
		code int
	}{
		{"success", "0", 0},
		{"shard failure", "23", 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			fake := `#!/bin/sh
[ "$#" -eq 1 ] && [ "$1" = test-shard ] || exit 99
[ "$TEST_SHARD_GROUP" = factory ] && [ "$TEST_SHARD_INDEX" = 2 ] || exit 99
[ "$TMPDIR" = "$RUNNER_TEMP" ] || exit 99
printf '%s' "$FAKE_DIAGNOSTIC"
exit "$FAKE_EXIT"
`
			if err := os.WriteFile(filepath.Join(root, "make"), []byte(fake), 0o700); err != nil {
				t.Fatal(err)
			}
			env := []string{"FAKE_DIAGNOSTIC=" + diagnostic, "FAKE_EXIT=" + tc.exit}
			for name, value := range step.Env {
				value = strings.NewReplacer("${{ matrix.group }}", "factory", "${{ matrix.index }}", "2", "${{ runner.temp }}", root).Replace(value)
				env = append(env, name+"="+value)
			}
			output, code := runMergeGateStep(t, step, root, env)
			if code != tc.code {
				t.Fatalf("shard pipeline exited %d, want %d: %s", code, tc.code, output)
			}
			raw, err := os.ReadFile(filepath.Join(root, "go-test.jsonl"))
			if err != nil || string(raw) != diagnostic || output != diagnostic {
				t.Fatalf("shard diagnostics lost: file=%q, output=%q, read error=%v", raw, output, err)
			}
		})
	}
}

func TestMergeGateLintInstaller(t *testing.T) {
	job := readMergeGateJobs(t)["lint"]
	installer := slices.IndexFunc(job.Steps, func(step mergeGateStep) bool {
		return step.Name == "Install checksum-pinned golangci-lint"
	})
	consumer := slices.IndexFunc(job.Steps, func(step mergeGateStep) bool {
		return strings.HasPrefix(step.Uses, "golangci/golangci-lint-action@")
	})
	if installer < 0 || consumer <= installer || job.Steps[consumer].With["install-mode"] != "none" {
		t.Fatal("lint action must consume the executable published by the verified installer")
	}
	const releaseChecksum = "ab90aeb7b066f92a33415b638a50fe5344bbb75a0d32ad30cc248d88f81032ab"
	const archiveFixture = "archive fixture"
	step := job.Steps[installer]
	if strings.Count(step.Run, releaseChecksum) != 1 {
		t.Fatal("installer must retain the reviewed release archive checksum")
	}
	fixtureChecksum := fmt.Sprintf("%x", sha256.Sum256([]byte(archiveFixture)))
	step.Run = strings.Replace(step.Run, releaseChecksum, fixtureChecksum, 1)
	var checksumTool string
	// Prefer the optional coreutils prefix over a platform-provided namesake.
	for _, name := range []string{"gsha256sum", "sha256sum"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		checksumTool = path
		break
	}
	if checksumTool == "" && runtime.GOOS == "linux" {
		t.Fatal("Linux installer contract requires sha256sum")
	}
	// Exercise --check --status with both matching and corrupt archive bytes;
	// GNU and uutils implementations must satisfy the same checksum contract.
	// The stub fallback remains limited to macOS without a checksum executable.
	// Only the test copy substitutes a synthetic hash; no release is downloaded.
	const stub = `#!/bin/sh
set -eu
tool=${0##*/}
printf '%s\n' "$tool" >> "$RUNNER_TEMP/installer-trace"
case "$tool" in
  curl)
    [ "$FAKE_FAILURE" != download ] || exit 23
    for archive in "$@"; do :; done
    printf '%s' "$ARCHIVE_FIXTURE" > "$archive"
    if [ "$FAKE_FAILURE" = checksum ]; then printf 'corrupt' >> "$archive"; fi
    ;;
  sha256sum)
    [ "$*" = '--check --status' ] || exit 99
    cat > "$RUNNER_TEMP/checksum-input"
    if [ -n "$REAL_SHA256SUM" ]; then
      "$REAL_SHA256SUM" "$@" < "$RUNNER_TEMP/checksum-input"
    else
      [ "$FAKE_FAILURE" != checksum ] || exit 1
    fi
    read -r checksum archive < "$RUNNER_TEMP/checksum-input"
    [ "$checksum" = "$FIXTURE_CHECKSUM" ] || exit 99
    [ -f "$archive" ] || exit 99
    printf '%s\n' "$archive" > "$RUNNER_TEMP/verified-archive"
    ;;
  tar)
    [ "$#" -eq 5 ] && [ "$1" = -xzf ] && [ "$3" = -C ] || exit 99
    IFS= read -r verified_archive < "$RUNNER_TEMP/verified-archive"
    [ "$2" = "$verified_archive" ] || exit 99
    [ "$5" = golangci-lint-2.14.0-linux-amd64/golangci-lint ] || exit 99
    mkdir -p "$4/${5%/*}"
    printf '#!/bin/sh\nexit 0\n' > "$4/$5"
    chmod 700 "$4/$5"
    ;;
  *) exit 99 ;;
esac
`
	for _, tc := range []struct {
		name, failure, trace string
		code                 int
	}{
		{"success", "", "curl\nsha256sum\ntar\n", 0},
		{"download failure", "download", "curl\n", 23},
		{"checksum mismatch", "checksum", "curl\nsha256sum\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, tool := range []string{"curl", "sha256sum", "tar"} {
				if err := os.WriteFile(filepath.Join(root, tool), []byte(stub), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			pathFile := filepath.Join(root, "github-path")
			if err := os.WriteFile(pathFile, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			output, code := runMergeGateStep(t, step, root, []string{
				"GITHUB_PATH=" + pathFile, "FAKE_FAILURE=" + tc.failure,
				"REAL_SHA256SUM=" + checksumTool, "FIXTURE_CHECKSUM=" + fixtureChecksum,
				"ARCHIVE_FIXTURE=" + archiveFixture,
			})
			if code != tc.code {
				t.Fatalf("installer exited %d, want %d: %s", code, tc.code, output)
			}
			trace, err := os.ReadFile(filepath.Join(root, "installer-trace"))
			if err != nil || string(trace) != tc.trace {
				t.Fatalf("unexpected installer operations: %q (read error: %v)", trace, err)
			}
			published, err := os.ReadFile(pathFile)
			if err != nil {
				t.Fatal(err)
			}
			if tc.code != 0 {
				if len(published) != 0 {
					t.Fatalf("failed installer published PATH: %q", published)
				}
				if tc.failure == "checksum" && !strings.Contains(output, "::error::golangci-lint checksum verification failed") {
					t.Fatalf("missing checksum failure annotation: %s", output)
				}
				return
			}
			path := strings.TrimSuffix(string(published), "\n")
			if !strings.HasPrefix(path, root+string(os.PathSeparator)) {
				t.Fatalf("lint executable must remain in runner temporary storage: %q", path)
			}
			info, err := os.Stat(filepath.Join(path, "golangci-lint"))
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
				t.Fatalf("published PATH does not contain an executable golangci-lint: %v", err)
			}
		})
	}
}

func mergeGateStepByID(t *testing.T, job mergeGateJob, id string) mergeGateStep {
	t.Helper()
	for _, step := range job.Steps {
		if step.ID == id {
			if step.Run == "" || step.If != "" || step.ContinueOnError != nil && step.ContinueOnError != false {
				t.Fatalf("step %s must run unconditionally and propagate failures", id)
			}
			return step
		}
	}
	t.Fatalf("missing step %s", id)
	return mergeGateStep{}
}

func runMergeGateStep(t *testing.T, step mergeGateStep, root string, env []string) (string, int) {
	t.Helper()
	script := filepath.Join(root, "step.sh")
	if err := os.WriteFile(script, []byte(step.Run), 0o600); err != nil {
		t.Fatal(err)
	}
	// GitHub's default Linux shell uses -e; explicit bash additionally enables
	// pipefail. Execute the declared script with the matching runner semantics.
	args := []string{"-e", script}
	switch step.Shell {
	case "":
	case "bash":
		args = []string{"--noprofile", "--norc", "-e", "-o", "pipefail", script}
	default:
		t.Fatalf("unsupported workflow shell %q", step.Shell)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", args...)
	command.Dir = root
	command.Env = append([]string{"PATH=" + root + string(os.PathListSeparator) + os.Getenv("PATH"), "RUNNER_TEMP=" + root}, env...)
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("workflow step exceeded deadline: %v", ctx.Err())
	}
	if err != nil {
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			t.Fatal(err)
		}
		return string(output), exitError.ExitCode()
	}
	return string(output), 0
}
