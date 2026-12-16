// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

const (
	imageManifestDigest = "sha256:" + "4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e"
	controllerInput     = "  controller:\n    output: nvke-controller\n    component: nvke-controller\n    format: oci\n    versionStamp: BUILD_VERSION\n"
)

// imageRegistration adds a controller image role to the contract suite, read
// by its path and version.
func imageRegistration(t *testing.T, input string) string {
	t.Helper()
	root := registrationFixture(t)
	raw := bytes.Replace(shippedContract(t), []byte("inputs:\n"), []byte("inputs:\n"+input), 1)
	raw = bytes.Replace(raw, []byte("  HOME: /tmp\n"), []byte("  HOME: /tmp\n  CONTROLLER_ARCHIVE: ${inputs.controller.path}\n  CONTROLLER_TAG: ${inputs.controller.version}\n"), 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	return root
}

func imagePrepared(t *testing.T) *PreparedValidation {
	t.Helper()
	p, err := Prepare(t.Context(), imageRegistration(t, controllerInput), []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// imageRun adds a single-platform controller image to the fixture Run. Images
// record their manifest digest and components, but no build subjects.
func imageRun() *fakeRun {
	run := fixtureRun()
	run.payload = fixturePayload
	run.producer("nvkectl", "nvkectl").SubjectDigest = payloadDigest(fixturePayload)
	run.record.Outputs = append(run.record.Outputs, testinput.Output{Name: "nvke-controller", Format: lifecycle.OutputOCI,
		Platform: "linux/arm64", BuildDigest: fixtureBuildDigest, Digest: imageManifestDigest,
		Producers: []testinput.Producer{{Component: "nvke-controller",
			Source:        &testinput.Revision{Repository: "https://github.com/dsx-ai-factory/nvke", Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40)},
			VersionStamps: map[string]string{"BUILD_VERSION": "v0.24.1", "GIT_VERSION": strings.Repeat("1", 12)}}}})
	run.archive = []byte("fixture OCI archive")
	return run
}

// An image input binds to its manifest digest and is staged as a read-only OCI
// archive named with its version tag, at the path the suite reads.
func TestImageInputBindsAndStagesAnArchive(t *testing.T) {
	run, opened := imageRun(), []string{}
	bound, err := imagePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if input := bound.Suites()[0].Inputs["controller"]; input != (BoundInput{Output: "nvke-controller", Component: "nvke-controller", Format: "oci",
		Platform: "linux/arm64", Digest: imageManifestDigest, OutputDigest: imageManifestDigest, BuildDigest: fixtureBuildDigest, Version: "v0.24.1"}) {
		t.Fatalf("image binding %+v", input)
	}
	fake := &fakeExecutor{t: t}
	fake.during = func(command pipeline.IsolatedCommand) {
		if !command.Offline {
			return
		}
		for _, mount := range command.Inputs {
			if mount.Target == "/inputs/controller/nvke-controller" {
				info, err := os.Stat(mount.Source)
				raw, readErr := os.ReadFile(mount.Source)
				if err != nil || readErr != nil || info.Mode().Perm() != 0o444 || !bytes.Equal(raw, run.archive) {
					t.Errorf("staged archive %v %v %v", info, err, readErr)
				}
			}
		}
	}
	execution, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
	if err != nil || execution.Status != StatusPassed {
		t.Fatalf("execution %+v: %v", execution, err)
	}
	if !reflect.DeepEqual(run.archives, []string{"nvke-controller linux/arm64 nvkr.invalid/nvke-controller:v0.24.1"}) {
		t.Fatalf("archive requests %v", run.archives)
	}
	test := fake.commands[len(fake.commands)-1]
	if !slices.ContainsFunc(test.Inputs, func(m pipeline.IsolatedMount) bool { return m.Target == "/inputs/controller/nvke-controller" }) {
		t.Fatalf("archive not mounted: %+v", test.Inputs)
	}
	if path, _ := environmentValue(test.Environment, "CONTROLLER_ARCHIVE"); path != "/inputs/controller/nvke-controller" {
		t.Fatal(path)
	}
	if tag, _ := environmentValue(test.Environment, "CONTROLLER_TAG"); tag != "v0.24.1" {
		t.Fatal(tag)
	}
}

// Image binding refuses what cannot be staged as one named single-platform image.
func TestImageInputBindingRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeRun)
		code   e.Code
		rule   string
	}{
		// An image without a platform, or an index without children, supplies no platform.
		{"image-index", func(r *fakeRun) {
			r.output("nvke-controller").Platform, r.output("nvke-controller").MultiPlatform = "", true
		}, e.CodeEngineCapability, "share no declared platform"},
		{"no-single-platform", func(r *fakeRun) { r.output("nvke-controller").Platform = "" }, e.CodeEngineCapability, "share no declared platform"},
		{"other-component", func(r *fakeRun) { r.producer("nvke-controller", "nvke-controller").Component = "capi-provisioned" }, e.CodeVerifyFailed, "not built from"},
		// The version becomes the image's tag; a tag cannot hold '+'.
		{"version-not-a-tag", func(r *fakeRun) {
			r.producer("nvke-controller", "nvke-controller").VersionStamps["BUILD_VERSION"] = "v0.24.1+build"
		}, e.CodeEngineCapability, "not a valid image tag"},
		{"version-missing", func(r *fakeRun) {
			delete(r.producer("nvke-controller", "nvke-controller").VersionStamps, "BUILD_VERSION")
		}, e.CodeVerifyFailed, "version stamp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := imageRun(), []string{}
			run.producer("nvke-controller", "nvke-controller").VersionStamps = map[string]string{"BUILD_VERSION": "v0.24.1"}
			tc.mutate(run)
			bound, err := imagePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			catalogMessage(t, err, tc.code, tc.rule)
			if bound != nil || run.closes != 1 {
				t.Fatal("refused image was bound")
			}
		})
	}
}

