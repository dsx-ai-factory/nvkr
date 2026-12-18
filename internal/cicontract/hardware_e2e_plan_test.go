// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// These contracts cover the plan intake script: what it accepts from a validation plan and a node
// image manifest, what it refuses, and what it writes for the later jobs. They prove the script's
// checks. They do not prove that a release exists at the references a plan names, that NVKR
// authenticated it, or that a machine boots what the plan describes.

// hardwareE2ENamespace is the synthetic registry namespace the Release root sits in. Every product
// reference is <namespace>/<output>@sha256:DIGEST beside it.
const hardwareE2ENamespace = "registry.example.test/team"

// hardwareE2EReleaseRoot is the synthetic Release publication root, as the plan spells it.
func hardwareE2EReleaseRoot() string {
	return hardwareE2ENamespace + "/releases@sha256:" + hardwareE2EDigest("9")
}

func hardwareE2EProduct(output, digestSeed string) string {
	return hardwareE2ENamespace + "/" + output + "@sha256:" + hardwareE2EDigest(digestSeed)
}

const hardwareE2EBootloader = "https://boot.example.test/qcow-imager-"

// hardwareE2EComponents are the components of one target, in the spellings the NVKR plan uses.
func hardwareE2EComponents() map[string]any {
	release := func(output, seed string) map[string]any {
		return map[string]any{"origin": "release", "version": hardwareE2EVersion, "reference": hardwareE2EProduct(output, seed)}
	}
	value := func(origin, version string) map[string]any {
		return map[string]any{"origin": origin, "version": version}
	}
	return map[string]any{
		"controller":                release("controller", "a"),
		"capi-provisioned":          release("capi", "b"),
		"cli-amd64":                 release("cli", "c"),
		"cli-arm64":                 release("cli-arm64", "d"),
		"os-image-amd64":            hardwareE2ENodeComponent("node-amd64", "e"),
		"os-image-arm64":            hardwareE2ENodeComponent("node-arm64", "f"),
		"os-image":                  value("resolved", hardwareE2EVersion),
		"os-image-bootloader-amd64": map[string]any{"origin": "resolved", "url": hardwareE2EBootloader + "amd64.efi"},
		"os-image-bootloader-arm64": map[string]any{"origin": "resolved", "url": hardwareE2EBootloader + "arm64.efi"},
		"kube":                      value("declared", "1.36.3"),
		"cni-ovn":                   value("declared", "2.4.2"),
		"kind":                      value("resolved", "v0.32.0"),
		"clusterctl":                value("resolved", "v1.13.6"),
		"nerdctl":                   value("resolved", "2.3.5"),
	}
}

// hardwareE2ENodeURL is where the plan says a node image is served, and where the manifest fixture's
// publication run recorded putting it: the content-addressed path of ADR-20, which ends with the hex of the
// node image's payload digest and has no file suffix.
func hardwareE2ENodeURL(seed string) string {
	return "https://cdn.example.test/nvkr-packages/os-image/blobs/sha256/" + hardwareE2EDigest(seed)
}

// hardwareE2ENodeComponent is a node image as the plan carries it: the release's product reference, the
// release's raw payload digest and the location the planner assumes the bytes are served at.
func hardwareE2ENodeComponent(output, seed string) map[string]any {
	return map[string]any{
		"origin": "release", "version": hardwareE2EVersion, "reference": hardwareE2EProduct(output, seed),
		"url": hardwareE2ENodeURL(seed), "payloadDigest": "sha256:" + hardwareE2EDigest(seed),
	}
}

// hardwareE2ETargetID is the id the target of an architecture carries.
func hardwareE2ETargetID(arch string) string {
	return "e2e/forge-gb200-" + arch + "-ubuntu-24.04-kube-1.36"
}

func hardwareE2ETarget(arch string) map[string]any {
	return map[string]any{
		"id":       hardwareE2ETargetID(arch),
		"executor": "nvke-e2e-gotest",
		"inputs": map[string]any{
			"suite":   "nvke/e2e",
			"testEnv": "forge-gb200-" + arch + "-ubuntu-24.04-kube-1.36",
			"capabilities": map[string]any{
				"arch": arch, "gpu": "gb200", "kube": "1.36", "provider": hardwareE2EHarnessProvider, "ubuntu": "24.04",
			},
			"testParams": map[string]any{"tenantWorkers": "2", "suiteTimeoutMinutes": "240"},
			"testOrigin": map[string]any{
				"repo": "https://github.com/dsx-ai-factory/nvke", "commit": hardwareE2ECommit,
				"treeHash": hardwareE2EDigest("1")[:40], "tag": hardwareE2EVersion,
			},
			"components": hardwareE2EComponents(),
		},
		"source": map[string]any{"planner": "nvke-qualify", "combination": "combination-1"},
	}
}

// hardwareE2EValidationPlan is an accepted plan built only from synthetic values.
func hardwareE2EValidationPlan() map[string]any {
	return map[string]any{
		"schemaVersion":          "nvkr.dev/validation-plan/v1",
		"qualificationAuthority": "none",
		"release":                map[string]any{"reference": hardwareE2EReleaseRoot()},
		"targets":                []any{hardwareE2ETarget("amd64"), hardwareE2ETarget("arm64")},
	}
}

func hardwareE2ETargets(plan map[string]any) []any { return plan["targets"].([]any) }

// hardwareE2EComponent returns the component of one target, for a test to edit in place.
func hardwareE2EComponent(plan map[string]any, target int, name string) map[string]any {
	inputs := hardwareE2ETargets(plan)[target].(map[string]any)["inputs"].(map[string]any)
	return inputs["components"].(map[string]any)[name].(map[string]any)
}

func hardwareE2EInputs(plan map[string]any, target int) map[string]any {
	return hardwareE2ETargets(plan)[target].(map[string]any)["inputs"].(map[string]any)
}

// hardwareE2EOutputs is an accepted node image manifest built only from synthetic values: the plan's
// release published both images, and the lane fetches each itself.
func hardwareE2EOutputs() map[string]any {
	image := func(url, digest string) map[string]any {
		return map[string]any{"url": url, "sha256": hardwareE2EDigest(digest), "verification": map[string]any{"method": "http-get"}, "source": map[string]any{
			"kind": "nvkr-release", "reference": "oci://" + hardwareE2EReleaseRoot(), "version": hardwareE2EVersion,
		}}
	}
	return map[string]any{
		"schema":        "nvkr.dev/hardware-e2e-outputs/v1",
		"producerRunId": "1234567890",
		"outputs": map[string]any{
			"os-image-amd64": image(hardwareE2ENodeURL("e"), "e"),
			"os-image-arm64": image(hardwareE2ENodeURL("f"), "f"),
		},
	}
}

func hardwareE2ESlots(manifest map[string]any) map[string]any {
	return manifest["outputs"].(map[string]any)
}

// hardwareE2ENodeSource returns a node image's source object, for a test to edit in place.
func hardwareE2ENodeSource(manifest map[string]any, slot string) map[string]any {
	return hardwareE2ESlots(manifest)[slot].(map[string]any)["source"].(map[string]any)
}

// hardwareE2EVerification returns a node image's verification object, for a test to edit in place.
func hardwareE2EVerification(manifest map[string]any, slot string) map[string]any {
	return hardwareE2ESlots(manifest)[slot].(map[string]any)["verification"].(map[string]any)
}

// hardwareE2EPublicationRun is the synthetic run a read-back verification cites.
const hardwareE2EPublicationRun = "https://github.com/dsx-ai-factory/nvkr/actions/runs/9000000001/attempts/1"

// hardwareE2EReadback is the verification the publication workflow records for an image it read back.
func hardwareE2EReadback() map[string]any {
	return map[string]any{
		"method": "s3-readback", "run": hardwareE2EPublicationRun, "bytes": hardwareE2ENodeImageBytes,
		"qcow2Version": 3, "virtualSizeBytes": 12 << 30,
	}
}

