// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// These contracts cover the script that records what a hardware E2E run covered and
// refuses a record that claims more. Every input is synthetic, and the plan and the substitution record
// are the ones the real intake script writes for the synthetic fixtures. Nothing here is evidence about a
// run on hardware.

const (
	hardwareE2ESummaryTool        = "scripts/hardware-e2e-summary.sh"
	hardwareE2EOrchestratorCommit = "81c8f1e2a9b3d4c5e6f708192a3b4c5d6e7f8091"
	hardwareE2EOrchestratorRun    = "9876543210"
	hardwareE2EAmdStart           = "2026-11-18T10:00:00Z"
	hardwareE2EArmStart           = "2026-11-18T12:00:00Z"
)

var hardwareE2ESummaryFields = []string{
	"armStartedAfterAmd", "complete", "harness", "legs", "nodeImageVersionSkew", "nodeImages", "nodeUser",
	"orchestrator", "overrides", "plan", "plannedTargets", "producer", "qualificationAuthority", "release",
	"schema", "stage", "subject",
}

var hardwareE2ENodeImageSlots = []string{"os-image-amd64", "os-image-arm64"}

type hardwareE2ESummary struct {
	Schema                 string `json:"schema"`
	QualificationAuthority string `json:"qualificationAuthority"`
	Stage                  string `json:"stage"`
	Complete               bool   `json:"complete"`
	NodeUser               string `json:"nodeUser"`
	ArmStartedAfterAmd     bool   `json:"armStartedAfterAmd"`
	NodeImageVersionSkew   bool   `json:"nodeImageVersionSkew"`
	PlannedTargets         int    `json:"plannedTargets"`
	Harness                struct {
		Commit string `json:"commit"`
	} `json:"harness"`
	Subject struct {
		Commit  string `json:"commit"`
		Version string `json:"version"`
	} `json:"subject"`
	Orchestrator struct {
		Commit string `json:"commit"`
		RunID  string `json:"runId"`
	} `json:"orchestrator"`
	Producer struct {
		RunID string `json:"runId"`
	} `json:"producer"`
	Release struct {
		Reference string `json:"reference"`
	} `json:"release"`
	Plan struct {
		SHA256 string `json:"sha256"`
	} `json:"plan"`
	NodeImages []struct {
		Slot   string `json:"slot"`
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
		Source struct {
			Kind      string `json:"kind"`
			Reference string `json:"reference"`
			Version   string `json:"version"`
		} `json:"source"`
		Checked struct {
			Method            string `json:"method"`
			ObservedByThisRun bool   `json:"observedByThisRun"`
			Run               string `json:"run"`
			Bytes             int64  `json:"bytes"`
			QCOW2Version      int    `json:"qcow2Version"`
			RangeSupported    bool   `json:"rangeSupported"`
			VirtualSizeBytes  int64  `json:"virtualSizeBytes"`
		} `json:"checked"`
	} `json:"nodeImages"`
	Legs []struct {
		Arch      string `json:"arch"`
		Target    string `json:"target"`
		StartedAt string `json:"startedAt"`
		Coverage  struct {
			Complete bool `json:"complete"`
		} `json:"coverage"`
		Staged struct {
			NotNvkrBuilt   []string          `json:"notNvkrBuilt"`
			PulledByDigest map[string]string `json:"pulledByDigest"`
		} `json:"staged"`
	} `json:"legs"`
}

func hardwareE2EReadSummary(t *testing.T, filename string) hardwareE2ESummary {
	t.Helper()
	var summary hardwareE2ESummary
	hardwareE2EReadJSON(t, filename, &summary)
	return summary
}

func hardwareE2ECoverage(stage string) map[string]any {
	passed := 80
	// Below the full stage the later specs skip by design: only the provisioning group passes here.
	categories := map[string]any{
		"provisioning": map[string]any{"selected": 7, "passed": 7},
		"site-checks":  map[string]any{"selected": 31, "passed": 31},
		"tenant":       map[string]any{"selected": 42, "passed": 42},
	}
	if stage != "full" {
		passed = 7
		categories["site-checks"] = map[string]any{"selected": 31, "passed": 0}
		categories["tenant"] = map[string]any{"selected": 42, "passed": 0}
	}
	return map[string]any{
		"schema":       "nvkr.dev/hardware-e2e-coverage/v1",
		"stage":        stage,
		"complete":     stage == "full",
		"selected":     80,
		"passed":       passed,
		"specsInSuite": 530,
		"labelFilter":  "site-controller && !nico-dsx",
		"tenantLabel":  hardwareE2ETenantLabel,
		"categories":   categories,
		"dryRunSha256": hardwareE2EDigest("1"),
		"reportSha256": hardwareE2EDigest("2"),
	}
}

// hardwareE2EStaged is what hardware-e2e-stage-inputs.sh records for a leg: the references the plan's
// target names, and, when its node image is not an NVKR release, the node image as not NVKR-built.
func hardwareE2EStaged(plan map[string]any, index int, arch string, nodeIsNvkrBuilt bool) map[string]any {
	notBuilt := []any{"deploy-path", "imager-efi", "node-image", "site-profiles"}
	if nodeIsNvkrBuilt {
		notBuilt = []any{"deploy-path", "imager-efi", "site-profiles"}
	}
	reference := func(slot string) any { return hardwareE2EComponent(plan, index, slot)["reference"] }
	return map[string]any{
		"schema": "nvkr.dev/hardware-e2e-staged/v1",
		"arch":   arch,
		"target": hardwareE2ETargetID(arch),
		"files": map[string]any{
			"controller.tar":        hardwareE2EDigest("3"),
			"capi-provisioned.tar":  hardwareE2EDigest("4"),
			"profiles.tar":          hardwareE2EDigest("6"),
			"nvkectl-linux-" + arch: hardwareE2EDigest("5"),
		},
		"imagePrefix":            "localhost/nvke-e2e",
		"controllerVersionCheck": "matched",
		"cliVersionCheck":        "not-determined",
		"notNvkrBuilt":           notBuilt,
		"pulledByDigest": map[string]any{
			"controller":       reference("controller"),
			"capi-provisioned": reference("capi-provisioned"),
			"cli-" + arch:      reference("cli-" + arch),
		},
	}
}

// hardwareE2ENodeSourceKindOf is the kind of source the substitution record gives an architecture's
// node image, as the staging script reads it.
func hardwareE2ENodeSourceKindOf(t *testing.T, substitutions, arch string) string {
	t.Helper()
	for _, entry := range hardwareE2EReadMap(t, substitutions)["replaced"].([]any) {
		replacement := entry.(map[string]any)
		if replacement["slot"] == "os-image-"+arch {
			return replacement["source"].(map[string]any)["kind"].(string)
		}
	}
	t.Fatalf("the substitution record has no node image for %s", arch)
	return ""
}

// hardwareE2ENodeImageRule is the summary rule that holds each node image's check record.
const hardwareE2ENodeImageRule = "each node image must record how it was checked, whether this run observed that, and what the check saw"

// hardwareE2ENodeImageURLRule is the summary rule that holds each node image's location and digest.
const hardwareE2ENodeImageURLRule = "nodeImages must be nonempty https locations with a sha256"

// hardwareE2ECoverageGroupsRule is the summary rule that holds each leg's per-group coverage counts.
const hardwareE2ECoverageGroupsRule = "every leg coverage must count its groups, the groups must add up to the totals"

// hardwareE2ENodeBuiltRule is the summary rule that ties a leg's list of what NVKR did not build to the
// source of its node image.
const hardwareE2ENodeBuiltRule = "a node image whose source is not an NVKR release must be named as not NVKR-built"

// hardwareE2EStagedRule is the summary rule that holds what each leg staged.
const hardwareE2EStagedRule = "every leg must record what it staged, by digest, and what is not NVKR-built"

// hardwareE2ENodeImageCheck is what the check-node-image subcommand of internal/hwe2e writes for a node image, built
// from the same synthetic outputs manifest the intake script was given.
func hardwareE2ENodeImageCheck(manifest map[string]any, slot string) map[string]any {
	image := hardwareE2ESlots(manifest)[slot].(map[string]any)
	if verification := image["verification"].(map[string]any); verification["method"] == "s3-readback" {
		// The check does not fetch such an image: it records what the publication run reported.
		return map[string]any{
			"schema":            "nvkr.dev/hardware-e2e-node-image-check/v1",
			"slot":              slot,
			"method":            "s3-readback",
			"observedByThisRun": false,
			"run":               verification["run"],
			"url":               image["url"],
			"sha256":            image["sha256"],
			"bytes":             verification["bytes"],
			"qcow2":             map[string]any{"version": verification["qcow2Version"], "virtualSizeBytes": verification["virtualSizeBytes"]},
		}
	}
	if image["verification"].(map[string]any)["method"] == "s3-get" {
		// The check read the object through the object store: this run observed the bytes, and there is no server
		// whose Range support it could describe.
		return map[string]any{
			"schema":            "nvkr.dev/hardware-e2e-node-image-check/v1",
			"slot":              slot,
			"method":            "s3-get",
			"observedByThisRun": true,
			"url":               image["url"],
			"sha256":            image["sha256"],
			"bytes":             hardwareE2ENodeImageBytes,
			"qcow2":             map[string]any{"version": 3, "virtualSizeBytes": 12 << 30, "clusterSizeBytes": 65536},
		}
	}
	return map[string]any{
		"schema":            "nvkr.dev/hardware-e2e-node-image-check/v1",
		"slot":              slot,
		"method":            "http-get",
		"observedByThisRun": true,
		"url":               image["url"],
		"sha256":            image["sha256"],
		"bytes":             hardwareE2ENodeImageBytes,
		"rangeSupported":    false,
		"acceptRanges":      "",
		"qcow2":             map[string]any{"version": 3, "virtualSizeBytes": 12 << 30, "clusterSizeBytes": 65536},
	}
}

type hardwareE2ESummaryLeg struct{ target, arch string }

// hardwareE2ESummaryInputs is a scratch directory holding everything `write` consumes: the plan and the
// record the real intake script wrote for it, the matrix, and one stamped, covered and staged directory
// per target.
type hardwareE2ESummaryInputs struct {
	scratch       string
	stage         string
	harnessCommit string
	legs          []hardwareE2ESummaryLeg
}

func (in hardwareE2ESummaryInputs) path(parts ...string) string {
	return filepath.Join(append([]string{in.scratch}, parts...)...)
}

func (in hardwareE2ESummaryInputs) leg(arch string) string { return in.path("leg-" + arch) }

func (in hardwareE2ESummaryInputs) nodeCheck(slot string) string {
	return in.path("check-" + slot + ".json")
}

func (in hardwareE2ESummaryInputs) writeArgs(out string) []string {
	args := []string{
		"write", out,
		"--stage", in.stage,
		"--harness-commit", in.harnessCommit,
		"--orchestrator-commit", hardwareE2EOrchestratorCommit,
		"--orchestrator-run", hardwareE2EOrchestratorRun,
		"--plan", in.path("sub", "plan.json"),
		"--substitutions", in.path("sub", "substitutions.json"),
		"--matrix", in.path("matrix.json"),
	}
	for _, slot := range hardwareE2ENodeImageSlots {
		args = append(args, "--node-image-check", in.nodeCheck(slot))
	}
	for _, leg := range in.legs {
		args = append(args, "--leg", in.leg(leg.arch))
	}
	return args
}

func hardwareE2EBuildSummaryInputs(t *testing.T, stage, armStart string) hardwareE2ESummaryInputs {
	t.Helper()
	return hardwareE2EBuildSummaryInputsFrom(t, stage, armStart, hardwareE2EOutputs())
}

// hardwareE2EBuildSummaryInputsFrom builds the inputs from the given outputs manifest, running the
// real intake script with any extra leading flags.
func hardwareE2EBuildSummaryInputsFrom(t *testing.T, stage, armStart string, manifest map[string]any, intakeFlags ...string) hardwareE2ESummaryInputs {
	t.Helper()
	return hardwareE2EBuildSummaryInputsForPlan(t, stage, armStart, hardwareE2EValidationPlan(), manifest, intakeFlags...)
}

func hardwareE2EBuildSummaryInputsForPlan(t *testing.T, stage, armStart string, validationPlan, manifest map[string]any, intakeFlags ...string) hardwareE2ESummaryInputs {
	t.Helper()
	in := hardwareE2ESummaryInputs{scratch: t.TempDir(), stage: stage, harnessCommit: hardwareE2ECommit}
	plan := hardwareE2EWriteJSON(t, in.scratch, "validation-plan.json", validationPlan)
	outputs := hardwareE2EWriteJSON(t, in.scratch, "outputs.json", manifest)
	for _, slot := range hardwareE2ENodeImageSlots {
		hardwareE2EWriteJSON(t, in.scratch, "check-"+slot+".json", hardwareE2ENodeImageCheck(manifest, slot))
	}
	result := hardwareE2EIntake(t, append(slices.Clone(intakeFlags), plan, outputs, in.path("sub"))...)
	if result.exit != 0 {
		t.Fatalf("plan intake: exit %d\n%s", result.exit, result.output)
	}
	return hardwareE2EFinishSummaryInputs(t, in, armStart)
}

