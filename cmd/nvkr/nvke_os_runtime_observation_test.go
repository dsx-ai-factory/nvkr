// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOSWorkflowRetainsPrimaryLifecycleFailure(t *testing.T) {
	var build, record osWorkflowStep
	for _, step := range osValidationWorkflow(t)["validate-full"].Steps {
		switch step.Name {
		case "Build one QCOW2 through the NVKR lifecycle":
			build = step
		case "Record exact native toolchain image ID":
			record = step
		}
	}
	if build.ID != "lifecycle" || record.If != "always() && (steps.lifecycle.outcome == 'success' || steps.lifecycle.outcome == 'failure')" {
		t.Fatal("runtime recording must run only after an executed lifecycle step")
	}
	var toolchainID, recordCondition string
	for _, step := range osValidationWorkflow(t)["validate-toolchain"].Steps {
		switch step.Name {
		case "Build and validate pinned native toolchain":
			toolchainID = step.ID
		case "Record exact native toolchain image ID":
			recordCondition = step.If
		}
	}
	if toolchainID != "toolchain" || recordCondition != "always() && steps.toolchain.outcome == 'success'" {
		t.Fatal("toolchain-only recording must not mask a failed or skipped toolchain build")
	}
	image := "sha256:" + strings.Repeat("a", 64)
	buildDigest := "sha256:" + strings.Repeat("b", 64)
	foreign := "sha256:" + strings.Repeat("c", 64)
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			plan := `{"builds":[{"name":"disk","executionGraph":{"nodes":[{"kind":"build","builderType":"vm-image","component":"disk","outputType":"disk-image","toolchainPlatform":"linux/` + arch + `","toolchainProducer":{"buildDigest":"` + buildDigest + `","component":"runtime"}}]}}]}`
			observation := `{"schemaVersion":"nvkr.dev/factory-local-run/v1","workspace":".nvkr/runs/gha-` + arch + `-fixture","diskRuntimeImages":{"disk":{"buildDigest":"` + buildDigest + `","component":"runtime","platform":"linux/` + arch + `","archiveDigest":"` + foreign + `","manifestDigest":"` + foreign + `","configDigest":"` + image + `"}}}`
			for _, test := range []struct {
				name, plan, observation, outcome, image string
				wantError, missingImage, wantImage      bool
				wantOutput                              string
			}{
				{name: "failure before Plan", outcome: "failure", wantOutput: "No executable Plan"},
				{name: "failure before disk result", outcome: "failure", plan: plan, wantOutput: "No disk runtime observation"},
				{name: "failure after disk result", outcome: "failure", plan: plan, observation: observation, image: image, wantImage: true},
				{name: "successful lifecycle retains observed ID", outcome: "success", plan: plan, observation: observation, image: image, wantImage: true},
				{name: "containerd manifest ID", outcome: "success", plan: plan, observation: strings.Replace(observation, `"configDigest":`, `"localImageDigest":"`+foreign+`","configDigest":`, 1), image: foreign, wantImage: true},
				{name: "unbound local image ID", outcome: "success", plan: plan, observation: strings.Replace(observation, `"configDigest":`, `"localImageDigest":"sha256:`+strings.Repeat("d", 64)+`","configDigest":`, 1), wantError: true},
				{name: "invalid Plan", outcome: "failure", plan: `{}`, wantError: true, wantOutput: "exactly one native disk runtime result"},
				{name: "static image cannot replace runtime producer", outcome: "failure", plan: strings.Replace(plan, "toolchainProducer", "retiredProducer", 1), wantError: true},
				{name: "ambiguous disk selection", outcome: "failure", plan: `{"builds":[{"executionGraph":{"nodes":[{"kind":"build","builderType":"vm-image"},{"kind":"build","builderType":"vm-image"}]}}]}`, wantError: true},
				{name: "successful lifecycle requires Plan", outcome: "success", wantError: true, wantOutput: "Successful lifecycle did not retain its executable Plan"},
				{name: "successful lifecycle requires observation", outcome: "success", plan: plan, wantError: true, wantOutput: "Successful lifecycle did not retain its disk runtime observation"},
				{name: "malformed observation", outcome: "failure", plan: plan, observation: "{", wantError: true},
				{name: "foreign runtime Build", outcome: "success", plan: plan, observation: strings.Replace(observation, buildDigest, foreign, 1), wantError: true},
				{name: "foreign runtime component", outcome: "success", plan: plan, observation: strings.Replace(observation, `"component":"runtime"`, `"component":"foreign"`, 1), wantError: true},
				{name: "foreign output", outcome: "success", plan: plan, observation: strings.Replace(observation, `"disk":`, `"foreign":`, 1), wantError: true},
				{name: "foreign attempt", outcome: "success", plan: plan, observation: strings.Replace(observation, "-fixture", "-other", 1), wantError: true},
				{name: "foreign runtime platform", outcome: "success", plan: plan, observation: strings.Replace(observation, "linux/"+arch, "linux/s390x", 1), wantError: true},
				{name: "non-digest config", outcome: "success", plan: plan, observation: strings.Replace(observation, image, "mutable:tag", 1), wantError: true},
				{name: "mismatched Docker image", outcome: "failure", plan: plan, observation: observation, image: foreign, wantError: true, wantOutput: "Docker image does not match"},
				{name: "missing Docker image", outcome: "failure", plan: plan, observation: observation, missingImage: true, wantError: true, wantOutput: "runtime image is not available locally"},
			} {
				t.Run(test.name, func(t *testing.T) {
					root := t.TempDir()
					writeOSBootstrapFixture(t, root, "scripts/nvke-os-local.sh", "#!/bin/sh\necho primary-fetch-error >&2\nexit 20\n")
					writeOSBootstrapFixture(t, root, "bin/docker", "#!/bin/sh\nif test \"$MISSING_IMAGE\" = true; then exit 1; fi\nprintf '%s\\n' \"$OBSERVED_IMAGE\"\n")
					if err := os.MkdirAll(filepath.Join(root, ".nvkr/evidence"), 0o700); err != nil {
						t.Fatal(err)
					}
					run := strings.NewReplacer("${{ matrix.arch }}", arch, "${{ needs.select.outputs.commit }}", "fixture").Replace(build.Run)
					command := exec.CommandContext(t.Context(), "bash", "-c", run)
					command.Dir = root
					output, err := command.CombinedOutput()
					if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 20 || !strings.Contains(string(output), "primary-fetch-error") {
						t.Fatalf("primary lifecycle error was lost: %v: %s", err, output)
					}
					workspace := ".nvkr/runs/gha-" + arch + "-fixture"
					if test.plan != "" {
						writeOSBootstrapFixture(t, root, workspace+"/.runner/plan.json", test.plan)
					}
					if test.observation != "" {
						writeOSBootstrapFixture(t, root, workspace+"/run.json", test.observation)
					}
					missingImage := "false"
					if test.missingImage {
						missingImage = "true"
					}
					command = exec.CommandContext(t.Context(), "bash", "-c", record.Run)
					command.Dir = root
					command.Env = append(os.Environ(), "ARCH="+arch, "LIFECYCLE_OUTCOME="+test.outcome, "OBSERVED_IMAGE="+test.image,
						"MISSING_IMAGE="+missingImage, "PATH="+filepath.Join(root, "bin")+":"+os.Getenv("PATH"))
					output, err = command.CombinedOutput()
					if (err != nil) != test.wantError {
						t.Fatalf("runtime recording error=%v, want error=%t: %s", err, test.wantError, output)
					}
					if test.wantOutput != "" && !strings.Contains(string(output), test.wantOutput) {
						t.Fatalf("missing expected diagnostic %q: %s", test.wantOutput, output)
					}
					imageID, err := os.ReadFile(filepath.Join(root, ".nvkr/evidence/toolchain-"+arch+".image-id"))
					if test.wantImage {
						if err != nil || string(imageID) != test.image+"\n" {
							t.Fatalf("retained image ID=%q, error=%v, want %q", imageID, err, test.image)
						}
					} else if !os.IsNotExist(err) {
						t.Fatalf("failed or incomplete observation retained an image ID: %q, %v", imageID, err)
					}
				})
			}
		})
	}
}