// hardwareE2EUseReadback makes every node image in the manifest a published, read-back one.
func hardwareE2EUseReadback(manifest map[string]any) {
	for _, slot := range []string{"os-image-amd64", "os-image-arm64"} {
		hardwareE2ESlots(manifest)[slot].(map[string]any)["verification"] = hardwareE2EReadback()
	}
}

// hardwareE2EIntakeFiles writes a plan and a manifest and returns their paths and a fresh OUT.
func hardwareE2EIntakeFiles(t *testing.T, plan, manifest map[string]any) (planFile, outputsFile, out string) {
	t.Helper()
	scratch := t.TempDir()
	return hardwareE2EWriteJSON(t, scratch, "plan.json", plan), hardwareE2EWriteJSON(t, scratch, "outputs.json", manifest), filepath.Join(scratch, "out")
}

// hardwareE2EIntake runs the intake tool for the fixture subject. The arguments are the other flags,
// if any, and then the operands from PLAN onward.
func hardwareE2EIntake(t *testing.T, args ...string) hardwareE2EResult {
	t.Helper()
	return hardwareE2EIntakeFor(t, hardwareE2ECommit, hardwareE2EVersion, args...)
}

func hardwareE2EIntakeFor(t *testing.T, commit, version string, args ...string) hardwareE2EResult {
	t.Helper()
	return hardwareE2ERun(t, hardwareE2EPlanTool, append([]string{"--subject-commit", commit, "--subject-version", version}, args...)...)
}

// hardwareE2EIntakeRefuses runs the tool on a plan and a manifest, expects the refusal, and checks that
// it left no partial output.
func hardwareE2EIntakeRefuses(t *testing.T, plan, manifest map[string]any, exit int, code, message string) {
	t.Helper()
	planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, manifest)
	hardwareE2EExpectFailure(t, hardwareE2EIntake(t, planFile, outputs, out), exit, code, message)
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refusal must leave no partial output: %v", err)
	}
}

func hardwareE2EReadJSON(t *testing.T, filename string, into any) {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("decode %s: %v", filename, err)
	}
}

// The shipped planner leaves testParams out of a target that has none, so the intake accepts that and gives the
// stream empty parameters. This is the shape the planner emits for the maintained streams.
func TestHardwareE2EPlanIntakeAcceptsATargetWithNoTestParams(t *testing.T) {
	plan := hardwareE2EValidationPlan()
	for index := range hardwareE2ETargets(plan) {
		delete(hardwareE2EInputs(plan, index), "testParams")
	}
	planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, hardwareE2EOutputs())
	result := hardwareE2EIntake(t, planFile, outputs, out)
	if result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	var derived struct {
		Combinations []struct {
			Streams []struct {
				Parameters map[string]any `json:"parameters"`
			} `json:"streams"`
		} `json:"combinations"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "harness-plan.json"), &derived)
	count := 0
	for _, combination := range derived.Combinations {
		for _, stream := range combination.Streams {
			count++
			if stream.Parameters == nil || len(stream.Parameters) != 0 {
				t.Errorf("a target with no testParams must give its stream empty parameters, got %v", stream.Parameters)
			}
		}
	}
	if count == 0 {
		t.Fatal("the derived plan holds no streams")
	}
}

// s3-get has the check read the object through the object store, and takes no other field.
func TestHardwareE2EPlanIntakeAcceptsAnS3GetVerification(t *testing.T) {
	plan, manifest := hardwareE2EValidationPlan(), hardwareE2EOutputs()
	for _, slot := range []string{"os-image-amd64", "os-image-arm64"} {
		hardwareE2EVerification(manifest, slot)["method"] = "s3-get"
	}
	planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, manifest)
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	var record struct {
		Replaced []struct {
			Slot         string         `json:"slot"`
			Verification map[string]any `json:"verification"`
		} `json:"replaced"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
	if len(record.Replaced) != 2 {
		t.Fatalf("replaced %d node images, want 2", len(record.Replaced))
	}
	for _, replaced := range record.Replaced {
		if !reflect.DeepEqual(replaced.Verification, map[string]any{"method": "s3-get"}) {
			t.Errorf("%s verification = %v, want exactly {method: s3-get}", replaced.Slot, replaced.Verification)
		}
	}

	// It names no bucket, run or size: the check reads those from the object store, and a field the lane does not
	// read would be a claim nothing checks.
	extra := hardwareE2EOutputs()
	for _, slot := range []string{"os-image-amd64", "os-image-arm64"} {
		hardwareE2EVerification(extra, slot)["method"] = "s3-get"
	}
	hardwareE2EVerification(extra, "os-image-amd64")["bucket"] = "some-bucket"
	planFile, outputs, out = hardwareE2EIntakeFiles(t, plan, extra)
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 49 {
		t.Errorf("an s3-get verification with another field: exit %d, want 49:\n%s", result.exit, result.output)
	}
}

// --node-image-check chooses the method of a derived manifest. A manifest file names its own, so the flag beside one
// would be a second, silent choice.
func TestHardwareE2EPlanIntakeRefusesANodeImageCheckBesideAManifest(t *testing.T) {
	planFile, outputs, out := hardwareE2EIntakeFiles(t, hardwareE2EValidationPlan(), hardwareE2EOutputs())
	result := hardwareE2EIntake(t, "--node-image-check", "s3-get", planFile, outputs, out)
	if result.exit != 2 || !strings.Contains(result.output, "a manifest file names its own verification") {
		t.Errorf("exit %d, output %q; want usage error 2 saying a manifest names its own verification", result.exit, result.output)
	}
}