// hardwareE2EFinishSummaryInputs reads the plan in in.path("sub") and writes the matrix and one
// stamped, covered and staged directory per target.
func hardwareE2EFinishSummaryInputs(t *testing.T, in hardwareE2ESummaryInputs, armStart string) hardwareE2ESummaryInputs {
	t.Helper()
	plan := hardwareE2EReadMap(t, in.path("sub", "plan.json"))
	var amd, arm []hardwareE2ESummaryLeg
	for _, entry := range hardwareE2ETargets(plan) {
		target := entry.(map[string]any)
		switch arch := target["inputs"].(map[string]any)["capabilities"].(map[string]any)["arch"]; arch {
		case "amd64":
			amd = append(amd, hardwareE2ESummaryLeg{target["id"].(string), "amd64"})
		case "arm64":
			arm = append(arm, hardwareE2ESummaryLeg{target["id"].(string), "arm64"})
		default:
			t.Fatalf("target %v names architecture %v", target["id"], arch)
		}
	}
	in.legs = append(amd, arm...)

	var matrix []map[string]any
	for index, leg := range in.legs {
		target := hardwareE2ETargets(plan)[index].(map[string]any)
		stream := hardwareE2EStream(target["source"].(map[string]any)["combination"].(string),
			target["inputs"].(map[string]any)["testEnv"].(string), leg.arch, hardwareE2EHarnessProvider)
		stream["target"] = leg.target
		matrix = append(matrix, stream)

		directory := in.leg(leg.arch)
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		start := hardwareE2EAmdStart
		if leg.arch == "arm64" {
			start = armStart
		}
		stamped := hardwareE2ERunEnv(t, []string{"HARDWARE_E2E_NOW=" + start}, hardwareE2ESummaryTool,
			"leg", directory, leg.target, leg.arch)
		if stamped.exit != 0 {
			t.Fatalf("stamp %s: exit %d\n%s", leg.target, stamped.exit, stamped.output)
		}
		// The leg keeps the dry run its coverage was computed against, and the coverage names it by digest.
		dryRun := []byte("<testsuite name=\"dry-run " + leg.target + "\"/>\n")
		if err := os.WriteFile(filepath.Join(directory, "dry-run.junit.xml"), dryRun, 0o600); err != nil {
			t.Fatal(err)
		}
		coverage := hardwareE2ECoverage(in.stage)
		coverage["dryRunSha256"] = fmt.Sprintf("%x", sha256.Sum256(dryRun))
		hardwareE2EWriteJSON(t, directory, "coverage.json", coverage)
		nvkrNode := hardwareE2ENodeSourceKindOf(t, in.path("sub", "substitutions.json"), leg.arch) == "nvkr-release"
		hardwareE2EWriteJSON(t, directory, "staged.json", hardwareE2EStaged(plan, index, leg.arch, nvkrNode))
	}
	hardwareE2EWriteJSON(t, in.scratch, "matrix.json", map[string]any{"include": matrix})
	return in
}

func hardwareE2ERequireSummaryWritten(t *testing.T, args []string) string {
	t.Helper()
	result := hardwareE2ERun(t, hardwareE2ESummaryTool, args...)
	if result.exit != 0 {
		t.Fatalf("write: exit %d, want 0:\n%s", result.exit, result.output)
	}
	return args[1]
}

func TestHardwareE2ESummaryRecordsAFullRunAndDescribesItself(t *testing.T) {
	in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
	out := in.path("summary.json")

	result := hardwareE2ERun(t, hardwareE2ESummaryTool, append(in.writeArgs(out), "--node-user", "node-admin")...)
	if result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	if !strings.Contains(result.output, "qualificationAuthority none") {
		t.Errorf("the script should say it recorded no authority:\n%s", result.output)
	}

	summary := hardwareE2EReadSummary(t, out)
	plan := hardwareE2EReadMap(t, in.path("sub", "plan.json"))
	planBytes := []byte(hardwareE2EReadFile(t, in.path("sub", "plan.json")))
	slots := hardwareE2ESlots(hardwareE2EOutputs())
	image := func(slot string) map[string]any { return slots[slot].(map[string]any) }
	controller := func(index int) string { return hardwareE2EComponent(plan, index, "controller")["reference"].(string) }

	checks := []struct {
		name      string
		got, want any
	}{
		{"schema", summary.Schema, "nvkr.dev/hardware-e2e-summary/v1"},
		{"authority", summary.QualificationAuthority, "none"},
		{"stage", summary.Stage, "full"},
		{"complete", summary.Complete, true},
		{"nodeUser", summary.NodeUser, "node-admin"},
		{"harness commit", summary.Harness.Commit, hardwareE2ECommit},
		{"subject commit", summary.Subject.Commit, hardwareE2ECommit},
		{"subject version", summary.Subject.Version, hardwareE2EVersion},
		{"orchestrator commit", summary.Orchestrator.Commit, hardwareE2EOrchestratorCommit},
		{"orchestrator run", summary.Orchestrator.RunID, hardwareE2EOrchestratorRun},
		{"producer run", summary.Producer.RunID, "1234567890"},
		{"release reference", summary.Release.Reference, hardwareE2EReleaseRoot()},
		{"plan digest", summary.Plan.SHA256, hardwareE2ESHA256(planBytes)},
		{"planned targets", summary.PlannedTargets, 2},
		{"arm started after amd", summary.ArmStartedAfterAmd, true},
		{"node images", len(summary.NodeImages), 2},
		{"first node image slot", summary.NodeImages[0].Slot, "os-image-amd64"},
		{"first node image url", summary.NodeImages[0].URL, image("os-image-amd64")["url"]},
		{"first node image digest", summary.NodeImages[0].SHA256, image("os-image-amd64")["sha256"]},
		{"second node image url", summary.NodeImages[1].URL, image("os-image-arm64")["url"]},
		{"node image version skew", summary.NodeImageVersionSkew, false},
		{"first node image source kind", summary.NodeImages[0].Source.Kind, "nvkr-release"},
		{"first node image source reference", summary.NodeImages[0].Source.Reference, "oci://" + hardwareE2EReleaseRoot()},
		{"first node image source version", summary.NodeImages[0].Source.Version, hardwareE2EVersion},
		{"second node image source version", summary.NodeImages[1].Source.Version, hardwareE2EVersion},
		{"first node image bytes seen", summary.NodeImages[0].Checked.Bytes, int64(hardwareE2ENodeImageBytes)},
		{"first node image qcow2 version", summary.NodeImages[0].Checked.QCOW2Version, 3},
		{"first node image virtual size", summary.NodeImages[0].Checked.VirtualSizeBytes, int64(12 << 30)},
		{"first node image range support", summary.NodeImages[0].Checked.RangeSupported, false},
		{"legs", len(summary.Legs), 2},
		{"first leg arch", summary.Legs[0].Arch, "amd64"},
		{"first leg target", summary.Legs[0].Target, hardwareE2ETargetID("amd64")},
		{"first leg start", summary.Legs[0].StartedAt, hardwareE2EAmdStart},
		{"first leg controller", summary.Legs[0].Staged.PulledByDigest["controller"], controller(0)},
		{"second leg arch", summary.Legs[1].Arch, "arm64"},
		{"second leg target", summary.Legs[1].Target, hardwareE2ETargetID("arm64")},
		{"second leg start", summary.Legs[1].StartedAt, hardwareE2EArmStart},
		{"second leg controller", summary.Legs[1].Staged.PulledByDigest["controller"], controller(1)},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s = %v, want %v", check.name, check.got, check.want)
		}
	}

	if got := slices.Sorted(maps.Keys(hardwareE2EReadMap(t, out))); !slices.Equal(got, hardwareE2ESummaryFields) {
		t.Errorf("summary fields = %v, want %v", got, hardwareE2ESummaryFields)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("summary mode = %v (%v), want 0600", info, err)
	}

	if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
		t.Errorf("assert of a written summary: exit %d\n%s", asserted.exit, asserted.output)
	}

	defaulted := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("default-user.json")))
	if got := hardwareE2EReadSummary(t, defaulted).NodeUser; got != "" {
		t.Errorf("nodeUser without --node-user = %q, want the harness default (empty)", got)
	}
}

// The staging script's own records must satisfy the summary contract: the summary tests above build
// their staged records by hand, so this is the one place the two scripts meet.
func TestHardwareE2ESummaryAcceptsTheStagedRecordsTheStageScriptWrites(t *testing.T) {
	in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
	for _, arch := range []string{"amd64", "arm64"} {
		r := hardwareE2ENewStageRun(t, arch)
		if planned, staged := hardwareE2EReadFile(t, in.path("sub", "plan.json")), hardwareE2EReadFile(t, r.plan); planned != staged {
			t.Fatal("the stage fixtures and the summary fixtures must read the same plan")
		}
		if result := r.run(); result.exit != 0 {
			t.Fatalf("stage %s: exit %d\n%s", arch, result.exit, result.output)
		}
		contents := hardwareE2EReadFile(t, r.staged)
		if err := os.WriteFile(filepath.Join(in.leg(arch), "staged.json"), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("summary.json")))
	if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
		t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
	}
}

func TestHardwareE2ESummaryLegStampsItsStartAndRefusesToRestamp(t *testing.T) {
	directory := t.TempDir()
	run := func(env []string, args ...string) hardwareE2EResult {
		t.Helper()
		return hardwareE2ERunEnv(t, env, hardwareE2ESummaryTool, append([]string{"leg"}, args...)...)
	}
	fixed := []string{"HARDWARE_E2E_NOW=" + hardwareE2EAmdStart}
	target := hardwareE2ETargetID("amd64")

	if result := run(fixed, directory, target, "amd64"); result.exit != 0 {
		t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
	}
	got := hardwareE2EReadMap(t, filepath.Join(directory, "leg.json"))
	want := map[string]any{
		"schema":    "nvkr.dev/hardware-e2e-leg/v1",
		"target":    target,
		"arch":      "amd64",
		"startedAt": hardwareE2EAmdStart,
	}
	if !maps.Equal(got, want) {
		t.Errorf("leg.json = %v, want %v", got, want)
	}
	if info, err := os.Stat(filepath.Join(directory, "leg.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("leg.json mode = %v (%v), want 0600", info, err)
	}

	again := run([]string{"HARDWARE_E2E_NOW=2026-11-18T13:00:00Z"}, directory, target, "amd64")
	hardwareE2EExpectFailure(t, again, 47, "NVKR-E-IMMUTABLE-VIOLATION", "")
	if after := hardwareE2EReadMap(t, filepath.Join(directory, "leg.json")); after["startedAt"] != hardwareE2EAmdStart {
		t.Errorf("a refused restamp changed the start to %v", after["startedAt"])
	}

	t.Run("stamps the real clock when none is injected", func(t *testing.T) {
		directory := t.TempDir()
		before := time.Now().UTC().Truncate(time.Second)
		result := run([]string{"HARDWARE_E2E_NOW="}, directory, "e2e/s", "arm64")
		after := time.Now().UTC()
		if result.exit != 0 {
			t.Fatalf("exit %d:\n%s", result.exit, result.output)
		}
		stamped, err := time.Parse(time.RFC3339, hardwareE2EReadMap(t, filepath.Join(directory, "leg.json"))["startedAt"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if stamped.Before(before) || stamped.After(after) {
			t.Errorf("stamped %s outside [%s, %s]", stamped, before, after)
		}
	})

	cases := []struct {
		name  string
		env   []string
		args  func(directory string) []string
		exit  int
		code  string
		clean bool
	}{
		{"missing directory", fixed, func(string) []string { return []string{"/nonexistent/leg", "e2e/s", "amd64"} }, 2, "NVKR-E-USAGE", false},
		{"too few arguments", fixed, func(d string) []string { return []string{d, "e2e/s"} }, 2, "NVKR-E-USAGE", true},
		{"too many arguments", fixed, func(d string) []string { return []string{d, "e2e/s", "amd64", "extra"} }, 2, "NVKR-E-USAGE", true},
		{"unsupported architecture", fixed, func(d string) []string { return []string{d, "e2e/s", "ppc64le"} }, 13, "NVKR-E-UNSUPPORTED", true},
		{"target that is not a plan target id", fixed, func(d string) []string { return []string{d, "s", "amd64"} }, 13, "NVKR-E-UNSUPPORTED", true},
		{"target with a path separator", fixed, func(d string) []string { return []string{d, "e2e/../s", "amd64"} }, 13, "NVKR-E-UNSUPPORTED", true},
		{"target with a space", fixed, func(d string) []string { return []string{d, "e2e/a b", "amd64"} }, 13, "NVKR-E-UNSUPPORTED", true},
		{"empty target name", fixed, func(d string) []string { return []string{d, "e2e/", "amd64"} }, 13, "NVKR-E-UNSUPPORTED", true},
		{"clock that is not a time", []string{"HARDWARE_E2E_NOW=yesterday"}, func(d string) []string { return []string{d, "e2e/s", "amd64"} }, 2, "NVKR-E-USAGE", true},
		{"clock that is not UTC", []string{"HARDWARE_E2E_NOW=2026-11-18T10:00:00+01:00"}, func(d string) []string { return []string{d, "e2e/s", "amd64"} }, 2, "NVKR-E-USAGE", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			hardwareE2EExpectFailure(t, run(tc.env, tc.args(directory)...), tc.exit, tc.code, "")
			if _, err := os.Lstat(filepath.Join(directory, "leg.json")); tc.clean && err == nil {
				t.Error("a refused stamp left a leg.json")
			}
		})
	}

	t.Run("directory that is a symlink", func(t *testing.T) {
		target := t.TempDir()
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		hardwareE2EExpectFailure(t, run(fixed, link, "e2e/s", "amd64"), 2, "NVKR-E-USAGE", "")
		if _, err := os.Lstat(filepath.Join(target, "leg.json")); err == nil {
			t.Error("a stamp followed a symlink out of the leg directory")
		}
	})
}

func TestHardwareE2ESummaryUsage(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"verify"},
		{"assert"},
		{"assert", "a", "b"},
		{"write"},
	} {
		hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, args...), 2, "NVKR-E-USAGE", "")
	}
}