// Staging requires the archive to hold the bound manifest, and the suite
// cannot change the archive it reads.
func TestImageInputStagingChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeRun, *fakeExecutor)
		reason string
	}{
		{"other-manifest", func(r *fakeRun, _ *fakeExecutor) { r.archiveManifest = fixtureSubject }, "is not the bound image"},
		{"archive-refused", func(r *fakeRun, _ *fakeExecutor) {
			r.archiveErr = e.New(e.CodeVerifyFailed, "held image closure changed")
		}, "held image closure changed"},
		// The archive on disk must be the one the Run wrote.
		{"archive-differs", func(r *fakeRun, _ *fakeExecutor) { r.archiveDigest = fixtureSubject }, "archive changed while staging"},
		{"archive-changed", func(_ *fakeRun, x *fakeExecutor) {
			x.during = func(command pipeline.IsolatedCommand) {
				for _, mount := range command.Inputs {
					if command.Offline && mount.Target == "/inputs/controller/nvke-controller" {
						_ = os.Chmod(mount.Source, 0o600)
						_ = os.WriteFile(mount.Source, []byte("changed"), 0o600)
					}
				}
			}
		}, `input "controller" bytes changed during execution`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := imageRun(), []string{}
			fake := &fakeExecutor{t: t}
			tc.mutate(run, fake)
			bound, err := imagePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = bound.Close() })
			execution, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
			catalogCode(t, err, e.CodeVerifyFailed)
			if execution.Status == StatusPassed || !strings.Contains(execution.Reason+err.Error(), tc.reason) {
				t.Fatalf("execution %+v: %v", execution, err)
			}
		})
	}
}

// An image is staged under a tag made from its version, so it names one; and
// its output must make a valid repository name.
func TestImageInputRegistrationAndAdmission(t *testing.T) {
	root := imageRegistration(t, strings.Replace(controllerInput, "    versionStamp: BUILD_VERSION\n", "", 1))
	_, err := LoadRegistrations(t.Context(), root)
	catalogMessage(t, err, e.CodeUsage, "versionStamp")
	root = imageRegistration(t, strings.ReplaceAll(controllerInput, "output: nvke-controller", "output: nvke..controller"))
	_, err = Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	catalogCode(t, err, e.CodeEngineCapability)
}

