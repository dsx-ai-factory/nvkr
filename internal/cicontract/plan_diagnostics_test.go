// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestPlanDiagnosticScriptsTriggerPipeline(t *testing.T) {
	var filters map[string][]string
	for _, step := range readMergeGateJobs(t)["check-paths"].Steps {
		if !strings.HasPrefix(step.Uses, "dorny/paths-filter@") {
			continue
		}
		raw, ok := step.With["filters"].(string)
		if !ok {
			t.Fatal("path filters must be a YAML document")
		}
		if err := yaml.Unmarshal([]byte(raw), &filters); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"scripts/gate-plan-identities.sh", "scripts/check-plan-index.sh"} {
		if !slices.Contains(filters["pipeline"], name) {
			t.Fatalf("%s changes must activate pipeline checks", name)
		}
	}
}

func TestMergeGatePlanDiagnostics(t *testing.T) {
	job := readMergeGateJobs(t)["workflows-regen"]
	steps := map[string]mergeGateStep{}
	positions := map[string]int{}
	for i, step := range job.Steps {
		steps[step.ID] = step
		positions[step.ID] = i
		if step.Name == "Retain Plan-store navigation" {
			steps["upload"] = step
			positions["upload"] = i
		}
	}
	if steps["drift"].Run != "make workflows-check" || steps["drift"].ContinueOnError == true {
		t.Fatal("drift must remain a required check")
	}
	for _, id := range []string{"plan-identities", "plan-index", "upload"} {
		step, ok := steps[id]
		if !ok || positions[id] <= positions["drift"] || step.TimeoutMinutes <= 0 {
			t.Fatalf("%s must run after drift with a bounded timeout", id)
		}
		if (step.ContinueOnError == true) != (id == "plan-identities") {
			t.Fatalf("%s: only the identity report must be informational", id)
		}
	}
	if job.TimeoutMinutes < 15+steps["plan-identities"].TimeoutMinutes+steps["plan-index"].TimeoutMinutes+steps["upload"].TimeoutMinutes {
		t.Fatal("diagnostics consume the original drift job budget")
	}
	const afterDrift = "${{ !cancelled() && (steps.drift.outcome == 'success' || steps.drift.outcome == 'failure') }}" //nolint:misspell // GitHub expression function spelling.
	for _, id := range []string{"plan-identities", "plan-index"} {
		if steps[id].If != afterDrift || steps[id].Shell != "bash" {
			t.Fatalf("%s must retain failed-check diagnostics and propagate shell pipeline failures", id)
		}
	}
	identity := steps["plan-identities"]
	if identity.Env["PLAN_BASE_SHA"] != "${{ github.event.pull_request.base.sha || github.event.merge_group.base_sha || github.event.before }}" ||
		!strings.Contains(identity.Run, `bash scripts/gate-plan-identities.sh "$PLAN_BASE_SHA" | tee -a "$GITHUB_STEP_SUMMARY"`) {
		t.Fatal("identity report must bind the event baseline through an environment variable")
	}
	upload := steps["upload"]
	const afterIndex = "${{ !cancelled() && steps.plan-index.outcome == 'success' }}" //nolint:misspell // GitHub expression function spelling.
	if positions["upload"] <= positions["plan-index"] || upload.If != afterIndex ||
		upload.Uses != "actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9" ||
		upload.With["path"] != "${{ runner.temp }}/plan-store-index.json" ||
		upload.With["name"] != "merge-gate-plan-index" || upload.With["if-no-files-found"] != "error" || upload.With["retention-days"] != float64(7) {
		t.Fatal("upload must retain only a completed gate navigation index through the pinned action")
	}
	if steps["plan-index"].Run != "make plan-index-check" || steps["plan-index"].Env["PLAN_INDEX_OUTPUT"] != "${{ runner.temp }}/plan-store-index.json" {
		t.Fatal("required reconstruction must use the local gate target with an optional artifact destination")
	}
	for _, tc := range []struct {
		name, result string
		code         int
	}{
		{"complete index", "0", 0},
		{"partial index refusal", "51", 2}, // Make preserves failure as exit 2.
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			stub := "#!/bin/sh\n[ \"$*\" = 'run index --root .' ] || exit 99\nprintf '%s' '{\"jobs\":{},\"objects\":{}}'\nexit " + tc.result + "\n"
			if err := os.WriteFile(filepath.Join(root, "bin/nvkr-exec"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"Makefile", "scripts/check-plan-index.sh"} {
				raw, err := os.ReadFile(filepath.Join("../..", name))
				if err != nil {
					t.Fatal(err)
				}
				if name == "Makefile" {
					raw = append(raw, []byte("\nworkflow-generator go-version-check:\n\t@:\n")...)
				}
				destination := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(destination, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Stub only compilation; execute the real target and reconstruction script.
			out, code := runMergeGateStep(t, steps["plan-index"], root, []string{
				"PLAN_INDEX_OUTPUT=" + filepath.Join(root, "plan-store-index.json"),
			})
			if code != tc.code {
				t.Fatalf("index exited %d, want %d: %s", code, tc.code, out)
			}
			raw, err := os.ReadFile(filepath.Join(root, "plan-store-index.json"))
			if tc.code == 0 {
				if err != nil || string(raw) != `{"jobs":{},"objects":{}}` {
					t.Fatalf("wrong uploaded bytes %q: %v", raw, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("failed reconstruction exposed partial bytes to upload")
			}
		})
	}
	t.Run("identity failure survives tee", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "scripts"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "scripts/gate-plan-identities.sh"), []byte("echo 'unavailable (read failed)'\nexit 51\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		summary := filepath.Join(root, "summary.md")
		out, code := runMergeGateStep(t, identity, root, []string{"PLAN_BASE_SHA=" + strings.Repeat("a", 40), "GITHUB_STEP_SUMMARY=" + summary})
		if code != 51 || !strings.Contains(out, "unavailable (read failed)") {
			t.Fatalf("identity failure was hidden: exit %d, %s", code, out)
		}
		raw, err := os.ReadFile(summary)
		if err != nil || !strings.Contains(string(raw), "Plan identity report incomplete; consult step diagnostics. Drift verification is unchanged.") {
			t.Fatalf("report failure must remain visible in the summary: %s, %v", raw, err)
		}
		for _, drift := range []string{"success", "failure"} {
			t.Run("drift "+drift, func(t *testing.T) {
				in := newMergeGateInputs(map[string]string{
					"pipeline": "true", "code": "false", "actions": "false", "management": "false",
					"demo": "false", "notices": "false", "docs": "false", "preflight": "false",
				}, false)
				in.results["workflows-regen"] = drift
				// Apply the workflow's reporting-step failure policy to the job
				// result, then exercise the real aggregate gate.
				if code != 0 && identity.ContinueOnError != true {
					in.results["workflows-regen"] = "failure"
				}
				gate := readMergeGateJobs(t)["gate"].Steps[0]
				output, gateCode := runMergeGateStep(t, gate, t.TempDir(), in.env(t))
				if (gateCode == 0) != (drift == "success") {
					t.Fatalf("report changed %s drift verdict: exit %d, %s", drift, gateCode, output)
				}
			})
		}
	})
}
