// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These contracts cover the hardware E2E workflow's offline pieces: the plan intake script and the
// matrix script. They do not exercise hardware, the object store, a registry or a hosted run; the
// ADR-18 reconciliation row states that scope.
//
// No run reads the plans built here. The plan the workflow reads is a document a person wrote until
// NVKR generates one, so these fixtures stand for the shape the intake script was written against.

const (
	hardwareE2EPlanTool = "scripts/hardware-e2e-plan.sh"
	hardwareE2ECommit   = "c044392984cdd74149d00110cbb68adfd1075024"
	hardwareE2EVersion  = "v0.24.0-beta.12"
)

// Integration boundary: these are the pinned NVKE harness's own spellings, not NVKR's. The plan's
// provider and stream names, and the label its Ginkgo specs carry, stay as NVKE writes them. Tests
// name them here and nowhere else.
const (
	hardwareE2EHarnessProvider = "forge"
	hardwareE2ETenantLabel     = "nico-forge"
	hardwareE2EPlanStream      = "forge-gb200-amd64"
)

func hardwareE2ERoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func hardwareE2ERequireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("hardware E2E contract tests require %s: %v", tool, err)
		}
	}
}

func hardwareE2EDigest(character string) string { return strings.Repeat(character, 64) }

func hardwareE2ESHA256(data []byte) string {
	sum := sha256.Sum256(data) // blob integrity of a committed test fixture, not a typed identity
	return hex.EncodeToString(sum[:])
}

type hardwareE2EResult struct {
	output string
	exit   int
}

func hardwareE2ERun(t *testing.T, script string, args ...string) hardwareE2EResult {
	t.Helper()
	return hardwareE2ERunEnv(t, nil, script, args...)
}

// hardwareE2ERunEnv runs a script with extra environment entries; HARDWARE_E2E_NOW fixes the
// clock of the summary script.
func hardwareE2ERunEnv(t *testing.T, env []string, script string, args ...string) hardwareE2EResult {
	t.Helper()
	hardwareE2ERequireTools(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, filepath.Join(hardwareE2ERoot(t), script), args...)
	command.Dir = hardwareE2ERoot(t)
	command.Env = append(os.Environ(), env...)
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("%s exceeded test bound: %v\n%s", script, ctx.Err(), output)
	}
	if err == nil {
		return hardwareE2EResult{output: string(output)}
	}
	var exited *exec.ExitError
	if !errors.As(err, &exited) {
		t.Fatalf("execute %s: %v", script, err)
	}
	return hardwareE2EResult{output: string(output), exit: exited.ExitCode()}
}

func hardwareE2EWriteJSON(t *testing.T, directory, name string, value any) string {
	t.Helper()
	filename := filepath.Join(directory, name)
	fixtureJSON(t, filename, value)
	return filename
}

func hardwareE2EReadMap(t *testing.T, filename string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode %s: %v", filename, err)
	}
	return value
}

func hardwareE2EWriteMap(t *testing.T, filename string, value map[string]any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func hardwareE2EEditJSON(t *testing.T, filename string, edit func(map[string]any)) {
	t.Helper()
	value := hardwareE2EReadMap(t, filename)
	edit(value)
	hardwareE2EWriteMap(t, filename, value)
}

func hardwareE2EReadFile(t *testing.T, filename string) string {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func hardwareE2EWriteExecutable(t *testing.T, filename, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(contents), 0o700); err != nil { //nolint:gosec // test stand-in must be executable
		t.Fatal(err)
	}
}

func hardwareE2ESetFlag(args []string, flag, value string) []string {
	args = slices.Clone(args)
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			args[i+1] = value
			return args
		}
	}
	return append(args, flag, value)
}

// hardwareE2EDropFlag removes a flag and its value; an empty value removes every occurrence.
func hardwareE2EDropFlag(args []string, flag, value string) []string {
	var kept []string
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) && (value == "" || args[i+1] == value) {
			i++
			continue
		}
		kept = append(kept, args[i])
	}
	return kept
}

func hardwareE2EExpectFailure(t *testing.T, result hardwareE2EResult, exit int, code, message string) {
	t.Helper()
	if result.exit != exit {
		t.Fatalf("exit %d, want %d:\n%s", result.exit, exit, result.output)
	}
	if !strings.Contains(result.output, "["+code+"]") {
		t.Errorf("output does not carry code %s:\n%s", code, result.output)
	}
	if message != "" && !strings.Contains(result.output, message) {
		t.Errorf("output does not say %q:\n%s", message, result.output)
	}
}

