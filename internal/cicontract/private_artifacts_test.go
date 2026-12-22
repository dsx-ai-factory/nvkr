// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

type privateStorageWorkflow struct {
	Env  map[string]string `json:"env"`
	Jobs map[string]struct {
		Permissions map[string]string     `json:"permissions"`
		Env         map[string]string     `json:"env"`
		Steps       []storageWorkflowStep `json:"steps"`
	} `json:"jobs"`
}

func readPrivateStorageWorkflow(t *testing.T, name string) privateStorageWorkflow {
	t.Helper()
	raw, err := os.ReadFile("../../.github/workflows/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var workflow privateStorageWorkflow
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow
}

var (
	pinnedActionRef = regexp.MustCompile(`^\S+@[0-9a-fA-F]{40}$`)
	numericComment  = regexp.MustCompile(`^#[ \t]+[0-9]`)
)

func TestWorkflowActionVersionComments(t *testing.T) {
	for _, filename := range workflowPaths(t) {
		raw, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		lines, err := unprefixedActionVersions(raw)
		if err != nil {
			t.Fatalf("%s: %v", filename, err)
		}
		for _, line := range lines {
			t.Errorf("%s:%d: action version comments must include the upstream v prefix for Renovate", filename, line)
		}
	}
}

// YAML nodes preserve the inline comment on the actual uses value, independent
// of quoting, standalone comments and script contents.
func unprefixedActionVersions(raw []byte) ([]int, error) {
	var workflow struct {
		Jobs map[string]struct {
			Uses  yamlv3.Node `yaml:"uses"`
			Steps []struct {
				Uses yamlv3.Node `yaml:"uses"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yamlv3.Unmarshal(raw, &workflow); err != nil {
		return nil, err
	}
	var lines []int
	check := func(uses yamlv3.Node) {
		if pinnedActionRef.MatchString(uses.Value) && numericComment.MatchString(uses.LineComment) {
			lines = append(lines, uses.Line)
		}
	}
	for _, job := range workflow.Jobs {
		check(job.Uses)
		for _, step := range job.Steps {
			check(step.Uses)
		}
	}
	slices.Sort(lines)
	return lines, nil
}

func TestUnprefixedActionVersions(t *testing.T) {
	const pin = "actions/checkout@0123456789abcdef0123456789abcdef01234567"
	const step = "jobs:\n  build:\n    steps:\n      - "
	for _, test := range []struct {
		name, raw string
		want      []int
	}{
		{"plain", step + "uses: " + pin + " # 4.2.2", []int{4}},
		{"single quotes", step + "uses: '" + pin + "' # 4.2.2", []int{4}},
		{"double quotes", step + `uses: "` + pin + `" # 4.2.2`, []int{4}},
		{"job reference", "jobs:\n  build:\n    uses: org/repo/.github/workflows/build.yml@" + strings.Repeat("a", 40) + " # 1.0.0", []int{3}},
		{"multiple jobs in source order", `jobs:
  reuse:
    uses: org/repo/.github/workflows/build.yml@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa # 1.0.0
  build:
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567 # 4.2.2
      - uses: actions/setup-go@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb # 5.0.0
`, []int{3, 6, 7}},
		{"prefixed", step + "uses: " + pin + " # v4.2.2", nil},
		{"quoted prefixed", step + "uses: '" + pin + "' # v4.2.2", nil},
		{"tag reference", step + "uses: actions/checkout@v4 # 4.2.2", nil},
		{"standalone note", step + "uses: " + pin + "\n        # 123 is a note", nil},
		{"script", step + "run: |\n          uses: " + pin + " # 4.2.2", nil},
		{"input named uses", step + "with:\n          uses: " + pin + " # 4.2.2", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			iterations := 1
			if len(test.want) > 1 { // Only multiple findings can expose job map ordering.
				iterations = 64
			}
			for range iterations {
				lines, err := unprefixedActionVersions([]byte(test.raw))
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(lines, test.want) {
					t.Fatalf("unprefixed versions on lines %v, want %v", lines, test.want)
				}
			}
		})
	}
}

// Check uses: in workflows and local actions. CLI uploads inside run: scripts
// are not parsed.
func TestPublicArtifactUploadsExcludeProducts(t *testing.T) {
	check := func(t *testing.T, filename, id string, steps []storageWorkflowStep) {
		t.Helper()
		for i, step := range steps {
			if !publicUploadAllowed(filename, step) {
				t.Errorf("%s step %d (%s): unreviewed action %q or unsafe public upload path %#v", id, i+1, step.Name, step.Uses, step.With["path"])
			}
		}
	}
	for _, workflow := range readWorkflowSteps(t) {
		t.Run(workflow.Filename, func(t *testing.T) {
			for id, job := range workflow.Jobs {
				if !publicUploadAllowed(workflow.Filename, storageWorkflowStep{Uses: job.Uses}) {
					t.Errorf("%s: unreviewed workflow %q", id, job.Uses)
				}
				check(t, workflow.Filename, id, job.Steps)
			}
		})
	}
	actions := readActionSteps(t, os.DirFS("../.."))
	for filename, steps := range actions {
		t.Run(filename, func(t *testing.T) { check(t, filename, "runs", steps) })
	}
	for _, bundle := range reviewedBundles {
		filename := ".github/" + bundle + "/actions/ci-upload/action.yml"
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		out, err := exec.CommandContext(ctx, "git", "-C", "../..", "check-attr", "nvkr-regenerate", "--", filename).Output()
		cancel()
		if err != nil || strings.TrimSpace(string(out)) != filename+": nvkr-regenerate: set" {
			t.Fatalf("%s: expected generated transfer action, git check-attr: %s (%v)", filename, out, err)
		}
		if !slices.ContainsFunc(actions[filename], func(step storageWorkflowStep) bool {
			return step.ID == "index" && strings.HasPrefix(step.Uses, "actions/upload-artifact@") && step.With["path"] == locatorPath
		}) {
			t.Errorf("%s: missing locator upload", filename)
		}
	}
}

func TestUploadCheckWithScalarPermissions(t *testing.T) {
	const upload = " actions/upload-artifact@v4 "
	const raw = `jobs:
  compute:
    permissions: read-all
    steps:
      - id: index
        uses: %q
        with:
          path: %q
`
	for _, test := range []struct {
		name, uses, path string
		want             bool
	}{
		{"metadata", upload, "report.json", true},
		{"product", upload, "out/", false},
		{"unknown release uploader", "softprops/action-gh-release@v2", "report.json", false},
		{"unknown local action", "./.github/nvkr-dev/actions/release", "report.json", false},
		{"locator in workflow", upload, locatorPath, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var workflow workflowSteps
			if err := yaml.Unmarshal([]byte(fmt.Sprintf(raw, test.uses, test.path)), &workflow); err != nil {
				t.Fatal(err)
			}
			steps := workflow.Jobs["compute"].Steps
			if len(steps) != 1 || steps[0].Uses != test.uses || steps[0].With["path"] != test.path {
				t.Fatalf("expected one decoded upload, got %#v", steps)
			}
			if got := publicUploadAllowed("build.yml", steps[0]); got != test.want {
				t.Fatalf("publicUploadAllowed(%q, %q) = %t, want %t", test.uses, test.path, got, test.want)
			}
		})
	}
}

func TestCompositeUploadAllowed(t *testing.T) {
	const generated = ".github/nvkr-dev/actions/ci-upload/action.yml"
	const nested = ".github/actions/build/archive/action.yaml"
	const raw = `runs:
  using: composite
  steps:
    - id: %q
      uses: actions/upload-artifact@v4
      with:
        path: %q
`
	for _, test := range []struct {
		name, filename, id, path string
		want                     bool
	}{
		{"metadata", nested, "index", "report.json", true},
		{"output", nested, "index", "out/**", false},
		{"packages", nested, "index", "packages/**", false},
		{"locator", generated, "index", locatorPath, true},
		{"other step", generated, "extra", locatorPath, false},
		{"other action", nested, "index", locatorPath, false},
		{"other bundle", ".github/nvkr-other/actions/ci-upload/action.yml", "index", locatorPath, false},
		{"other expression", generated, "index", "${{ steps.store.outputs.path }}", false},
		{"extra path", generated, "index", locatorPath + "\nout/**", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := []byte(fmt.Sprintf(raw, test.id, test.path))
			steps := readActionSteps(t, fstest.MapFS{test.filename: {Data: data}})[test.filename]
			if len(steps) != 1 {
				t.Fatalf("expected one composite step, got %#v", steps)
			}
			if got := publicUploadAllowed(test.filename, steps[0]); got != test.want {
				t.Fatalf("publicUploadAllowed(%q, %q) = %t, want %t", test.filename, test.path, got, test.want)
			}
		})
	}
}

