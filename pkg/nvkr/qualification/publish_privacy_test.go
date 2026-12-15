// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualification

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestQualificationPublishCredentialPrivacy(t *testing.T) {
	plan, policy := generationFixture(t)
	setQualificationResults(t, plan, testQualificationResults())
	bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var script string
	for _, step := range decodeQualificationWorkflow(t, bundle.files[policy.QualificationWorkflow]).Jobs["publish"].Steps {
		if step.Name == "Admit and protect results credentials" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("no credential admission step")
	}
	values := map[string]string{
		"RESULTS_BUCKET":   "sentinel-bucket",
		"RESULTS_PROVIDER": "projects/123456789012/locations/global/workloadIdentityPools/sentinel-pool/providers/sentinel-provider",
		"RESULTS_ACCOUNT":  "sentinel-account@sentinel-project.iam.gserviceaccount.com",
	}
	for _, missing := range []string{"", "RESULTS_BUCKET", "RESULTS_PROVIDER", "RESULTS_ACCOUNT", "whitespace", "multiline"} {
		t.Run("missing-"+missing, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-c", script)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
			for key, value := range values {
				if key == missing {
					value = ""
				}
				if missing == "whitespace" && key == "RESULTS_ACCOUNT" {
					value = " \t "
				}
				if missing == "multiline" && key == "RESULTS_PROVIDER" {
					value += "\ninjected"
				}
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			output, err := cmd.CombinedOutput()
			if missing != "" {
				if err == nil || strings.Contains(string(output), "sentinel") || strings.Contains(string(output), "::add-mask::") {
					t.Fatalf("invalid credentials were not privately refused: %v\n%s", err, output)
				}
				return
			}
			if err != nil {
				t.Fatalf("credential admission: %v\n%s", err, output)
			}
			// Denied STS diagnostics may echo only a resource component, which the
			// runner's whole-secret masking cannot cover. Require every such component.
			masks := map[string]bool{}
			for line := range strings.SplitSeq(string(output), "\n") {
				if value, ok := strings.CutPrefix(line, "::add-mask::"); ok {
					masks[value] = true
				}
			}
			for _, value := range []string{"sentinel-bucket", "123456789012", "sentinel-pool", "sentinel-provider", "sentinel-account", "sentinel-project"} {
				if !masks[value] {
					t.Errorf("auth diagnostic component %q is not protected", value)
				}
			}
			// Optional exact pinned-action replay, with synthetic OIDC and denied
			// STS HTTP responses. The file never contains deployed credentials.
			if path := os.Getenv("NVKR_TEST_RESULTS_AUTH_DENIED_LOG"); path != "" {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				log := string(raw)
				if !strings.Contains(log, "fixture HTTP 403 sts.googleapis.com") || !strings.Contains(log, "::error::google-github-actions/auth failed") {
					t.Fatal("replay did not exercise the pinned action's denied STS exchange")
				}
				// Check mask coverage; this is not a hosted Actions runner replay.
				for mask := range masks {
					log = strings.ReplaceAll(log, mask, "***")
				}
				for _, identifier := range []string{"123456789012", "sentinel-pool", "sentinel-provider", "sentinel-account", "sentinel-project"} {
					if strings.Contains(log, identifier) {
						t.Errorf("denied exchange leaves identifying component %q uncovered", identifier)
					}
				}
			}

		})
	}
}