// hardwareE2ENodeImageBytes is the size every synthetic node image check reports.
const hardwareE2ENodeImageBytes = 538 * 1000 * 1000

const hardwareE2EMatrixTool = "scripts/hardware-e2e-matrix.sh"

// hardwareE2EFakeHarness writes a stand-in for release/hack/qualify-e2e.sh. Like the real
// harness it changes into its own directory before it reads its plan argument, and for
// the `matrix` step it prints that file, so a test's "plan" is the matrix it wants back.
func hardwareE2EFakeHarness(t *testing.T, dir string, exit int) string {
	t.Helper()
	body := "#!/usr/bin/env bash\nset -euo pipefail\ncd \"$(dirname \"$0\")\"\n" +
		"[[ $1 == matrix ]] || exit 99\n"
	if exit != 0 {
		body += "echo 'harness: no such plan' >&2\nexit " + strconv.Itoa(exit) + "\n"
	} else {
		body += "cat \"$2\"\n"
	}
	name := filepath.Join(dir, "qualify-e2e.sh")
	if err := os.WriteFile(name, []byte(body), 0o700); err != nil { //nolint:gosec // test stand-in must be executable
		t.Fatal(err)
	}
	return name
}

func hardwareE2EStream(combination, stream, arch, provider string) map[string]any {
	return map[string]any{"combination": combination, "stream": stream, "arch": arch, "provider": provider}
}

// hardwareE2EMatrixFile writes what the fake harness prints for its matrix step, and beside it the
// validation plan the matrix is matched against, with one target for each stream that names itself.
func hardwareE2EMatrixFile(t *testing.T, dir string, streams ...map[string]any) string {
	t.Helper()
	targets := []any{}
	for _, stream := range streams {
		combination, _ := stream["combination"].(string)
		name, _ := stream["stream"].(string)
		arch, _ := stream["arch"].(string)
		if combination != "" && name != "" {
			targets = append(targets, hardwareE2EMatrixTarget("e2e/"+name, combination, name, arch))
		}
	}
	hardwareE2EWriteJSON(t, dir, "plan.json", map[string]any{"targets": targets})
	return hardwareE2EWriteJSON(t, dir, "matrix.json", map[string]any{"include": streams})
}

func hardwareE2EMatrixTarget(id, combination, stream, arch string) map[string]any {
	return map[string]any{"id": id, "source": map[string]any{"combination": combination},
		"inputs": map[string]any{"testEnv": stream, "capabilities": map[string]any{"arch": arch}}}
}

// hardwareE2EPlanBeside is the validation plan hardwareE2EMatrixFile wrote beside a matrix file.
func hardwareE2EPlanBeside(matrix string) string {
	return filepath.Join(filepath.Dir(matrix), "plan.json")
}

func TestHardwareE2EMatrixRunsAmd64BeforeArm64AndKeepsPlanOrderWithinAnArchitecture(t *testing.T) {
	scratch := t.TempDir()
	harness := hardwareE2EFakeHarness(t, scratch, 0)
	plan := hardwareE2EMatrixFile(t, scratch,
		hardwareE2EStream("c", "arm64-first", "arm64", hardwareE2EHarnessProvider),
		hardwareE2EStream("c", "amd64-first", "amd64", hardwareE2EHarnessProvider),
		hardwareE2EStream("c", "arm64-second", "arm64", hardwareE2EHarnessProvider),
		hardwareE2EStream("c", "amd64-second", "amd64", hardwareE2EHarnessProvider),
	)
	result := hardwareE2ERun(t, hardwareE2EMatrixTool, harness, plan, hardwareE2EPlanBeside(plan))
	if result.exit != 0 {
		t.Fatalf("exit %d:\n%s", result.exit, result.output)
	}
	var matrix struct {
		Include []struct {
			Stream string `json:"stream"`
		} `json:"include"`
	}
	if err := json.Unmarshal([]byte(result.output), &matrix); err != nil {
		t.Fatalf("the script must print the matrix and nothing else: %v\n%s", err, result.output)
	}
	var got []string
	for _, entry := range matrix.Include {
		got = append(got, entry.Stream)
	}
	want := []string{"amd64-first", "amd64-second", "arm64-first", "arm64-second"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("streams %v, want %v", got, want)
	}
	if strings.Count(strings.TrimSpace(result.output), "\n") != 0 {
		t.Errorf("the matrix must be one compact line for $GITHUB_OUTPUT:\n%s", result.output)
	}
}

