// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	helperEnv     = "NVKR_VALIDATIONPLAN_CHILD_MODE"
	helperPIDFile = "NVKR_VALIDATIONPLAN_CHILD_PIDFILE"
)

// TestChildHelper is the child process of the tests below. It is not a test when
// the mode is unset.
func TestChildHelper(t *testing.T) {
	mode := os.Getenv(helperEnv)
	if mode == "" {
		t.Skip("runs only as a child process")
	}
	switch mode {
	case "garbage":
		fmt.Print("this is not json")
		os.Exit(0)
	case "big":
		chunk := strings.Repeat("x", 1<<20)
		for i := 0; i < 40; i++ {
			fmt.Print(chunk)
		}
		os.Exit(0)
	case "badcode":
		fmt.Print(`{"Code":"NVKR-E-NOT-A-CODE","Error":"made up"}`)
		os.Exit(0)
	case "crash":
		fmt.Fprint(os.Stderr, "boom")
		os.Exit(3)
	}
	planners := map[string]Planner{"fake": helperPlanner{mode: mode}}
	if err := ServeChild(context.Background(), os.Stdin, os.Stdout, planners); err != nil {
		fmt.Fprint(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

type helperPlanner struct{ mode string }

func (p helperPlanner) Plan(ctx context.Context, in Input) (Result, error) {
	switch p.mode {
	case "error":
		return Result{}, e.New(e.CodeAmbiguous, "two things matched %s", in.Config)
	case "sleep":
		if file := os.Getenv(helperPIDFile); file != "" {
			_ = os.WriteFile(file, []byte(fmt.Sprint(os.Getpid())), 0o600)
		}
		time.Sleep(time.Hour)
	}
	embedded, err := NewPlannerPlan("fake", map[string]string{"config": in.Config})
	if err != nil {
		return Result{}, err
	}
	target := runnable("fake", "e2e/a")
	target.Source.PlannerPlanDigest = embedded.Digest
	return Result{Targets: []Target{target}, Plans: []PlannerPlan{embedded}}, nil
}

func helperChild(t *testing.T, mode string) Child {
	t.Helper()
	t.Setenv(helperEnv, mode)
	return Child{
		Name:    "fake",
		Command: []string{os.Args[0], "-test.run=^TestChildHelper$"},
		Timeout: 30 * time.Second,
	}
}

func TestChildReturnsWhatThePlannerReturns(t *testing.T) {
	child := helperChild(t, "ok")
	in := Input{Release: Release{Reference: reference}, Config: "dir/planner.json", Root: "dir", Vars: map[string]string{"k": "<v&w>"}}
	got, err := child.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	want, err := helperPlanner{mode: "ok"}.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("the child returned %s, want %s", gotJSON, wantJSON)
	}
}

func TestChildKeepsAPlannersErrorCode(t *testing.T) {
	_, err := helperChild(t, "error").Plan(context.Background(), Input{Config: "c.json"})
	if err == nil || codeOf(t, err) != e.CodeAmbiguous || !strings.Contains(err.Error(), "two things matched c.json") {
		t.Fatalf("err = %v, want the planner's ambiguity error", err)
	}
}

func TestChildFailsClosed(t *testing.T) {
	tests := []struct {
		mode string
		want string
	}{
		{"garbage", "no usable result"},
		{"big", "wrote more than"},
		{"badcode", "made up"},
		{"crash", "boom"},
	}
	for _, tc := range tests {
		t.Run(tc.mode, func(t *testing.T) {
			result, err := helperChild(t, tc.mode).Plan(context.Background(), Input{})
			if err == nil || codeOf(t, err) != e.CodeInternal || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want an internal error mentioning %q", err, tc.want)
			}
			if len(result.Targets) != 0 || len(result.Plans) != 0 {
				t.Fatalf("a failure returned %+v", result)
			}
		})
	}
}

func TestChildRefusesAnUnusableCommand(t *testing.T) {
	for name, child := range map[string]Child{
		"no command": {Name: "fake"},
		"no planner": {Command: []string{"x"}},
	} {
		if _, err := child.Plan(context.Background(), Input{}); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Errorf("%s: err = %v, want a usage error", name, err)
		}
	}
	if _, err := (Child{Name: "fake", Command: []string{"x"}}).Plan(nil, Input{}); err == nil || codeOf(t, err) != e.CodeUsage { //nolint:staticcheck // a nil context is the case under test
		t.Errorf("a nil context: err = %v, want a usage error", err)
	}
}

func TestServeChildRefusesAPlannerThatIsNotBuiltIn(t *testing.T) {
	var out strings.Builder
	request := `{"Planner":"nonesuch","Input":{}}`
	if err := ServeChild(context.Background(), strings.NewReader(request), &out, map[string]Planner{}); err != nil {
		t.Fatal(err)
	}
	var response childResponse
	if err := json.Unmarshal([]byte(out.String()), &response); err != nil {
		t.Fatal(err)
	}
	if response.Code != e.CodeUnsupported || response.Result != nil {
		t.Fatalf("response = %+v, want an unsupported answer and no result", response)
	}
}

func TestServeChildRefusesAMalformedRequest(t *testing.T) {
	for name, request := range map[string]string{
		"not json":       "nope",
		"unknown field":  `{"Planner":"fake","Input":{},"Extra":1}`,
		"two documents":  `{"Planner":"fake","Input":{}}{"Planner":"fake","Input":{}}`,
		"empty request":  "",
		"trailing value": `{"Planner":"fake","Input":{}} 1`,
	} {
		var out strings.Builder
		err := ServeChild(context.Background(), strings.NewReader(request), &out, map[string]Planner{"fake": helperPlanner{mode: "ok"}})
		if err == nil || codeOf(t, err) != e.CodeUsage {
			t.Errorf("%s: err = %v, want a usage error", name, err)
		}
		if out.Len() != 0 {
			t.Errorf("%s: wrote %q for a request it refused", name, out.String())
		}
	}
}

// admittingPlanner records the files and values it was asked to admit.
type admittingPlanner struct {
	helperPlanner
	root, config string
	vars         map[string]string
	err          error
}

func (p *admittingPlanner) Admit(root, config string, vars map[string]string) error {
	p.root, p.config, p.vars = root, config, vars
	return p.err
}

func TestChildAdmitsThroughTheLocalPlannerWithoutAProcess(t *testing.T) {
	local := &admittingPlanner{}
	child := Child{Name: "fake", Command: []string{"/nonexistent"}, Local: local}
	if err := child.Admit("root", "root/fake/planner.json", map[string]string{"k": "v"}); err != nil {
		t.Fatal(err)
	}
	if local.root != "root" || local.config != "root/fake/planner.json" || local.vars["k"] != "v" {
		t.Fatalf("the local planner was asked to admit %q, %q, %v", local.root, local.config, local.vars)
	}
	local.err = e.New(e.CodeUsage, "malformed")
	if err := child.Admit("root", "c", nil); err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want the planner's refusal", err)
	}
	// A planner that checks nothing admits.
	if err := (Child{Name: "fake", Command: []string{"x"}, Local: helperPlanner{}}).Admit("r", "c", nil); err != nil {
		t.Fatalf("a planner with no admission step was refused: %v", err)
	}
}
