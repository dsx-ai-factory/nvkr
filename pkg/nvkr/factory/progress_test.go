// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
)

func toolSiblingProgressPlan() *Plan {
	return &Plan{Definition: authored.Definition{Outputs: []authored.DefinitionOutput{{Name: "images"}, {Name: "cli", Platform: "linux/amd64"}}},
		LifecycleOutputs: []LifecycleOutputPlan{
			{Name: "images", Kind: "oci", ArtifactID: "index", ImageIndex: &ImageIndexPlan{Children: []ImageIndexChildPlan{{BuildTarget: "images/linux/amd64"}, {BuildTarget: "images/linux/arm64"}}}},
			{Name: "cli", Kind: "executable", ArtifactID: "cli-payload"},
		}, Graph: ArtifactGraph{Nodes: []Node{
			{ID: "tool", Kind: NodeAcquire, Outputs: []string{"tool-payload"}},
			{ID: "amd64", Kind: NodeBuild, BuildTarget: "images/linux/amd64", Inputs: []string{"tool-payload"}, Outputs: []string{"amd64-payload"}},
			{ID: "arm64", Kind: NodeBuild, BuildTarget: "images/linux/arm64", Inputs: []string{"tool-payload"}, Outputs: []string{"arm64-payload"}},
			{ID: "index", Kind: NodePackage, Inputs: []string{"amd64-payload", "arm64-payload"}, Outputs: []string{"index"}},
			{ID: "cli", Kind: NodeBuild, BuildTarget: "cli", Inputs: []string{"tool-payload"}, Outputs: []string{"cli-payload"}},
			{ID: "publish-cli", Kind: NodePublish, Inputs: []string{"cli-payload", "tool-payload"}, Outputs: []string{"cli-reference"}},
			{ID: "assemble", Kind: NodeAssembleRelease, Inputs: []string{"index", "cli-reference"}},
		}, Artifacts: []Artifact{
			{ID: "tool-payload", Kind: "pipeline-tool", Producer: "tool"}, {ID: "amd64-payload", Producer: "amd64"},
			{ID: "arm64-payload", Producer: "arm64"}, {ID: "index", Producer: "index"}, {ID: "cli-payload", Producer: "cli"}, {ID: "cli-reference", Producer: "publish-cli"},
		}}}
}

func TestProgressProjectsIndexMembersWithoutSharedToolSiblingReuse(t *testing.T) {
	plan := toolSiblingProgressPlan()
	got := projectProgress(plan, "attempt", "digest")
	want := map[string][]string{"tool": {"cli", "images"}, "amd64": {"images"}, "arm64": {"images"}, "index": {"images"}, "cli": {"cli"}, "publish-cli": {"cli"}, "assemble": {"cli", "images"}}
	for _, operation := range got.Operations {
		if !slices.Equal(operation.Outputs, want[operation.ID]) {
			t.Fatalf("%s membership=%v want=%v", operation.ID, operation.Outputs, want[operation.ID])
		}
	}
	wantOutputOperations := map[string][]string{
		"images": {"amd64", "arm64", "assemble", "index", "tool"},
		"cli":    {"assemble", "cli", "publish-cli", "tool"},
	}
	for _, output := range got.Outputs {
		if !slices.Equal(output.Operations, wantOutputOperations[output.Name]) {
			t.Fatalf("%s operations=%v want=%v", output.Name, output.Operations, wantOutputOperations[output.Name])
		}
		wantPlatform := "linux/amd64"
		if output.Name == "images" {
			wantPlatform = "aggregate"
		}
		if output.Platform != wantPlatform {
			t.Fatalf("%s platform=%q want=%q", output.Name, output.Platform, wantPlatform)
		}
	}
	slices.Reverse(plan.Graph.Nodes)
	if reordered := projectProgress(plan, "attempt", "digest"); !reflect.DeepEqual(reordered, got) {
		t.Fatal("graph iteration order changed the projected snapshot")
	}
	if got.Mode != "inspection" || got.Phase != "plan" || !got.StartedAt.IsZero() {
		t.Fatalf("static Plan claimed execution: %+v", got)
	}
}