// The harness changes directory before it opens the plan, so a path relative to the
// caller must still reach the file the caller named.
func TestHardwareE2EMatrixResolvesRelativePathsBeforeTheHarnessChangesDirectory(t *testing.T) {
	root := hardwareE2ERoot(t)
	scratch := t.TempDir()
	harness := hardwareE2EFakeHarness(t, scratch, 0)
	plan := hardwareE2EMatrixFile(t, scratch, hardwareE2EStream("c", "amd64", "amd64", hardwareE2EHarnessProvider))
	relativePlan, err := filepath.Rel(root, plan)
	if err != nil {
		t.Fatal(err)
	}
	relativeHarness, err := filepath.Rel(root, harness)
	if err != nil {
		t.Fatal(err)
	}
	relativeTargets, err := filepath.Rel(root, hardwareE2EPlanBeside(plan))
	if err != nil {
		t.Fatal(err)
	}
	if result := hardwareE2ERun(t, hardwareE2EMatrixTool, relativeHarness, relativePlan, relativeTargets); result.exit != 0 ||
		!strings.Contains(result.output, `"stream":"amd64"`) {
		t.Fatalf("exit %d:\n%s", result.exit, result.output)
	}
}

func TestHardwareE2EMatrixRejectsStreamsTheLaneCannotRun(t *testing.T) {
	tests := []struct {
		name     string
		streams  []map[string]any
		raw      string
		wantExit int
		wantCode string
		wantText string
	}{
		{name: "stream of another provider", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "dsx-stream",
			streams: []map[string]any{hardwareE2EStream("c", "harness-stream", "amd64", hardwareE2EHarnessProvider), hardwareE2EStream("c", "dsx-stream", "amd64", "dsx")}},
		{name: "missing provider", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "no-provider",
			streams: []map[string]any{{"combination": "c", "stream": "no-provider", "arch": "amd64"}}},
		{name: "unknown architecture", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "riscv=riscv64",
			streams: []map[string]any{hardwareE2EStream("c", "riscv", "riscv64", hardwareE2EHarnessProvider)}},
		{name: "missing architecture", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "blank=",
			streams: []map[string]any{hardwareE2EStream("c", "blank", "", hardwareE2EHarnessProvider)}},
		// A non-forge entry is refused whatever it is called, so an entry with no stream name cannot slip past.
		{name: "stream of another provider without a stream name", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "c/null=dsx",
			streams: []map[string]any{hardwareE2EStream("c", "harness-stream", "amd64", hardwareE2EHarnessProvider), {"combination": "c", "arch": "amd64", "provider": "dsx"}}},
		{name: "entry with another provider and an empty stream name", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "c/=dsx",
			streams: []map[string]any{hardwareE2EStream("c", "", "amd64", "dsx")}},
		{name: "entry with no stream name", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "without a combination and stream name, at positions: 1",
			streams: []map[string]any{hardwareE2EStream("c", "named", "amd64", hardwareE2EHarnessProvider), {"combination": "c", "arch": "amd64", "provider": hardwareE2EHarnessProvider}}},
		{name: "entry with an empty stream name", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "without a combination and stream name, at positions: 0",
			streams: []map[string]any{hardwareE2EStream("c", "", "amd64", hardwareE2EHarnessProvider)}},
		{name: "entry with no combination", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "without a combination and stream name, at positions: 0",
			streams: []map[string]any{{"stream": "s", "arch": "amd64", "provider": hardwareE2EHarnessProvider}}},
		{name: "entry with an empty combination", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "without a combination and stream name, at positions: 0",
			streams: []map[string]any{hardwareE2EStream("", "s", "amd64", hardwareE2EHarnessProvider)}},
		{name: "two entries with no stream name are not a duplicate to ignore", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "positions: 0, 1",
			streams: []map[string]any{{"combination": "c", "arch": "amd64", "provider": hardwareE2EHarnessProvider}, {"combination": "c", "arch": "arm64", "provider": hardwareE2EHarnessProvider}}},
		{name: "duplicate stream in one combination", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "twice",
			streams: []map[string]any{hardwareE2EStream("c", "twice", "amd64", hardwareE2EHarnessProvider), hardwareE2EStream("c", "twice", "amd64", hardwareE2EHarnessProvider)}},
		{name: "no streams", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", wantText: "named no streams",
			streams: []map[string]any{}},
		{name: "no include key", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", raw: `{"streams":[]}`, wantText: "named no streams"},
		{name: "not JSON", wantExit: 13, wantCode: "NVKR-E-UNSUPPORTED", raw: `not json`, wantText: "named no streams"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scratch := t.TempDir()
			harness := hardwareE2EFakeHarness(t, scratch, 0)
			plan := filepath.Join(scratch, "matrix.json")
			if test.raw != "" {
				if err := os.WriteFile(plan, []byte(test.raw), 0o600); err != nil {
					t.Fatal(err)
				}
				hardwareE2EWriteJSON(t, scratch, "plan.json", map[string]any{"targets": []any{}})
			} else {
				plan = hardwareE2EMatrixFile(t, scratch, test.streams...)
			}
			result := hardwareE2ERun(t, hardwareE2EMatrixTool, harness, plan, hardwareE2EPlanBeside(plan))
			if result.exit != test.wantExit || !strings.Contains(result.output, "["+test.wantCode+"]") ||
				!strings.Contains(result.output, test.wantText) {
				t.Fatalf("exit %d, want %d with %s containing %q:\n%s", result.exit, test.wantExit, test.wantCode, test.wantText, result.output)
			}
			if strings.HasPrefix(strings.TrimSpace(result.output), "{") {
				t.Errorf("a rejected matrix must print no matrix:\n%s", result.output)
			}
		})
	}
}