// withLegsRoot swaps the per-leg flags of write's arguments for one --legs-root.
func (in hardwareE2ESummaryInputs) withLegsRoot(args []string, root string) []string {
	return append(hardwareE2EDropFlag(args, "--leg", ""), "--legs-root", root)
}

// actions/download-artifact puts several matching artifacts in a directory each and a single one straight
// into the path, so a run of one target, the usual hardware run, has no per-leg directory. The summary job
// failed on exactly that, the first time it ran on a real run's evidence.
func TestHardwareE2ESummaryReadsLegsFromTheDownloadRoot(t *testing.T) {
	t.Run("one directory for each of several artifacts", func(t *testing.T) {
		in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
		root := in.path("legs")
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		for arch, name := range map[string]string{"amd64": "nvkr-hardware-e2e-leg-a-1", "arm64": "nvkr-hardware-e2e-leg-b-1"} {
			if err := os.Rename(in.leg(arch), filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}
		out := hardwareE2ERequireSummaryWritten(t, in.withLegsRoot(in.writeArgs(in.path("summary.json")), root))
		summary := hardwareE2EReadSummary(t, out)
		if len(summary.Legs) != 2 || !summary.Complete {
			t.Errorf("legs = %d, complete = %v, want 2 legs of a complete full run", len(summary.Legs), summary.Complete)
		}
		if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
			t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
		}
	})

	t.Run("one artifact extracted into the root itself", func(t *testing.T) {
		in := hardwareE2EBuildSummaryInputs(t, "provision", hardwareE2EArmStart)
		hardwareE2EEditJSON(t, in.path("matrix.json"), func(m map[string]any) { m["include"] = m["include"].([]any)[:1] })
		root := in.path("legs")
		if err := os.Rename(in.leg("amd64"), root); err != nil {
			t.Fatal(err)
		}
		args := in.withLegsRoot(hardwareE2EDropFlag(in.writeArgs(in.path("summary.json")), "--leg", in.leg("arm64")), root)
		out := hardwareE2ERequireSummaryWritten(t, args)
		summary := hardwareE2EReadSummary(t, out)
		if len(summary.Legs) != 1 || summary.PlannedTargets != 2 || summary.Complete {
			t.Errorf("legs = %d, planned = %d, complete = %v, want one leg of two planned targets, not complete",
				len(summary.Legs), summary.PlannedTargets, summary.Complete)
		}
		if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
			t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
		}
	})

	t.Run("directories whose names begin with a dot are legs", func(t *testing.T) {
		in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
		root := in.path("legs")
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		for arch, name := range map[string]string{"amd64": ".leg-a", "arm64": "..leg-b"} {
			if err := os.Rename(in.leg(arch), filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}
		out := hardwareE2ERequireSummaryWritten(t, in.withLegsRoot(in.writeArgs(in.path("summary.json")), root))
		if summary := hardwareE2EReadSummary(t, out); len(summary.Legs) != 2 {
			t.Errorf("legs = %d, want the two hidden directories read as legs", len(summary.Legs))
		}
	})

	t.Run("a root spelled with trailing slashes", func(t *testing.T) {
		in := hardwareE2EBuildSummaryInputs(t, "provision", hardwareE2EArmStart)
		hardwareE2EEditJSON(t, in.path("matrix.json"), func(m map[string]any) { m["include"] = m["include"].([]any)[:1] })
		root := in.path("legs")
		if err := os.Rename(in.leg("amd64"), root); err != nil {
			t.Fatal(err)
		}
		args := in.withLegsRoot(hardwareE2EDropFlag(in.writeArgs(in.path("summary.json")), "--leg", in.leg("arm64")), root+"//")
		out := hardwareE2ERequireSummaryWritten(t, args)
		if summary := hardwareE2EReadSummary(t, out); len(summary.Legs) != 1 {
			t.Errorf("legs = %d, want the one leg", len(summary.Legs))
		}
	})

	// A layout the script does not know is refused with a coded error, never guessed at, and nothing is written.
	for _, test := range []struct {
		name    string
		arrange func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string
		message string
	}{
		{"a root that holds a leg and a directory", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Rename(in.leg("amd64"), root); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "other"), 0o700); err != nil {
				t.Fatal(err)
			}
			return in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
		}, "holds a leg and directories"},
		{"a root that holds no leg", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			return in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
		}, "holds no leg"},
		{"a root that is missing", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			return in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
		}, "legs root does not exist"},
		{"a root that is a symbolic link", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Symlink(in.leg("amd64"), root); err != nil {
				t.Fatal(err)
			}
			return in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
		}, "legs root is a symbolic link"},
		// A trailing slash makes a link test look through the link, so the slash must not hide it.
		{"a root that is a symbolic link, spelled with a trailing slash", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Symlink(in.leg("amd64"), root); err != nil {
				t.Fatal(err)
			}
			return in.withLegsRoot(in.writeArgs(in.path("summary.json")), root+"/")
		}, "legs root is a symbolic link"},
		// The scan has to see every directory, or a root that holds a leg and a hidden one is read as a single leg.
		{"a root that holds a leg and a hidden directory", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Rename(in.leg("amd64"), root); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, ".other"), 0o700); err != nil {
				t.Fatal(err)
			}
			return in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
		}, "holds a leg and directories"},
		// An empty value still counts as the option being given.
		{"an empty root beside a leg flag", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			return append(in.writeArgs(in.path("summary.json")), "--legs-root", "")
		}, "cannot be combined"},
		{"an empty root followed by another root", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			args := hardwareE2EDropFlag(in.writeArgs(in.path("summary.json")), "--leg", "")
			return append(args, "--legs-root", "", "--legs-root", root)
		}, "is given once"},
		{"an empty root alone", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			return append(hardwareE2EDropFlag(in.writeArgs(in.path("summary.json")), "--leg", ""), "--legs-root", "")
		}, "needs a path"},
		{"a root with a leg that is a symbolic link", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(in.leg("amd64"), filepath.Join(root, "linked")); err != nil {
				t.Fatal(err)
			}
			return in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
		}, "leg directory does not exist"},
		{"a root beside a leg flag", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			return append(in.writeArgs(in.path("summary.json")), "--legs-root", root)
		}, "cannot be combined"},
		{"two roots", func(t *testing.T, in hardwareE2ESummaryInputs, root string) []string {
			args := in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
			return append(args, "--legs-root", root)
		}, "is given once"},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
			args := test.arrange(t, in, in.path("legs"))
			hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, args...), 2, "NVKR-E-USAGE", test.message)
			if _, err := os.Stat(in.path("summary.json")); err == nil {
				t.Error("a refused run left a summary behind")
			}
		})
	}
}

// The caller's environment can hand the shell glob options through BASHOPTS: dotglob makes an ordinary glob
// see hidden names, so a second scan for them counts each twice, and failglob turns a pattern that matches
// nothing into an abort. The layout rule must read the same under each.
func TestHardwareE2ESummaryLegsRootIgnoresInheritedGlobOptions(t *testing.T) {
	for _, options := range []string{"dotglob", "nullglob", "failglob", "dotglob:nullglob:failglob"} {
		env := []string{"BASHOPTS=" + options}
		run := func(t *testing.T, in hardwareE2ESummaryInputs, args []string) hardwareE2EResult {
			t.Helper()
			return hardwareE2ERunEnv(t, env, hardwareE2ESummaryTool, args...)
		}
		t.Run(options+"/hidden directories are each one leg", func(t *testing.T) {
			in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
			root := in.path("legs")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			for arch, name := range map[string]string{"amd64": ".leg-a", "arm64": "..leg-b"} {
				if err := os.Rename(in.leg(arch), filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			}
			args := in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
			if result := run(t, in, args); result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			if summary := hardwareE2EReadSummary(t, in.path("summary.json")); len(summary.Legs) != 2 {
				t.Errorf("legs = %d, want the two hidden directories read once each", len(summary.Legs))
			}
		})
		t.Run(options+"/visible directories are each one leg", func(t *testing.T) {
			in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
			root := in.path("legs")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			for arch, name := range map[string]string{"amd64": "leg-a", "arm64": "leg-b"} {
				if err := os.Rename(in.leg(arch), filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			}
			args := in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
			if result := run(t, in, args); result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			if summary := hardwareE2EReadSummary(t, in.path("summary.json")); len(summary.Legs) != 2 {
				t.Errorf("legs = %d, want 2", len(summary.Legs))
			}
		})
		t.Run(options+"/a lone leg in the root", func(t *testing.T) {
			in := hardwareE2EBuildSummaryInputs(t, "provision", hardwareE2EArmStart)
			hardwareE2EEditJSON(t, in.path("matrix.json"), func(m map[string]any) { m["include"] = m["include"].([]any)[:1] })
			root := in.path("legs")
			if err := os.Rename(in.leg("amd64"), root); err != nil {
				t.Fatal(err)
			}
			args := in.withLegsRoot(hardwareE2EDropFlag(in.writeArgs(in.path("summary.json")), "--leg", in.leg("arm64")), root)
			if result := run(t, in, args); result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			if summary := hardwareE2EReadSummary(t, in.path("summary.json")); len(summary.Legs) != 1 {
				t.Errorf("legs = %d, want the one leg", len(summary.Legs))
			}
		})
		t.Run(options+"/a leg and a hidden directory are still refused", func(t *testing.T) {
			in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
			root := in.path("legs")
			if err := os.Rename(in.leg("amd64"), root); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, ".other"), 0o700); err != nil {
				t.Fatal(err)
			}
			args := in.withLegsRoot(in.writeArgs(in.path("summary.json")), root)
			hardwareE2EExpectFailure(t, run(t, in, args), 2, "NVKR-E-USAGE", "holds a leg and directories")
		})
	}
}

type hardwareE2EMutation func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string

// hardwareE2EEdit edits one scratch file and leaves the arguments alone.
func hardwareE2EEdit(edit func(map[string]any), parts ...string) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		hardwareE2EEditJSON(t, in.path(parts...), edit)
		return args
	}
}

// hardwareE2EArgs edits only the arguments.
func hardwareE2EArgs(edit func(in hardwareE2ESummaryInputs, args []string) []string) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		return edit(in, args)
	}
}

func hardwareE2EReplaced(slot, field string, value any) func(map[string]any) {
	return func(record map[string]any) {
		for _, entry := range record["replaced"].([]any) {
			replacement := entry.(map[string]any)
			if replacement["slot"] != slot {
				continue
			}
			if value == nil {
				delete(replacement, field)
			} else {
				replacement[field] = value
			}
		}
	}
}

// hardwareE2EReplacedSource edits one field of a node image's source in the substitution record.
func hardwareE2EReplacedSource(slot, field string, value any) func(map[string]any) {
	return func(record map[string]any) {
		for _, entry := range record["replaced"].([]any) {
			if replacement := entry.(map[string]any); replacement["slot"] == slot {
				replacement["source"].(map[string]any)[field] = value
			}
		}
	}
}

// hardwareE2EAppendText adds text to a file under the scratch directory, as a second JSON document would be.
func hardwareE2EAppendText(text string, parts ...string) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		hardwareE2EAppendFile(t, in.path(parts...), text)
		return args
	}
}

func hardwareE2EAppendFile(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// hardwareE2ECoverageEdit edits one leg's coverage record and leaves the arguments alone.
func hardwareE2ECoverageEdit(arch string, edit func(map[string]any)) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		hardwareE2EEditJSON(t, filepath.Join(in.leg(arch), "coverage.json"), edit)
		return args
	}
}

// hardwareE2EStagedEdit edits one leg's staged record and leaves the arguments alone.
func hardwareE2EStagedEdit(arch string, edit func(map[string]any)) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		hardwareE2EEditJSON(t, filepath.Join(in.leg(arch), "staged.json"), edit)
		return args
	}
}

