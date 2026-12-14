// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationoutcome"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/resultspublish"
	yaml "go.yaml.in/yaml/v3"
)

const committedQualifier = "../../.github/workflows/nvkr-qualify-nvke.yml"

// Extract the trusted generated script; Bash owns its parsing and expansion.
func committedScript(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(committedQualifier)
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	for _, step := range workflow.Jobs["publish"].Steps {
		if step.Name == name && step.Run != "" {
			return step.Run
		}
	}
	t.Fatalf("committed publish job has no script for %q", name)
	return ""
}

// The subprocess runs the real CLI with a local store, without cloud credentials.
func TestResultsPublishWorkflowHelper(t *testing.T) {
	if os.Getenv("NVKR_TEST_PUBLISH_HELPER") != "1" {
		return
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		os.Exit(2)
	}
	open := func(context.Context, string) (resultspublish.ObjectStore, func() error, error) {
		return localStore{root: os.Getenv("NVKR_TEST_STORE")}, func() error { return nil }, nil
	}
	os.Exit(run(t.Context(), os.Args[separator+1:], os.Stdout, os.Stderr, os.LookupEnv, func() time.Time { return now }, open))
}

func TestResultsPublishCommittedWorkflowCommands(t *testing.T) {
	work := t.TempDir()
	outcomes := filepath.Join(work, "outcomes with 'quotes' and $literal")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/usr/bin/env bash\nexec \"$NVKR_TEST_PUBLISH_BINARY\" -test.run='^TestResultsPublishWorkflowHelper$' -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(work, "nvkr-results-publish"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	event := producerEvent(t, "failure", "push")
	raw, err := os.ReadFile(event)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	payload["workflow_run"].(map[string]any)["path"] = ".github/workflows/nvkr-run-nvke.yml"
	raw, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(event, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	store, output := t.TempDir(), filepath.Join(work, "github-output")
	vars := map[string]string{
		"OUTCOMES": outcomes, "GITHUB_EVENT_PATH": event, "GITHUB_OUTPUT": output,
		"GITHUB_REPOSITORY": "example/nvkr", "GITHUB_SHA": strings.Repeat("b", 40),
		"GITHUB_WORKFLOW_REF": "example/nvkr/.github/workflows/nvkr-qualify-nvke.yml@refs/heads/main",
		"GITHUB_RUN_ID":       "202", "GITHUB_RUN_ATTEMPT": "1", "QUALIFY_RESULT": "skipped",
		"QUALIFY_ATTEMPT": "", "OUTCOME_WRITTEN": "", bucketEnv: sentinelBucket,
		"NVKR_TEST_PUBLISH_HELPER": "1", "NVKR_TEST_PUBLISH_BINARY": binary, "NVKR_TEST_STORE": store,
	}
	runStep := func(name string) ([]byte, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-c", committedScript(t, name))
		cmd.Dir = work
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		for name, value := range vars {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
		return cmd.CombinedOutput()
	}
	if log, err := runStep("Select the outcomes to publish"); err != nil {
		t.Fatalf("committed select: %v\n%s", err, log)
	}
	if raw, err := os.ReadFile(output); err != nil || string(raw) != "built=true\n" {
		t.Fatalf("GITHUB_OUTPUT: %q, %v", raw, err)
	}
	built, err := os.ReadFile(filepath.Join(outcomes, "built-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if log, err := runStep("Publish the outcomes"); err != nil || !strings.Contains(string(log), "published 1 outcome(s)") {
		t.Fatalf("committed publish: %v\n%s", err, log)
	}
	record := filepath.Join(store, "results", "nvke", "nvke-release", "101-1", "202-1", "outcome.json")
	if raw, err := os.ReadFile(record); err != nil || !bytes.Equal(raw, built) {
		t.Fatalf("committed publish must write the exact source/qualifier attempt record: %v", err)
	}
	// Equal relative filenames must remain separate so collection sees conflicts.
	for _, artifact := range []string{"original", "conflict"} {
		dir := filepath.Join(outcomes, artifact)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		raw := built
		if artifact == "conflict" {
			outcome, err := qualificationoutcome.Decode(built)
			if err != nil {
				t.Fatal(err)
			}
			_, finished, err := outcome.Times()
			if err != nil {
				t.Fatal(err)
			}
			outcome.FinishedAt = qualificationoutcome.FormatTime(finished.Add(time.Minute))
			raw, err = outcome.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(raw, built) {
				t.Fatal("conflicting-record control did not change the outcome")
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "outcome.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	log, err := runStep("Select the outcomes to publish")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != e.ExitCode(e.New(e.CodeVerifyFailed, "")) || !strings.Contains(string(log), "two different outcomes") {
		t.Fatalf("conflicting artifact filenames were not refused with the CLI's exit status: %v\n%s", err, log)
	}
}