const (
	indexDigest      = "sha256:" + "5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a"
	amd64Manifest    = "sha256:" + "6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b"
	amd64BuildDigest = "sha256:" + "7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c"
)

// indexRun makes the controller image an image index for linux/amd64 and
// linux/arm64, listing each native child.
func indexRun() *fakeRun {
	run := imageRun()
	run.producer("nvke-controller", "nvke-controller").VersionStamps = map[string]string{"BUILD_VERSION": "v0.24.1"}
	output := run.output("nvke-controller")
	output.Digest, output.Platform, output.MultiPlatform, output.BuildDigest = indexDigest, "", true, fixtureSubject
	output.Children = []testinput.Child{
		{Platform: "linux/amd64", BuildDigest: amd64BuildDigest, Digest: amd64Manifest},
		{Platform: "linux/arm64", BuildDigest: fixtureBuildDigest, Digest: imageManifestDigest},
	}
	return run
}

// An image index binds its child for the platform the suite's other inputs
// choose, and that child alone is staged.
func TestImageIndexInputBindsThePlatformChild(t *testing.T) {
	run, opened := indexRun(), []string{}
	bound, err := imagePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	suite := bound.Suites()[0]
	if input := suite.Inputs["controller"]; suite.Platform != "linux/arm64" || input != (BoundInput{Output: "nvke-controller", Component: "nvke-controller", Format: "oci",
		Platform: "linux/arm64", Digest: imageManifestDigest, OutputDigest: indexDigest, BuildDigest: fixtureBuildDigest, Version: "v0.24.1"}) {
		t.Fatalf("index binding %+v on %s", input, suite.Platform)
	}
	execution, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, (&fakeExecutor{t: t}).executor())
	if err != nil || execution.Status != StatusPassed {
		t.Fatalf("execution %+v: %v", execution, err)
	}
	if !reflect.DeepEqual(run.archives, []string{"nvke-controller linux/arm64 nvkr.invalid/nvke-controller:v0.24.1"}) {
		t.Fatalf("archive requests %v", run.archives)
	}
}

// An image index binds only a child it lists exactly once for the platform.
func TestImageIndexInputBindingRefusals(t *testing.T) {
	child := func(r *fakeRun) *testinput.Child { return &r.output("nvke-controller").Children[1] }
	for _, tc := range []struct {
		name   string
		mutate func(*fakeRun)
		code   e.Code
		rule   string
	}{
		// The index has no child for the platform the executable chooses.
		{"no-child", func(r *fakeRun) { child(r).Platform = "linux/riscv64" }, e.CodeEngineCapability, "share no declared platform"},
		{"two-children", func(r *fakeRun) {
			output := r.output("nvke-controller")
			output.Children = append(output.Children, output.Children[1])
		}, e.CodeVerifyFailed, "exactly one linux/arm64 child"},
		{"other-component", func(r *fakeRun) { r.producer("nvke-controller", "nvke-controller").Component = "capi-provisioned" }, e.CodeVerifyFailed, "not built from"},
		// The staged archive must hold the child the record names.
		{"no-children", func(r *fakeRun) { r.output("nvke-controller").Children = nil }, e.CodeEngineCapability, "share no declared platform"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := indexRun(), []string{}
			tc.mutate(run)
			bound, err := imagePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			catalogMessage(t, err, tc.code, tc.rule)
			if bound != nil || run.closes != 1 {
				t.Fatal("refused image index was bound")
			}
		})
	}
	// Staging refuses an archive that holds another child's manifest.
	run, opened := indexRun(), []string{}
	run.archiveManifest = amd64Manifest
	bound, err := imagePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	execution, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, (&fakeExecutor{t: t}).executor())
	catalogCode(t, err, e.CodeVerifyFailed)
	if execution.Status == StatusPassed {
		t.Fatal("another child was staged")
	}
}