// hardwareE2ENodeCheckEdit edits one node image's check record and leaves the arguments alone.
func hardwareE2ENodeCheckEdit(slot string, edit func(map[string]any)) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		hardwareE2EEditJSON(t, in.nodeCheck(slot), edit)
		return args
	}
}

// hardwareE2ENodeImageBoth changes a node image in the substitution record and in its check alike.
// A nil value removes the field.
func hardwareE2ENodeImageBoth(slot, replacedField, checkField string, value any) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		hardwareE2EEditJSON(t, in.path("sub", "substitutions.json"), hardwareE2EReplaced(slot, replacedField, value))
		hardwareE2EEditJSON(t, in.nodeCheck(slot), func(check map[string]any) {
			if value == nil {
				delete(check, checkField)
			} else {
				check[checkField] = value
			}
		})
		return args
	}
}

// hardwareE2EReplacePlan writes new bytes over the plan and rewrites the record's digest of it, so the
// edit reaches the script's own checks and not only the check that the plan is the one the record names.
func hardwareE2EReplacePlan(contents string) hardwareE2EMutation {
	return func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
		t.Helper()
		if err := os.WriteFile(in.path("sub", "plan.json"), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		hardwareE2EEditJSON(t, in.path("sub", "substitutions.json"), func(record map[string]any) {
			record["plan"].(map[string]any)["sha256"] = hardwareE2ESHA256([]byte(contents))
		})
		return args
	}
}

