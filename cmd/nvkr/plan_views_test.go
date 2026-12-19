// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/planview"
)

func TestRunPlanTUIProgressRoutes(t *testing.T) {
	lifecycleCommandRepo(t)
	tree := ".github/nvkr-run-nvke/plan.json"
	plan, err := factory.LoadPlanContext(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	packed := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(packed, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		flags []string
		plan  *factory.Plan
	}{
		{"tree", []string{"--plan", tree}, plan},
		{"packed", []string{"--plan", packed}, plan},
		{"plain", []string{"--definition", "docs/examples/nvke-tutorial/definition-amd64.yaml", "--environment", "docs/examples/nvke-tutorial/environment-local-amd64.yaml"}, nil},
		{"composite", []string{"--definition", "inputs/definitions/nvke/nvke.composite.yaml", "--environment", "inputs/environments/github-development.yaml"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantPlan := tc.plan
			if wantPlan == nil {
				t.Chdir(nvkefixture.Root(t))
				var err error
				wantPlan, err = lifecycle.CompileFiles(t.Context(), tc.flags[1], tc.flags[3], factoryGeneratorVersion())
				if err != nil {
					t.Fatal(err)
				}
			}
			want, err := factory.NewProgress(wantPlan, "")
			if err != nil {
				t.Fatal(err)
			}
			shown := false
			app := newApp()
			app.Metadata = map[string]interface{}{commandPresentationServicesKey: runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(_ context.Context, options runpresenter.Options, source runSnapshotSource, work func(context.Context) error) runpresenter.Result {
				shown = true
				if work != nil || options.Live || !reflect.DeepEqual(source.Snapshot(), want.Snapshot()) {
					t.Error("TUI projection differs from admitted Plan")
				}
				return runpresenter.Result{}
			}}}
			args := append([]string{"nvkr", "run", "plan"}, tc.flags...)
			args = append(args, "--ui=tui")
			out, err := runCLIWithCapturedStdout(t, app, args...)
			if err != nil || !shown || len(out) != 0 {
				t.Fatalf("show=%v output=%q error=%v", shown, out, err)
			}
		})
	}
}

