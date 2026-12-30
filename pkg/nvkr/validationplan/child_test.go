// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	helperEnv     = "NVKR_VALIDATIONPLAN_CHILD_MODE"
	helperPIDFile = "NVKR_VALIDATIONPLAN_CHILD_PIDFILE"

	// helperDescendantFile is where the helper writes the process id of a process
	// it started and left running.
	helperDescendantFile = "NVKR_VALIDATIONPLAN_CHILD_DESCENDANT"
)

// helperModeFlag selects the helper's mode on its command line, for a test that
// starts the child with the closed environment a real child gets.
var helperModeFlag = flag.String("nvkr.helpermode", "", "mode of the child helper process")

// TestChildHelper is the child process of the tests below. It is not a test when
// the mode is unset.
func TestChildHelper(t *testing.T) {
	mode := os.Getenv(helperEnv)
	if mode == "" {
		mode = *helperModeFlag
	}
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
	case "scratch":
		// Leave something in the temporary directory, as a planner that fetches a
		// source tree does, and then wait to be stopped.
		_ = os.WriteFile(os.TempDir()+"/left-behind", []byte("x"), 0o600)
		if file := os.Getenv(helperPIDFile); file != "" {
			_ = os.WriteFile(file, []byte(os.TempDir()), 0o600)
		}
		time.Sleep(time.Hour)
	case "descendant", "stubborn":
		// Start a process of its own, as NVKE's Git commands are, and leave it
		// running. A stubborn one ignores SIGTERM.
		script := "exec sleep 3600"
		if p.mode == "stubborn" {
			// The marker says the trap is in place, so a stop sent after it meets a
			// process that ignores SIGTERM.
			script = `trap '' TERM; echo $$ > "$1.tmp" && mv "$1.tmp" "$1"; exec sleep 3600`
		}
		descendantFile := os.Getenv(helperDescendantFile)
		descendant := exec.Command("sh", "-c", script, "sh", descendantFile)
		if err := descendant.Start(); err != nil {
			return Result{}, err
		}
		if p.mode != "stubborn" {
			_ = os.WriteFile(descendantFile, []byte(fmt.Sprint(descendant.Process.Pid)), 0o600)
		} else {
			for i := 0; i < 1000; i++ {
				if _, err := os.Stat(descendantFile); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		if file := os.Getenv(helperPIDFile); file != "" {
			_ = os.WriteFile(file, []byte(fmt.Sprint(os.Getpid())), 0o600)
		}
		time.Sleep(time.Hour)
	case "directory":
		// Report the working directory and the temporary directory.
		wd, err := os.Getwd()
		if err != nil {
			return Result{}, err
		}
		embedded, err := NewPlannerPlan("fake", map[string]string{"dir": wd, "tmp": os.TempDir()})
		if err != nil {
			return Result{}, err
		}
		target := runnable("fake", "e2e/a")
		target.Source.PlannerPlanDigest = embedded.Digest
		return Result{Targets: []Target{target}, Plans: []PlannerPlan{embedded}}, nil
	case "environment":
		// Report the names of the variables this process was started with.
		var names []string
		for _, field := range os.Environ() {
			name, _, _ := strings.Cut(field, "=")
			names = append(names, name)
		}
		sort.Strings(names)
		embedded, err := NewPlannerPlan("fake", map[string]string{"names": strings.Join(names, ",")})
		if err != nil {
			return Result{}, err
		}
		target := runnable("fake", "e2e/a")
		target.Source.PlannerPlanDigest = embedded.Digest
		return Result{Targets: []Target{target}, Plans: []PlannerPlan{embedded}}, nil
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

// helperChild is a child that runs this test binary as the planner. It starts with
// a closed environment, as a real child does, plus the mode it is to run in.
func helperChild(t *testing.T, mode string) Child {
	t.Helper()
	return Child{
		Env:     append(ChildEnvironment(os.Environ()), helperEnv+"="+mode),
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
	if err == nil || codeOf(t, err) != e.CodeAmbiguous || err.Error() != "[NVKR-E-AMBIGUOUS] two things matched c.json" {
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
	if _, err := (Child{Name: "fake", Command: []string{"x"}}).Plan(testutil.NilContext(), Input{}); err == nil || codeOf(t, err) != e.CodeUsage {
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
		"stray bracket":  `{"Planner":"fake","Input":{}}]`,
		"stray brace":    `{"Planner":"fake","Input":{}}}`,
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

// secretsAndGitVariables are variables that must never reach a planner's child.
var secretsAndGitVariables = map[string]string{
	"NVKR_REGISTRY_PASSWORD":           "registry-secret",
	"NVKR_GITHUB_TOKEN":                "github-secret",
	"NVKR_CI_STORAGE_TOKEN":            "storage-secret",
	"GIT_DIR":                          "/somewhere/else/.git",
	"GIT_OBJECT_DIRECTORY":             "/somewhere/else/objects",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": "/somewhere/else/alternates",
	"GIT_REPLACE_REF_BASE":             "refs/replace-elsewhere/",
	"GIT_CONFIG_PARAMETERS":            "'core.hooksPath=/x'",
}

// A child starts with the variables a planner needs and none of the caller's
// credentials, and none of the Git variables that redirect Git to another
// repository.
func TestChildStartsWithAClosedEnvironment(t *testing.T) {
	for name, value := range secretsAndGitVariables {
		t.Setenv(name, value)
	}
	t.Setenv("LC_ALL", "C")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url./srv/repo.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://example.test/repo")
	child := Child{
		Name:    "fake",
		Command: []string{os.Args[0], "-test.run=^TestChildHelper$", "-nvkr.helpermode=environment"},
		Timeout: 30 * time.Second,
	}
	result, err := child.Plan(context.Background(), Input{})
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]string
	if err := json.Unmarshal(result.Plans[0].Plan, &report); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, name := range strings.Split(report["names"], ",") {
		seen[name] = true
	}
	for name := range secretsAndGitVariables {
		if seen[name] {
			t.Errorf("the child was started with %s", name)
		}
	}
	for _, name := range []string{"PATH", "LC_ALL", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0"} {
		if !seen[name] {
			t.Errorf("the child was not given %s, which a planner needs", name)
		}
	}
}

func TestChildEnvironmentKeepsOnlyWhatAPlannerNeeds(t *testing.T) {
	environ := []string{"PATH=/bin", "HOME=/h", "TMPDIR=/t", "LANG=C", "LC_ALL=C", "SSH_AUTH_SOCK=/s", "HTTPS_PROXY=p",
		"NVKR_SOURCE_TOKEN=t", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=k", "GIT_CONFIG_VALUE_0=v",
		"AWS_SECRET_ACCESS_KEY=x", "NVKR_REGISTRY_PASSWORD=y", "GIT_DIR=/g", "GIT_CONFIG_PARAMETERS=z", "GIT_CONFIG_GLOBAL=/etc/x"}
	got := map[string]bool{}
	for _, field := range ChildEnvironment(environ) {
		name, _, _ := strings.Cut(field, "=")
		got[name] = true
	}
	for _, name := range []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "SSH_AUTH_SOCK", "HTTPS_PROXY", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0"} {
		if !got[name] {
			t.Errorf("%s was dropped", name)
		}
	}
	for _, name := range []string{"NVKR_SOURCE_TOKEN", "AWS_SECRET_ACCESS_KEY", "NVKR_REGISTRY_PASSWORD", "GIT_DIR", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_GLOBAL"} {
		if got[name] {
			t.Errorf("%s was kept", name)
		}
	}
}

// DetachGitEnvironment removes the Git variables from the process and returns
// them, so the code that passes Git its settings explicitly can still use them.
func TestDetachGitEnvironmentRemovesGitVariablesAndReturnsThem(t *testing.T) {
	t.Setenv("GIT_DIR", "/somewhere/else/.git")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("KEEP_ME", "yes")
	// The call removes variables that t.Setenv knows nothing about, so the test
	// puts every one of them back.
	original := os.Environ()
	t.Cleanup(func() {
		for _, field := range original {
			if name, value, ok := strings.Cut(field, "="); ok && strings.HasPrefix(name, "GIT_") {
				_ = os.Setenv(name, value)
			}
		}
	})
	before := DetachGitEnvironment()
	var hadDir bool
	for _, field := range before {
		if strings.HasPrefix(field, "GIT_DIR=") {
			hadDir = true
		}
	}
	if !hadDir {
		t.Fatal("the returned environment lost GIT_DIR")
	}
	for _, field := range os.Environ() {
		if strings.HasPrefix(field, "GIT_") {
			t.Errorf("%s is still set in the process", field)
		}
	}
	if os.Getenv("KEEP_ME") != "yes" {
		t.Error("a variable that is not a Git variable was removed")
	}
}

func TestDecodeChildResponseRefusesAnythingAfterTheDocument(t *testing.T) {
	for name, raw := range map[string]string{
		"second document": `{"Code":"x"}{"Code":"x"}`,
		"trailing value":  `{"Code":"x"} 1`,
		"stray bracket":   `{"Code":"x"}]`,
		"stray brace":     `{"Code":"x"}}`,
	} {
		var response childResponse
		if err := decodeChildResponse([]byte(raw), &response); err == nil {
			t.Errorf("%s: decoded %q without an error", name, raw)
		}
	}
	var response childResponse
	if err := decodeChildResponse([]byte(`{"Error":"x"}`+"\n"), &response); err != nil {
		t.Errorf("one document and a newline: %v", err)
	}
}

// A repeated member, or one that differs from another only in case, decodes to
// the last value, so a reviewer reading the first would be misled.
func TestTheChildExchangeRefusesRepeatedAndCaseVariantMembers(t *testing.T) {
	for name, raw := range map[string]string{
		"repeated":                            `{"Result":null,"Code":"NVKR-E-USAGE","Error":"a","Error":"b"}`,
		"case variant":                        `{"Result":null,"Code":"NVKR-E-USAGE","Error":"a","ERROR":"b"}`,
		"unknown":                             `{"Code":"x","Extra":1}`,
		"alias inside a struct held in a map": `{"Result":{"Targets":[{"id":"t","inputs":{"components":{"c":{"version":"v1","VERSION":"v2","origin":"declared"}}}}]}}`,
	} {
		var response childResponse
		if err := decodeChildResponse([]byte(raw), &response); err == nil {
			t.Errorf("response %s: decoded %q without an error", name, raw)
		}
	}
	for name, request := range map[string]string{
		"repeated":     `{"Planner":"fake","Planner":"other","Input":{}}`,
		"case variant": `{"Planner":"fake","PLANNER":"other","Input":{}}`,
	} {
		var out strings.Builder
		err := ServeChild(context.Background(), strings.NewReader(request), &out, map[string]Planner{"fake": helperPlanner{mode: "ok"}})
		if err == nil || codeOf(t, err) != e.CodeUsage || out.Len() != 0 {
			t.Errorf("request %s: err = %v, wrote %q, want a usage error and no answer", name, err, out.String())
		}
	}
}

// A result's maps keep their member names as written, so capability keys that
// differ only by case are two keys and not a repeated member.
func TestTheChildExchangeKeepsMapKeysThatDifferByCase(t *testing.T) {
	raw := `{"Result":{"Targets":[{"id":"t","executor":"","inputs":{"capabilities":{"gpu":"a","GPU":"b"},"components":{}},"source":{}}],"Plans":null},"Code":"","Error":""}`
	var response childResponse
	if err := decodeChildResponse([]byte(raw), &response); err != nil {
		t.Fatalf("decoding a result with the keys gpu and GPU: %v", err)
	}
	if got := response.Result.Targets[0].Inputs.Capabilities; got["gpu"] != "a" || got["GPU"] != "b" {
		t.Errorf("capabilities = %v, want both keys kept", got)
	}
}

// The child starts in the scratch directory made for the call, so a command that
// code in it starts without a directory of its own does not run in a repository
// of the caller's.
func TestTheChildRunsInItsScratchDirectory(t *testing.T) {
	result, err := helperChild(t, "directory").Plan(context.Background(), Input{})
	if err != nil {
		t.Fatal(err)
	}
	var plan struct{ Dir, Tmp string }
	if err := json.Unmarshal(result.Plans[0].Plan, &plan); err != nil {
		t.Fatalf("plan %s: %v", result.Plans[0].Plan, err)
	}
	if plan.Dir == "" || plan.Tmp == "" {
		t.Fatalf("working directory = %q, temporary directory = %q, want both", plan.Dir, plan.Tmp)
	}
	// The child's working directory is the physical path, and TMPDIR keeps the
	// spelling it was given, which a symlinked temporary directory makes differ.
	// The directory is gone once the call returns, so its parent is resolved.
	physical := func(path string) string {
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(parent, filepath.Base(path))
	}
	dir, tmp := physical(plan.Dir), physical(plan.Tmp)
	if dir != tmp {
		t.Fatalf("working directory = %q, temporary directory = %q, want the same scratch directory", dir, tmp)
	}
}