const locatorPath = "${{ steps.store.outputs.locator_path }}"

var reviewedBundles = []string{"nvkr-dev", "nvkr-run-nvke", "nvkr-run-nvke-nightly", "nvkr-run-wli-imds-agent"}

type uploadPolicy int

const (
	notPublicUploader uploadPolicy = iota + 1
	checkArtifact
	checkPages
)

var reviewedActions = func() map[string]uploadPolicy {
	actions := map[string]uploadPolicy{
		"actions/upload-artifact":       checkArtifact,
		"actions/upload-pages-artifact": checkPages,
	}
	for _, name := range []string{
		"actions/checkout", "actions/create-github-app-token", "actions/dependency-review-action",
		"actions/download-artifact", "actions/github-script", "actions/setup-go", "actions/setup-node", "actions/stale",
		"aws-actions/configure-aws-credentials", "docker/login-action", "docker/setup-buildx-action", "dorny/paths-filter",
		"google-github-actions/auth",
		"github/codeql-action/analyze", "github/codeql-action/init",
		"golangci/golangci-lint-action", "peter-evans/create-pull-request",
		"./.github/workflows/nvkr-dev-smoke.yml", "./.github/workflows/nvkr-smoke-nvke.yml",
		"./.github/workflows/nvkr-smoke-nvke-nightly.yml",
	} {
		actions[name] = notPublicUploader
	}
	// Local references aren't public uploaders themselves. Check their steps
	// separately, including the public locator upload inside ci-upload.
	for _, bundle := range reviewedBundles {
		for _, name := range []string{
			"bootstrap-linux-amd64", "bootstrap-linux-arm64", "prepare-runner",
			"ci-bootstrap-download", "ci-download", "ci-upload",
			"jobs/preflight-images-arc-amd64-kvm/part-1", "jobs/preflight-images-arc-arm64-kvm/part-1",
			"jobs/preflight-images-ubuntu-24-04/part-1", "jobs/preflight-images-ubuntu-24-04-arm/part-1",
			"shared/collect-node-outputs", "shared/download-carriers", "shared/execute-node",
			"shared/execute-publication", "shared/execute-registry", "shared/prepare-inputs",
			"shared/prepare-stage", "shared/recover-inputs", "shared/upload-carrier",
		} {
			actions["./.github/"+bundle+"/actions/"+name] = notPublicUploader
		}
	}
	return actions
}()