func TestRunPlanTUIRejectsBeforePresenter(t *testing.T) {
	lifecycleCommandRepo(t)
	plan, err := factory.LoadPlanContext(t.Context(), ".github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	validBytes, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.SchemaVersion = "invalid"
	invalidBytes, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(valid, validBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(invalid, invalidBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	alternate := filepath.Join(dir, "alternate.json")
	if err := os.WriteFile(alternate, append([]byte(" "), invalidBytes...), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(invalid, link); err != nil {
		t.Fatal(err)
	}
	treeBytes, err := os.ReadFile(".github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(dir, ".github/nvkr-run-nvke/plan.json")
	if err := os.MkdirAll(filepath.Dir(tree), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tree, treeBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		flags []string
		code  e.Code
	}{
		{"mixed missing", []string{"--plan", "missing", "--definition", "missing"}, e.CodeUsage},
		{"missing plan", []string{"--plan", "missing"}, e.CodePipelineDrift},
		{"missing authored pair", []string{"--definition", "missing"}, e.CodeUsage},
		{"positional before read", []string{"--plan", "missing", "extra"}, e.CodeUsage},
		{"invalid packed schema", []string{"--plan", invalid}, e.CodeInvalidCatalog},
		{"alternate bytes precede schema", []string{"--plan", alternate}, e.CodePipelineDrift},
		{"symlink packed", []string{"--plan", link}, e.CodePipelineDrift},
		{"tree missing manifest", []string{"--plan", tree}, e.CodePipelineDrift},
		{"missing authored definition", []string{"--definition", "missing", "--environment", "missing"}, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shown := false
			app := newApp()
			app.Metadata = map[string]interface{}{commandPresentationServicesKey: runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(context.Context, runpresenter.Options, runSnapshotSource, func(context.Context) error) runpresenter.Result {
				shown = true
				return runpresenter.Result{}
			}}}
			args := append([]string{"nvkr", "run", "plan", "--ui=tui"}, tc.flags...)
			out, err := runCLIWithCapturedStdout(t, app, args...)
			assertLifecycleCommandCode(t, err, tc.code)
			if shown || len(out) != 0 {
				t.Fatalf("failed admission showed output: shown=%v output=%q", shown, out)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	app := newApp()
	shown := false
	app.Metadata = map[string]interface{}{commandPresentationServicesKey: runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(context.Context, runpresenter.Options, runSnapshotSource, func(context.Context) error) runpresenter.Result {
		shown = true
		return runpresenter.Result{}
	}}}
	err = app.RunContext(ctx, []string{"nvkr", "run", "plan", "--plan", valid, "--ui=tui"})
	assertLifecycleCommandCode(t, err, e.CodeTimeout)
	if shown {
		t.Fatal("canceled admission reached presenter")
	}
}

func TestRunPlanTUIPreservesPresenterErrors(t *testing.T) {
	lifecycleCommandRepo(t)
	work := e.New(e.CodeVerifyFailed, "work failure")
	presentation := errors.New("presentation failure")
	app := newApp()
	app.Metadata = map[string]interface{}{commandPresentationServicesKey: runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(_ context.Context, _ runpresenter.Options, _ runSnapshotSource, callback func(context.Context) error) runpresenter.Result {
		if callback != nil {
			t.Fatal("inspection presenter received work")
		}
		return runpresenter.Result{WorkErr: work, PresentationErr: presentation}
	}}}
	out, err := runCLIWithCapturedStdout(t, app, "nvkr", "run", "plan", "--plan", ".github/nvkr-run-nvke/plan.json", "--ui=tui")
	assertLifecycleCommandCode(t, err, e.CodeVerifyFailed)
	if !errors.Is(err, work) || !errors.Is(err, presentation) || len(out) != 0 {
		t.Fatalf("presenter errors lost: output=%q error=%v", out, err)
	}
}

func TestRunPlanTUICompositeRefusesEnvironmentBeforeMissingMembers(t *testing.T) {
	lifecycleCommandRepo(t)
	composite, err := os.ReadFile("inputs/definitions/nvke/nvke.composite.yaml")
	if err != nil {
		t.Fatal(err)
	}
	environment, err := os.ReadFile("inputs/environments/github-development.yaml")
	if err != nil {
		t.Fatal(err)
	}
	environment = []byte(strings.Replace(string(environment), "apiVersion: nvkr.dev/environment/v1", "apiVersion: invalid.example/environment/v1", 1))
	t.Chdir(t.TempDir())
	if err := os.WriteFile("composite.yaml", composite, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("environment.yaml", environment, 0o600); err != nil {
		t.Fatal(err)
	}
	shown := false
	app := newApp()
	app.Metadata = map[string]interface{}{commandPresentationServicesKey: runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(context.Context, runpresenter.Options, runSnapshotSource, func(context.Context) error) runpresenter.Result {
		shown = true
		return runpresenter.Result{}
	}}}
	out, err := runCLIWithCapturedStdout(t, app, "nvkr", "run", "plan", "--definition", "composite.yaml", "--environment", "environment.yaml", "--ui=tui")
	assertLifecycleCommandCode(t, err, e.CodeInvalidCatalog)
	if !strings.Contains(err.Error(), "environment has unsupported apiVersion") {
		t.Fatalf("wrong environment rejection: %v", err)
	}
	if shown || len(out) != 0 {
		t.Fatalf("refused input showed output: shown=%v output=%q", shown, out)
	}
}

func TestFactoryPlanDigestUsesRetainedIdentity(t *testing.T) {
	lifecycleCommandRepo(t)
	path := ".github/nvkr-run-nvke/plan.json"
	plan, err := factory.LoadPlanContext(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := plan.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	output, err := invokeLifecycleCLI(t, "factory", "plan-digest", "--plan", path)
	if err != nil || strings.TrimSpace(output) != want {
		t.Fatalf("typed Plan identity: %q, %v; want %s", output, err, want)
	}
}

func TestRunPlanFileViewsRetainCanonicalBytes(t *testing.T) {
	lifecycleCommandRepo(t)
	path := ".github/nvkr-run-nvke/plan.json"
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := factory.LoadPlanContext(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		flags []string
	}{{"canonical", []string{"--format=json"}}, {"legacy canonical", []string{"--json"}}, {"pretty", []string{"--pretty"}}, {"text", nil}} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"run", "plan", "--plan", path}, test.flags...)
			output, err := invokeLifecycleCLI(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(test.name, "canonical") && !bytes.Equal([]byte(output), packed) {
				t.Fatal("canonical CLI output is not exact reconstructed Plan bytes")
			}
			if test.name == "pretty" {
				var plan factory.Plan
				if err := json.Unmarshal([]byte(output), &plan); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(output, "\n  ") {
					t.Fatal("pretty did not indent")
				}
				if canonical.UnmarshalExact([]byte(output), &plan) == nil {
					t.Fatal("pretty display became executable Plan input")
				}
			}
			if test.name == "text" && !strings.Contains(output, "Artifact operations") {
				t.Fatal("no readable operations")
			}
		})
	}
	unchanged, _ := os.ReadFile(path)
	if !bytes.Equal(unchanged, original) {
		t.Fatal("inspection modified generated Plan")
	}
}

func TestRunGraphFormats(t *testing.T) {
	lifecycleCommandRepo(t)
	for _, format := range []string{"json", "dot", "mermaid"} {
		t.Run(format, func(t *testing.T) {
			output, err := invokeLifecycleCLI(t, "run", "graph", "--plan", ".github/nvkr-run-nvke/plan.json", "--format", format)
			if err != nil {
				t.Fatal(err)
			}
			if format == "json" {
				var graph planview.Graph
				if err := json.Unmarshal([]byte(output), &graph); err != nil {
					t.Fatal(err)
				}
				if len(graph.Vertices) == 0 || len(graph.Edges) == 0 || graph.View != "complete" {
					t.Fatal("missing complete graph")
				}
			} else if !strings.Contains(output, "controller-chart") {
				t.Fatal("graph missing required output")
			}
		})
	}
}

func TestRunGraphOutputFocusIsSmallerAndMarked(t *testing.T) {
	lifecycleCommandRepo(t)
	decode := func(args ...string) planview.Graph {
		t.Helper()
		output, err := invokeLifecycleCLI(t, append([]string{"run", "graph", "--plan", ".github/nvkr-run-nvke/plan.json", "--format", "json"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		var graph planview.Graph
		if err := json.Unmarshal([]byte(output), &graph); err != nil {
			t.Fatal(err)
		}
		return graph
	}
	full, focused := decode(), decode("--output", "controller-chart")
	if focused.Output != "controller-chart" || focused.PlanDigest != full.PlanDigest || len(focused.Vertices) == 0 || len(focused.Vertices) >= len(full.Vertices) || len(focused.Edges) >= len(full.Edges) {
		t.Fatalf("focus did not narrow the graph: %d/%d vertices, %d/%d edges", len(focused.Vertices), len(full.Vertices), len(focused.Edges), len(full.Edges))
	}
	for _, vertex := range focused.Vertices {
		if vertex.Key == "output/nvkectl" {
			t.Fatal("unrelated output kept")
		}
	}
}

func TestRunDiffCountsAllChangesAndSupportsExitStatus(t *testing.T) {
	lifecycleCommandRepo(t)
	before := ".github/nvkr-run-nvke/plan.json"
	p, err := factory.LoadPlanContext(t.Context(), before)
	if err != nil {
		t.Fatal(err)
	}
	p.GeneratorVersion = "new-generator"
	raw, err := canonical.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	after := filepath.Join(t.TempDir(), "after.json")
	if err := os.WriteFile(after, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		flags []string
		after string
		code  e.Code
	}{{"summary", nil, after, ""}, {"details", []string{"--details"}, after, ""}, {"json", []string{"--format", "json"}, after, ""}, {"status", []string{"--exit-code"}, after, e.CodeDiff}, {"equal", []string{"--exit-code"}, before, ""}} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"run", "diff", "--before", before, "--after", test.after}, test.flags...)
			output, err := invokeLifecycleCLI(t, args...)
			if test.code != "" {
				assertLifecycleCommandCode(t, err, test.code)
			} else if err != nil {
				t.Fatal(err)
			}
			if test.name == "json" {
				var comparison planview.Comparison
				if err := json.Unmarshal([]byte(output), &comparison); err != nil {
					t.Fatal(err)
				}
				if len(comparison.Changes) != 1 || len(comparison.Builds) != 0 {
					t.Fatalf("unexpected changes: %+v", comparison)
				}
			} else if test.name == "equal" {
				if !strings.Contains(output, "No changes") {
					t.Fatal("missing equal report")
				}
			} else if !strings.Contains(output, "generatorVersion") || !strings.Contains(output, "0 changed/added/removed") {
				t.Fatalf("missing semantic cause: %s", output)
			}
		})
	}
}