func TestHardwareE2EPlanIntakeAccepts(t *testing.T) {
	plan, manifest := hardwareE2EValidationPlan(), hardwareE2EOutputs()
	planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, manifest)
	result := hardwareE2EIntake(t, planFile, outputs, out)
	if result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}

	// The plan reaches the later jobs byte for byte, and the record names its digest.
	planBytes, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(filepath.Join(out, "plan.json"))
	if err != nil || string(copied) != string(planBytes) {
		t.Errorf("plan.json must be the plan exactly as given: %v", err)
	}

	var record struct {
		Schema  string `json:"schema"`
		Subject struct {
			Commit  string `json:"commit"`
			Version string `json:"version"`
		} `json:"subject"`
		Plan struct {
			SHA256  string `json:"sha256"`
			Release string `json:"release"`
		} `json:"plan"`
		ProducerRunID        string `json:"producerRunId"`
		NodeImageVersionSkew *bool  `json:"nodeImageVersionSkew"`
		Replaced             []struct {
			Slot         string         `json:"slot"`
			From         string         `json:"from"`
			To           string         `json:"to"`
			SHA256       string         `json:"sha256"`
			Source       map[string]any `json:"source"`
			Verification map[string]any `json:"verification"`
		} `json:"replaced"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
	if record.Schema != "nvkr.dev/hardware-e2e-substitutions/v1" || record.ProducerRunID != "1234567890" ||
		record.Subject.Commit != hardwareE2ECommit || record.Subject.Version != hardwareE2EVersion {
		t.Errorf("record identity = %+v", record)
	}
	if record.Plan.SHA256 != hardwareE2ESHA256(planBytes) || record.Plan.Release != hardwareE2EReleaseRoot() {
		t.Errorf("record plan = %+v, want the digest of the plan bytes and its release", record.Plan)
	}
	if record.NodeImageVersionSkew == nil || *record.NodeImageVersionSkew {
		t.Errorf("nodeImageVersionSkew = %v, want an explicit false when every image is at the subject's version", record.NodeImageVersionSkew)
	}
	slots := hardwareE2ESlots(manifest)
	if len(record.Replaced) != 2 {
		t.Fatalf("replaced %d slots, want the two node images", len(record.Replaced))
	}
	for _, replaced := range record.Replaced {
		entry, ok := slots[replaced.Slot].(map[string]any)
		if !ok {
			t.Fatalf("replaced names %q, which is not a node image slot", replaced.Slot)
		}
		wantFrom := hardwareE2EComponent(plan, 0, replaced.Slot)["reference"]
		if replaced.From != wantFrom || replaced.To != entry["url"] || replaced.SHA256 != entry["sha256"] ||
			!reflect.DeepEqual(any(replaced.Source), entry["source"]) || !reflect.DeepEqual(any(replaced.Verification), entry["verification"]) {
			t.Errorf("replaced %+v, want the plan's reference beside the manifest's url, sha256, source and verification", replaced)
		}
	}

	// The harness view lets the harness's own steps decide what a stream is, from the targets alone.
	var harness struct {
		Commit       string `json:"commit"`
		Combinations []struct {
			ID         string `json:"id"`
			Components []struct {
				Name, Version, VersionStrategy string
			} `json:"components"`
			Dependencies []struct {
				Name, Version, URL string
			} `json:"dependencies"`
			Streams []struct {
				Name         string         `json:"name"`
				Capabilities map[string]any `json:"capabilities"`
				Parameters   map[string]any `json:"parameters"`
				Dependencies []struct {
					Name, Version, URL string
				} `json:"dependencies"`
			} `json:"streams"`
		} `json:"combinations"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "harness-plan.json"), &harness)
	if harness.Commit != hardwareE2ECommit || len(harness.Combinations) != 2 {
		t.Fatalf("harness plan = commit %s, %d combinations; want the dispatch's commit and one per target", harness.Commit, len(harness.Combinations))
	}
	for i, arch := range []string{"amd64", "arm64"} {
		combination := harness.Combinations[i]
		if combination.ID != "combination-1" || len(combination.Streams) != 1 {
			t.Fatalf("combination %d = %+v", i, combination)
		}
		stream := combination.Streams[0]
		if want := hardwareE2EInputs(plan, i)["testEnv"]; stream.Name != want || stream.Capabilities["arch"] != arch {
			t.Errorf("stream = %s %v, want %v for %s", stream.Name, stream.Capabilities, want, arch)
		}
		if stream.Parameters["tenantWorkers"] != float64(2) || stream.Parameters["suiteTimeoutMinutes"] != float64(240) {
			t.Errorf("stream parameters = %v, want the run settings as numbers", stream.Parameters)
		}
		components := map[string]string{}
		for _, entry := range combination.Components {
			components[entry.Name] = entry.Version + "|" + entry.VersionStrategy
		}
		if components["controller"] != hardwareE2EVersion+"|commitDescribe" || components["cli"] != hardwareE2EVersion+"|" {
			t.Errorf("harness components = %v", components)
		}
		urls := map[string]string{}
		for _, entry := range combination.Dependencies {
			urls[entry.Name] = entry.URL
		}
		for _, entry := range stream.Dependencies {
			urls[entry.Name] = entry.URL
		}
		for _, slot := range []string{"cli-amd64", "cli-arm64"} {
			if want := "oci://" + hardwareE2EComponent(plan, i, slot)["reference"].(string); urls[slot] != want {
				t.Errorf("target %d %s url = %q, want %q", i, slot, urls[slot], want)
			}
		}
		for _, slot := range []string{"os-image-amd64", "os-image-arm64"} {
			if want := slots[slot].(map[string]any)["url"]; urls[slot] != want {
				t.Errorf("target %d %s url = %q, want the served url %v", i, slot, urls[slot], want)
			}
		}
	}
}