// A suite runs on the one platform its declared platforms and every input
// share; inputs that are all image indexes do not choose one.
func TestSuitePlatform(t *testing.T) {
	both := []string{"linux/amd64", "linux/arm64"}
	for _, tc := range []struct {
		name       string
		declared   []string
		candidates map[string][]string
		want, rule string
	}{
		{"single", both, map[string][]string{"cli": {"linux/arm64"}}, "linux/arm64", ""},
		{"index-follows-executable", both, map[string][]string{"cli": {"linux/amd64"}, "image": both}, "linux/amd64", ""},
		{"declared-narrows-indexes", []string{"linux/arm64"}, map[string][]string{"a": both, "b": both}, "linux/arm64", ""},
		{"undeclared", []string{"linux/amd64"}, map[string][]string{"cli": {"linux/arm64"}}, "", "share no declared platform"},
		{"different", both, map[string][]string{"a": {"linux/amd64"}, "b": {"linux/arm64"}}, "", "share no declared platform"},
		{"indexes-only", both, map[string][]string{"a": both, "b": both}, "", "do not choose one platform"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := suitePlatform("suite", tc.declared, tc.candidates)
			if tc.rule == "" {
				if err != nil || got != tc.want {
					t.Fatalf("platform %q: %v", got, err)
				}
				return
			}
			catalogMessage(t, err, e.CodeEngineCapability, tc.rule)
		})
	}
}

// An input may omit its component when the output is built from one; the
// bound input names the component the record reports.
func TestInputWithoutComponentBindsTheProducers(t *testing.T) {
	root := imageRegistration(t, strings.Replace(controllerInput, "    component: nvke-controller\n", "", 1))
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	run, opened := imageRun(), []string{}
	run.producer("nvke-controller", "nvke-controller").VersionStamps = map[string]string{"BUILD_VERSION": "v0.24.1"}
	bound, err := p.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if component := bound.Suites()[0].Inputs["controller"].Component; component != "nvke-controller" {
		t.Fatalf("bound component %q", component)
	}
	// An output built from several components does not choose one.
	run, opened = imageRun(), []string{}
	output := run.output("nvke-controller")
	other := output.Producers[0]
	other.Component = "capi-provisioned"
	output.Producers = []testinput.Producer{other, output.Producers[0]}
	_, err = p.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	catalogMessage(t, err, e.CodeVerifyFailed, "must name one")
	// Before a build the same input is refused, without building.
	build := &fakeProvider{planned: plannedRecord(run), run: run}
	_, err = p.build(t.Context(), fixtureBuildRequest(), build)
	catalogMessage(t, err, e.CodeEngineCapability, "must name one")
	if build.executed != 0 {
		t.Fatal("ambiguous input was built")
	}
}

// Build-first chooses the same platform from the planned image index, and the
// completed Run binds that child.
func TestImageIndexInputBuildFirst(t *testing.T) {
	run := indexRun()
	build := &fakeProvider{planned: plannedRecord(run), run: run}
	bound, err := imagePrepared(t).build(t.Context(), fixtureBuildRequest(), build)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if input := bound.Suites()[0].Inputs["controller"]; input.Platform != "linux/arm64" || input.Digest != imageManifestDigest || build.executed != 1 {
		t.Fatalf("index built and bound %+v, executed %d", input, build.executed)
	}
	// Binding selects no child of an executable index, so a suite whose
	// executable is one is refused, naming the index, and nothing is built.
	run = indexRun()
	cli := run.output("nvkectl")
	cli.Platform, cli.MultiPlatform = "", true
	build = &fakeProvider{planned: plannedRecord(run), run: run}
	_, err = imagePrepared(t).build(t.Context(), fixtureBuildRequest(), build)
	catalogMessage(t, err, e.CodeEngineCapability, `output "nvkectl" is a multi-platform index`)
	if build.executed != 0 {
		t.Fatal("suite without one platform was built")
	}
}