func TestLoadProgressPackedAdmission(t *testing.T) {
	plan := githubTestPlan(t)
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	valid := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(valid, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "invalid.json")
	plan.SchemaVersion = "invalid"
	bad, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(invalid, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	alternate := filepath.Join(dir, "alternate.json")
	if err := os.WriteFile(alternate, append([]byte(" "), bad...), 0o600); err != nil {
		t.Fatal(err)
	}
	oversized := filepath.Join(dir, "oversized.json")
	if err := os.WriteFile(oversized, make([]byte, MaxPlanBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		path string
		code e.Code
		text string
	}{
		{"nil context", nil, valid, e.CodeUsage, ""},
		{"missing", t.Context(), filepath.Join(dir, "missing"), e.CodePipelineDrift, ""},
		{"symlink", t.Context(), link, e.CodePipelineDrift, ""},
		{"schema", t.Context(), invalid, e.CodeInvalidCatalog, ""},
		{"alternate bytes before schema", t.Context(), alternate, e.CodePipelineDrift, ""},
		{"packed size bound", t.Context(), oversized, e.CodePipelineDrift, "exceeds its size bound"},
		{"canceled valid", canceled, valid, e.CodeTimeout, ""},
		{"canceled missing", canceled, filepath.Join(dir, "missing"), e.CodeTimeout, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			monitor, err := LoadProgress(tc.ctx, tc.path)
			assertFactoryErrorCode(t, err, tc.code)
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("diagnostic %q lacks %q", err, tc.text)
			}
			if monitor != nil {
				t.Fatal("rejected Plan yielded monitor")
			}
		})
	}
}

func TestNewProgressValidatesPlanAndRetainsExactRows(t *testing.T) {
	_, err := NewProgress(nil, "")
	assertFactoryErrorCode(t, err, e.CodeUsage)
	plan := githubTestPlan(t)
	m, err := NewProgress(plan, "attempt")
	if err != nil {
		t.Fatal(err)
	}
	got := m.Snapshot()
	if len(got.Operations) != len(plan.Graph.Nodes) || len(got.Outputs) != len(plan.LifecycleOutputs) {
		t.Fatal("projection omitted admitted rows")
	}
	plan.SchemaVersion = "invalid"
	_, err = NewProgress(plan, "attempt")
	assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
}

func TestProgressSourceOwnsProjectionInputs(t *testing.T) {
	for _, source := range []*ProgressSource{nil, {}} {
		_, err := source.PlanDigest()
		assertFactoryErrorCode(t, err, e.CodeUsage)
		_, err = source.NewPreparedProgress("attempt", TierStaticUnqualified.String())
		assertFactoryErrorCode(t, err, e.CodeUsage)
	}
	_, err := NewProgressSource(nil)
	assertFactoryErrorCode(t, err, e.CodeUsage)
	plan := githubTestPlan(t)
	raw, err := NewProgress(plan, "attempt")
	if err != nil {
		t.Fatal(err)
	}
	source, err := NewProgressSource(plan)
	if err != nil {
		t.Fatal(err)
	}
	monitor, err := source.NewPreparedProgress("attempt", TierStaticUnqualified.String())
	if err != nil {
		t.Fatal(err)
	}
	want := raw.Snapshot()
	want.Lane = TierStaticUnqualified.String()
	if got := monitor.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("projection differs: %+v", got)
	}
	plan.GeneratorVersion = "different-generator"
	changed, err := NewProgressSource(plan)
	if err != nil {
		t.Fatal(err)
	}
	originalDigest, err := source.PlanDigest()
	if err != nil {
		t.Fatal(err)
	}
	changedDigest, err := changed.PlanDigest()
	if err != nil || changedDigest == originalDigest {
		t.Fatalf("valid generator change did not change identity: %v", err)
	}
	for i := range plan.Graph.Nodes {
		if len(plan.Graph.Nodes[i].Inputs) > 0 {
			plan.Graph.Nodes[i].Inputs[0] = "missing"
			break
		}
	}
	plan.LifecycleOutputs[0].Name = "changed"
	again, err := source.NewPreparedProgress("attempt", TierStaticUnqualified.String())
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatal("source aliases mutated Plan")
	}
	_, sourceErr := NewProgressSource(plan)
	_, rawErr := NewProgress(plan, "attempt")
	var sourceCode, rawCode *e.Error
	if !errors.As(sourceErr, &sourceCode) || !errors.As(rawErr, &rawCode) || sourceCode.Code != e.CodeUnverifiedRef || rawCode.Code != e.CodeUnverifiedRef {
		t.Fatalf("raw and source admission differ: %v / %v", rawErr, sourceErr)
	}
}