func publicUploadAllowed(filename string, step storageWorkflowStep) bool {
	if step.Uses == "" || moduleProxyCache(filename, step) {
		return true
	}
	uses := strings.TrimSpace(step.Uses)
	if !strings.HasPrefix(uses, "./") {
		uses, _, _ = strings.Cut(strings.ToLower(uses), "@")
	}
	paths, _ := step.With["path"].(string)
	switch reviewedActions[uses] {
	case notPublicUploader:
		return true
	case checkPages:
		// Pages passes the directory to tar verbatim, including whitespace.
		return publicArtifactDirectory(paths)
	case checkArtifact:
		// This manual diagnostic retains fixture-only bundles and scope records.
		// It never executes an NVKR publication or accepts a product output path.
		if filename == "management-arm64-diagnostic.yaml" && step.ID == "diagnostic-evidence" && paths == "${{ runner.temp }}/management-arm64-evidence" {
			return true
		}
		if step.ID == "index" && paths == locatorPath {
			return slices.ContainsFunc(reviewedBundles, func(bundle string) bool {
				return filename == ".github/"+bundle+"/actions/ci-upload/action.yml"
			})
		}
	default:
		return false
	}
	included := false
	for line := range strings.SplitSeq(paths, "\n") {
		line = strings.TrimSpace(line)
		// Actions expands expressions before splitting patterns. Even a
		// comment or exclusion can insert additional lines at runtime.
		if strings.Contains(line, "${{") && (strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!")) {
			return false
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Reject extended globs before interpreting !(...) as an exclusion.
		if strings.ContainsAny(line, "()") {
			return false
		}
		// Repeated ! toggles inclusion in the Actions globber.
		excluded := false
		for strings.HasPrefix(line, "!") {
			excluded = !excluded
			line = strings.TrimSpace(line[1:])
		}
		if excluded {
			continue
		}
		included = true
		if !publicArtifactPath(line) {
			return false
		}
	}
	return included
}

func TestManagementFixtureUploadScope(t *testing.T) {
	const evidence = "${{ runner.temp }}/management-arm64-evidence"
	for _, tc := range []struct {
		name, workflow, id, path string
		want                     bool
	}{
		{"fixture", "management-arm64-diagnostic.yaml", "diagnostic-evidence", evidence, true},
		{"other workflow", "build.yml", "diagnostic-evidence", evidence, false},
		{"other step", "management-arm64-diagnostic.yaml", "other", evidence, false},
		{"additional product", "management-arm64-diagnostic.yaml", "diagnostic-evidence", evidence + "\nout/", false},
		{"other directory", "management-arm64-diagnostic.yaml", "diagnostic-evidence", "${{ runner.temp }}/management-products", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := storageWorkflowStep{ID: tc.id, Uses: "actions/upload-artifact@v7", With: map[string]any{"path": tc.path}}
			if got := publicUploadAllowed(tc.workflow, step); got != tc.want {
				t.Fatalf("fixture upload admission = %t, want %t", got, tc.want)
			}
		})
	}
}