func TestHardwareE2EPlanIntakeRefusesPlans(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(plan map[string]any)
		wantExit int
		wantCode string
	}{
		{"another schema version", func(p map[string]any) { p["schemaVersion"] = "nvkr.dev/validation-plan/v2" }, 13, "NVKR-E-UNSUPPORTED"},
		{"a plan that claims qualification", func(p map[string]any) { p["qualificationAuthority"] = "qualified" }, 13, "NVKR-E-UNSUPPORTED"},
		{"a plan with no qualification authority", func(p map[string]any) { delete(p, "qualificationAuthority") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a field the lane does not read", func(p map[string]any) { p["trusted"] = true }, 13, "NVKR-E-UNSUPPORTED"},
		{"no release", func(p map[string]any) { delete(p, "release") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a release with a field the lane does not know", func(p map[string]any) { p["release"].(map[string]any)["trusted"] = true }, 13, "NVKR-E-UNSUPPORTED"},
		{"no targets", func(p map[string]any) { p["targets"] = []any{} }, 13, "NVKR-E-UNSUPPORTED"},
		{"targets that are not a list", func(p map[string]any) { p["targets"] = map[string]any{} }, 13, "NVKR-E-UNSUPPORTED"},
		{"a target with an unknown executor", func(p map[string]any) {
			hardwareE2ETargets(p)[0].(map[string]any)["executor"] = "shell"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a target id outside the e2e namespace", func(p map[string]any) { hardwareE2ETargets(p)[0].(map[string]any)["id"] = "bench/forge" }, 13, "NVKR-E-UNSUPPORTED"},
		{"two targets with one id", func(p map[string]any) {
			hardwareE2ETargets(p)[1].(map[string]any)["id"] = hardwareE2ETargetID("amd64")
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"two targets with one combination and stream", func(p map[string]any) {
			hardwareE2EInputs(p, 1)["testEnv"] = hardwareE2EInputs(p, 0)["testEnv"]
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"another suite", func(p map[string]any) { hardwareE2EInputs(p, 0)["suite"] = "nvke/other" }, 13, "NVKR-E-UNSUPPORTED"},
		{"an architecture the lane cannot run", func(p map[string]any) {
			hardwareE2EInputs(p, 0)["capabilities"].(map[string]any)["arch"] = "riscv64"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a capability that is not text", func(p map[string]any) { hardwareE2EInputs(p, 0)["capabilities"].(map[string]any)["gpu"] = 1 }, 13, "NVKR-E-UNSUPPORTED"},
		{"a missing capability", func(p map[string]any) { delete(hardwareE2EInputs(p, 0)["capabilities"].(map[string]any), "provider") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a run setting the lane does not read", func(p map[string]any) {
			hardwareE2EInputs(p, 0)["testParams"].(map[string]any)["skipTeardown"] = "true"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a kaps-bench recipe setting, which the lane does not run", func(p map[string]any) {
			hardwareE2EInputs(p, 0)["testParams"].(map[string]any)["kapsBenchRecipes"] = "recipe-a"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a run setting that is a number", func(p map[string]any) {
			hardwareE2EInputs(p, 0)["testParams"].(map[string]any)["tenantWorkers"] = 2
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a tenant worker count of zero", func(p map[string]any) {
			hardwareE2EInputs(p, 0)["testParams"].(map[string]any)["tenantWorkers"] = "0"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a source from another planner", func(p map[string]any) {
			hardwareE2ETargets(p)[0].(map[string]any)["source"].(map[string]any)["planner"] = "hand"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a plan digest that is not a typed digest", func(p map[string]any) {
			hardwareE2ETargets(p)[0].(map[string]any)["source"].(map[string]any)["planDigest"] = hardwareE2EDigest("1")
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a component the lane does not stage", func(p map[string]any) {
			hardwareE2EInputs(p, 1)["components"].(map[string]any)["extra"] = map[string]any{"origin": "declared", "version": "1.0.0"}
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a missing component", func(p map[string]any) { delete(hardwareE2EInputs(p, 1)["components"].(map[string]any), "cli-arm64") }, 41, "NVKR-E-RELEASE-INCOMPLETE"},
		{"a controller that is not from the release", func(p map[string]any) { hardwareE2EComponent(p, 0, "controller")["origin"] = "declared" }, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image without a version", func(p map[string]any) { delete(hardwareE2EComponent(p, 0, "os-image-amd64"), "version") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image without a url", func(p map[string]any) { delete(hardwareE2EComponent(p, 0, "os-image-amd64"), "url") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image without a payload digest", func(p map[string]any) { delete(hardwareE2EComponent(p, 0, "os-image-arm64"), "payloadDigest") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image payload digest that is not typed", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "os-image-arm64")["payloadDigest"] = hardwareE2EDigest("f")
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image url over http", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "os-image-amd64")["url"] = "http://cdn.example.test/n.qcow2"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image url that is not a content-addressed blob", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "os-image-amd64")["url"] = "https://cdn.example.test/n.img"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image url that keeps a file suffix after the digest", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "os-image-amd64")["url"] = hardwareE2ENodeURL("e") + ".qcow2"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image url that names another digest than the payload's", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "os-image-amd64")["url"] = hardwareE2ENodeURL("1")
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a node image with a field the lane does not know", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "os-image-amd64")["trusted"] = true
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"targets that serve one node image from two urls", func(p map[string]any) {
			hardwareE2EComponent(p, 1, "os-image-amd64")["url"] = "https://other.example.test/nvkr-packages/os-image/blobs/sha256/" + hardwareE2EDigest("e")
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"targets that carry two payload digests for one node image", func(p map[string]any) {
			hardwareE2EComponent(p, 1, "os-image-amd64")["payloadDigest"] = "sha256:" + hardwareE2EDigest("1")
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"no test origin", func(p map[string]any) { delete(hardwareE2EInputs(p, 0), "testOrigin") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a test origin without a commit", func(p map[string]any) { delete(hardwareE2EInputs(p, 1)["testOrigin"].(map[string]any), "commit") }, 13, "NVKR-E-UNSUPPORTED"},
		{"a test origin commit that is not a full commit", func(p map[string]any) {
			hardwareE2EInputs(p, 0)["testOrigin"].(map[string]any)["commit"] = "main"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a test origin with a field the lane does not know", func(p map[string]any) {
			hardwareE2EInputs(p, 0)["testOrigin"].(map[string]any)["branch"] = "main"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"an override on a release component", func(p map[string]any) { hardwareE2EComponent(p, 0, "controller")["origin"] = "override" }, 13, "NVKR-E-UNSUPPORTED"},
		{"an override on a node image", func(p map[string]any) { hardwareE2EComponent(p, 0, "os-image-amd64")["origin"] = "override" }, 13, "NVKR-E-UNSUPPORTED"},
		{"a bootloader over http", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "os-image-bootloader-amd64")["url"] = "http://boot.example.test/qcow-imager.efi"
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a declared version of latest", func(p map[string]any) { hardwareE2EComponent(p, 0, "kube")["version"] = "latest" }, 13, "NVKR-E-UNSUPPORTED"},
		{"a component origin the lane does not know", func(p map[string]any) { hardwareE2EComponent(p, 0, "kind")["origin"] = "trusted" }, 13, "NVKR-E-UNSUPPORTED"},
		{"a release version that is not a tag", func(p map[string]any) { hardwareE2EComponent(p, 0, "cli-amd64")["version"] = "main" }, 13, "NVKR-E-UNSUPPORTED"},
		{"targets that name different node images for one slot", func(p map[string]any) {
			hardwareE2EComponent(p, 1, "os-image-amd64")["reference"] = hardwareE2EProduct("node-amd64", "1")
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"a release pinned by tag", func(p map[string]any) {
			p["release"] = map[string]any{"reference": hardwareE2ENamespace + "/releases:v1"}
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a release with a scheme", func(p map[string]any) {
			p["release"] = map[string]any{"reference": "oci://" + hardwareE2EReleaseRoot()}
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a component pinned by tag", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "controller")["reference"] = hardwareE2ENamespace + "/controller:" + hardwareE2EVersion
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a component with a short digest", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "cli-arm64")["reference"] = hardwareE2ENamespace + "/cli@sha256:abc123"
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a component with no digest", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "capi-provisioned")["reference"] = hardwareE2ENamespace + "/capi"
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a component reference with a scheme", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "controller")["reference"] = "oci://" + hardwareE2EProduct("controller", "a")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a component in another namespace", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "controller")["reference"] = "registry.example.test/other/controller@sha256:" + hardwareE2EDigest("a")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a component on another registry", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "controller")["reference"] = "other.example.test/team/controller@sha256:" + hardwareE2EDigest("a")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a component below the release's namespace", func(p map[string]any) {
			hardwareE2EComponent(p, 0, "controller")["reference"] = hardwareE2ENamespace + "/deeper/controller@sha256:" + hardwareE2EDigest("a")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := hardwareE2EValidationPlan()
			test.mutate(plan)
			hardwareE2EIntakeRefuses(t, plan, hardwareE2EOutputs(), test.wantExit, test.wantCode, "")
		})
	}
}

// The per-output <namespace>/releases-<output> repositories hold internal metadata roots, with no payload
// layers, so a reference to one would stage nothing. The refusal says so, rather than only that the
// reference is not the product reference.
func TestHardwareE2EPlanIntakeSaysWhyAnInternalMetadataRootIsNotTheArtifact(t *testing.T) {
	plan := hardwareE2EValidationPlan()
	hardwareE2EComponent(plan, 0, "cli-amd64")["reference"] = hardwareE2ENamespace + "/releases-cli@sha256:" + hardwareE2EDigest("c")
	hardwareE2EIntakeRefuses(t, plan, hardwareE2EOutputs(), 49, "NVKR-E-UNPINNED-INPUT",
		"a releases-<output> repository is an internal metadata root, not the artifact")
}

func TestHardwareE2EPlanIntakeRefusesNonJSONPlans(t *testing.T) {
	good, err := json.Marshal(hardwareE2EValidationPlan())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"not JSON":      []byte("not a plan\n"),
		"an empty file": nil,
		"a JSON array":  []byte("[]\n"),
		"two documents": append(append(slices.Clone(good), '\n'), good...),
	} {
		t.Run(name, func(t *testing.T) {
			scratch := t.TempDir()
			planFile := filepath.Join(scratch, "plan.json")
			if err := os.WriteFile(planFile, content, 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(scratch, "out")
			outputs := hardwareE2EWriteJSON(t, scratch, "outputs.json", hardwareE2EOutputs())
			hardwareE2EExpectFailure(t, hardwareE2EIntake(t, planFile, outputs, out), 13, "NVKR-E-UNSUPPORTED", "")
			if _, err := os.Lstat(out); err == nil {
				t.Error("a refusal left an output directory")
			}
		})
	}
}

// The dispatch names the subject; the plan describes one. A plan whose release components were built at
// another version than the dispatch asked for must not reach a machine.
func TestHardwareE2EPlanIntakeRefusesAPlanOfAnotherVersion(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(plan map[string]any)
		wantNamed string
	}{
		{"the controller", func(p map[string]any) { hardwareE2EComponent(p, 0, "controller")["version"] = "v0.23.0" }, hardwareE2ETargetID("amd64") + ": controller is v0.23.0"},
		{"capi-provisioned", func(p map[string]any) { hardwareE2EComponent(p, 1, "capi-provisioned")["version"] = "v0.23.0" }, hardwareE2ETargetID("arm64") + ": capi-provisioned is v0.23.0"},
		{"the other architecture's cli", func(p map[string]any) { hardwareE2EComponent(p, 0, "cli-arm64")["version"] = "v0.23.0" }, "cli-arm64 is v0.23.0"},
		{"the resolved os-image version", func(p map[string]any) { hardwareE2EComponent(p, 0, "os-image")["version"] = "v0.23.0" }, "os-image is v0.23.0"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := hardwareE2EValidationPlan()
			test.mutate(plan)
			hardwareE2EIntakeRefuses(t, plan, hardwareE2EOutputs(), 22, "NVKR-E-VERIFY-FAILED", test.wantNamed)
		})
	}
	t.Run("a dispatch for another version", func(t *testing.T) {
		planFile, outputs, out := hardwareE2EIntakeFiles(t, hardwareE2EValidationPlan(), hardwareE2EOutputs())
		result := hardwareE2EIntakeFor(t, hardwareE2ECommit, "v0.24.0-rc.11", "--allow-node-image-version-skew", planFile, outputs, out)
		hardwareE2EExpectFailure(t, result, 22, "NVKR-E-VERIFY-FAILED", "does not describe v0.24.0-rc.11")
		if _, err := os.Lstat(out); err == nil {
			t.Error("a refusal left an output directory")
		}
	})
}

func TestHardwareE2EPlanIntakeRefusesNodeImageManifests(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(manifest map[string]any)
		wantExit int
		wantCode string
	}{
		{"node image over http", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["url"] = "http://cdn.example.test/node.qcow2"
		}, 29, "NVKR-E-ENGINE-CAPABILITY"},
		{"node image as an OCI artifact", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-arm64"].(map[string]any)["url"] = "oci://registry.example.test/team/node@sha256:" + hardwareE2EDigest("f")
		}, 29, "NVKR-E-ENGINE-CAPABILITY"},
		{"node image that is not a content-addressed blob", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-arm64"].(map[string]any)["url"] = "https://cdn.example.test/node.img"
		}, 29, "NVKR-E-ENGINE-CAPABILITY"},
		{"node image URL with a query string", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-arm64"].(map[string]any)["url"] = hardwareE2ENodeURL("f") + "?token=synthetic"
		}, 29, "NVKR-E-ENGINE-CAPABILITY"},
		{"node image that names a sha256 other than the plan's", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["sha256"] = hardwareE2EDigest("1")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"node image that names a url other than the plan's", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["url"] = "https://other.example.test/nvkr-packages/os-image/blobs/sha256/" + hardwareE2EDigest("e")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"node image entry with a field the lane does not know", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["trusted"] = true
		}, 2, "NVKR-E-USAGE"},
		{"node image with a short sha256", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["sha256"] = "abc"
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"node image with no source", func(m map[string]any) { delete(hardwareE2ESlots(m)["os-image-amd64"].(map[string]any), "source") }, 49, "NVKR-E-UNPINNED-INPUT"},
		{"node image source of an unknown kind", func(m map[string]any) { hardwareE2ENodeSource(m, "os-image-amd64")["kind"] = "docker-hub" }, 49, "NVKR-E-UNPINNED-INPUT"},
		{"CI run source that names an OCI reference", func(m map[string]any) {
			source := hardwareE2ENodeSource(m, "os-image-amd64")
			source["kind"], source["reference"] = "ci-run", "oci://registry.example.test/team/node@sha256:"+hardwareE2EDigest("e")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"release source that names an https reference", func(m map[string]any) {
			hardwareE2ENodeSource(m, "os-image-arm64")["reference"] = "https://ci.example.test/runs/9001"
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"release source pinned by tag", func(m map[string]any) {
			hardwareE2ENodeSource(m, "os-image-arm64")["reference"] = "oci://" + hardwareE2ENamespace + "/releases:" + hardwareE2EVersion
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"source version without the v prefix", func(m map[string]any) { hardwareE2ENodeSource(m, "os-image-amd64")["version"] = "0.24.0" }, 49, "NVKR-E-UNPINNED-INPUT"},
		{"source version of latest", func(m map[string]any) { hardwareE2ENodeSource(m, "os-image-amd64")["version"] = "latest" }, 49, "NVKR-E-UNPINNED-INPUT"},
		{"source with a field the lane does not know", func(m map[string]any) { hardwareE2ENodeSource(m, "os-image-amd64")["trusted"] = true }, 49, "NVKR-E-UNPINNED-INPUT"},
		{"source reference with credentials", func(m map[string]any) {
			source := hardwareE2ENodeSource(m, "os-image-amd64")
			source["kind"], source["reference"] = "ci-run", "https://user@ci.example.test/runs/1"
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"source reference with whitespace", func(m map[string]any) {
			source := hardwareE2ENodeSource(m, "os-image-amd64")
			source["kind"], source["reference"] = "ci-run", "https://ci.example.test/runs/1 and more"
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"source that is not an object", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["source"] = "https://ci.example.test/runs/1"
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a release source citing another release than the plan's", func(m map[string]any) {
			hardwareE2ENodeSource(m, "os-image-arm64")["reference"] = "oci://" + hardwareE2ENamespace + "/releases@sha256:" + hardwareE2EDigest("1")
		}, 49, "NVKR-E-UNPINNED-INPUT"},
		{"a release node image built at another version than the plan's", func(m map[string]any) { hardwareE2ENodeSource(m, "os-image-amd64")["version"] = "v0.23.1" }, 49, "NVKR-E-UNPINNED-INPUT"},
		{"missing slot", func(m map[string]any) { delete(hardwareE2ESlots(m), "os-image-arm64") }, 41, "NVKR-E-RELEASE-INCOMPLETE"},
		{"an OCI slot, which the plan supplies", func(m map[string]any) {
			hardwareE2ESlots(m)["controller"] = map[string]any{"url": "oci://" + hardwareE2EProduct("controller", "a")}
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"unknown slot", func(m map[string]any) {
			hardwareE2ESlots(m)["kind"] = map[string]any{"url": "https://cdn.example.test/kind"}
		}, 13, "NVKR-E-UNSUPPORTED"},
		{"an entry with no source", func(m map[string]any) { hardwareE2ESlots(m)["os-image-amd64"] = map[string]any{} }, 49, "NVKR-E-UNPINNED-INPUT"},
		{"non-numeric producer run id", func(m map[string]any) { m["producerRunId"] = "latest" }, 2, "NVKR-E-USAGE"},
		{"unsupported manifest schema", func(m map[string]any) { m["schema"] = "nvkr.dev/hardware-e2e-outputs/v2" }, 2, "NVKR-E-USAGE"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := hardwareE2EOutputs()
			test.mutate(manifest)
			hardwareE2EIntakeRefuses(t, hardwareE2EValidationPlan(), manifest, test.wantExit, test.wantCode, "")
		})
	}
}

func TestHardwareE2EPlanIntakeRequiresEachNodeImageToNameHowItIsChecked(t *testing.T) {
	const message = "node images must name their verification"
	editReadback := func(slot string, edit func(verification map[string]any)) func(map[string]any) {
		return func(m map[string]any) {
			verification := hardwareE2EReadback()
			edit(verification)
			hardwareE2ESlots(m)[slot].(map[string]any)["verification"] = verification
		}
	}
	tests := []struct {
		name   string
		mutate func(manifest map[string]any)
	}{
		{"no verification on amd64", func(m map[string]any) { delete(hardwareE2ESlots(m)["os-image-amd64"].(map[string]any), "verification") }},
		{"no verification on arm64", func(m map[string]any) { delete(hardwareE2ESlots(m)["os-image-arm64"].(map[string]any), "verification") }},
		{"verification that is not an object", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["verification"] = "http-get"
		}},
		{"verification that is null", func(m map[string]any) { hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["verification"] = nil }},
		{"verification with no method", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["verification"] = map[string]any{}
		}},
		{"verification of an unknown method", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["verification"] = map[string]any{"method": "head-object"}
		}},
		{"verification of a method in another case", func(m map[string]any) {
			hardwareE2ESlots(m)["os-image-amd64"].(map[string]any)["verification"] = map[string]any{"method": "HTTP-GET"}
		}},
		{"a fetch that cites a run", func(m map[string]any) {
			hardwareE2EVerification(m, "os-image-amd64")["run"] = hardwareE2EPublicationRun
		}},
		{"a read-back with no run", editReadback("os-image-amd64", func(v map[string]any) { delete(v, "run") })},
		{"a read-back with no bytes", editReadback("os-image-amd64", func(v map[string]any) { delete(v, "bytes") })},
		{"a read-back with no qcow2 version", editReadback("os-image-arm64", func(v map[string]any) { delete(v, "qcow2Version") })},
		{"a read-back with no virtual size", editReadback("os-image-arm64", func(v map[string]any) { delete(v, "virtualSizeBytes") })},
		{"a read-back with a field the lane does not know", editReadback("os-image-amd64", func(v map[string]any) { v["trusted"] = true })},
		{"a read-back run over http", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = "http://github.com/dsx-ai-factory/nvkr/actions/runs/9" })},
		{"a read-back run on another host", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = "https://ci.example.test/dsx-ai-factory/nvkr/actions/runs/9" })},
		{"a read-back run of another repository", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = "https://github.com/example/nvkr/actions/runs/9/attempts/1" })},
		{"a read-back that cites a pull request", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = "https://github.com/dsx-ai-factory/nvkr/pull/543" })},
		{"a read-back run with a query", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = hardwareE2EPublicationRun + "?x=1" })},
		{"a read-back run of zero", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = "https://github.com/dsx-ai-factory/nvkr/actions/runs/0" })},
		{"a read-back attempt of zero", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = "https://github.com/dsx-ai-factory/nvkr/actions/runs/9/attempts/0" })},
		{"a read-back run that is not text", editReadback("os-image-amd64", func(v map[string]any) { v["run"] = 9 })},
		{"a read-back of zero bytes", editReadback("os-image-amd64", func(v map[string]any) { v["bytes"] = 0 })},
		{"a read-back of negative bytes", editReadback("os-image-amd64", func(v map[string]any) { v["bytes"] = -5 })},
		{"a read-back of fractional bytes", editReadback("os-image-amd64", func(v map[string]any) { v["bytes"] = 1.5 })},
		{"a read-back whose bytes are text", editReadback("os-image-amd64", func(v map[string]any) { v["bytes"] = "538" })},
		{"a read-back with a qcow2 version of one", editReadback("os-image-amd64", func(v map[string]any) { v["qcow2Version"] = 1 })},
		{"a read-back with a qcow2 version of four", editReadback("os-image-amd64", func(v map[string]any) { v["qcow2Version"] = 4 })},
		{"a read-back whose qcow2 version is text", editReadback("os-image-amd64", func(v map[string]any) { v["qcow2Version"] = "3" })},
		{"a read-back of zero virtual size", editReadback("os-image-amd64", func(v map[string]any) { v["virtualSizeBytes"] = 0 })},
		{"a read-back whose virtual size is text", editReadback("os-image-amd64", func(v map[string]any) { v["virtualSizeBytes"] = "12" })},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := hardwareE2EOutputs()
			test.mutate(manifest)
			hardwareE2EIntakeRefuses(t, hardwareE2EValidationPlan(), manifest, 49, "NVKR-E-UNPINNED-INPUT", message)
		})
	}
}