func TestProgressSourceConcurrentIndependentMonitors(t *testing.T) {
	plan := githubTestPlan(t)
	source, err := NewProgressSource(plan)
	if err != nil {
		t.Fatal(err)
	}
	const count = 16
	monitors := make([]*progress.Monitor, count)
	var group sync.WaitGroup
	for i := range monitors {
		group.Go(func() {
			monitor, err := source.NewPreparedProgress("attempt", TierStaticUnqualified.String())
			if err != nil {
				t.Error(err)
				return
			}
			monitors[i] = monitor
		})
	}
	group.Wait()
	for i, monitor := range monitors {
		if monitor == nil {
			t.Fatal("missing monitor")
		}
		if i > 0 && monitor.Updates() == monitors[0].Updates() {
			t.Fatal("monitors share wake channels")
		}
		if !reflect.DeepEqual(monitor.Snapshot(), monitors[0].Snapshot()) {
			t.Fatal("open projections differ")
		}
	}
	snapshot := monitors[0].Snapshot()
	index := slices.IndexFunc(snapshot.Operations, func(operation progress.Operation) bool { return len(operation.Outputs) > 0 })
	if index < 0 {
		t.Fatal("fixture has no operation with outputs")
	}
	original := snapshot.Operations[index].Outputs[0]
	snapshot.Operations[index].Outputs[0] = "mutated"
	if got := monitors[0].Snapshot().Operations[index].Outputs[0]; got != original {
		t.Fatalf("snapshot aliases monitor: output %q want %q", got, original)
	}
	monitors[0].Start("local")
	if monitors[1].Snapshot().Mode != "inspection" {
		t.Fatal("monitor update reached sibling")
	}
}

func TestProgressSourceProjectionMatchesRawPlan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plan  func(*testing.T) *Plan
		valid bool
	}{
		{"github", githubTestPlan, true},
		{"image index", imageIndexTestPlan, true},
		{"tool sibling", func(*testing.T) *Plan { return toolSiblingProgressPlan() }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := tc.plan(t)
			want := projectProgress(plan, "attempt", "digest")
			detached := detachProgressPlan(plan)
			if got := projectProgress(detached, "attempt", "digest"); !reflect.DeepEqual(got, want) {
				t.Fatalf("detached inputs change projection:\n got %+v\nwant %+v", got, want)
			}
			// Source inputs must not share node Outputs with the caller's Plan.
			for i := range plan.Graph.Nodes {
				for j := range plan.Graph.Nodes[i].Outputs {
					plan.Graph.Nodes[i].Outputs[j] = "mutated"
				}
			}
			if got := projectProgress(detached, "attempt", "digest"); !reflect.DeepEqual(got, want) {
				t.Fatal("detached inputs alias node Outputs of the mutated Plan")
			}
			plan = tc.plan(t)
			if !tc.valid {
				return
			}
			raw, err := NewProgress(plan, "attempt")
			if err != nil {
				t.Fatal(err)
			}
			source, err := NewProgressSource(plan)
			if err != nil {
				t.Fatal(err)
			}
			monitor, err := source.NewPreparedProgress("attempt", plan.Qualification.String())
			if err != nil {
				t.Fatal(err)
			}
			if got, want := monitor.Snapshot(), raw.Snapshot(); !reflect.DeepEqual(got, want) {
				t.Fatalf("source projection differs:\n got %+v\nwant %+v", got, want)
			}
			for i := range plan.Graph.Nodes {
				for j := range plan.Graph.Nodes[i].Outputs {
					plan.Graph.Nodes[i].Outputs[j] = "mutated"
				}
			}
			again, err := source.NewPreparedProgress("attempt", plan.Qualification.String())
			if err != nil {
				t.Fatal(err)
			}
			if got, want := again.Snapshot(), raw.Snapshot(); !reflect.DeepEqual(got, want) {
				t.Fatal("source aliases node Outputs of the mutated Plan")
			}
		})
	}
}