func publicArtifactDirectory(name string) bool {
	switch strings.TrimSuffix(name, "/") {
	case "fern", "docs", "preview-metadata",
		"${{ runner.temp }}/candidate", "${{ runner.temp }}/tekton-evidence", "${{ runner.temp }}/zizmor-report":
		return true
	}
	return false
}

// Admit metadata paths and reviewed directories only. This checks workflow
// paths, not the contents or types of files present on the runner.
func publicArtifactPath(name string) bool {
	if publicArtifactDirectory(name) {
		return true
	}
	// Backslashes can escape glob characters or parts of a directory name.
	if strings.Contains(name, `\`) {
		return false
	}
	if rest, ok := strings.CutPrefix(name, "${{ runner.temp }}/"); ok {
		name = rest
	} else {
		name = strings.TrimPrefix(name, "${{ github.workspace }}/")
	}
	name = strings.ReplaceAll(name, "${{ github.run_attempt }}", "1")
	// Only workspace-relative paths or paths below one explicit root.
	if path.IsAbs(name) || strings.HasPrefix(name, "~") || strings.Contains(name, ":") {
		return false
	}
	// Only match simple, single-level globs. A run-specific prefix like
	// e2e-quick-* cannot select a product directory, but * or out* can.
	// Remaining braces indicate an unknown expression or brace expansion.
	if strings.Contains(name, "**") || strings.ContainsAny(name, "?[]{}") {
		return false
	}
	dir, base := path.Split(name)
	for part := range strings.SplitSeq(strings.ToLower(dir), "/") {
		if part == ".." {
			return false
		}
		for _, product := range []string{"out", "packages", "oci-layout", "blobs"} {
			if match, err := path.Match(part, product); err != nil || match {
				return false
			}
		}
	}
	switch path.Ext(base) {
	case ".log", ".txt", ".json", ".jsonl", ".xml", ".sarif", ".sha256", ".digest", ".sig", ".pem":
		return true
	}
	return false
}

func TestPublicUploadAllowed(t *testing.T) {
	for _, test := range []struct {
		name, paths string
		want        bool
	}{
		{"output", "out/", false},
		{"nested output", "${{ github.workspace }}/out/image/report.json", false},
		{"mixed-case output", "build/Out/x.json", false},
		{"escaped output", `o\ut/index.json`, false},
		{"packages", "build/packages/digest.txt", false},
		{"layout marker", "image/oci-layout", false},
		{"layout contents", "image/index.json\nimage/blobs/sha256/*", false},
		{"blob with metadata suffix", "image/blobs/sha256/x.json", false},
		{"layout with metadata suffix", "oci-layout/index.json", false},
		{"layout directory", "image/", false},
		{"tar", "dist/image.tar", false},
		{"compressed tar", "image.tar.gz", false},
		{"tgz", "chart.tgz", false},
		{"oci", "image.oci", false},
		{"qcow2", "disk.qcow2", false},
		{"img", "disk.img", false},
		{"raw", "disk.raw", false},
		{"zip", "disk.img.zip", false},
		{"recursive archive", "**/*.tar.gz", false},
		{"recursive directory", "build/**", false},
		{"recursive metadata in outputs", "**/*.json", false},
		{"double star in filename", "logs/**.log", false},
		{"double star with prefix", "build-**/report.json", false},
		{"character class", "build-[ab]/report.json", false},
		{"single character wildcard", "build-?/report.json", false},
		{"brace expansion", "{logs,out}/report.json", false},
		{"extended glob", "@(packages|logs)/report.json", false},
		{"extended glob after metadata", "worker.json\n!(logs)/report.json", false},
		{"wildcard directory", "*/report.json", false},
		{"wildcard output", "o*t/report.json", false},
		{"wildcard packages", "build/pack*/manifest.json", false},
		{"wildcard blob", "image/b*bs/x.json", false},
		{"mixed paths", "worker.json\n  out/cli\n!out/unrelated\n", false},
		{"re-included output", "worker.json\n!!out/data.json", false},
		{"spaced re-inclusion", "worker.json\n! !out/", false},
		{"empty", "", false},
		{"only exclusions", "!out/**", false},
		{"dynamic path", "${{ steps.build.outputs.path }}", false},
		{"dynamic directory", "${{ steps.build.outputs.dir }}/report.json", false},
		{"expression in comment", "report.json\n# ${{ steps.build.outputs.list }}", false},
		{"expression in exclusion", "report.json\n!${{ steps.build.outputs.list }}", false},
		{"absolute path", "/tmp/report.json", false},
		{"drive path", "C:/tmp/report.json", false},
		{"home path", "~/report.json", false},
		{"parent of runner temp", "${{ runner.temp }}/../x.json", false},
		{"parent component", "build/../x.json", false},
		{"multiple roots", "${{ runner.temp }}/${{ github.workspace }}/report.json", false},
		{"unreviewed directory", "reports/", false},
		{"comment", "# note\nreport.json", true},
		{"workspace metadata", "${{ github.workspace }}/report.json", true},
		{"run diagnostics", ".nvkr/e2e-quick-*/logs/*.log\n.nvkr/e2e-quick-*/qualification.txt", true},
		{"logs and reports", "${{ runner.temp }}/build.log\nreports/*.xml\nreport.json\n!out/**\n", true},
		{"digest and run record", "image.tar.sha256\n.nvkr/run.json", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			step := storageWorkflowStep{Uses: "Actions/Upload-Artifact@v4", With: map[string]any{"path": test.paths}}
			if got := publicUploadAllowed("build.yml", step); got != test.want {
				t.Fatalf("publicUploadAllowed(%q) = %t, want %t", test.paths, got, test.want)
			}
		})
	}
}

func TestPagesUploadAllowed(t *testing.T) {
	for _, test := range []struct {
		name string
		with map[string]any
		want bool
	}{
		{"missing path", nil, false},
		{"output", map[string]any{"path": "out/"}, false},
		{"metadata suffix", map[string]any{"path": "report.json"}, false},
		{"multiple paths", map[string]any{"path": "docs/\nfern/"}, false},
		{"docs", map[string]any{"path": "docs/"}, true},
		{"padded directory", map[string]any{"path": " docs/ \n"}, false},
		{"leading space", map[string]any{"path": " docs/"}, false},
		{"trailing newline", map[string]any{"path": "docs/\n"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			step := storageWorkflowStep{Uses: "actions/upload-pages-artifact@v3", With: test.with}
			if got := publicUploadAllowed("pages.yml", step); got != test.want {
				t.Fatalf("publicUploadAllowed(%#v) = %t, want %t", test.with, got, test.want)
			}
		})
	}
}

func TestAuthoredBinaryHandoffsUsePrivateStorage(t *testing.T) {
	for _, test := range []struct {
		workflow, job, step string
	}{
		{"nvke-os-validation.yaml", "validate-toolchain", "Upload toolchain evidence"},
		{"nvke-os-validation.yaml", "fetch-nvke-source", "Upload one-day NVKE source handoff"},
		{"nvke-os-validation.yaml", "validate-full", "Upload full validation evidence"},
		{"nvke-os-validation.yaml", "validate-full", "Upload retained QCOW2"},
	} {
		t.Run(test.workflow+"/"+test.step, func(t *testing.T) {
			workflow := readPrivateStorageWorkflow(t, test.workflow)
			job := workflow.Jobs[test.job]
			if job.Permissions["packages"] != "" || job.Permissions["contents"] != "read" {
				t.Fatal("private transfer must not grant repository-token package access")
			}
			found := false
			for _, step := range job.Steps {
				if step.Name != test.step {
					continue
				}
				found = true
				if step.Uses != "./.github/nvkr-run-nvke/actions/ci-upload" ||
					step.With["nvkr-ci-storage-write-token"] != "${{ secrets.NVKR_CI_STORAGE_WRITE_TOKEN }}" ||
					step.With["include-hidden-files"] != true {
					t.Fatal("binary handoff escaped the generated private transport")
				}
				if strings.Contains(step.If, "always()") && step.With["nvkr-ci-always"] != "true" {
					t.Fatal("private retention lost its explicit failure and cancellation condition")
				}
				if path, ok := step.With["path"].(string); !ok || path == "" || strings.Contains(path, "**") {
					t.Fatal("private transfer requires explicit paths, not a second glob implementation")
				}
			}
			if !found {
				t.Fatal("required private handoff disappeared")
			}
		})
	}
}

func TestAuthoredPrivateConsumersUseReadCredential(t *testing.T) {
	for _, test := range []struct {
		workflow, job, name, artifact, path string
	}{
		{"nvke-os-validation.yaml", "validate-full", "Download exact NVKE source handoff", "nvke-os-source-${{ github.run_id }}", ".trusted-transfer"},
	} {
		t.Run(test.workflow, func(t *testing.T) {
			workflow := readPrivateStorageWorkflow(t, test.workflow)
			job := workflow.Jobs[test.job]
			if job.Permissions["actions"] != "read" {
				t.Fatal("private locator download must have Actions read access")
			}
			index := slices.IndexFunc(job.Steps, func(step storageWorkflowStep) bool { return step.Name == test.name })
			if index < 0 {
				t.Fatal("private download disappeared")
			}
			step := job.Steps[index]
			if step.Uses != "./.github/nvkr-run-nvke/actions/ci-download" ||
				step.With["nvkr-ci-storage-read-token"] != "${{ secrets.NVKR_CI_STORAGE_READ_TOKEN }}" ||
				step.With["name"] != test.artifact || step.With["path"] != test.path {
				t.Fatal("private download changed its credential or locator handoff")
			}
		})
	}
}

func TestNightlyDoesNotUploadProductsOrMetadata(t *testing.T) {
	workflow := readPrivateStorageWorkflow(t, "nvkr-nightly.yml")
	for name, job := range workflow.Jobs {
		for permission, level := range job.Permissions {
			if permission == "packages" || permission == "id-token" || level == "write" {
				t.Fatalf("nightly job %s grants publication authority: %s=%s", name, permission, level)
			}
		}
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
				t.Fatalf("nightly job %s uploads files from the local build", name)
			}
			for _, action := range []string{"actions/cache@", "docker/build-push-action@", "./.github/nvkr-run-nvke/actions/ci-upload"} {
				if strings.HasPrefix(step.Uses, action) {
					t.Fatalf("nightly coordinator %s exports product artifacts through %s", name, step.Uses)
				}
			}
			if strings.HasPrefix(step.Uses, "actions/setup-go@") && step.With["cache"] != false {
				t.Fatalf("nightly job %s enables shared build cache", name)
			}
			if strings.HasPrefix(step.Uses, "docker/setup-buildx-action@") && step.With["cache-binary"] != false {
				t.Fatalf("nightly job %s enables shared Buildx binary cache", name)
			}
		}
	}
}

func TestOSCandidateCannotObtainPrivateWriterOrUploadFiles(t *testing.T) {
	workflow := readPrivateStorageWorkflow(t, "nvke-os-validation.yaml")
	const trusted = "needs.select.outputs.commit == github.workflow_sha"
	for _, name := range []string{"validate-toolchain", "validate-full"} {
		job := workflow.Jobs[name]
		if len(workflow.Env) != 0 || len(job.Env) != 0 || job.Permissions["packages"] != "" {
			t.Fatal("candidate execution must not inherit ambient storage credentials or package permissions")
		}
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
				t.Fatal("candidate-controlled files may not enter public artifact storage")
			}
			if step.Uses == "./.github/nvkr-run-nvke/actions/ci-upload" {
				if !strings.Contains(step.If, trusted) || strings.Contains(step.If, "||") || step.ContinueOnError != nil {
					t.Fatal("postcandidate private storage requires exact workflow source admission")
				}
			}
			for _, value := range step.Env {
				if strings.Contains(value, "NVKR_CI_STORAGE_WRITE_TOKEN") {
					t.Fatal("private writer credential must remain inside its admitted transfer action")
				}
			}
			for input, value := range step.With {
				if text, ok := value.(string); ok && strings.Contains(text, "NVKR_CI_STORAGE_WRITE_TOKEN") &&
					(step.Uses != "./.github/nvkr-run-nvke/actions/ci-upload" || input != "nvkr-ci-storage-write-token") {
					t.Fatal("private writer credential escaped its admitted transfer action")
				}
			}
		}
	}
	steps := workflow.Jobs["validate-full"].Steps
	download := slices.IndexFunc(steps, func(step storageWorkflowStep) bool { return step.Name == "Download exact NVKE source handoff" })
	candidate := slices.IndexFunc(steps, func(step storageWorkflowStep) bool { return step.Name == "Check out the selected NVKR candidate" })
	if download < 0 || candidate <= download {
		t.Fatal("private source credential may only enter the runner before candidate code")
	}
	for _, step := range steps[candidate:] {
		if _, ok := step.With["nvkr-ci-storage-read-token"]; ok {
			t.Fatal("candidate code can receive a later private source credential")
		}
	}
	selection := workflow.Jobs["select"].Steps
	if !slices.ContainsFunc(selection, func(step storageWorkflowStep) bool {
		return step.Name == "Validate selection" && step.Env["WORKFLOW_SHA"] == "${{ github.workflow_sha }}"
	}) || !slices.ContainsFunc(selection, func(step storageWorkflowStep) bool {
		return step.Name == "Summarize selected validation" && strings.Contains(step.Run, "GITHUB_STEP_SUMMARY")
	}) {
		t.Fatal("trusted selection identity and summary must precede candidate jobs")
	}
}
