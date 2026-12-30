// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// These contracts cover the two scripts that sit between `nvkr release validation-plan` and the hardware
// legs: the selection of the dispatch's targets, and the intake of a plan in the shape the planner emits.
// The fixture reproduces that shape from the planner's own types (its origins, plannerPlanDigest, test origin
// component and payload digests). They do not run the planner, authenticate a Release, or prove that the
// planner's output for a real Release is accepted: that needs an external run.

const (
	hardwareE2ESelectTool = "scripts/hardware-e2e-select.sh"
	// hardwareE2EProducerRun is the synthetic publication run an intake derived from the plan's own Release cites.
	hardwareE2EProducerRun = "9000000001"
)

// hardwareE2EGeneratedPlan is a plan in the shape `nvkr release validation-plan` emits, built only from
// synthetic values. It differs from the hand-written fixture where the planner does: release components carry
// the payload digest of their raw bytes, the node image's source version has origin release, what the node
// image carries is resolved from lock files, the bootloaders are the URLs the planner's inputs declare, the
// plan's digest is plannerPlanDigest, and the test origin names the component it came from with the tag the
// build resolved.
func hardwareE2EGeneratedPlan() map[string]any {
	plan := hardwareE2EValidationPlan()
	for target := range hardwareE2ETargets(plan) {
		for _, name := range []string{"controller", "capi-provisioned", "cli-amd64", "cli-arm64"} {
			component := hardwareE2EComponent(plan, target, name)
			component["payloadDigest"] = "sha256:" + hardwareE2EDigest("7")
		}
		hardwareE2EComponent(plan, target, "os-image")["origin"] = "release"
		for _, name := range []string{"kube", "cni-ovn"} {
			hardwareE2EComponent(plan, target, name)["origin"] = "resolved"
		}
		inputs := hardwareE2EInputs(plan, target)
		origin := inputs["testOrigin"].(map[string]any)
		origin["component"] = "controller"
		origin["tag"] = "controller/" + hardwareE2EVersion
		source := hardwareE2ETargets(plan)[target].(map[string]any)["source"].(map[string]any)
		source["plannerPlanDigest"] = "sha256:" + hardwareE2EDigest("5")
	}
	return plan
}

// hardwareE2EDerivedIntake runs the intake with no manifest file, the way the workflow does when the images
// are fetched over http-get, and returns the paths it used.
func hardwareE2EDerivedIntake(t *testing.T, plan map[string]any, extra ...string) (hardwareE2EResult, string) {
	t.Helper()
	scratch := t.TempDir()
	planFile := hardwareE2EWriteJSON(t, scratch, "plan.json", plan)
	out := filepath.Join(scratch, "out")
	args := append(append([]string{}, extra...), planFile, "-", out)
	return hardwareE2EIntake(t, args...), out
}