func TestProgressSourceLaneComesFromCaller(t *testing.T) {
	source, err := NewProgressSource(githubTestPlan(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, lane := range []string{TierStaticUnqualified.String(), "caller-lane"} {
		monitor, err := source.NewPreparedProgress("attempt", lane)
		if err != nil {
			t.Fatal(err)
		}
		if got := monitor.Snapshot().Lane; got != lane {
			t.Fatalf("lane %q want %q", got, lane)
		}
	}
}

func TestProgressSourceRejectsInvalidGraph(t *testing.T) {
	plan := githubTestPlan(t)
	plan.Graph.Nodes[0].Inputs = append(plan.Graph.Nodes[0].Inputs, "zz-missing")
	slices.Sort(plan.Graph.Nodes[0].Inputs)
	_, err := NewProgressSource(plan)
	assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
	_, err = NewProgress(plan, "attempt")
	assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
}

func TestProgressSourceOwnsIndexChildren(t *testing.T) {
	plan := imageIndexTestPlan(t)
	source, err := NewProgressSource(plan)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := NewProgress(plan, "attempt")
	if err != nil {
		t.Fatal(err)
	}
	want := raw.Snapshot()
	want.Lane = TierStaticUnqualified.String()
	var changed bool
	var retained string
	for i := range plan.LifecycleOutputs {
		index := plan.LifecycleOutputs[i].ImageIndex
		if index != nil && len(index.Children) > 0 {
			retained = source.plan.LifecycleOutputs[i].ImageIndex.Children[0].BuildTarget
			index.Children[0].BuildTarget = "invalid"
			if source.plan.LifecycleOutputs[i].ImageIndex.Children[0].BuildTarget != retained {
				t.Fatal("source aliases mutated index child")
			}
			changed = true
			break
		}
	}
	if !changed {
		t.Fatal("fixture has no index child")
	}
	monitor, err := source.NewPreparedProgress("attempt", TierStaticUnqualified.String())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(monitor.Snapshot(), want) {
		t.Fatal("source aliases mutated index child")
	}
	if _, err := NewProgressSource(plan); err == nil {
		t.Fatal("new source accepted mutated index child")
	}
}

func TestLocalProgressPreservesSchedulerResult(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "causal failure"}[fail], func(t *testing.T) {
			t.Chdir(t.TempDir())
			plan := githubTestPlan(t)
			m, err := NewProgress(plan, "attempt")
			if err != nil {
				t.Fatal(err)
			}
			m.Start("local")
			cause := e.New(e.CodeVerifyFailed, "private provider cause")
			deps := localRunDeps{prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil }, executeNode: func(_ context.Context, _ *Plan, node Node, _ LocalRunOptions, _ map[string]string) error {
				for _, operation := range m.Snapshot().Operations {
					if operation.ID == node.ID && operation.State != "running" {
						t.Errorf("executing node absent running state: %+v", operation)
					}
				}
				if fail && node.Kind == NodeFetch {
					return cause
				}
				return nil
			}}
			result, err := runLocal(t.Context(), plan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/progress", Jobs: 2, Progress: m}), deps)
			if fail {
				assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
				if !errors.Is(err, cause) {
					t.Fatal("progress changed causal error")
				}
			} else if err != nil || result == nil {
				t.Fatalf("progress changed successful result: %v", err)
			}
			for _, operation := range m.Snapshot().Operations {
				if operation.State == "running" {
					t.Fatal("operation returned without terminal state")
				}
			}
		})
	}
}

func BenchmarkProgressCheckedInPlan(b *testing.B) {
	plan, err := LoadPlanContext(b.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		b.Fatal(err)
	}
	digest, err := plan.Digest()
	if err != nil {
		b.Fatal(err)
	}
	b.Run("projection", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = projectProgress(plan, "benchmark", digest)
		}
	})
	b.Run("monitor", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := NewProgress(plan, "benchmark"); err != nil {
				b.Fatal(err)
			}
		}
	})
}