func TestHardwareE2EPlanIntakeCarriesEachNodeImageVerificationAndOnlyThose(t *testing.T) {
	manifest := hardwareE2EOutputs()
	hardwareE2ESlots(manifest)["os-image-arm64"].(map[string]any)["verification"] = hardwareE2EReadback()
	planFile, outputs, out := hardwareE2EIntakeFiles(t, hardwareE2EValidationPlan(), manifest)
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	var record struct {
		Replaced []struct {
			Slot         string         `json:"slot"`
			Verification map[string]any `json:"verification"`
		} `json:"replaced"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
	// The record is JSON, so compare through JSON: Go's ints and the decoded float64s are one value.
	encoded, err := json.Marshal(hardwareE2EReadback())
	if err != nil {
		t.Fatal(err)
	}
	var readback map[string]any
	if err := json.Unmarshal(encoded, &readback); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]any{"os-image-amd64": {"method": "http-get"}, "os-image-arm64": readback}
	if len(record.Replaced) != len(want) {
		t.Fatalf("the record names verification for %d node images, want %d", len(record.Replaced), len(want))
	}
	for _, replaced := range record.Replaced {
		if expected, found := want[replaced.Slot]; !found || !reflect.DeepEqual(replaced.Verification, expected) {
			t.Errorf("%s verification = %v, want %v", replaced.Slot, replaced.Verification, expected)
		}
	}
}

// A producer written in another language may spell a whole size as 538000000.0. jq 1.7 carries that literal
// into the record, where the node image check's whole number would no longer be equal to it.
func TestHardwareE2EPlanIntakeRecordsReadbackSizesAsWholeNumbers(t *testing.T) {
	manifest := hardwareE2EOutputs()
	hardwareE2EUseReadback(manifest)
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, field := range []string{
		`"bytes":` + strconv.Itoa(hardwareE2ENodeImageBytes),
		`"virtualSizeBytes":` + strconv.FormatInt(12<<30, 10),
	} {
		if !strings.Contains(text, field) {
			t.Fatalf("the manifest has no %s to respell", field)
		}
		text = strings.ReplaceAll(text, field, field+".0")
	}
	scratch := t.TempDir()
	outputs := filepath.Join(scratch, "outputs.json")
	if err := os.WriteFile(outputs, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(scratch, "out")
	planFile := hardwareE2EWriteJSON(t, scratch, "plan.json", hardwareE2EValidationPlan())
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	record, err := os.ReadFile(filepath.Join(out, "substitutions.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, spelled := range []string{strconv.Itoa(hardwareE2ENodeImageBytes) + ".0", strconv.FormatInt(12<<30, 10) + ".0"} {
		if strings.Contains(string(record), spelled) {
			t.Errorf("the record carries %s, want the whole number", spelled)
		}
	}
	for _, spelled := range []string{strconv.Itoa(hardwareE2ENodeImageBytes), strconv.FormatInt(12<<30, 10)} {
		if !strings.Contains(string(record), spelled) {
			t.Errorf("the record does not carry %s", spelled)
		}
	}
}

func TestHardwareE2EPlanIntakeNodeImageVersionSkew(t *testing.T) {
	const older = "v0.23.1"
	run := func(t *testing.T, flag bool, amd64, arm64 string) (hardwareE2EResult, string) {
		t.Helper()
		manifest := hardwareE2EOutputs()
		// A release's own node image is at the release's version, which the plan check already holds to the
		// subject's, so only an image another CI run published can be at another version.
		for slot, version := range map[string]string{"os-image-amd64": amd64, "os-image-arm64": arm64} {
			source := hardwareE2ENodeSource(manifest, slot)
			source["version"] = version
			if version != hardwareE2EVersion {
				source["kind"], source["reference"] = "ci-run", "https://ci.example.test/runs/9001"
			}
		}
		planFile, outputs, out := hardwareE2EIntakeFiles(t, hardwareE2EValidationPlan(), manifest)
		args := []string{planFile, outputs, out}
		if flag {
			args = append([]string{"--allow-node-image-version-skew"}, args...)
		}
		return hardwareE2EIntake(t, args...), out
	}

	accepted := []struct {
		name         string
		flag         bool
		amd64, arm64 string
		wantSkew     bool
	}{
		{"aligned, no flag", false, hardwareE2EVersion, hardwareE2EVersion, false},
		{"aligned, flag given: the flag permits skew, it does not claim it", true, hardwareE2EVersion, hardwareE2EVersion, false},
		{"amd64 skewed", true, older, hardwareE2EVersion, true},
		{"arm64 skewed", true, hardwareE2EVersion, older, true},
		{"both skewed", true, older, older, true},
		{"skewed to a newer version", true, "v0.25.0", hardwareE2EVersion, true},
	}
	for _, test := range accepted {
		t.Run(test.name, func(t *testing.T) {
			result, out := run(t, test.flag, test.amd64, test.arm64)
			if result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			var record struct {
				Skew *bool `json:"nodeImageVersionSkew"`
			}
			hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
			if record.Skew == nil || *record.Skew != test.wantSkew {
				t.Errorf("nodeImageVersionSkew = %v, want %v", record.Skew, test.wantSkew)
			}
		})
	}

	refused := []struct {
		name         string
		amd64, arm64 string
		wantNamed    string
	}{
		{"amd64 skewed", older, hardwareE2EVersion, "os-image-amd64 is " + older},
		{"arm64 skewed", hardwareE2EVersion, older, "os-image-arm64 is " + older},
		{"both skewed", older, older, "os-image-amd64 is " + older + ", os-image-arm64 is " + older},
	}
	for _, test := range refused {
		t.Run("refused without the flag: "+test.name, func(t *testing.T) {
			result, out := run(t, false, test.amd64, test.arm64)
			hardwareE2EExpectFailure(t, result, 13, "NVKR-E-UNSUPPORTED", test.wantNamed)
			for _, named := range []string{"--allow-node-image-version-skew", "the subject's " + hardwareE2EVersion} {
				if !strings.Contains(result.output, named) {
					t.Errorf("the refusal does not say %q:\n%s", named, result.output)
				}
			}
			if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused skew must leave no output: %v", err)
			}
		})
	}
}

// The subject flags are what the plan is held to, so each is required, strictly shaped and given once,
// and none is accepted after the operands.
func TestHardwareE2EPlanIntakeRequiresAWellFormedSubject(t *testing.T) {
	scratch := t.TempDir()
	operands := []string{
		hardwareE2EWriteJSON(t, scratch, "plan.json", hardwareE2EValidationPlan()),
		hardwareE2EWriteJSON(t, scratch, "outputs.json", hardwareE2EOutputs()),
		filepath.Join(scratch, "out"),
	}
	with := func(flags ...string) []string { return append(slices.Clone(flags), operands...) }
	subject := func(commit, version string, extra ...string) []string {
		return append([]string{"--subject-commit", commit, "--subject-version", version}, extra...)
	}
	tests := map[string][]string{
		"no subject flags":               slices.Clone(operands),
		"no commit":                      with("--subject-version", hardwareE2EVersion),
		"no version":                     with("--subject-commit", hardwareE2ECommit),
		"an upper-case commit":           with(subject(strings.ToUpper(hardwareE2ECommit), hardwareE2EVersion)...),
		"an abbreviated commit":          with(subject(hardwareE2ECommit[:12], hardwareE2EVersion)...),
		"a commit that is not hex":       with(subject(strings.Repeat("g", 40), hardwareE2EVersion)...),
		"a version without the v":        with(subject(hardwareE2ECommit, "0.24.0-beta.12")...),
		"a branch for the version":       with(subject(hardwareE2ECommit, "main")...),
		"a version with a path":          with(subject(hardwareE2ECommit, "refs/tags/"+hardwareE2EVersion)...),
		"the commit flag twice":          with(subject(hardwareE2ECommit, hardwareE2EVersion, "--subject-commit", hardwareE2ECommit)...),
		"the version flag twice":         with(subject(hardwareE2ECommit, hardwareE2EVersion, "--subject-version", hardwareE2EVersion)...),
		"a flag with no value":           append(subject(hardwareE2ECommit, hardwareE2EVersion), "--subject-commit"),
		"the subject after the operands": append(slices.Clone(operands), subject(hardwareE2ECommit, hardwareE2EVersion)...),
		"a flag the tool does not know":  with(subject(hardwareE2ECommit, hardwareE2EVersion, "--scope", "golden-path")...),
		"the removed build-subject flag": with(subject(hardwareE2ECommit, hardwareE2EVersion, "--build-subject")...),
		"the skew flag twice":            with(subject(hardwareE2ECommit, hardwareE2EVersion, "--allow-node-image-version-skew", "--allow-node-image-version-skew")...),
		"the skew flag after the operands": append(slices.Clone(operands), append(subject(hardwareE2ECommit, hardwareE2EVersion),
			"--allow-node-image-version-skew")...),
		"a missing OUT": subject(hardwareE2ECommit, hardwareE2EVersion, operands[0], operands[1]),
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2EPlanTool, args...), 2, "NVKR-E-USAGE", "")
			if _, err := os.Lstat(operands[2]); err == nil {
				t.Error("a usage error left an output directory")
			}
		})
	}
}

// A manifest read as a stream would answer for its last document, so a second one is refused.
func TestHardwareE2EPlanIntakeRefusesAManifestWithASecondDocument(t *testing.T) {
	scratch := t.TempDir()
	planFile := hardwareE2EWriteJSON(t, scratch, "plan.json", hardwareE2EValidationPlan())
	outputs := hardwareE2EWriteJSON(t, scratch, "outputs.json", hardwareE2EOutputs())
	file, err := os.OpenFile(outputs, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("{}\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(scratch, "out")
	hardwareE2EExpectFailure(t, hardwareE2EIntake(t, planFile, outputs, out), 2, "NVKR-E-USAGE", "the node image manifest is not exactly one JSON object")
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refusal must leave no partial output: %v", err)
	}
}

func TestHardwareE2EPlanIntakeRefusesAnExistingOutputAndSymlinkedInputs(t *testing.T) {
	scratch := t.TempDir()
	planFile := hardwareE2EWriteJSON(t, scratch, "plan.json", hardwareE2EValidationPlan())
	outputs := hardwareE2EWriteJSON(t, scratch, "outputs.json", hardwareE2EOutputs())
	existing := filepath.Join(scratch, "existing")
	if err := os.Mkdir(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	hardwareE2EExpectFailure(t, hardwareE2EIntake(t, planFile, outputs, existing), 47, "NVKR-E-IMMUTABLE-VIOLATION", "")
	if entries, err := os.ReadDir(existing); err != nil || len(entries) != 0 {
		t.Errorf("an existing output directory must stay untouched: %v %v", entries, err)
	}
	link := filepath.Join(scratch, "plan-link.json")
	if err := os.Symlink(planFile, link); err != nil {
		t.Fatal(err)
	}
	hardwareE2EExpectFailure(t, hardwareE2EIntake(t, link, outputs, filepath.Join(scratch, "out")), 2, "NVKR-E-USAGE", "not a regular file")
	hardwareE2EExpectFailure(t, hardwareE2EIntake(t, filepath.Join(scratch, "absent.json"), outputs, filepath.Join(scratch, "out")), 2, "NVKR-E-USAGE", "not a regular file")
}

// The plan, not the manifest, says where a node image is served and what its bytes hash to. A manifest
// entry that names neither is complete, and what the record carries is the plan's.
func TestHardwareE2EPlanIntakeTakesTheNodeImageLocationAndDigestFromThePlan(t *testing.T) {
	plan, manifest := hardwareE2EValidationPlan(), hardwareE2EOutputs()
	for _, slot := range []string{"os-image-amd64", "os-image-arm64"} {
		entry := hardwareE2ESlots(manifest)[slot].(map[string]any)
		delete(entry, "url")
		delete(entry, "sha256")
	}
	planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, manifest)
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	var record struct {
		Replaced []struct {
			Slot   string `json:"slot"`
			To     string `json:"to"`
			SHA256 string `json:"sha256"`
		} `json:"replaced"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
	if len(record.Replaced) != 2 {
		t.Fatalf("replaced %d slots, want 2", len(record.Replaced))
	}
	for _, replaced := range record.Replaced {
		component := hardwareE2EComponent(plan, 0, replaced.Slot)
		if replaced.To != component["url"] || "sha256:"+replaced.SHA256 != component["payloadDigest"] {
			t.Errorf("%s = %s %s, want the plan's url and the hex of its payloadDigest", replaced.Slot, replaced.To, replaced.SHA256)
		}
	}
	// The harness reads the same location, so the suite is given the image the lane checked.
	var harness struct {
		Combinations []struct {
			Streams []struct {
				Dependencies []struct{ Name, URL string } `json:"dependencies"`
			} `json:"streams"`
		} `json:"combinations"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "harness-plan.json"), &harness)
	for _, dependency := range harness.Combinations[0].Streams[0].Dependencies {
		if strings.HasPrefix(dependency.Name, "os-image-") && !strings.HasPrefix(dependency.Name, "os-image-bootloader") {
			if want := hardwareE2EComponent(plan, 0, dependency.Name)["url"]; dependency.URL != want {
				t.Errorf("the harness's %s url = %q, want the plan's %v", dependency.Name, dependency.URL, want)
			}
		}
	}
}

// The tests a plan names come from a source. That source is the subject, or the plan describes another run.
func TestHardwareE2EPlanIntakeBindsThePlanToTheSubjectThroughItsTestOrigin(t *testing.T) {
	other := strings.Repeat("3", 40)
	tests := []struct {
		name    string
		mutate  func(plan map[string]any)
		wantMsg string
	}{
		{"another commit", func(p map[string]any) { hardwareE2EInputs(p, 0)["testOrigin"].(map[string]any)["commit"] = other }, other},
		{"another commit on the second target", func(p map[string]any) { hardwareE2EInputs(p, 1)["testOrigin"].(map[string]any)["commit"] = other }, other},
		{"another tag at the right commit", func(p map[string]any) { hardwareE2EInputs(p, 0)["testOrigin"].(map[string]any)["tag"] = "v0.23.1" }, "v0.23.1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := hardwareE2EValidationPlan()
			test.mutate(plan)
			planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, hardwareE2EOutputs())
			result := hardwareE2EIntake(t, planFile, outputs, out)
			hardwareE2EExpectFailure(t, result, 22, "NVKR-E-VERIFY-FAILED", test.wantMsg)
			if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refusal must leave no partial output: %v", err)
			}
		})
	}
	// A test origin without a tag still binds by its commit.
	plan := hardwareE2EValidationPlan()
	for target := range hardwareE2ETargets(plan) {
		delete(hardwareE2EInputs(plan, target)["testOrigin"].(map[string]any), "tag")
	}
	planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, hardwareE2EOutputs())
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
		t.Fatalf("a test origin with no tag: exit %d, want 0:\n%s", result.exit, result.output)
	}
	// The dispatch's commit is what the origin is held to, whichever way they differ.
	result := hardwareE2EIntakeFor(t, other, hardwareE2EVersion, planFile, outputs, filepath.Join(t.TempDir(), "out"))
	hardwareE2EExpectFailure(t, result, 22, "NVKR-E-VERIFY-FAILED", hardwareE2ECommit)
}

// The suite runs from the harness checkout, so when the dispatch names a harness commit other than the
// subject's, the plan's tests must come from that commit, and a tag (which names the subject's) cannot.
func TestHardwareE2EPlanIntakeHoldsTheTestOriginToTheHarnessCommit(t *testing.T) {
	harness := strings.Repeat("4", 40)
	untagged := func(plan map[string]any, commit string) {
		for target := range hardwareE2ETargets(plan) {
			origin := hardwareE2EInputs(plan, target)["testOrigin"].(map[string]any)
			delete(origin, "tag")
			origin["commit"] = commit
		}
	}
	run := func(t *testing.T, plan map[string]any, args ...string) hardwareE2EResult {
		t.Helper()
		planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, hardwareE2EOutputs())
		return hardwareE2EIntake(t, append(append([]string{}, args...), planFile, outputs, out)...)
	}

	plan := hardwareE2EValidationPlan()
	untagged(plan, harness)
	if result := run(t, plan, "--harness-commit", harness); result.exit != 0 {
		t.Fatalf("tests from the harness commit: exit %d, want 0:\n%s", result.exit, result.output)
	}
	// The subject's commit is no longer the origin once another harness runs the tests.
	plan = hardwareE2EValidationPlan()
	untagged(plan, hardwareE2ECommit)
	hardwareE2EExpectFailure(t, run(t, plan, "--harness-commit", harness), 22, "NVKR-E-VERIFY-FAILED", "the plan's tests do not come from the harness at "+harness)
	// A tag names the subject's commit, which a different harness is not at.
	plan = hardwareE2EValidationPlan()
	for target := range hardwareE2ETargets(plan) {
		hardwareE2EInputs(plan, target)["testOrigin"].(map[string]any)["commit"] = harness
	}
	hardwareE2EExpectFailure(t, run(t, plan, "--harness-commit", harness), 22, "NVKR-E-VERIFY-FAILED", "the plan's tests do not come from the harness")
	// Omitted, the harness is the subject.
	if result := run(t, hardwareE2EValidationPlan()); result.exit != 0 {
		t.Fatalf("no harness commit: exit %d, want 0:\n%s", result.exit, result.output)
	}
	for _, bad := range []string{"abc", strings.Repeat("A", 40), ""} {
		hardwareE2EExpectFailure(t, run(t, hardwareE2EValidationPlan(), "--harness-commit", bad), 2, "NVKR-E-USAGE", "")
	}
}

// An override is a person's word. It is accepted where nothing in the release backs the value, and it is
// listed so the run summary can say it.
func TestHardwareE2EPlanIntakeRecordsEachOverrideAndRefusesOneOnAReleaseComponent(t *testing.T) {
	plan := hardwareE2EValidationPlan()
	hardwareE2EComponent(plan, 1, "kube")["origin"] = "override"
	hardwareE2EComponent(plan, 1, "kind")["origin"] = "override"
	hardwareE2EComponent(plan, 0, "os-image-bootloader-amd64")["origin"] = "override"
	hardwareE2EComponent(plan, 0, "cni-ovn")["origin"] = "override"
	planFile, outputs, out := hardwareE2EIntakeFiles(t, plan, hardwareE2EOutputs())
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	var record struct {
		Overrides []map[string]string `json:"overrides"`
	}
	hardwareE2EReadJSON(t, filepath.Join(out, "substitutions.json"), &record)
	want := []map[string]string{
		{"target": hardwareE2ETargetID("amd64"), "component": "cni-ovn"},
		{"target": hardwareE2ETargetID("amd64"), "component": "os-image-bootloader-amd64"},
		{"target": hardwareE2ETargetID("arm64"), "component": "kind"},
		{"target": hardwareE2ETargetID("arm64"), "component": "kube"},
	}
	if !reflect.DeepEqual(record.Overrides, want) {
		t.Errorf("overrides = %v, want %v, sorted by target then component", record.Overrides, want)
	}
	// A plan with none says so with an empty list, not an absent one.
	planFile, outputs, out = hardwareE2EIntakeFiles(t, hardwareE2EValidationPlan(), hardwareE2EOutputs())
	if result := hardwareE2EIntake(t, planFile, outputs, out); result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	if text := hardwareE2EReadFile(t, filepath.Join(out, "substitutions.json")); !strings.Contains(text, `"overrides": []`) {
		t.Errorf("a plan with no overrides must record an empty list:\n%s", text)
	}
}