func TestHardwareE2EGeneratedPlanIntakeDerivesTheManifestFromTheRelease(t *testing.T) {
	plan := hardwareE2EGeneratedPlan()
	result, out := hardwareE2EDerivedIntake(t, plan, "--producer-run-id", hardwareE2EProducerRun)
	if result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	var record struct {
		ProducerRunID string `json:"producerRunId"`
		Overrides     []struct {
			Target    string `json:"target"`
			Component string `json:"component"`
		} `json:"overrides"`
		Replaced []struct {
			Slot         string         `json:"slot"`
			Source       map[string]any `json:"source"`
			Verification map[string]any `json:"verification"`
		} `json:"replaced"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
	if record.ProducerRunID != hardwareE2EProducerRun {
		t.Errorf("producerRunId = %q, want the run the dispatch named", record.ProducerRunID)
	}
	if len(record.Replaced) != 2 {
		t.Fatalf("replaced %d slots, want the two node images", len(record.Replaced))
	}
	wantSource := map[string]any{"kind": "nvkr-release", "version": hardwareE2EVersion, "reference": "oci://" + hardwareE2EReleaseRoot()}
	for _, replaced := range record.Replaced {
		if !reflect.DeepEqual(replaced.Source, wantSource) {
			t.Errorf("%s source = %v, want the plan's own Release at the image's version", replaced.Slot, replaced.Source)
		}
		if !reflect.DeepEqual(replaced.Verification, map[string]any{"method": "http-get"}) {
			t.Errorf("%s verification = %v, want http-get: a derived manifest cites no read-back", replaced.Slot, replaced.Verification)
		}
	}
	// The planner's own inputs declare the imagers, so a plan with no dispatched URL carries no override.
	if len(record.Overrides) != 0 {
		t.Errorf("overrides = %v, want none when the dispatch names no bootloader URL", record.Overrides)
	}
}

// A derived manifest says how each image is checked. http-get is the default, and --node-image-check s3-get has the
// check read the same object through the object store, because the CDN refuses a hosted runner's address.
func TestHardwareE2EGeneratedPlanIntakeNamesTheNodeImageCheck(t *testing.T) {
	read := func(t *testing.T, extra ...string) (hardwareE2EResult, map[string]string) {
		t.Helper()
		result, out := hardwareE2EDerivedIntake(t, hardwareE2EGeneratedPlan(), append([]string{"--producer-run-id", hardwareE2EProducerRun}, extra...)...)
		methods := map[string]string{}
		if result.exit == 0 {
			var record struct {
				Replaced []struct {
					Slot         string `json:"slot"`
					Verification struct {
						Method string `json:"method"`
					} `json:"verification"`
				} `json:"replaced"`
			}
			hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
			for _, replaced := range record.Replaced {
				methods[replaced.Slot] = replaced.Verification.Method
			}
		}
		return result, methods
	}
	for name, test := range map[string]struct {
		extra []string
		want  string
	}{
		"no flag keeps http-get":      {nil, "http-get"},
		"http-get named":              {[]string{"--node-image-check", "http-get"}, "http-get"},
		"s3-get named":                {[]string{"--node-image-check", "s3-get"}, "s3-get"},
		"s3-get with the other flags": {[]string{"--node-image-check", "s3-get", "--allow-node-image-version-skew"}, "s3-get"},
	} {
		t.Run(name, func(t *testing.T) {
			result, methods := read(t, test.extra...)
			if result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			if len(methods) != 2 || methods["os-image-amd64"] != test.want || methods["os-image-arm64"] != test.want {
				t.Errorf("verification methods = %v, want %s for both node images", methods, test.want)
			}
		})
	}
	for name, test := range map[string]struct {
		extra    []string
		fragment string
	}{
		"s3-readback is not derivable": {[]string{"--node-image-check", "s3-readback"}, "must be http-get or s3-get"},
		"an unknown method":            {[]string{"--node-image-check", "head-object"}, "must be http-get or s3-get"},
		"an empty method":              {[]string{"--node-image-check", ""}, "must be http-get or s3-get"},
		"named twice":                  {[]string{"--node-image-check", "s3-get", "--node-image-check", "http-get"}, "hardware-e2e-plan.sh"},
	} {
		t.Run(name, func(t *testing.T) {
			result, _ := read(t, test.extra...)
			if result.exit != 2 || !strings.Contains(result.output, test.fragment) {
				t.Errorf("exit %d, output %q; want a usage error (2) containing %q", result.exit, result.output, test.fragment)
			}
		})
	}
}

func TestHardwareE2EGeneratedPlanIntakeListsABootloaderOverride(t *testing.T) {
	plan := hardwareE2EGeneratedPlan()
	for target := range hardwareE2ETargets(plan) {
		hardwareE2EComponent(plan, target, "os-image-bootloader-amd64")["origin"] = "override"
	}
	result, out := hardwareE2EDerivedIntake(t, plan, "--producer-run-id", hardwareE2EProducerRun)
	if result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	var record struct {
		Overrides []struct {
			Target    string `json:"target"`
			Component string `json:"component"`
		} `json:"overrides"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
	// A bootloader URL a person supplied is their word, and the record lists it for the run summary, once for each target.
	var overridden []string
	for _, entry := range record.Overrides {
		overridden = append(overridden, entry.Target+" "+entry.Component)
	}
	want := []string{}
	for _, arch := range []string{"amd64", "arm64"} {
		want = append(want, hardwareE2ETargetID(arch)+" os-image-bootloader-amd64")
	}
	if !reflect.DeepEqual(overridden, want) {
		t.Errorf("overrides = %v, want %v", overridden, want)
	}
}

func TestHardwareE2EGeneratedPlanIntakeRefuses(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(plan map[string]any)
		exit    int
		code    string
		message string
	}{
		{"a test origin naming a component the target lacks", func(plan map[string]any) {
			hardwareE2EInputs(plan, 0)["testOrigin"].(map[string]any)["component"] = "kernel"
		}, 13, "NVKR-E-UNSUPPORTED", "names a component the target does not list"},
		{"a test origin with no tree hash", func(plan map[string]any) {
			delete(hardwareE2EInputs(plan, 0)["testOrigin"].(map[string]any), "treeHash")
		}, 13, "NVKR-E-UNSUPPORTED", "not a nvkr.dev/validation-plan/v1 document"},
		{"a test origin tag of another version", func(plan map[string]any) {
			hardwareE2EInputs(plan, 0)["testOrigin"].(map[string]any)["tag"] = "controller/v0.1.0"
		}, 22, "NVKR-E-VERIFY-FAILED", "do not come from the harness"},
		{"the retired planDigest spelling", func(plan map[string]any) {
			source := hardwareE2ETargets(plan)[0].(map[string]any)["source"].(map[string]any)
			delete(source, "plannerPlanDigest")
			source["planDigest"] = "sha256:" + hardwareE2EDigest("5")
		}, 13, "NVKR-E-UNSUPPORTED", "not a nvkr.dev/validation-plan/v1 document"},
		{"a malformed plannerPlanDigest", func(plan map[string]any) {
			hardwareE2ETargets(plan)[0].(map[string]any)["source"].(map[string]any)["plannerPlanDigest"] = "sha256:short"
		}, 13, "NVKR-E-UNSUPPORTED", "not a nvkr.dev/validation-plan/v1 document"},
		{"a release component with a malformed payload digest", func(plan map[string]any) {
			hardwareE2EComponent(plan, 0, "controller")["payloadDigest"] = "sha256:short"
		}, 13, "NVKR-E-UNSUPPORTED", "a component has fields, an origin or a value its kind does not allow"},
		{"a release component that is an override", func(plan map[string]any) {
			hardwareE2EComponent(plan, 0, "cli-amd64")["origin"] = "override"
		}, 13, "NVKR-E-UNSUPPORTED", "a component has fields, an origin or a value its kind does not allow"},
		{"a node image that is an override", func(plan map[string]any) {
			hardwareE2EComponent(plan, 0, "os-image-amd64")["origin"] = "override"
		}, 13, "NVKR-E-UNSUPPORTED", "a component has fields, an origin or a value its kind does not allow"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			plan := hardwareE2EGeneratedPlan()
			test.mutate(plan)
			result, out := hardwareE2EDerivedIntake(t, plan, "--producer-run-id", hardwareE2EProducerRun)
			hardwareE2EExpectFailure(t, result, test.exit, test.code, test.message)
			if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refusal must leave no partial output: %v", err)
			}
		})
	}
}