func TestHardwareE2ESummaryWriteRefusesWhatItCannotSupport(t *testing.T) {
	const verify = "NVKR-E-VERIFY-FAILED"
	other := "ghcr.io/example/other-run/"
	cases := []struct {
		name     string
		stage    string
		armStart string
		mutate   hardwareE2EMutation
		exit     int
		code     string
		message  string
	}{
		// Usage.
		{name: "no legs", exit: 2, code: "NVKR-E-USAGE",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string { return hardwareE2EDropFlag(a, "--leg", "") })},
		{name: "no stage", exit: 2, code: "NVKR-E-USAGE",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string { return hardwareE2EDropFlag(a, "--stage", "") })},
		{name: "no matrix", exit: 2, code: "NVKR-E-USAGE",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string { return hardwareE2EDropFlag(a, "--matrix", "") })},
		{name: "no substitution record", exit: 2, code: "NVKR-E-USAGE",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2EDropFlag(a, "--substitutions", "")
			})},
		{name: "no plan", exit: 2, code: "NVKR-E-USAGE",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string { return hardwareE2EDropFlag(a, "--plan", "") })},
		{name: "an artifact source flag the contract no longer has", exit: 2, code: "NVKR-E-USAGE", message: "unknown argument",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return append(slices.Clone(a), "--artifact-source", "nvkr-outputs")
			})},
		{name: "flag without a value", exit: 2, code: "NVKR-E-USAGE", message: "needs a value",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string { return append(a[:2:2], "--stage") })},
		{name: "unknown flag", exit: 2, code: "NVKR-E-USAGE", message: "unknown argument",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return append(slices.Clone(a), "--verdict", "pass")
			})},
		{name: "no output path", exit: 2, code: "NVKR-E-USAGE",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, _ []string) []string { return []string{"write"} })},
		{name: "plan is a directory", exit: 2, code: "NVKR-E-USAGE", message: "not a regular file",
			mutate: hardwareE2EArgs(func(in hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2ESetFlag(a, "--plan", in.scratch)
			})},
		{name: "leg directory does not exist", exit: 2, code: "NVKR-E-USAGE", message: "leg directory does not exist",
			mutate: hardwareE2EArgs(func(in hardwareE2ESummaryInputs, a []string) []string {
				return append(slices.Clone(a), "--leg", in.path("nowhere"))
			})},
		{name: "leg without coverage", exit: 2, code: "NVKR-E-USAGE", message: "not a regular file",
			mutate: func(t *testing.T, in hardwareE2ESummaryInputs, a []string) []string {
				t.Helper()
				if err := os.Remove(filepath.Join(in.leg("amd64"), "coverage.json")); err != nil {
					t.Fatal(err)
				}
				return a
			}},

		// Existing output.
		{name: "output already exists", exit: 47, code: "NVKR-E-IMMUTABLE-VIOLATION",
			mutate: func(t *testing.T, in hardwareE2ESummaryInputs, a []string) []string {
				t.Helper()
				if err := os.WriteFile(a[1], []byte("keep\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return a
			}},

		// Inputs the script does not understand.
		{name: "substitution record with another schema", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "unsupported schema",
			mutate: hardwareE2EEdit(func(m map[string]any) { m["schema"] = "nvkr.dev/hardware-e2e-substitutions/v2" }, "sub", "substitutions.json")},
		{name: "matrix naming no targets", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "names no targets",
			mutate: hardwareE2EEdit(func(m map[string]any) { m["include"] = []any{} }, "matrix.json")},
		{name: "plan that is not JSON, though the record digests it", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "the plan is not exactly one JSON object",
			mutate: hardwareE2EReplacePlan("not json\n")},
		// An input read as a stream answers for its last document, so each must be exactly one object.
		{name: "a substitution record with a second document", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "the substitution record is not exactly one JSON object",
			mutate: hardwareE2EAppendText("{}\n", "sub", "substitutions.json")},
		{name: "a matrix with a second document", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "the matrix is not exactly one JSON object",
			mutate: hardwareE2EAppendText("{}\n", "matrix.json")},
		{name: "a leg's coverage with a second document", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "the leg's coverage record is not exactly one JSON object",
			mutate: func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
				t.Helper()
				hardwareE2EAppendFile(t, filepath.Join(in.leg("amd64"), "coverage.json"), "{}\n")
				return args
			}},
		{name: "a node image check with a second document", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "a node image check is not exactly one JSON object",
			mutate: func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
				t.Helper()
				hardwareE2EAppendFile(t, in.nodeCheck("os-image-amd64"), "{}\n")
				return args
			}},
		// The coverage a leg reports is bound to the dry run the leg kept.
		{name: "coverage that names another dry run than the leg kept", exit: 22, code: verify, message: "does not name the dry run the leg kept",
			mutate: hardwareE2ECoverageEdit("arm64", func(m map[string]any) { m["dryRunSha256"] = hardwareE2EDigest("9") })},
		{name: "a leg that kept no dry run", exit: 2, code: "NVKR-E-USAGE", message: "not a regular file",
			mutate: func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
				t.Helper()
				if err := os.Remove(filepath.Join(in.leg("amd64"), "dry-run.junit.xml")); err != nil {
					t.Fatal(err)
				}
				return args
			}},
		// A stage below full may skip specs, but a leg that passed none has shown nothing.
		{name: "coverage with no passed spec below the full stage", stage: "provision", exit: 22, code: verify, message: "every leg coverage must match the summary stage",
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				m["passed"] = 0
				for _, group := range m["categories"].(map[string]any) {
					group.(map[string]any)["passed"] = 0
				}
			})},
		{name: "a leg that staged no controller archive", exit: 22, code: verify, message: "must record the hash of the controller, capi-provisioned and profiles archives",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { delete(m["files"].(map[string]any), "controller.tar") })},
		{name: "a leg that staged the other architecture's nvkectl", exit: 22, code: verify, message: "must record the hash of the controller, capi-provisioned and profiles archives",
			mutate: hardwareE2EStagedEdit("arm64", func(m map[string]any) {
				files := m["files"].(map[string]any)
				files["nvkectl-linux-amd64"] = files["nvkectl-linux-arm64"]
				delete(files, "nvkectl-linux-arm64")
			})},
		{name: "coverage with another schema", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "unsupported schema",
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) { m["schema"] = "nvkr.dev/hardware-e2e-coverage/v2" })},
		{name: "staged files for another architecture", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "mixes architectures",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["arch"] = "arm64" })},
		{name: "staged files for another target", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "staged for another target",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["target"] = hardwareE2ETargetID("arm64") })},
		{name: "evidence for a target that was not dispatched", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "were not dispatched",
			mutate: hardwareE2EEdit(func(m map[string]any) { m["include"] = m["include"].([]any)[:1] }, "matrix.json")},

		// The record carries the node images the plan names.
		{name: "a substitution record that names another node image URL than the plan", exit: 22, code: verify, message: "names another node image than the plan's for: os-image-amd64",
			mutate: hardwareE2EEdit(func(m map[string]any) {
				for _, replaced := range m["replaced"].([]any) {
					if entry := replaced.(map[string]any); entry["slot"] == "os-image-amd64" {
						entry["to"] = "https://cdn.example.test/nvkr-packages/os-image/blobs/sha256/" + strings.Repeat("9", 64)
					}
				}
			}, "sub", "substitutions.json")},
		{name: "a substitution record that names another node image digest than the plan", exit: 22, code: verify, message: "names another node image than the plan's for: os-image-arm64",
			mutate: hardwareE2EEdit(func(m map[string]any) {
				for _, replaced := range m["replaced"].([]any) {
					if entry := replaced.(map[string]any); entry["slot"] == "os-image-arm64" {
						entry["sha256"] = strings.Repeat("e", 64)
					}
				}
			}, "sub", "substitutions.json")},

		// The plan is the one the record digests.
		{name: "a plan edited after intake", exit: 22, code: verify, message: "not the one the substitution record digests",
			mutate: hardwareE2EEdit(func(m map[string]any) { m["qualificationAuthority"] = "qualified" }, "sub", "plan.json")},
		{name: "a plan that is not JSON and not what the record digests", exit: 22, code: verify, message: "not the one the substitution record digests",
			mutate: func(t *testing.T, in hardwareE2ESummaryInputs, a []string) []string {
				t.Helper()
				if err := os.WriteFile(in.path("sub", "plan.json"), []byte("not json\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return a
			}},
		{name: "a record that digests no plan", exit: 22, code: verify, message: "not the one the substitution record digests",
			mutate: hardwareE2EEdit(func(m map[string]any) { delete(m["plan"].(map[string]any), "sha256") }, "sub", "substitutions.json")},

		// A dispatched leg with no evidence.
		{name: "dispatched leg without evidence", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "no evidence for dispatched legs",
			mutate: hardwareE2EArgs(func(in hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2EDropFlag(a, "--leg", in.leg("arm64"))
			})},
		{name: "the same leg given twice", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "no evidence for dispatched legs",
			mutate: hardwareE2EArgs(func(in hardwareE2ESummaryInputs, a []string) []string {
				return append(slices.Clone(a), "--leg", in.leg("amd64"))
			})},
		{name: "a dispatched target on another architecture than the plan gives it", exit: 22, code: verify, message: "the matrix names targets the plan does not",
			mutate: hardwareE2EEdit(func(m map[string]any) { m["include"].([]any)[0].(map[string]any)["arch"] = "arm64" }, "matrix.json")},
		{name: "a dispatched target the plan does not name", exit: 22, code: verify, message: "e2e/not-in-the-plan",
			mutate: hardwareE2EEdit(func(m map[string]any) {
				m["include"].([]any)[1].(map[string]any)["target"] = "e2e/not-in-the-plan"
			}, "matrix.json")},
		{name: "a dispatched entry that names no target", exit: 22, code: verify, message: "the matrix names targets the plan does not: none",
			mutate: hardwareE2EEdit(func(m map[string]any) {
				delete(m["include"].([]any)[0].(map[string]any), "target")
			}, "matrix.json")},

		// The contract the summary must meet before it is written.
		{name: "a stage the harness does not have", exit: 22, code: verify, message: "stage is not one of the harness stages",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2ESetFlag(a, "--stage", "nightly")
			})},
		{name: "coverage of another stage", exit: 22, code: verify, message: "every leg coverage must match the summary stage",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2ESetFlag(a, "--stage", "provision")
			})},
		{name: "coverage claiming completeness before the full stage", stage: "provision", exit: 22, code: verify, message: "every leg coverage must match the summary stage",
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) { m["complete"] = true })},
		{name: "full stage with incomplete coverage", exit: 22, code: verify, message: "every leg coverage must match the summary stage",
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) { m["complete"] = false })},
		{name: "full stage where a selected spec did not pass", exit: 22, code: verify, message: "every leg coverage must match the summary stage",
			mutate: hardwareE2ECoverageEdit("arm64", func(m map[string]any) { m["passed"] = 79 })},
		{name: "coverage that selected nothing", exit: 22, code: verify, message: "every leg coverage must match the summary stage",
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) { m["selected"] = 0 })},
		// The groups a leg's coverage is made of: counted, adding up, and present where the stage registers them.
		{name: "coverage whose groups do not add up to its totals", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				m["categories"].(map[string]any)["tenant"] = map[string]any{"selected": 41, "passed": 41}
			})},
		{name: "coverage that counts its groups with bare numbers", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("arm64", func(m map[string]any) {
				m["categories"] = map[string]any{"provisioning": 7, "site-checks": 31, "tenant": 42}
			})},
		{name: "full stage where every group reports zero passes", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				for _, group := range m["categories"].(map[string]any) {
					group.(map[string]any)["passed"] = 0
				}
			})},
		{name: "a group that passed more than it selected", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				categories := m["categories"].(map[string]any)
				categories["provisioning"] = map[string]any{"selected": 7, "passed": 8}
				categories["tenant"] = map[string]any{"selected": 42, "passed": 41}
			})},
		{name: "below the full stage a group that passed more than it selected", stage: "deployment", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				m["categories"].(map[string]any)["site-checks"] = map[string]any{"selected": 31, "passed": 32}
				m["passed"] = 39
			})},
		{name: "a group the coverage does not count", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) { delete(m["categories"].(map[string]any), "tenant") })},
		{name: "a group with a count it should not have", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				m["categories"].(map[string]any)["tenant"].(map[string]any)["skipped"] = 0
			})},
		{name: "full stage with no tenant specs selected", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				m["categories"].(map[string]any)["tenant"] = map[string]any{"selected": 0, "passed": 0}
				m["selected"], m["passed"] = 38, 38
			})},
		{name: "deployment stage with no site checks selected", stage: "deployment", exit: 22, code: verify, message: hardwareE2ECoverageGroupsRule,
			mutate: hardwareE2ECoverageEdit("amd64", func(m map[string]any) {
				m["categories"].(map[string]any)["site-checks"] = map[string]any{"selected": 0, "passed": 0}
				m["selected"] = 49
			})},

		// What a leg staged must be what the plan's target names.
		{name: "staged evidence that pulled another controller", exit: 22, code: verify, message: "names other artifacts than the plan's target for: controller",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) {
				m["pulledByDigest"].(map[string]any)["controller"] = other + "controller@sha256:" + strings.Repeat("f", 64)
			})},
		{name: "staged evidence that pulled another CLI for its architecture", exit: 22, code: verify, message: "names other artifacts than the plan's target for: cli-arm64",
			mutate: hardwareE2EStagedEdit("arm64", func(m map[string]any) {
				m["pulledByDigest"].(map[string]any)["cli-arm64"] = other + "cli@sha256:" + strings.Repeat("e", 64)
			})},
		{name: "staged evidence that pulled the other architecture's CLI", exit: 22, code: verify, message: "names other artifacts than the plan's target for: cli-amd64",
			mutate: func(t *testing.T, in hardwareE2ESummaryInputs, args []string) []string {
				t.Helper()
				arm := hardwareE2EComponent(hardwareE2EReadMap(t, in.path("sub", "plan.json")), 1, "cli-arm64")["reference"]
				return hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["pulledByDigest"].(map[string]any)["cli-amd64"] = arm })(t, in, args)
			}},
		{name: "staged evidence that names nothing it pulled", exit: 22, code: verify, message: "names other artifacts than the plan's target for: controller, capi-provisioned, cli-amd64",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { delete(m, "pulledByDigest") })},
		{name: "staged evidence that pulled something more", exit: 22, code: verify, message: "the set of pulled references",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) {
				m["pulledByDigest"].(map[string]any)["cli-arm64"] = other + "cli@sha256:" + strings.Repeat("d", 64)
			})},
		{name: "staged evidence whose pulled references are not text", exit: 22, code: verify, message: "names other artifacts than the plan's target for: controller",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["pulledByDigest"].(map[string]any)["controller"] = 5 })},
		{name: "staged evidence whose pulled references are not an object", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "has no readable pulledByDigest",
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["pulledByDigest"] = "controller" })},

		// An observation flag must fit its method: a fetch was observed by this run, a read-back was not.
		{name: "an amd64 node image check whose observation flag does not fit its method", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "observation flag that does not fit its method",
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { m["observedByThisRun"] = !m["observedByThisRun"].(bool) })},
		{name: "an arm64 node image check whose observation flag does not fit its method", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "observation flag that does not fit its method",
			mutate: hardwareE2ENodeCheckEdit("os-image-arm64", func(m map[string]any) { m["observedByThisRun"] = !m["observedByThisRun"].(bool) })},
		{name: "a node image check with no observation flag", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "observation flag that does not fit its method",
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { delete(m, "observedByThisRun") })},

		{name: "harness commit that is not a full hash", exit: 22, code: verify, message: "harness must name exactly a 40-hex commit",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2ESetFlag(a, "--harness-commit", "c044392")
			})},
		{name: "harness named by a ref", exit: 22, code: verify, message: "harness must name exactly a 40-hex commit",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2ESetFlag(a, "--harness-commit", "main")
			})},
		{name: "orchestrator commit in upper case", exit: 22, code: verify, message: "orchestrator must name a 40-hex commit and a run id",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2ESetFlag(a, "--orchestrator-commit", strings.ToUpper(hardwareE2EOrchestratorCommit))
			})},
		{name: "orchestrator run that is not a number", exit: 22, code: verify, message: "orchestrator must name a 40-hex commit and a run id",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2ESetFlag(a, "--orchestrator-run", "latest")
			})},
		{name: "node user with a space", exit: 22, code: verify, message: "nodeUser must be empty or a plain account name",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return append(slices.Clone(a), "--node-user", "bad user")
			})},
		{name: "node user that looks like an option", exit: 22, code: verify, message: "nodeUser must be empty or a plain account name",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return append(slices.Clone(a), "--node-user", "-rf")
			})},
		{name: "controller version check with an unknown value", exit: 22, code: verify, message: hardwareE2EStagedRule,
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["controllerVersionCheck"] = "skipped" })},
		{name: "CLI version check with an unknown value", exit: 22, code: verify, message: hardwareE2EStagedRule,
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["cliVersionCheck"] = "skipped" })},
		{name: "a leg that staged nothing", exit: 22, code: verify, message: hardwareE2EStagedRule,
			mutate: hardwareE2EStagedEdit("arm64", func(m map[string]any) { m["files"] = map[string]any{} })},
		{name: "a staged file without a sha256", exit: 22, code: verify, message: hardwareE2EStagedRule,
			mutate: hardwareE2EStagedEdit("amd64", func(m map[string]any) { m["files"].(map[string]any)["controller.tar"] = "not-a-digest" })},
		{name: "arm64 leg started before the amd64 leg", armStart: "2026-11-18T09:00:00Z", exit: 22, code: verify, message: "armStartedAfterAmd must be true"},
		{name: "arm64 leg started at the same instant as the amd64 leg", armStart: hardwareE2EAmdStart, exit: 22, code: verify, message: "armStartedAfterAmd must be true"},

		// The node image the record carries, and the check that saw it. These change the record and its
		// check together, so the two agree and the plan, which they no longer match, refuses the image. The
		// summary contract's own rule for the same values is exercised through assert below.
		{name: "node image over plain http", exit: 22, code: verify, message: "names another node image than the plan's for",
			mutate: hardwareE2ENodeImageBoth("os-image-amd64", "to", "url", "http://cdn.example.test/node.qcow2")},
		{name: "node image URL with credentials", exit: 22, code: verify, message: "names another node image than the plan's for",
			mutate: hardwareE2ENodeImageBoth("os-image-amd64", "to", "url", "https://user@cdn.example.test/node.qcow2")},
		{name: "node image URL with a query", exit: 22, code: verify, message: "names another node image than the plan's for",
			mutate: hardwareE2ENodeImageBoth("os-image-arm64", "to", "url", "https://cdn.example.test/node.qcow2?sig=synthetic")},
		{name: "node image without a digest", exit: 22, code: verify, message: "names another node image than the plan's for",
			mutate: hardwareE2ENodeImageBoth("os-image-amd64", "sha256", "sha256", nil)},

		// The node image checks: required, one per slot, and naming exactly the bytes the record carries.
		{name: "no node image check", exit: 2, code: "NVKR-E-USAGE",
			mutate: hardwareE2EArgs(func(_ hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2EDropFlag(a, "--node-image-check", "")
			})},
		{name: "node image check that does not exist", exit: 2, code: "NVKR-E-USAGE", message: "not a regular file",
			mutate: hardwareE2EArgs(func(in hardwareE2ESummaryInputs, a []string) []string {
				return append(hardwareE2EDropFlag(a, "--node-image-check", in.nodeCheck("os-image-arm64")), "--node-image-check", in.path("nowhere.json"))
			})},
		{name: "node image check with another schema", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "node image check",
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { m["schema"] = "nvkr.dev/hardware-e2e-node-image-check/v2" })},
		{name: "node image check for a slot the record does not carry", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "names a slot the substitution record does not carry",
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { m["slot"] = "os-image-ppc64le" })},
		{name: "node image check for a slot that is not a node image", exit: 13, code: "NVKR-E-UNSUPPORTED", message: "names a slot the substitution record does not carry",
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { m["slot"] = "controller" })},
		{name: "node image check of another URL than the record carries", exit: 22, code: verify, message: "names other bytes than the substitution record for: os-image-amd64",
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { m["url"] = "https://cdn.example.test/other.qcow2" })},
		{name: "node image check of other bytes than the record carries", exit: 22, code: verify, message: "names other bytes than the substitution record for: os-image-arm64",
			mutate: hardwareE2ENodeCheckEdit("os-image-arm64", func(m map[string]any) { m["sha256"] = hardwareE2EDigest("9") })},
		{name: "only one node image checked", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "without exactly one check: os-image-arm64",
			mutate: hardwareE2EArgs(func(in hardwareE2ESummaryInputs, a []string) []string {
				return hardwareE2EDropFlag(a, "--node-image-check", in.nodeCheck("os-image-arm64"))
			})},
		{name: "one node image checked twice", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "without exactly one check",
			mutate: hardwareE2EArgs(func(in hardwareE2ESummaryInputs, a []string) []string {
				return append(hardwareE2EDropFlag(a, "--node-image-check", in.nodeCheck("os-image-arm64")), "--node-image-check", in.nodeCheck("os-image-amd64"))
			})},
		{name: "node image check that read nothing", exit: 22, code: verify, message: hardwareE2ENodeImageRule,
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { m["bytes"] = 0 })},
		{name: "node image check of a qcow2 version the lane does not support", exit: 22, code: verify, message: hardwareE2ENodeImageRule,
			mutate: hardwareE2ENodeCheckEdit("os-image-arm64", func(m map[string]any) { m["qcow2"].(map[string]any)["version"] = 4 })},
		{name: "node image check with a range answer that is not a boolean", exit: 22, code: verify, message: hardwareE2ENodeImageRule,
			mutate: hardwareE2ENodeCheckEdit("os-image-amd64", func(m map[string]any) { m["rangeSupported"] = "yes" })},

		// Where the node image came from, and whether its NVKE version differs from the subject's.
		{name: "node image source of an unknown kind", exit: 22, code: verify, message: "each node image must name its source",
			mutate: hardwareE2EEdit(hardwareE2EReplacedSource("os-image-amd64", "kind", "docker-hub"), "sub", "substitutions.json")},
		{name: "node image source version that is not a version", exit: 22, code: verify, message: "each node image must name its source",
			mutate: hardwareE2EEdit(hardwareE2EReplacedSource("os-image-arm64", "version", "latest"), "sub", "substitutions.json")},
		{name: "node image source with a field the contract does not know", exit: 22, code: verify, message: "each node image must name its source",
			mutate: hardwareE2EEdit(hardwareE2EReplacedSource("os-image-amd64", "trusted", true), "sub", "substitutions.json")},
		{name: "node image with no source", exit: 22, code: verify, message: "each node image must name its source",
			mutate: hardwareE2EEdit(hardwareE2EReplaced("os-image-amd64", "source", nil), "sub", "substitutions.json")},
		{name: "substitution record that says nothing about version skew", exit: 22, code: verify, message: "nodeImageVersionSkew must say",
			mutate: hardwareE2EEdit(func(m map[string]any) { delete(m, "nodeImageVersionSkew") }, "sub", "substitutions.json")},
		{name: "substitution record that claims a skew nobody has", exit: 22, code: verify, message: "nodeImageVersionSkew must say",
			mutate: hardwareE2EEdit(func(m map[string]any) { m["nodeImageVersionSkew"] = true }, "sub", "substitutions.json")},
		{name: "substitution record that hides a skew", exit: 22, code: verify, message: "nodeImageVersionSkew must say",
			mutate: hardwareE2EEdit(hardwareE2EReplacedSource("os-image-arm64", "version", "v0.23.1"), "sub", "substitutions.json")},

		// The run's identity: the producer and the Release.
		{name: "record with no producer run", exit: 22, code: verify, message: "producer must name the run id",
			mutate: hardwareE2EEdit(func(m map[string]any) { delete(m, "producerRunId") }, "sub", "substitutions.json")},
		{name: "record whose release is not pinned by digest", exit: 22, code: verify, message: "release must name the Release's publication root, pinned by digest",
			mutate: hardwareE2EEdit(func(m map[string]any) {
				m["plan"].(map[string]any)["release"] = "registry.example.test/team/releases:latest"
			}, "sub", "substitutions.json")},
		{name: "record with no subject", exit: 22, code: verify, message: "subject must name a 40-hex commit and a version",
			mutate: hardwareE2EEdit(func(m map[string]any) { m["subject"] = map[string]any{} }, "sub", "substitutions.json")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Each case builds its own inputs in its own temporary directory and shares no state, so the
			// cases run side by side. Run one after another they took longer than Go's default test timeout
			// on a slow machine.
			t.Parallel()
			stage, armStart := tc.stage, tc.armStart
			if stage == "" {
				stage = "full"
			}
			if armStart == "" {
				armStart = hardwareE2EArmStart
			}
			in := hardwareE2EBuildSummaryInputs(t, stage, armStart)
			out := in.path("summary.json")
			args := in.writeArgs(out)
			if tc.mutate != nil {
				args = tc.mutate(t, in, args)
			}

			hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, args...), tc.exit, tc.code, tc.message)

			content, err := os.ReadFile(out)
			switch {
			case tc.exit == 47:
				if err != nil || string(content) != "keep\n" {
					t.Errorf("a refused write changed the existing output: %q (%v)", content, err)
				}
			case err == nil:
				t.Errorf("a refused write left a summary:\n%s", content)
			}
		})
	}
}