func TestPlanViewCommandsRejectBeforeOutput(t *testing.T) {
	lifecycleCommandRepo(t)
	for _, test := range []struct {
		name string
		args []string
		code e.Code
	}{
		{"mixed inputs", []string{"run", "plan", "--plan", "missing", "--definition", "missing"}, e.CodeUsage},
		{"missing inputs", []string{"run", "plan"}, e.CodeUsage},
		{"extra arguments", []string{"run", "plan", "--plan", "missing", "argument"}, e.CodeUsage},
		{"bad graph view", []string{"run", "graph", "--plan", "missing", "--view", "unknown"}, e.CodeUsage},
		{"bad graph format", []string{"run", "graph", "--plan", "missing", "--format", "unknown"}, e.CodeUsage},
		{"unknown graph output", []string{"run", "graph", "--plan", ".github/nvkr-run-nvke/plan.json", "--output", "no-such-output"}, e.CodeUsage},
		{"empty graph output", []string{"run", "graph", "--plan", ".github/nvkr-run-nvke/plan.json", "--output", ""}, e.CodeUsage},
		{"bad diff format", []string{"run", "diff", "--before", "missing", "--after", "missing", "--format", "unknown"}, e.CodeUsage},
		{"JSON details before input", []string{"run", "diff", "--before", "missing", "--after", "missing", "--format", "json", "--details"}, e.CodeUsage},
		{"JSON details with valid plans", []string{"run", "diff", "--before", ".github/nvkr-run-nvke/plan.json", "--after", ".github/nvkr-run-nvke/plan.json", "--format", "json", "--details"}, e.CodeUsage},
		{"missing plan", []string{"run", "graph", "--plan", "missing"}, e.CodePipelineDrift},
		{"missing after", []string{"run", "diff", "--before", ".github/nvkr-run-nvke/plan.json", "--after", "missing"}, e.CodePipelineDrift},
	} {
		t.Run(test.name, func(t *testing.T) {
			output, err := invokeLifecycleCLI(t, test.args...)
			assertLifecycleCommandCode(t, err, test.code)
			if output != "" {
				t.Fatalf("failed command emitted partial result: %q", output)
			}
		})
	}
}