func TestHardwareE2EDerivedManifestNeedsTheProducerRunAndNothingElse(t *testing.T) {
	plan := hardwareE2EGeneratedPlan()
	for name, extra := range map[string][]string{
		"no producer run":            nil,
		"a producer run that is 0":   {"--producer-run-id", "0"},
		"a producer run with text":   {"--producer-run-id", "12ab"},
		"a producer run given twice": {"--producer-run-id", "1", "--producer-run-id", "2"},
	} {
		t.Run(name, func(t *testing.T) {
			result, _ := hardwareE2EDerivedIntake(t, plan, extra...)
			hardwareE2EExpectFailure(t, result, 2, "NVKR-E-USAGE", "")
		})
	}
	t.Run("a producer run beside a manifest file", func(t *testing.T) {
		planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, hardwareE2EOutputs())
		result := hardwareE2EIntake(t, "--producer-run-id", hardwareE2EProducerRun, planFile, outputs, out)
		hardwareE2EExpectFailure(t, result, 2, "NVKR-E-USAGE", "a manifest file carries its own producerRunId")
	})
	t.Run("a manifest file still reads a generated plan", func(t *testing.T) {
		planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, hardwareE2EOutputs())
		if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
			t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
		}
	})
}

// hardwareE2ESelect runs the selection tool and returns its result and the output path it was given.
func hardwareE2ESelect(t *testing.T, plan map[string]any, ids string) (hardwareE2EResult, string) {
	t.Helper()
	scratch := t.TempDir()
	planFile := hardwareE2EWriteJSON(t, scratch, "plan.json", plan)
	out := filepath.Join(scratch, "selected.json")
	return hardwareE2ERun(t, hardwareE2ESelectTool, planFile, ids, out), out
}

