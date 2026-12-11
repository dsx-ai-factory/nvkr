// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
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
	archive := "sha256:" + strings.Repeat("b", 64)
	manifest := "sha256:" + strings.Repeat("c", 64)
	foreign := "sha256:" + strings.Repeat("d", 64)
	planDigest := "sha256:" + strings.Repeat("e", 64)
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			plan, buildDigest, component := committedDiskRuntimePlan(t, arch)
			observation := `{"schemaVersion":"nvkr.dev/factory-local-run/v1","planDigest":"` + planDigest + `","workspace":".nvkr/runs/gha-` + arch + `-fixture","diskRuntimeImages":{"disk":{"buildDigest":"` + buildDigest + `","component":"` + component + `","platform":"linux/` + arch + `","archiveDigest":"` + archive + `","manifestDigest":"` + manifest + `","localImageDigest":"` + image + `","configDigest":"` + image + `"}}}`
			containerdObservation := strings.Replace(observation, `"localImageDigest":"`+image+`"`, `"localImageDigest":"`+manifest+`"`, 1)
			var duplicate struct {
				Builds []json.RawMessage `json:"builds"`
			}
			if err := json.Unmarshal([]byte(plan), &duplicate); err != nil {
				t.Fatal(err)
			}
			duplicate.Builds = append(duplicate.Builds, []byte(strings.Replace(string(duplicate.Builds[0]), `"name":"disk"`, `"name":"sibling"`, 1)))
			ambiguous, err := json.Marshal(duplicate)
			if err != nil {
				t.Fatal(err)
			}
			for _, test := range []struct {
				name, plan, observation, outcome, image, address string
				wantError, missingImage, wantImage               bool
				wantOutput                                       string
			}{
				{name: "failure before Plan", outcome: "failure", wantOutput: "No executable Plan"},
				{name: "failure before disk result", outcome: "failure", plan: plan, wantOutput: "No disk runtime observation"},
				{name: "failure after disk result", outcome: "failure", plan: plan, observation: observation, image: image, wantImage: true},
				{name: "successful lifecycle retains observed ID", outcome: "success", plan: plan, observation: observation, image: image, wantImage: true},
				{name: "containerd manifest ID", outcome: "success", plan: plan, observation: containerdObservation, image: manifest, address: manifest, wantImage: true},
				{name: "archive-only local image ID", outcome: "success", plan: plan, observation: strings.Replace(observation, `"localImageDigest":"`+image+`"`, `"localImageDigest":"`+archive+`"`, 1), image: archive, address: archive, wantError: true, wantOutput: "Disk runtime observation must match the exact Plan selection"},
				{name: "unbound local image ID", outcome: "success", plan: plan, observation: strings.Replace(observation, `"localImageDigest":"`+image+`"`, `"localImageDigest":"`+foreign+`"`, 1), image: foreign, address: foreign, wantError: true, wantOutput: "Disk runtime observation must match the exact Plan selection"},
				{name: "missing local image ID", outcome: "success", plan: plan, observation: strings.Replace(observation, `"localImageDigest":"`+image+`",`, "", 1), wantError: true},
				{name: "foreign Plan identity with same runtime selection", outcome: "success", plan: plan, observation: strings.Replace(observation, planDigest, foreign, 1), wantError: true},
				{name: "invalid Plan", outcome: "failure", plan: `{}`, wantError: true, wantOutput: "exactly one native disk runtime result"},
				{name: "static image cannot replace runtime producer", outcome: "failure", plan: strings.Replace(plan, "producedToolchain", "retiredProducer", 1), wantError: true},
				{name: "ambiguous disk selection", outcome: "failure", plan: string(ambiguous), wantError: true, wantOutput: "expected exactly one disk producer"},
				{name: "successful lifecycle requires Plan", outcome: "success", wantError: true, wantOutput: "Successful lifecycle did not retain its executable Plan"},
				{name: "successful lifecycle requires observation", outcome: "success", plan: plan, wantError: true, wantOutput: "Successful lifecycle did not retain its disk runtime observation"},
				{name: "malformed observation", outcome: "failure", plan: plan, observation: "{", wantError: true},
				{name: "foreign runtime Build", outcome: "success", plan: plan, observation: strings.Replace(observation, buildDigest, foreign, 1), wantError: true},
				{name: "foreign runtime component", outcome: "success", plan: plan, observation: strings.Replace(observation, `"component":"`+component+`"`, `"component":"foreign"`, 1), wantError: true},
				{name: "foreign output", outcome: "success", plan: plan, observation: strings.Replace(observation, `"disk":`, `"foreign":`, 1), wantError: true},
				{name: "foreign attempt", outcome: "success", plan: plan, observation: strings.Replace(observation, "-fixture", "-other", 1), wantError: true},
				{name: "foreign runtime platform", outcome: "success", plan: plan, observation: strings.Replace(observation, "linux/"+arch, "linux/s390x", 1), wantError: true},
				{name: "non-digest config", outcome: "success", plan: plan, observation: strings.Replace(containerdObservation, `"configDigest":"`+image+`"`, `"configDigest":"mutable:tag"`, 1), image: manifest, address: manifest, wantError: true},
				{name: "mismatched Docker image", outcome: "failure", plan: plan, observation: observation, image: foreign, wantError: true, wantOutput: "Docker image does not match"},
				{name: "missing Docker image", outcome: "failure", plan: plan, observation: observation, missingImage: true, wantError: true, wantOutput: "runtime image is not available locally"},
			} {
				t.Run(test.name, func(t *testing.T) {
					root := t.TempDir()
					writeOSBootstrapFixture(t, root, "scripts/nvke-os-local.sh", "#!/bin/sh\necho primary-fetch-error >&2\nexit 20\n")
					writeOSBootstrapFixture(t, root, "bin/docker", "#!/bin/sh\ntest \"$#\" = 5 && test \"$1 $2 $3 $4\" = 'image inspect --format {{.Id}}' && test \"$5\" = \"$EXPECTED_ADDRESS\" || { echo wrong-image-address >&2; exit 1; }\nif test \"$MISSING_IMAGE\" = true; then exit 1; fi\nprintf '%s\\n' \"$OBSERVED_IMAGE\"\n")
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
					writeOSBootstrapFixture(t, root, ".nvkr/bootstrap/gha-"+arch+"-fixture/nvkr", "#!/bin/sh\ntest \"$*\" = 'factory plan-digest --plan "+workspace+"/.runner/plan.json' || exit 1\nprintf '%s\\n' '"+planDigest+"'\n")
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
					expectedAddress := test.address
					if expectedAddress == "" {
						expectedAddress = image
					}
					command.Env = append(os.Environ(), "ARCH="+arch, "LIFECYCLE_OUTCOME="+test.outcome, "OBSERVED_IMAGE="+test.image,
						"MISSING_IMAGE="+missingImage, "EXPECTED_ADDRESS="+expectedAddress, "PATH="+filepath.Join(root, "bin")+":"+os.Getenv("PATH"))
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

// Keep the producer node exactly as serialized by the maintained compiler.
// A hand-written node can accidentally teach this test the workflow's mistake.
func committedDiskRuntimePlan(t *testing.T, arch string) (string, string, string) {
	t.Helper()
	root := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	raw, err := os.ReadFile(filepath.Join(root, ".github/nvkr-plan-store/steps/nvke-release", "nvke-node-image-"+arch, "linux-"+arch+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var build struct {
		ExecutionGraph struct{ Nodes []json.RawMessage }
	}
	if err := json.Unmarshal(raw, &build); err != nil {
		t.Fatal(err)
	}
	var selected json.RawMessage
	var buildDigest, component string
	var diskNodes int
	for _, rawNode := range build.ExecutionGraph.Nodes {
		var node struct {
			Kind, BuilderType string
			ProducedToolchain *struct{ BuildDigest, Component string }
			ToolchainProducer json.RawMessage
		}
		if err := json.Unmarshal(rawNode, &node); err != nil {
			t.Fatal(err)
		}
		if node.Kind != "build" || node.BuilderType != "vm-image" {
			continue
		}
		diskNodes++
		if node.ProducedToolchain == nil || len(node.ToolchainProducer) != 0 {
			t.Fatal("committed disk node must select producedToolchain, not toolchainProducer")
		}
		selected, buildDigest, component = rawNode, node.ProducedToolchain.BuildDigest, node.ProducedToolchain.Component
	}
	if diskNodes != 1 {
		t.Fatalf("committed Plan has %d disk producers; want exactly one", diskNodes)
	}
	return `{"builds":[{"name":"disk","executionGraph":{"nodes":[` + string(selected) + `]}}]}`, buildDigest, component
}
