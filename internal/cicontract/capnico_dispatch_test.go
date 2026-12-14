// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

func TestCAPNICoDispatchRetainsOnlyRecords(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/e2e-quick.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Permissions map[string]string `json:"permissions"`
		Jobs        map[string]struct {
			If          string                `json:"if"`
			Permissions map[string]string     `json:"permissions"`
			Env         map[string]string     `json:"env"`
			Steps       []storageWorkflowStep `json:"steps"`
		} `json:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["capnico-amd64"]
	if job.If != "github.event_name == 'workflow_dispatch' && inputs.capnico_amd64" {
		t.Fatal("CAPNICo execution must require an explicit manual dispatch")
	}
	if len(workflow.Permissions) != 1 || workflow.Permissions["contents"] != "read" || len(job.Permissions) != 0 {
		t.Fatal("CAPNICo diagnostic must retain only repository read permission")
	}
	jobBytes, err := yaml.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(jobBytes), "secrets.") || strings.Contains(string(jobBytes), "github.token") {
		t.Fatal("CAPNICo diagnostic must not receive a secret or explicit repository token")
	}
	const root = "${{ runner.temp }}/capnico-amd64/"
	const attempt = ".nvkr/runs/*/"
	allowed := map[string]bool{}
	for _, path := range []string{
		"*.txt", "*.json", "*.log", "*.sha256",
		attempt + "lifecycle.json", attempt + "compile-inputs.json", attempt + ".runner/plan.json",
		attempt + "capnico-controller-amd64/results/*.json",
		attempt + "capnico-controller-amd64/source-receipts/*.json",
		attempt + "capnico-controller-amd64/terminal-observation.json",
		attempt + "capnico-controller-amd64/sbom/*.json",
	} {
		allowed[root+path] = true
	}
	uploads := 0
	for _, step := range job.Steps {
		action, _, _ := strings.Cut(step.Uses, "@")
		switch action {
		case "", "actions/checkout", "actions/setup-go", "actions/upload-artifact":
		default:
			t.Fatalf("unapproved action %q in CAPNICo diagnostic", step.Uses)
		}
		if !strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			continue
		}
		uploads++
		if step.If != "always() && steps.admission.outcome == 'success'" {
			t.Fatal("diagnostic retention must require admission and retain later failure records")
		}
		paths, ok := step.With["path"].(string)
		if !ok || strings.TrimSpace(paths) == "" {
			t.Fatal("diagnostic upload has no explicit record paths")
		}
		for _, path := range strings.Split(strings.TrimSpace(paths), "\n") {
			if !allowed[path] {
				t.Fatalf("public upload selects unapproved path %q; product bytes must stay on the runner", path)
			}
		}
	}
	if uploads != 1 {
		t.Fatalf("got %d diagnostic uploads, want one", uploads)
	}
}

func TestCAPNICoDispatchAdmission(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	var guard string
	for _, step := range readPrivateStorageWorkflow(t, "e2e-quick.yml").Jobs["capnico-amd64"].Steps {
		if step.Name == "Require the reviewed commit and native AMD64 host and daemon" {
			guard = step.Run
		}
	}
	if guard == "" {
		t.Fatal("native dispatch admission is missing")
	}
	for _, test := range []struct {
		name, expected, actual, hostOS, hostArch, goArch, daemon string
		wantOK                                                   bool
	}{
		{"native x86_64", commit, commit, "Linux", "x86_64", "amd64", "linux/x86_64", true},
		{"native amd64 alias", commit, commit, "Linux", "x86_64", "amd64", "linux/amd64", true},
		{"missing review", "", commit, "Linux", "x86_64", "amd64", "linux/amd64", false},
		{"moved branch", commit, strings.Repeat("a", 40), "Linux", "x86_64", "amd64", "linux/amd64", false},
		{"shell input", "$(touch injected)", commit, "Linux", "x86_64", "amd64", "linux/amd64", false},
		{"macOS host", commit, commit, "Darwin", "x86_64", "amd64", "linux/amd64", false},
		{"ARM64 host", commit, commit, "Linux", "aarch64", "arm64", "linux/amd64", false},
		{"cross compiler", commit, commit, "Linux", "x86_64", "arm64", "linux/amd64", false},
		{"ARM64 daemon", commit, commit, "Linux", "x86_64", "amd64", "linux/aarch64", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{
				"git":    "printf '%s\\n' \"$TEST_COMMIT\"",
				"uname":  "case \"$1\" in -s) echo \"$TEST_OS\";; -m) echo \"$TEST_ARCH\";; *) exit 1;; esac",
				"go":     "case \"$2\" in GOOS) echo linux;; GOARCH) echo \"$TEST_GOARCH\";; *) exit 1;; esac",
				"docker": "printf '%s\\n' \"$TEST_DAEMON\"",
			} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "-c", guard)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"EXPECTED_COMMIT="+test.expected, "TEST_COMMIT="+test.actual,
				"TEST_OS="+test.hostOS, "TEST_ARCH="+test.hostArch, "TEST_GOARCH="+test.goArch,
				"TEST_DAEMON="+test.daemon, "RUNNER_TEMP="+root)
			output, err := cmd.CombinedOutput()
			if (err == nil) != test.wantOK {
				t.Fatalf("admission error=%v, want success=%v: %s", err, test.wantOK, output)
			}
			if _, err := os.Stat(filepath.Join(root, "injected")); !os.IsNotExist(err) {
				t.Fatal("dispatch input executed as shell code")
			}
			recorded, err := os.ReadFile(filepath.Join(root, "capnico-amd64", "nvkr-commit.txt"))
			if test.wantOK {
				if err != nil || string(recorded) != commit+"\n" {
					t.Fatalf("admitted commit was not recorded: %q, %v", recorded, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("refused dispatch created build evidence")
			}
		})
	}
}