func TestHardwareE2ESelectKeepsExactlyTheNamedTargets(t *testing.T) {
	plan := hardwareE2EGeneratedPlan()
	third := hardwareE2ETarget("amd64")
	third["id"] = "e2e/dsx-amd64-ubuntu-24.04-kube-1.36"
	plan["targets"] = append(hardwareE2ETargets(plan), third)

	for name, test := range map[string]struct {
		ids  string
		keep []string
	}{
		"one target":    {hardwareE2ETargetID("amd64"), []string{hardwareE2ETargetID("amd64")}},
		"two targets":   {hardwareE2ETargetID("arm64") + "," + hardwareE2ETargetID("amd64"), []string{hardwareE2ETargetID("amd64"), hardwareE2ETargetID("arm64")}},
		"a third group": {"e2e/dsx-amd64-ubuntu-24.04-kube-1.36", []string{"e2e/dsx-amd64-ubuntu-24.04-kube-1.36"}},
	} {
		t.Run(name, func(t *testing.T) {
			result, out := hardwareE2ESelect(t, plan, test.ids)
			if result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			var selected map[string]any
			hardwareE2EReadJSON(t, out, &selected)
			var kept []string
			for _, target := range selected["targets"].([]any) {
				kept = append(kept, target.(map[string]any)["id"].(string))
			}
			if !reflect.DeepEqual(kept, test.keep) {
				t.Errorf("kept %v, want %v in the plan's own order", kept, test.keep)
			}
			// Nothing but the target list changes: the schema, the authority and the Release carry over, and each
			// kept target has the content the planner produced.
			original, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			var before map[string]any
			if err := json.Unmarshal(original, &before); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"schemaVersion", "qualificationAuthority", "release"} {
				if !reflect.DeepEqual(selected[field], before[field]) {
					t.Errorf("%s changed to %v from %v", field, selected[field], before[field])
				}
			}
			byID := map[string]any{}
			for _, target := range before["targets"].([]any) {
				byID[target.(map[string]any)["id"].(string)] = target
			}
			for _, target := range selected["targets"].([]any) {
				if id := target.(map[string]any)["id"].(string); !reflect.DeepEqual(target, byID[id]) {
					t.Errorf("target %s changed", id)
				}
			}
		})
	}
}

func TestHardwareE2ESelectRefuses(t *testing.T) {
	plan := hardwareE2EGeneratedPlan()
	known := hardwareE2ETargetID("amd64")
	for _, test := range []struct {
		name, ids string
		exit      int
		code      string
		message   string
	}{
		{"an id the plan does not hold", known + ",e2e/forge-nowhere", 41, "NVKR-E-RELEASE-INCOMPLETE", "holds no target named: e2e/forge-nowhere"},
		{"a duplicate", known + "," + known, 2, "NVKR-E-USAGE", "more than once"},
		{"an empty selection", "", 2, "NVKR-E-USAGE", "comma-separated list"},
		{"an empty entry", known + ",", 2, "NVKR-E-USAGE", "comma-separated list"},
		{"a space", known + ", " + hardwareE2ETargetID("arm64"), 2, "NVKR-E-USAGE", "comma-separated list"},
		{"an id without the e2e prefix", "forge-gb200-amd64", 2, "NVKR-E-USAGE", "comma-separated list"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, out := hardwareE2ESelect(t, plan, test.ids)
			hardwareE2EExpectFailure(t, result, test.exit, test.code, test.message)
			if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refusal must leave no partial output: %v", err)
			}
		})
	}
	t.Run("a plan with no targets", func(t *testing.T) {
		empty := map[string]any{"schemaVersion": "nvkr.dev/validation-plan/v1", "targets": []any{}}
		result, _ := hardwareE2ESelect(t, empty, known)
		hardwareE2EExpectFailure(t, result, 13, "NVKR-E-UNSUPPORTED", "")
	})
	t.Run("an output that exists", func(t *testing.T) {
		scratch := t.TempDir()
		planFile := hardwareE2EWriteJSON(t, scratch, "plan.json", plan)
		out := hardwareE2EWriteJSON(t, scratch, "selected.json", map[string]any{})
		hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESelectTool, planFile, known, out), 47, "NVKR-E-IMMUTABLE-VIOLATION", "")
	})
	t.Run("the wrong number of operands", func(t *testing.T) {
		hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESelectTool, "plan.json"), 2, "NVKR-E-USAGE", "")
	})
}