// hardwareE2EMatrixEntries returns the entries of the matrix the script printed, as {stream: target}.
func hardwareE2EMatrixEntries(t *testing.T, output string) []map[string]string {
	t.Helper()
	var matrix struct {
		Include []map[string]any `json:"include"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &matrix); err != nil {
		t.Fatalf("the script must print the matrix and nothing else: %v\n%s", err, output)
	}
	var entries []map[string]string
	for _, entry := range matrix.Include {
		target := entry["target"].(string)
		if slug, _ := entry["slug"].(string); slug != strings.TrimPrefix(target, "e2e/") {
			t.Errorf("entry %v: slug %q is not the target without its e2e/ prefix", entry, slug)
		}
		entries = append(entries, map[string]string{"stream": entry["stream"].(string), "target": target})
	}
	return entries
}

// A target is the key of a leg and of its result, so each entry of the matrix carries the id of the one
// target it runs, whatever order the harness listed the streams in.
func TestHardwareE2EMatrixNamesTheTargetEachStreamRuns(t *testing.T) {
	scratch := t.TempDir()
	plan := hardwareE2EMatrixFile(t, scratch,
		hardwareE2EStream("c", "arm64-first", "arm64", hardwareE2EHarnessProvider),
		hardwareE2EStream("c", "amd64-first", "amd64", hardwareE2EHarnessProvider))
	result := hardwareE2ERun(t, hardwareE2EMatrixTool, hardwareE2EFakeHarness(t, scratch, 0), plan, hardwareE2EPlanBeside(plan))
	if result.exit != 0 {
		t.Fatalf("exit %d:\n%s", result.exit, result.output)
	}
	got := hardwareE2EMatrixEntries(t, result.output)
	want := []map[string]string{
		{"stream": "amd64-first", "target": "e2e/amd64-first"},
		{"stream": "arm64-first", "target": "e2e/arm64-first"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("matrix entries %v, want %v", got, want)
	}
}

// The plan's targets and the harness's streams are one set seen two ways. Where they disagree, something
// edited one of them, and nothing may run on a guess or be silently left out.
func TestHardwareE2EMatrixRefusesStreamsAndTargetsThatDoNotMatch(t *testing.T) {
	provider := hardwareE2EHarnessProvider
	tests := []struct {
		name     string
		streams  []map[string]any
		targets  []any
		wantText string
	}{
		{name: "a stream no target names",
			streams:  []map[string]any{hardwareE2EStream("c", "a", "amd64", provider), hardwareE2EStream("c", "b", "arm64", provider)},
			targets:  []any{hardwareE2EMatrixTarget("e2e/a", "c", "a", "amd64")},
			wantText: "match no single target of the validation plan: c/b"},
		{name: "a stream two targets name",
			streams:  []map[string]any{hardwareE2EStream("c", "a", "amd64", provider)},
			targets:  []any{hardwareE2EMatrixTarget("e2e/a", "c", "a", "amd64"), hardwareE2EMatrixTarget("e2e/again", "c", "a", "amd64")},
			wantText: "match no single target of the validation plan: c/a"},
		{name: "a target the matrix does not run",
			streams:  []map[string]any{hardwareE2EStream("c", "a", "amd64", provider)},
			targets:  []any{hardwareE2EMatrixTarget("e2e/a", "c", "a", "amd64"), hardwareE2EMatrixTarget("e2e/left-out", "c", "other", "amd64")},
			wantText: "targets the matrix does not run: e2e/left-out"},
		{name: "a stream whose architecture is not the target's",
			streams:  []map[string]any{hardwareE2EStream("c", "a", "amd64", provider)},
			targets:  []any{hardwareE2EMatrixTarget("e2e/a", "c", "a", "arm64")},
			wantText: "match no single target of the validation plan: c/a"},
		{name: "a stream in another combination",
			streams:  []map[string]any{hardwareE2EStream("c", "a", "amd64", provider)},
			targets:  []any{hardwareE2EMatrixTarget("e2e/a", "other", "a", "amd64")},
			wantText: "match no single target of the validation plan: c/a"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scratch := t.TempDir()
			plan := hardwareE2EMatrixFile(t, scratch, test.streams...)
			targets := hardwareE2EWriteJSON(t, scratch, "plan.json", map[string]any{"targets": test.targets})
			result := hardwareE2ERun(t, hardwareE2EMatrixTool, hardwareE2EFakeHarness(t, scratch, 0), plan, targets)
			hardwareE2EExpectFailure(t, result, 13, "NVKR-E-UNSUPPORTED", test.wantText)
			if strings.HasPrefix(strings.TrimSpace(result.output), "{") {
				t.Errorf("a refused matrix must print no matrix:\n%s", result.output)
			}
		})
	}
	t.Run("a plan with no targets list", func(t *testing.T) {
		scratch := t.TempDir()
		plan := hardwareE2EMatrixFile(t, scratch, hardwareE2EStream("c", "a", "amd64", provider))
		targets := hardwareE2EWriteJSON(t, scratch, "plan.json", map[string]any{"streams": []any{}})
		hardwareE2EExpectFailure(t, hardwareE2ERun(t, hardwareE2EMatrixTool, hardwareE2EFakeHarness(t, scratch, 0), plan, targets), 13, "NVKR-E-UNSUPPORTED", "")
	})
}

func TestHardwareE2EMatrixFailsClosedOnTheHarnessAndItsArguments(t *testing.T) {
	scratch := t.TempDir()
	plan := hardwareE2EMatrixFile(t, scratch, hardwareE2EStream("c", "amd64", "amd64", hardwareE2EHarnessProvider))
	failing := hardwareE2EFakeHarness(t, t.TempDir(), 3)

	notExecutable := filepath.Join(t.TempDir(), "qualify-e2e.sh")
	if err := os.WriteFile(notExecutable, []byte("#!/usr/bin/env bash\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "qualify-e2e.sh")
	if err := os.Symlink(hardwareE2EFakeHarness(t, t.TempDir(), 0), link); err != nil {
		t.Fatal(err)
	}
	planLink := filepath.Join(linkDir, "plan.json")
	if err := os.Symlink(plan, planLink); err != nil {
		t.Fatal(err)
	}
	good := hardwareE2EFakeHarness(t, t.TempDir(), 0)
	targets := hardwareE2EPlanBeside(plan)
	targetsLink := filepath.Join(linkDir, "targets.json")
	if err := os.Symlink(targets, targetsLink); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		args     []string
		wantExit int
		wantCode string
	}{
		{"harness step fails", []string{failing, plan, targets}, 17, "NVKR-E-PREFLIGHT-FAILED"},
		{"harness is not executable", []string{notExecutable, plan, targets}, 2, "NVKR-E-USAGE"},
		{"harness is a symlink", []string{link, plan, targets}, 2, "NVKR-E-USAGE"},
		{"harness is missing", []string{filepath.Join(scratch, "absent.sh"), plan, targets}, 2, "NVKR-E-USAGE"},
		{"harness plan is a symlink", []string{good, planLink, targets}, 2, "NVKR-E-USAGE"},
		{"harness plan is missing", []string{good, filepath.Join(scratch, "absent.json"), targets}, 2, "NVKR-E-USAGE"},
		{"validation plan is a symlink", []string{good, plan, targetsLink}, 2, "NVKR-E-USAGE"},
		{"validation plan is missing", []string{good, plan, filepath.Join(scratch, "absent.json")}, 2, "NVKR-E-USAGE"},
		{"too few arguments", []string{good, plan}, 2, "NVKR-E-USAGE"},
		{"too many arguments", []string{good, plan, targets, "extra"}, 2, "NVKR-E-USAGE"},
		{"the removed amd64-only flag", []string{"--amd64-only", good, plan, targets}, 2, "NVKR-E-USAGE"},
		{"another flag", []string{"--arm64-only", good, plan, targets}, 2, "NVKR-E-USAGE"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := hardwareE2ERun(t, hardwareE2EMatrixTool, test.args...)
			if result.exit != test.wantExit || !strings.Contains(result.output, "["+test.wantCode+"]") {
				t.Fatalf("exit %d, want %d with %s:\n%s", result.exit, test.wantExit, test.wantCode, result.output)
			}
		})
	}
}
