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
		{"image-index", func(r *fakeRun) {
			r.output("nvke-controller").Platform, r.output("nvke-controller").MultiPlatform = "", true
		}, e.CodeEngineCapability, "image index"},
		{"no-single-platform", func(r *fakeRun) { r.output("nvke-controller").Platform = "" }, e.CodeEngineCapability, "image index"},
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