func TestHardwareE2ESummaryOfAnUnfinishedRunIsNeverComplete(t *testing.T) {
	for _, stage := range []string{"provision", "bootstrap", "deployment"} {
		t.Run(stage, func(t *testing.T) {
			in := hardwareE2EBuildSummaryInputs(t, stage, hardwareE2EArmStart)
			out := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("summary.json")))

			summary := hardwareE2EReadSummary(t, out)
			if summary.Complete || summary.Stage != stage {
				t.Errorf("stage %s: complete = %v, stage = %q", stage, summary.Complete, summary.Stage)
			}
			for _, leg := range summary.Legs {
				if leg.Coverage.Complete {
					t.Errorf("stage %s: leg %s claims complete coverage", stage, leg.Target)
				}
			}
			if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
				t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
			}
		})
	}

	t.Run("full stage with one of two targets dispatched", func(t *testing.T) {
		in := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
		hardwareE2EEditJSON(t, in.path("matrix.json"), func(m map[string]any) { m["include"] = m["include"].([]any)[:1] })
		args := hardwareE2EDropFlag(in.writeArgs(in.path("summary.json")), "--leg", in.leg("arm64"))
		out := hardwareE2ERequireSummaryWritten(t, args)

		summary := hardwareE2EReadSummary(t, out)
		if summary.Complete {
			t.Error("a run that covered one of two planned targets is complete")
		}
		if len(summary.Legs) != 1 || summary.PlannedTargets != 2 {
			t.Errorf("legs = %d, planned targets = %d, want 1 and 2", len(summary.Legs), summary.PlannedTargets)
		}
		if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
			t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
		}
	})
}

// hardwareE2ESkewNodeImage makes a slot's image another CI run's, at another version. A release's own
// image is at the release's version, so only an image from elsewhere can be skewed.
func hardwareE2ESkewNodeImage(manifest map[string]any, slot, version string) {
	source := hardwareE2ENodeSource(manifest, slot)
	source["kind"], source["reference"], source["version"] = "ci-run", "https://ci.example.test/runs/9001", version
}

// A person's override of a plan component is a claim the summary has to keep in view.
func TestHardwareE2ESummaryCarriesTheOverridesAPersonSupplied(t *testing.T) {
	plan := hardwareE2EValidationPlan()
	hardwareE2EComponent(plan, 1, "kube")["origin"] = "override"
	hardwareE2EComponent(plan, 0, "kind")["origin"] = "override"
	in := hardwareE2EBuildSummaryInputsForPlan(t, "full", hardwareE2EArmStart, plan, hardwareE2EOutputs())
	out := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("summary.json")))

	got, _ := json.Marshal(hardwareE2EReadMap(t, out)["overrides"])
	want := `[{"component":"kind","target":"` + hardwareE2ETargetID("amd64") + `"},{"component":"kube","target":"` + hardwareE2ETargetID("arm64") + `"}]`
	if string(got) != want {
		t.Errorf("overrides = %s, want %s", got, want)
	}
	if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
		t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
	}
	// A summary whose overrides are out of order, or repeated, is not one this lane wrote.
	hardwareE2EEditJSON(t, out, func(m map[string]any) {
		o := m["overrides"].([]any)
		m["overrides"] = []any{o[1], o[0]}
	})
	if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit == 0 {
		t.Error("assert accepted overrides that are not sorted")
	}
}

func TestHardwareE2ESummaryStatesWhereNodeImagesCameFromAndWhetherTheyAreSkewed(t *testing.T) {
	t.Run("a skewed run is recorded as skewed and still carries no authority", func(t *testing.T) {
		manifest := hardwareE2EOutputs()
		hardwareE2ESkewNodeImage(manifest, "os-image-amd64", "v0.23.1")
		hardwareE2ESkewNodeImage(manifest, "os-image-arm64", "v0.23.1")
		in := hardwareE2EBuildSummaryInputsFrom(t, "full", hardwareE2EArmStart, manifest, "--allow-node-image-version-skew")
		out := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("summary.json")))

		summary := hardwareE2EReadSummary(t, out)
		if !summary.NodeImageVersionSkew || summary.Subject.Version != hardwareE2EVersion {
			t.Errorf("skew = %v, subject version = %q, want true and %q", summary.NodeImageVersionSkew, summary.Subject.Version, hardwareE2EVersion)
		}
		for _, image := range summary.NodeImages {
			if image.Source.Version != "v0.23.1" {
				t.Errorf("%s source version = %q, want the version the image was built at", image.Slot, image.Source.Version)
			}
		}
		if summary.QualificationAuthority != "none" {
			t.Errorf("authority = %q, want none", summary.QualificationAuthority)
		}
		if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
			t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
		}
	})

	t.Run("one skewed image is enough to mark the run", func(t *testing.T) {
		manifest := hardwareE2EOutputs()
		hardwareE2ESkewNodeImage(manifest, "os-image-arm64", "v0.23.1")
		in := hardwareE2EBuildSummaryInputsFrom(t, "full", hardwareE2EArmStart, manifest, "--allow-node-image-version-skew")
		out := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("summary.json")))

		summary := hardwareE2EReadSummary(t, out)
		if !summary.NodeImageVersionSkew || summary.NodeImages[0].Source.Version != hardwareE2EVersion {
			t.Errorf("skew = %v, amd64 version = %q", summary.NodeImageVersionSkew, summary.NodeImages[0].Source.Version)
		}
	})

	t.Run("an image from a CI run is named as not NVKR-built, and one from the release is not", func(t *testing.T) {
		manifest := hardwareE2EOutputs()
		source := hardwareE2ENodeSource(manifest, "os-image-arm64")
		source["kind"], source["reference"] = "ci-run", "https://ci.example.test/runs/9001"
		in := hardwareE2EBuildSummaryInputsFrom(t, "full", hardwareE2EArmStart, manifest)
		out := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("summary.json")))

		summary := hardwareE2EReadSummary(t, out)
		if got := summary.NodeImages[0].Source; got.Kind != "nvkr-release" || got.Reference != "oci://"+hardwareE2EReleaseRoot() {
			t.Errorf("amd64 source = %+v, want the release's publication root", got)
		}
		if got := summary.NodeImages[1].Source.Kind; got != "ci-run" {
			t.Errorf("arm64 source kind = %q, want ci-run: sources are recorded per image", got)
		}
		if summary.NodeImageVersionSkew {
			t.Error("no image differs from the subject, so there is no skew to declare")
		}
		// Only the NVKR release is claimed as NVKR-built: the amd64 leg does not name its node image as
		// built elsewhere, and the arm64 leg, whose image is another CI run's, does.
		for _, leg := range summary.Legs {
			listed := slices.Contains(leg.Staged.NotNvkrBuilt, "node-image")
			if want := leg.Arch != "amd64"; listed != want {
				t.Errorf("%s leg lists node-image as not NVKR-built = %v, want %v (not NVKR-built: %v)", leg.Arch, listed, want, leg.Staged.NotNvkrBuilt)
			}
		}
		if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
			t.Errorf("assert: exit %d\n%s", asserted.exit, asserted.output)
		}
	})
}

func TestHardwareE2ESummaryStatesHowEachNodeImageWasCheckedAndWhetherThisRunSawIt(t *testing.T) {
	const verify, unsupported = "NVKR-E-VERIFY-FAILED", "NVKR-E-UNSUPPORTED"
	writeSummary := func(t *testing.T, manifest map[string]any) hardwareE2ESummary {
		t.Helper()
		in := hardwareE2EBuildSummaryInputsFrom(t, "full", hardwareE2EArmStart, manifest)
		out := hardwareE2ERequireSummaryWritten(t, in.writeArgs(in.path("summary.json")))
		if asserted := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", out); asserted.exit != 0 {
			t.Fatalf("assert: exit %d\n%s", asserted.exit, asserted.output)
		}
		return hardwareE2EReadSummary(t, out)
	}

	t.Run("a fetched image is recorded as observed by this run", func(t *testing.T) {
		summary := writeSummary(t, hardwareE2EOutputs())
		for _, image := range summary.NodeImages {
			got := image.Checked
			if got.Method != "http-get" || !got.ObservedByThisRun || got.Run != "" || got.Bytes != hardwareE2ENodeImageBytes || got.QCOW2Version != 3 {
				t.Errorf("%s checked = %+v, want a fetch this run observed", image.Slot, got)
			}
		}
	})

	t.Run("a published image is recorded as read back by another run and not observed here", func(t *testing.T) {
		manifest := hardwareE2EOutputs()
		hardwareE2EUseReadback(manifest)
		summary := writeSummary(t, manifest)
		if len(summary.NodeImages) != 2 {
			t.Fatalf("%d node images, want 2", len(summary.NodeImages))
		}
		for _, image := range summary.NodeImages {
			got := image.Checked
			if got.Method != "s3-readback" || got.ObservedByThisRun || got.Run != hardwareE2EPublicationRun ||
				got.Bytes != hardwareE2ENodeImageBytes || got.QCOW2Version != 3 || got.VirtualSizeBytes != 12<<30 || got.RangeSupported {
				t.Errorf("%s checked = %+v, want what the publication run reported, not observed here", image.Slot, got)
			}
		}
		if summary.QualificationAuthority != "none" {
			t.Errorf("authority = %q, want none", summary.QualificationAuthority)
		}
	})

	t.Run("each image keeps the method its own output named", func(t *testing.T) {
		manifest := hardwareE2EOutputs()
		hardwareE2ESlots(manifest)["os-image-arm64"].(map[string]any)["verification"] = hardwareE2EReadback()
		summary := writeSummary(t, manifest)
		methods := map[string]string{}
		for _, image := range summary.NodeImages {
			methods[image.Slot] = image.Checked.Method
		}
		if methods["os-image-amd64"] != "http-get" || methods["os-image-arm64"] != "s3-readback" {
			t.Errorf("methods = %v, want amd64 fetched and arm64 read back", methods)
		}
	})

	useS3Get := func(manifest map[string]any, slots ...string) {
		for _, slot := range slots {
			hardwareE2ESlots(manifest)[slot].(map[string]any)["verification"] = map[string]any{"method": "s3-get"}
		}
	}

	t.Run("an image read through the object store is recorded as observed by this run", func(t *testing.T) {
		manifest := hardwareE2EOutputs()
		useS3Get(manifest, "os-image-amd64", "os-image-arm64")
		summary := writeSummary(t, manifest)
		if len(summary.NodeImages) != 2 {
			t.Fatalf("%d node images, want 2", len(summary.NodeImages))
		}
		for _, image := range summary.NodeImages {
			got := image.Checked
			if got.Method != "s3-get" || !got.ObservedByThisRun || got.Run != "" || got.Bytes != hardwareE2ENodeImageBytes ||
				got.QCOW2Version != 3 || got.VirtualSizeBytes != 12<<30 || got.RangeSupported {
				t.Errorf("%s checked = %+v, want a read this run observed, with no range claim", image.Slot, got)
			}
		}
	})

	t.Run("s3-get and http-get can be mixed, each image keeping its own", func(t *testing.T) {
		manifest := hardwareE2EOutputs()
		useS3Get(manifest, "os-image-arm64")
		summary := writeSummary(t, manifest)
		methods := map[string]string{}
		for _, image := range summary.NodeImages {
			methods[image.Slot] = image.Checked.Method
			if !image.Checked.ObservedByThisRun {
				t.Errorf("%s was not recorded as observed by this run", image.Slot)
			}
		}
		if methods["os-image-amd64"] != "http-get" || methods["os-image-arm64"] != "s3-get" {
			t.Errorf("methods = %v, want amd64 fetched and arm64 read through the object store", methods)
		}
	})

	for _, tc := range []struct {
		name    string
		edit    func(m map[string]any)
		exit    int
		code    string
		message string
	}{
		{"an s3-get check that says this run did not observe it", func(m map[string]any) { m["observedByThisRun"] = false },
			13, unsupported, "observation flag that does not fit its method"},
		{"an s3-get record whose check says it fetched the URL", func(m map[string]any) {
			m["method"], m["rangeSupported"], m["acceptRanges"] = "http-get", false, ""
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-amd64"},
		{"an s3-get check that names other bytes than the record", func(m map[string]any) { m["sha256"] = hardwareE2EDigest("9") },
			22, verify, "names other bytes than the substitution record for: os-image-amd64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := hardwareE2EOutputs()
			useS3Get(manifest, "os-image-amd64", "os-image-arm64")
			in := hardwareE2EBuildSummaryInputsFrom(t, "full", hardwareE2EArmStart, manifest)
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-amd64"), tc.edit)
			out := in.path("summary.json")
			hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, in.writeArgs(out)...), tc.exit, tc.code, tc.message)
			if _, err := os.Lstat(out); err == nil {
				t.Errorf("a refused summary left %s behind", out)
			}
		})
	}

	refusals := []struct {
		name     string
		readback bool
		edit     func(t *testing.T, in hardwareE2ESummaryInputs)
		exit     int
		code     string
		message  string
	}{
		{"the record names a read-back and the check fetched", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EWriteMap(t, in.nodeCheck("os-image-amd64"), hardwareE2ENodeImageCheck(hardwareE2EOutputs(), "os-image-amd64"))
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-amd64"},
		{"the record names a fetch and the check read back", false, func(t *testing.T, in hardwareE2ESummaryInputs) {
			readback := hardwareE2EOutputs()
			hardwareE2EUseReadback(readback)
			hardwareE2EWriteMap(t, in.nodeCheck("os-image-arm64"), hardwareE2ENodeImageCheck(readback, "os-image-arm64"))
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-arm64"},
		{"the check cites another run than the record", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-amd64"), func(m map[string]any) {
				m["run"] = "https://github.com/dsx-ai-factory/nvkr/actions/runs/9000000002"
			})
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-amd64"},
		{"the check reports other bytes than the record's verification", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-arm64"), func(m map[string]any) { m["bytes"] = hardwareE2ENodeImageBytes + 1 })
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-arm64"},
		{"the check reports another qcow2 version than the record's verification", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-amd64"), func(m map[string]any) { m["qcow2"].(map[string]any)["version"] = 2 })
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-amd64"},
		{"the check reports another virtual size than the record's verification", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-amd64"), func(m map[string]any) { m["qcow2"].(map[string]any)["virtualSizeBytes"] = 1 })
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-amd64"},
		{"the record names no verification", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.path("sub", "substitutions.json"), hardwareE2EReplaced("os-image-amd64", "verification", nil))
		}, 22, verify, "disagrees with the verification the substitution record names for: os-image-amd64"},
		{"a read-back image whose check names other bytes than the record", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-amd64"), func(m map[string]any) { m["sha256"] = hardwareE2EDigest("9") })
		}, 22, verify, "names other bytes than the substitution record for: os-image-amd64"},
		{"a check of a method the lane does not know", true, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-amd64"), func(m map[string]any) { m["method"] = "head-object" })
		}, 13, unsupported, "unsupported schema or method"},
		{"a check with no method", false, func(t *testing.T, in hardwareE2ESummaryInputs) {
			hardwareE2EEditJSON(t, in.nodeCheck("os-image-amd64"), func(m map[string]any) { delete(m, "method") })
		}, 13, unsupported, "unsupported schema or method"},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			manifest := hardwareE2EOutputs()
			if tc.readback {
				hardwareE2EUseReadback(manifest)
			}
			in := hardwareE2EBuildSummaryInputsFrom(t, "full", hardwareE2EArmStart, manifest)
			tc.edit(t, in)
			out := in.path("summary.json")
			hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, in.writeArgs(out)...), tc.exit, tc.code, tc.message)
			if _, err := os.Lstat(out); err == nil {
				t.Errorf("a refused summary left %s behind", out)
			}
		})
	}
}

