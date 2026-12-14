// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
		Concurrency struct {
			Group string `json:"group"`
		} `json:"concurrency"`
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
	for _, id := range []string{"quick", "local-publication", "local-boot"} {
		if workflow.Jobs[id].If != "${{ !inputs.capnico_amd64 }}" {
			t.Fatalf("job %s must be skipped by the CAPNICo dispatch", id)
		}
	}
	if workflow.Concurrency.Group != "e2e-quick-${{ github.ref }}-${{ inputs.capnico_amd64 && 'capnico' || 'quick' }}" {
		t.Fatal("CAPNICo and quick runs on one ref must use distinct concurrency groups")
	}
	job := workflow.Jobs["capnico-amd64"]
	if job.If != "github.event_name == 'workflow_dispatch' && inputs.capnico_amd64" {
		t.Fatal("CAPNICo execution must require an explicit manual dispatch")
	}
	if len(workflow.Permissions) != 1 || workflow.Permissions["contents"] != "read" || len(job.Permissions) != 0 {
		t.Fatal("CAPNICo diagnostic must retain only repository read permission")
	}
	var complete struct {
		Jobs map[string]any `json:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &complete); err != nil {
		t.Fatal(err)
	}
	jobBytes, err := yaml.Marshal(complete.Jobs["capnico-amd64"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(jobBytes), "secrets.") || strings.Contains(string(jobBytes), "github.token") {
		t.Fatal("CAPNICo diagnostic must not receive a secret or explicit repository token")
	}
	const root = "${{ runner.temp }}/capnico-amd64/"
	const attempt = ".nvkr/runs/capnico-amd64-${{ github.run_attempt }}/"
	// The upload paths name the attempt directory, so it must match the Run attempt.
	if job.Env["ATTEMPT"] != "capnico-amd64-${{ github.run_attempt }}" {
		t.Fatalf("ATTEMPT = %q, want the attempt directory the upload names", job.Env["ATTEMPT"])
	}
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
	admissionIndex, admissions := -1, 0
	for i, step := range job.Steps {
		if step.ID == "admission" {
			admissions++
			admissionIndex = i
			if step.Name != "Require the reviewed commit and native AMD64 host and daemon" {
				t.Fatal("admission ID must identify the native dispatch guard")
			}
		}
	}
	if admissions != 1 {
		t.Fatalf("got %d admission steps, want one", admissions)
	}
	uploads := 0
	for i, step := range job.Steps {
		if (step.Run != "" && step.ID != "admission" || strings.HasPrefix(step.Uses, "actions/upload-artifact@")) && i <= admissionIndex {
			t.Fatalf("step %q must follow admission", step.Name)
		}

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
	for _, shell := range diagnosticShells(t, "bash", "/bin/bash") {
		t.Run(shell, func(t *testing.T) { testCAPNICoDispatchAdmission(t, shell) })
	}
}

func testCAPNICoDispatchAdmission(t *testing.T, shell string) {
	t.Helper()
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
		name, expected, actual, hostOS, hostArch, goOS, goArch, daemon string
		wantOK                                                         bool
	}{
		{"native x86_64", commit, commit, "Linux", "x86_64", "linux", "amd64", "linux/x86_64", true},
		{"native amd64 alias", commit, commit, "Linux", "x86_64", "linux", "amd64", "linux/amd64", true},
		{"missing review", "", "", "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"moved branch", commit, strings.Repeat("a", 40), "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"shell input", "$(touch injected)", "$(touch injected)", "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"macOS host", commit, commit, "Darwin", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"ARM64 host", commit, commit, "Linux", "aarch64", "linux", "amd64", "linux/amd64", false},
		{"abbreviated commit", "0123456", "0123456", "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"uppercase commit", strings.ToUpper(commit), strings.ToUpper(commit), "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"nonhex commit", strings.Repeat("g", 40), strings.Repeat("g", 40), "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"non-ASCII commit", strings.Repeat("a", 39) + "é", strings.Repeat("a", 39) + "é", "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"overlong commit", commit + "a", commit + "a", "Linux", "x86_64", "linux", "amd64", "linux/amd64", false},
		{"foreign Go OS", commit, commit, "Linux", "x86_64", "darwin", "amd64", "linux/amd64", false},
		{"cross compiler", commit, commit, "Linux", "x86_64", "linux", "arm64", "linux/amd64", false},
		{"ARM64 daemon", commit, commit, "Linux", "x86_64", "linux", "amd64", "linux/aarch64", false},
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
				"go":     "case \"$2\" in GOOS) echo \"$TEST_GOOS\";; GOARCH) echo \"$TEST_GOARCH\";; *) exit 1;; esac",
				"docker": "printf '%s\\n' \"$TEST_DAEMON\"",
			} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, shell, "-c", guard)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"EXPECTED_COMMIT="+test.expected, "TEST_COMMIT="+test.actual,
				"TEST_OS="+test.hostOS, "TEST_ARCH="+test.hostArch, "TEST_GOARCH="+test.goArch, "TEST_GOOS="+test.goOS,
				"TEST_DAEMON="+test.daemon, "RUNNER_TEMP="+root, "LC_ALL=en_US.UTF-8")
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

func TestCAPNICoCompletionRequiresEvidence(t *testing.T) {
	for _, shell := range diagnosticShells(t, "bash", "/bin/bash") {
		t.Run(shell, func(t *testing.T) { testCAPNICoCompletionRequiresEvidence(t, shell) })
	}
}

func testCAPNICoCompletionRequiresEvidence(t *testing.T, shell string) {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is required to exercise the diagnostic completion step")
	}
	var check string
	for _, step := range readPrivateStorageWorkflow(t, "e2e-quick.yml").Jobs["capnico-amd64"].Steps {
		if step.Name == "Check completion and record archive integrity" {
			check = step.Run
		}
	}
	if check == "" {
		t.Fatal("diagnostic completion check is missing")
	}
	const output = "capnico-controller-amd64/"
	files := []string{
		"lifecycle.json", "compile-inputs.json", ".runner/plan.json",
		output + "terminal-observation.json", output + "results/producer.json",
		output + "source-receipts/source.json", output + "sbom/image.json",
		output + "out/capnico-controller/capnico-controller-amd64.oci.tar",
	}
	type completionCase struct {
		name, missing, empty, directory, status string
		lifecycle                               string // overrides lifecycle.json when set
		wantOK                                  bool
	}
	cases := []completionCase{
		{name: "complete evidence", status: "complete", wantOK: true},
		{name: "failed Run", status: "failed"},
		{name: "running Run", status: "running"},
		{name: "whitespace-only lifecycle.json", status: "complete", lifecycle: " \n\t\n"},
		{name: "two lifecycle records", status: "complete", lifecycle: "{\"status\":\"complete\"}\n{\"status\":\"complete\"}\n"},
	}
	for _, file := range files {
		cases = append(cases,
			completionCase{name: "missing " + file, missing: file, status: "complete"},
			completionCase{name: "directory " + file, directory: file, status: "complete"})
	}
	for _, file := range files {
		cases = append(cases,
			completionCase{name: "empty " + file, empty: file, status: "complete"})
	}
	cases = append(cases, completionCase{name: "later empty group record", empty: output + "source-receipts/z-last.json", status: "complete"})
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			for _, file := range files {
				if file == test.missing {
					continue
				}
				path := filepath.Join(root, ".nvkr/runs/test", file)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if file == test.directory {
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatal(err)
					}
					continue
				}
				contents := "{\"status\":\"" + test.status + "\"}\n"
				if file == "lifecycle.json" && test.lifecycle != "" {
					contents = test.lifecycle
				}
				if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if test.empty != "" {
				if err := os.WriteFile(filepath.Join(root, ".nvkr/runs/test", test.empty), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Use a deterministic hash stand-in to isolate the evidence gate.
			bin := filepath.Join(root, "bin")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "sha256sum"), []byte("#!/bin/sh\nprintf 'synthetic archive digest\\n'\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, shell, "-c", check)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "ATTEMPT=test", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := cmd.CombinedOutput()
			if (err == nil) != test.wantOK {
				t.Fatalf("completion error=%v, want success=%v: %s", err, test.wantOK, output)
			}
			digest, err := os.ReadFile(filepath.Join(root, "archive.sha256"))
			if test.wantOK {
				if err != nil || string(digest) != "synthetic archive digest\n" {
					t.Fatalf("archive digest = %q, error=%v", digest, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("incomplete evidence reached archive digest recording")
			}
		})
	}
}

// The first shell is required; additional installations are optional and deduplicated.
func diagnosticShells(t *testing.T, candidates ...string) []string {
	t.Helper()
	var paths []string
	var files []os.FileInfo
	for i, candidate := range candidates {
		path, err := exec.LookPath(candidate)
		if err != nil {
			if i == 0 {
				t.Fatal(err)
			}
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		duplicate := false
		for _, previous := range files {
			if os.SameFile(info, previous) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			paths = append(paths, path)
			files = append(files, info)
		}
	}
	return paths
}

func TestDiagnosticShells(t *testing.T) {
	root := t.TempDir()
	first, second, link, hardLink := filepath.Join(root, "bash"), filepath.Join(root, "other-bash"), filepath.Join(root, "bash-link"), filepath.Join(root, "bash-hard-link")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(first, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(first, hardLink); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		optional []string
		want     []string
	}{
		{"single installation", nil, []string{first}},
		{"missing optional", []string{filepath.Join(root, "missing")}, []string{first}},
		{"same path", []string{first}, []string{first}},
		{"symlink", []string{link}, []string{first}},
		{"hard link", []string{hardLink}, []string{first}},
		{"distinct installation", []string{second}, []string{first, second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := diagnosticShells(t, append([]string{first}, tc.optional...)...)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("shells = %v, want %v", got, tc.want)
			}
		})
	}
}