func TestHardwareE2ESummaryAssertRefusesAnySummaryThatClaimsMore(t *testing.T) {
	const verify = "NVKR-E-VERIFY-FAILED"

	full := hardwareE2EBuildSummaryInputs(t, "full", hardwareE2EArmStart)
	fullPath := hardwareE2ERequireSummaryWritten(t, full.writeArgs(full.path("summary.json")))
	fullBytes, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	provision := hardwareE2EBuildSummaryInputs(t, "provision", hardwareE2EArmStart)
	provisionPath := hardwareE2ERequireSummaryWritten(t, provision.writeArgs(provision.path("summary.json")))
	provisionBytes, err := os.ReadFile(provisionPath)
	if err != nil {
		t.Fatal(err)
	}
	readbackManifest := hardwareE2EOutputs()
	hardwareE2EUseReadback(readbackManifest)
	readbackInputs := hardwareE2EBuildSummaryInputsFrom(t, "full", hardwareE2EArmStart, readbackManifest)
	readbackPath := hardwareE2ERequireSummaryWritten(t, readbackInputs.writeArgs(readbackInputs.path("summary.json")))
	readbackBytes, err := os.ReadFile(readbackPath)
	if err != nil {
		t.Fatal(err)
	}

	leg := func(s map[string]any, i int) map[string]any { return s["legs"].([]any)[i].(map[string]any) }
	field := func(s map[string]any, key string) map[string]any { return s[key].(map[string]any) }
	image := func(s map[string]any) map[string]any { return s["nodeImages"].([]any)[0].(map[string]any) }
	imageField := func(s map[string]any, key string) map[string]any { return image(s)[key].(map[string]any) }
	coverage := func(s map[string]any, i int) map[string]any { return leg(s, i)["coverage"].(map[string]any) }
	staged := func(s map[string]any, i int) map[string]any { return leg(s, i)["staged"].(map[string]any) }
	pulled := func(s map[string]any, i int) map[string]any { return staged(s, i)["pulledByDigest"].(map[string]any) }
	swap := func(s map[string]any) {
		legs := s["legs"].([]any)
		legs[0], legs[1] = legs[1], legs[0]
	}

	cases := []struct {
		name    string
		base    []byte
		edit    func(map[string]any)
		message string
	}{
		{"authority claimed", fullBytes, func(s map[string]any) { s["qualificationAuthority"] = "qualified" }, "qualificationAuthority is not none"},
		{"authority emptied", fullBytes, func(s map[string]any) { s["qualificationAuthority"] = "" }, "qualificationAuthority is not none"},
		{"authority removed", fullBytes, func(s map[string]any) { delete(s, "qualificationAuthority") }, "unexpected or missing top-level fields"},
		{"a verdict added", fullBytes, func(s map[string]any) { s["verdict"] = "pass" }, "unexpected or missing top-level fields"},
		{"an artifact source added back", fullBytes, func(s map[string]any) { s["artifactSource"] = "nvkr-outputs" }, "unexpected or missing top-level fields"},
		{"a field removed", fullBytes, func(s map[string]any) { delete(s, "armStartedAfterAmd") }, "unexpected or missing top-level fields"},
		{"another schema", fullBytes, func(s map[string]any) { s["schema"] = "nvkr.dev/hardware-e2e-summary/v2" }, "schema is not nvkr.dev/hardware-e2e-summary/v1"},
		{"a stage the harness does not have", fullBytes, func(s map[string]any) { s["stage"] = "nightly" }, "stage is not one of the harness stages"},
		{"another stage than the coverage", fullBytes, func(s map[string]any) { s["stage"] = "provision" }, "every leg coverage must match the summary stage"},
		{"node user with a space", fullBytes, func(s map[string]any) { s["nodeUser"] = "bad user" }, "nodeUser must be empty or a plain account name"},
		{"node user that is a number", fullBytes, func(s map[string]any) { s["nodeUser"] = 5 }, "nodeUser must be empty or a plain account name"},
		{"harness named by a ref", fullBytes, func(s map[string]any) { field(s, "harness")["commit"] = "main" }, "harness must name exactly a 40-hex commit"},
		{"harness with an extra field", fullBytes, func(s map[string]any) { field(s, "harness")["branch"] = "main" }, "harness must name exactly a 40-hex commit"},
		{"subject without a version", fullBytes, func(s map[string]any) { field(s, "subject")["version"] = "" }, "subject must name a 40-hex commit and a version"},
		{"orchestrator run that is not a number", fullBytes, func(s map[string]any) { field(s, "orchestrator")["runId"] = "run-1" }, "orchestrator must name a 40-hex commit and a run id"},
		{"producer run of zero", fullBytes, func(s map[string]any) { field(s, "producer")["runId"] = "0" }, "producer must name the run id"},
		{"producer run too long to be a run id", fullBytes, func(s map[string]any) { field(s, "producer")["runId"] = strings.Repeat("9", 21) }, "producer must name the run id"},
		{"no producer", fullBytes, func(s map[string]any) { s["producer"] = nil }, "producer must name the run id"},
		{"release pinned by a tag", fullBytes, func(s map[string]any) { field(s, "release")["reference"] = "registry.example.test/team/releases:v1" }, "release must name the Release's publication root"},
		{"release with an extra field", fullBytes, func(s map[string]any) { field(s, "release")["tag"] = "v1" }, "release must name the Release's publication root"},
		{"plan digest that is not hex", fullBytes, func(s map[string]any) { field(s, "plan")["sha256"] = "xyz" }, "plan must carry the sha256"},
		{"a second plan digest", fullBytes, func(s map[string]any) { field(s, "plan")["generatedSha256"] = hardwareE2EDigest("1") }, "plan must carry the sha256"},
		{"no node images", fullBytes, func(s map[string]any) { s["nodeImages"] = []any{} }, hardwareE2ENodeImageURLRule},
		{"node image over http", fullBytes, func(s map[string]any) { image(s)["url"] = "http://cdn.example.test/node.qcow2" }, hardwareE2ENodeImageURLRule},
		{"node image URL with credentials", fullBytes, func(s map[string]any) { image(s)["url"] = "https://user@cdn.example.test/node.qcow2" }, hardwareE2ENodeImageURLRule},
		{"node image URL with a query", fullBytes, func(s map[string]any) { image(s)["url"] = "https://cdn.example.test/node.qcow2?sig=synthetic" }, hardwareE2ENodeImageURLRule},
		{"node image digest in upper case", fullBytes, func(s map[string]any) { image(s)["sha256"] = strings.Repeat("E", 64) }, hardwareE2ENodeImageURLRule},
		{"node image in another slot", fullBytes, func(s map[string]any) { image(s)["slot"] = "controller" }, hardwareE2ENodeImageURLRule},
		{"node image with an extra field", fullBytes, func(s map[string]any) { image(s)["trusted"] = true }, hardwareE2ENodeImageURLRule},
		{"node image source of an unknown kind", fullBytes, func(s map[string]any) { imageField(s, "source")["kind"] = "docker-hub" }, "each node image must name its source"},
		{"node image source version without the v", fullBytes, func(s map[string]any) { imageField(s, "source")["version"] = "0.24.0" }, "each node image must name its source"},
		{"node image source version of latest", fullBytes, func(s map[string]any) { imageField(s, "source")["version"] = "latest" }, "each node image must name its source"},
		{"node image CI run source that is not https", fullBytes, func(s map[string]any) {
			imageField(s, "source")["kind"], imageField(s, "source")["reference"] = "ci-run", "http://ci.example.test/runs/1"
		}, "each node image must name its source"},
		{"node image CI run source with credentials", fullBytes, func(s map[string]any) {
			imageField(s, "source")["kind"], imageField(s, "source")["reference"] = "ci-run", "https://user@ci.example.test/runs/1"
		}, "each node image must name its source"},
		{"node image release source pinned by tag", fullBytes, func(s map[string]any) {
			imageField(s, "source")["reference"] = "oci://registry.example.test/team/node:v0.24.0-beta.12"
		}, "each node image must name its source"},
		{"node image source with an extra field", fullBytes, func(s map[string]any) { imageField(s, "source")["trusted"] = true }, "each node image must name its source"},
		{"node image source removed", fullBytes, func(s map[string]any) { delete(image(s), "source") }, "each node image must name its source"},
		{"a CI-run node image not named as not NVKR-built", fullBytes, func(s map[string]any) {
			imageField(s, "source")["kind"], imageField(s, "source")["reference"] = "ci-run", "https://ci.example.test/runs/1"
		}, hardwareE2ENodeBuiltRule},
		{"an NVKR release node image named as not NVKR-built", fullBytes, func(s map[string]any) {
			staged(s, 0)["notNvkrBuilt"] = []any{"deploy-path", "imager-efi", "node-image", "site-profiles"}
		}, hardwareE2ENodeBuiltRule},
		{"node image check removed", fullBytes, func(s map[string]any) { delete(image(s), "checked") }, hardwareE2ENodeImageRule},
		{"node image check that is null", fullBytes, func(s map[string]any) { image(s)["checked"] = nil }, hardwareE2ENodeImageRule},
		{"node image check that is text", fullBytes, func(s map[string]any) { image(s)["checked"] = "fetched" }, hardwareE2ENodeImageRule},
		{"node image check that is a number", fullBytes, func(s map[string]any) { image(s)["checked"] = 3 }, hardwareE2ENodeImageRule},
		{"node image check that is a list", fullBytes, func(s map[string]any) { image(s)["checked"] = []any{"http-get"} }, hardwareE2ENodeImageRule},
		{"node image check of zero bytes", fullBytes, func(s map[string]any) { imageField(s, "checked")["bytes"] = 0 }, hardwareE2ENodeImageRule},
		{"node image check of a fractional size", fullBytes, func(s map[string]any) { imageField(s, "checked")["bytes"] = 1.5 }, hardwareE2ENodeImageRule},
		{"node image check of a qcow2 version the lane does not support", fullBytes, func(s map[string]any) { imageField(s, "checked")["qcow2Version"] = 4 }, hardwareE2ENodeImageRule},
		{"node image check without a virtual size", fullBytes, func(s map[string]any) { imageField(s, "checked")["virtualSizeBytes"] = 0 }, hardwareE2ENodeImageRule},
		{"node image check with a range answer that is not a boolean", fullBytes, func(s map[string]any) { imageField(s, "checked")["rangeSupported"] = "yes" }, hardwareE2ENodeImageRule},
		{"node image check with an extra field", fullBytes, func(s map[string]any) { imageField(s, "checked")["acceptRanges"] = "bytes" }, hardwareE2ENodeImageRule},
		{"node image check with no method", fullBytes, func(s map[string]any) { delete(imageField(s, "checked"), "method") }, hardwareE2ENodeImageRule},
		{"node image check of an unknown method", fullBytes, func(s map[string]any) { imageField(s, "checked")["method"] = "head-object" }, hardwareE2ENodeImageRule},
		{"node image check of a method in another case", fullBytes, func(s map[string]any) { imageField(s, "checked")["method"] = "HTTP-GET" }, hardwareE2ENodeImageRule},
		{"node image check with no statement of who observed it", fullBytes, func(s map[string]any) { delete(imageField(s, "checked"), "observedByThisRun") }, hardwareE2ENodeImageRule},
		{"a fetched image said not to be observed by this run", fullBytes, func(s map[string]any) { imageField(s, "checked")["observedByThisRun"] = false }, hardwareE2ENodeImageRule},
		{"a fetched image whose observation is not a boolean", fullBytes, func(s map[string]any) { imageField(s, "checked")["observedByThisRun"] = "true" }, hardwareE2ENodeImageRule},
		{"a fetched image citing a run", fullBytes, func(s map[string]any) { imageField(s, "checked")["run"] = hardwareE2EPublicationRun }, hardwareE2ENodeImageRule},
		{"a read-back image said to be observed by this run", readbackBytes, func(s map[string]any) { imageField(s, "checked")["observedByThisRun"] = true }, hardwareE2ENodeImageRule},
		{"a read-back image with no statement of who observed it", readbackBytes, func(s map[string]any) { delete(imageField(s, "checked"), "observedByThisRun") }, hardwareE2ENodeImageRule},
		{"a read-back image with a range answer", readbackBytes, func(s map[string]any) { imageField(s, "checked")["rangeSupported"] = false }, hardwareE2ENodeImageRule},
		{"a read-back image with no run", readbackBytes, func(s map[string]any) { delete(imageField(s, "checked"), "run") }, hardwareE2ENodeImageRule},
		{"a read-back image citing a run over http", readbackBytes, func(s map[string]any) {
			imageField(s, "checked")["run"] = "http://github.com/dsx-ai-factory/nvkr/actions/runs/9000000001"
		}, hardwareE2ENodeImageRule},
		{"a read-back image citing a page that is not a run", readbackBytes, func(s map[string]any) {
			imageField(s, "checked")["run"] = "https://github.com/dsx-ai-factory/nvkr/pull/543"
		}, hardwareE2ENodeImageRule},
		{"a read-back image citing a run with a query", readbackBytes, func(s map[string]any) { imageField(s, "checked")["run"] = hardwareE2EPublicationRun + "?check_suite=1" }, hardwareE2ENodeImageRule},
		{"a read-back image of zero bytes", readbackBytes, func(s map[string]any) { imageField(s, "checked")["bytes"] = 0 }, hardwareE2ENodeImageRule},
		{"a read-back image of a qcow2 version the lane does not support", readbackBytes, func(s map[string]any) { imageField(s, "checked")["qcow2Version"] = 1 }, hardwareE2ENodeImageRule},
		{"a node image version that differs while no skew is declared", fullBytes, func(s map[string]any) { imageField(s, "source")["version"] = "v0.23.1" }, "nodeImageVersionSkew must say"},
		{"a skew declared while every node image matches", fullBytes, func(s map[string]any) { s["nodeImageVersionSkew"] = true }, "nodeImageVersionSkew must say"},
		{"a skew statement that is not a boolean", fullBytes, func(s map[string]any) { s["nodeImageVersionSkew"] = "false" }, "nodeImageVersionSkew must say"},
		{"the skew statement removed", fullBytes, func(s map[string]any) { delete(s, "nodeImageVersionSkew") }, "unexpected or missing top-level fields"},
		{"the same node image slot twice", fullBytes, func(s map[string]any) {
			s["nodeImages"] = []any{s["nodeImages"].([]any)[0], s["nodeImages"].([]any)[0]}
		}, "each node image slot must appear once"},
		{"a leg architecture with no node image", fullBytes, func(s map[string]any) {
			s["nodeImages"] = s["nodeImages"].([]any)[:1]
		}, "every leg architecture must have its node image"},
		{"retained entries added back", fullBytes, func(s map[string]any) { s["retainedFromNvke"] = []any{"x"} }, "unexpected or missing top-level fields"},
		{"planned streams instead of planned targets", fullBytes, func(s map[string]any) { s["plannedStreams"] = s["plannedTargets"]; delete(s, "plannedTargets") }, "unexpected or missing top-level fields"},
		{"no planned targets", fullBytes, func(s map[string]any) { s["plannedTargets"] = 0 }, "plannedTargets must be at least 1"},
		{"no legs", fullBytes, func(s map[string]any) { s["legs"] = []any{} }, "legs must be nonempty"},
		{"a leg with an extra field", fullBytes, func(s map[string]any) { leg(s, 0)["verdict"] = "pass" }, "legs must be nonempty with exactly the leg fields"},
		{"a leg keyed by a stream instead of a target", fullBytes, func(s map[string]any) { leg(s, 0)["stream"] = leg(s, 0)["target"]; delete(leg(s, 0), "target") }, "legs must be nonempty with exactly the leg fields"},
		{"a leg on an unsupported architecture", fullBytes, func(s map[string]any) { leg(s, 0)["arch"] = "ppc64le" }, "legs must be nonempty with exactly the leg fields"},
		{"a leg start that is not a time", fullBytes, func(s map[string]any) { leg(s, 0)["startedAt"] = "yesterday" }, "legs must be nonempty with exactly the leg fields"},
		{"a leg target that is not a plan target id", fullBytes, func(s map[string]any) { leg(s, 0)["target"] = "forge-gb200-amd64" }, "legs must be nonempty with exactly the leg fields"},
		{"legs out of start order", fullBytes, swap, "legs must be ordered by start time"},
		{"one target in two legs", fullBytes, func(s map[string]any) { leg(s, 1)["target"] = leg(s, 0)["target"] }, "a target appears in more than one leg"},
		{"arm64 claimed to start after amd64 when it did not", fullBytes, func(s map[string]any) {
			swap(s)
			leg(s, 0)["startedAt"] = "2026-11-18T09:00:00Z"
		}, "armStartedAfterAmd must be true"},
		{"armStartedAfterAmd false", fullBytes, func(s map[string]any) { s["armStartedAfterAmd"] = false }, "armStartedAfterAmd must be true"},
		{"coverage of another stage", fullBytes, func(s map[string]any) { coverage(s, 0)["stage"] = "provision" }, "every leg coverage must match the summary stage"},
		{"coverage not complete at the full stage", fullBytes, func(s map[string]any) { coverage(s, 1)["complete"] = false }, "every leg coverage must match the summary stage"},
		{"coverage with specs that did not pass", fullBytes, func(s map[string]any) { coverage(s, 0)["passed"] = 79 }, "every leg coverage must match the summary stage"},
		{"coverage that selected nothing", fullBytes, func(s map[string]any) { coverage(s, 0)["selected"] = 0 }, "every leg coverage must match the summary stage"},
		{"coverage with an extra field", fullBytes, func(s map[string]any) { coverage(s, 0)["verdict"] = "pass" }, "every leg coverage must match the summary stage"},
		{"controller version check with an unknown value", fullBytes, func(s map[string]any) { staged(s, 0)["controllerVersionCheck"] = "skipped" }, hardwareE2EStagedRule},
		{"CLI version check removed", fullBytes, func(s map[string]any) { delete(staged(s, 0), "cliVersionCheck") }, hardwareE2EStagedRule},
		{"a leg that staged nothing", fullBytes, func(s map[string]any) { staged(s, 0)["files"] = map[string]any{} }, hardwareE2EStagedRule},
		{"a staged file digest that is not hex", fullBytes, func(s map[string]any) { staged(s, 1)["files"].(map[string]any)["controller.tar"] = "nothex" }, hardwareE2EStagedRule},
		{"not-NVKR-built inputs that are not a list", fullBytes, func(s map[string]any) { staged(s, 0)["notNvkrBuilt"] = "imager-efi" }, hardwareE2EStagedRule},
		{"a leg that names nothing it pulled", fullBytes, func(s map[string]any) { delete(staged(s, 0), "pulledByDigest") }, hardwareE2EStagedRule},
		{"a pulled reference that is not pinned by digest", fullBytes, func(s map[string]any) { pulled(s, 0)["controller"] = "registry.example.test/team/controller:latest" }, hardwareE2EStagedRule},
		{"a pulled reference that is not text", fullBytes, func(s map[string]any) { pulled(s, 0)["controller"] = 5 }, hardwareE2EStagedRule},
		{"a leg that pulled the other architecture's CLI", fullBytes, func(s map[string]any) {
			pulled(s, 0)["cli-arm64"] = pulled(s, 0)["cli-amd64"]
			delete(pulled(s, 0), "cli-amd64")
		}, "every leg must have pulled the controller, capi-provisioned and the CLI of its own architecture"},
		{"a leg that pulled one reference too many", fullBytes, func(s map[string]any) { pulled(s, 0)["nodeimage"] = pulled(s, 0)["controller"] }, hardwareE2EStagedRule},
		{"a leg that did not pull capi-provisioned", fullBytes, func(s map[string]any) {
			pulled(s, 0)["extra"] = pulled(s, 0)["controller"]
			delete(pulled(s, 0), "capi-provisioned")
		}, "every leg must have pulled the controller, capi-provisioned and the CLI of its own architecture"},
		{"a complete run reported as incomplete", fullBytes, func(s map[string]any) { s["complete"] = false }, "complete must be true exactly for a full-stage run"},
		{"more planned targets than legs, still complete", fullBytes, func(s map[string]any) { s["plannedTargets"] = 3 }, "complete must be true exactly for a full-stage run"},
		{"an unfinished run reported as complete", provisionBytes, func(s map[string]any) { s["complete"] = true }, "complete must be true exactly for a full-stage run"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var summary map[string]any
			if err := json.Unmarshal(tc.base, &summary); err != nil {
				t.Fatal(err)
			}
			tc.edit(summary)
			tampered := filepath.Join(t.TempDir(), "summary.json")
			hardwareE2EWriteMap(t, tampered, summary)
			hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", tampered), 22, verify, tc.message)
		})
	}

	raw := []struct{ name, content string }{
		{"an empty file", ""},
		{"text that is not JSON", "not json\n"},
		{"two documents", string(fullBytes) + string(fullBytes)},
		{"a JSON array", "[]\n"},
		{"a JSON string", "\"verified\"\n"},
		{"JSON null", "null\n"},
	}
	for _, tc := range raw {
		t.Run(tc.name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "summary.json")
			if err := os.WriteFile(filename, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", filename), 22, verify, "")
		})
	}

	t.Run("a missing file", func(t *testing.T) {
		hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", filepath.Join(t.TempDir(), "absent.json")), 2, "NVKR-E-USAGE", "not a regular file")
	})
	t.Run("a symlink to a valid summary", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "summary.json")
		if err := os.Symlink(fullPath, link); err != nil {
			t.Fatal(err)
		}
		hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", link), 2, "NVKR-E-USAGE", "not a regular file")
	})
	t.Run("the untampered summaries pass", func(t *testing.T) {
		for _, filename := range []string{fullPath, provisionPath, readbackPath} {
			if result := hardwareE2ERun(t, hardwareE2ESummaryTool, "assert", filename); result.exit != 0 {
				t.Errorf("assert %s: exit %d\n%s", filename, result.exit, result.output)
			}
		}
	})
}
