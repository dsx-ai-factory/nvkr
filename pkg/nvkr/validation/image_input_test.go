// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

var (
	indexDigest  = "sha256:" + strings.Repeat("3", 64)
	amd64Image   = "sha256:" + strings.Repeat("4", 64)
	arm64Image   = "sha256:" + strings.Repeat("5", 64)
	amd64Build   = "sha256:" + strings.Repeat("6", 64)
	arm64Build   = "sha256:" + strings.Repeat("7", 64)
	controllerIx = "sha256:" + strings.Repeat("8", 64)
)

// imageRegistration adds a v2 controller image role to the shipped contract,
// whose executable role keeps supplying the test origin and execution image.
func imageRegistration(t *testing.T, controller string) []byte {
	t.Helper()
	raw := bytes.Replace(shippedContract(t), []byte("validator-registration/v1"), []byte("validator-registration/v2"), 1)
	return bytes.Replace(raw, []byte("    format: executable\n"), []byte("    format: executable\n    versionStamp: NVKECTL_VERSION\n"+
		"  controller:\n    output: nvke-controller\n    component: nvke-controller\n    format: oci\n"+controller), 1)
}

func imagePrepared(t *testing.T, controller string) *PreparedValidation {
	t.Helper()
	root := registrationFixture(t)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), imageRegistration(t, controller))
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// imageRun adds the controller as an image index built for both platforms;
// the fixture's executable is built for linux/arm64.
func imageRun() *fakeRun {
	run := fixtureRun()
	run.payload, run.archive = fixturePayload, []byte("archive bytes")
	run.description.Outputs[0].BuildSubjects[0].Digest = payloadDigest(fixturePayload)
	run.provenance.Outputs[0].Producers[0].Members[0].Digest = payloadDigest(fixturePayload)
	run.manifests = map[string]string{"nvke-controller linux/amd64": amd64Image, "nvke-controller linux/arm64": arm64Image}
	run.description.Outputs = append(run.description.Outputs, delivery.PublicationOutput{Output: delivery.Output{
		Name: "nvke-controller", Kind: lifecycle.OutputOCI, Digest: indexDigest, BuildDigest: controllerIx, Components: []string{"nvke-controller"},
		ImageIndex: &delivery.ImageIndexBinding{Children: []delivery.ImageIndexChildBinding{
			{Platform: "linux/amd64", ManifestDigest: amd64Image, BuildDigest: amd64Build, Component: "nvke-controller"},
			{Platform: "linux/arm64", ManifestDigest: arm64Image, BuildDigest: arm64Build, Component: "nvke-controller"},
		}}}})
	producer := func() []provenance.Producer {
		return []provenance.Producer{{Component: "nvke-controller", VersionStamps: map[string]string{"BUILD_VERSION": "v1.2.3"}}}
	}
	run.provenance.Outputs = append(run.provenance.Outputs, provenance.Output{Name: "nvke-controller", Format: lifecycle.OutputOCI,
		BuildDigest: controllerIx, Digest: indexDigest, Children: []provenance.Child{
			{Platform: "linux/amd64", BuildDigest: amd64Build, Subject: amd64Image, Producers: producer()},
			{Platform: "linux/arm64", BuildDigest: arm64Build, Subject: arm64Image, Producers: producer()},
		}})
	return run
}

const controllerStamp = "    versionStamp: BUILD_VERSION\n"

// A v2 image role names its version stamp and stages no member; v1 binds no image.
func TestImageInputRegistration(t *testing.T) {
	for _, tc := range []struct {
		name, controller string
		code             e.Code
	}{
		{"stamp", controllerStamp, ""},
		{"no-stamp", "", e.CodeUsage},
		{"member", controllerStamp + "    member: nvke-controller\n", e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := registrationFixture(t)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), imageRegistration(t, tc.controller))
			_, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
			if tc.code == "" && err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				catalogCode(t, err, tc.code)
			}
		})
	}
	root := registrationFixture(t)
	v1 := bytes.Replace(shippedContract(t), []byte("    format: executable\n"), []byte("    format: oci\n"), 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), v1)
	_, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	catalogCode(t, err, e.CodeEngineCapability)
}

// The executable fixes the suite's platform, so the index's arm64 child is
// bound, staged as an archive named by its version tag, and mounted read-only.
func TestImageIndexChildIsBoundAndStaged(t *testing.T) {
	run, opened := imageRun(), []string{}
	bound, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	suite := bound.Suites()[0]
	if got := suite.Inputs["controller"]; got != (BoundInput{Output: "nvke-controller", Component: "nvke-controller", Format: lifecycle.OutputOCI,
		Platform: "linux/arm64", Digest: arm64Image, OutputDigest: indexDigest, BuildDigest: arm64Build, Version: "v1.2.3"}) {
		t.Fatalf("image binding %+v", got)
	}
	fake := &fakeExecutor{t: t}
	var mode os.FileMode
	var archived []byte
	fake.during = func(command pipeline.IsolatedCommand) {
		for _, input := range command.Inputs {
			if strings.HasSuffix(input.Target, "/controller/nvke-controller") {
				info, _ := os.Stat(input.Source)
				mode = info.Mode().Perm()
				archived, _ = os.ReadFile(input.Source)
			}
		}
	}
	result, err := bound.execute(t.Context(), suite.ID, ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
	if err != nil || result.Status != StatusPassed {
		t.Fatalf("execution %+v, %v", result, err)
	}
	if len(run.archived) != 1 || run.archived[0] != "nvke-controller linux/arm64 nvkr.invalid/nvke-controller:v1.2.3" {
		t.Fatalf("archives %v", run.archived)
	}
	if mode != 0o444 || !bytes.Equal(archived, run.archive) {
		t.Fatalf("staged archive mode %o, bytes %q", mode, archived)
	}
}

// A staged archive must hash to the digest its writer reports, and must still
// hash to it after the suite: otherwise no command starts, or the run fails.
func TestImageArchiveDigestIsChecked(t *testing.T) {
	t.Run("writer reports another digest", func(t *testing.T) {
		run, opened := imageRun(), []string{}
		run.reportedArchive = payloadDigest([]byte("other archive"))
		bound, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = bound.Close() })
		fake := &fakeExecutor{t: t}
		_, err = bound.execute(t.Context(), bound.Suites()[0].ID, ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
		catalogCode(t, err, e.CodeVerifyFailed)
		if len(fake.commands) != 0 {
			t.Fatalf("a command started on an unchecked archive: %d", len(fake.commands))
		}
	})
	t.Run("suite changes the archive", func(t *testing.T) {
		run, opened := imageRun(), []string{}
		bound, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = bound.Close() })
		fake := &fakeExecutor{t: t}
		fake.during = func(command pipeline.IsolatedCommand) {
			for _, input := range command.Inputs {
				if strings.HasSuffix(input.Target, "/controller/nvke-controller") {
					if err := os.Chmod(input.Source, 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(input.Source, []byte("changed archive"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		result, err := bound.execute(t.Context(), bound.Suites()[0].ID, ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
		catalogCode(t, err, e.CodeVerifyFailed)
		if result.Status != StatusExecutionError || !strings.Contains(result.Reason, `input "controller" bytes changed`) {
			t.Fatalf("result %+v", result)
		}
	})
}

func TestImageInputRefusals(t *testing.T) {
	child := func(r *fakeRun) *delivery.ImageIndexChildBinding {
		return &r.description.Outputs[1].ImageIndex.Children[1]
	}
	described := func(r *fakeRun) *provenance.Output { return &r.provenance.Outputs[1] }
	for _, tc := range []struct {
		name   string
		mutate func(*fakeRun)
		code   e.Code
	}{
		{"no-child-for-platform", func(r *fakeRun) { described(r).Children = described(r).Children[:1] }, e.CodeEngineCapability},
		{"stamp-missing", func(r *fakeRun) { described(r).Children[1].Producers[0].VersionStamps = nil }, e.CodeProvenanceMissing},
		{"stamp-not-a-tag", func(r *fakeRun) {
			described(r).Children[1].Producers[0].VersionStamps["BUILD_VERSION"] = "v1.2.3+build"
		}, e.CodeEngineCapability},
		{"component-missing", func(r *fakeRun) { described(r).Children[1].Producers[0].Component = "other" }, e.CodeProvenanceMissing},
		{"child-manifest-differs", func(r *fakeRun) { child(r).ManifestDigest = amd64Image }, e.CodeVerifyFailed},
		{"child-build-differs", func(r *fakeRun) { child(r).BuildDigest = amd64Build }, e.CodeVerifyFailed},
		{"child-component-differs", func(r *fakeRun) { child(r).Component = "other" }, e.CodeVerifyFailed},
		{"index-digest-differs", func(r *fakeRun) { r.description.Outputs[1].Digest = amd64Image }, e.CodeVerifyFailed},
		{"single-image-for-other-platform", func(r *fakeRun) {
			out := &r.description.Outputs[1]
			out.ImageIndex, out.Digest, out.OS, out.Arch = nil, amd64Image, "linux", "amd64"
			p := described(r)
			p.Digest, p.Platform, p.Producers, p.Children = amd64Image, "linux/amd64", p.Children[0].Producers, nil
		}, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := imageRun(), []string{}
			tc.mutate(run)
			bound, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			catalogCode(t, err, tc.code)
			if bound != nil || run.closes != 1 {
				t.Fatal("refused image was bound")
			}
		})
	}
}

// An image index alone does not choose among the declared platforms.
func TestImageIndexAloneChoosesNoPlatform(t *testing.T) {
	d := imageRun().provenance
	input := RegistrationInput{Output: "nvke-controller", Component: "nvke-controller", Format: lifecycle.OutputOCI, VersionStamp: new("BUILD_VERSION")}
	_, err := selectOne(d, []string{"linux/amd64", "linux/arm64"}, input, inputUse{})
	catalogCode(t, err, e.CodeEngineCapability)
	chosen, err := selectOne(d, []string{"linux/amd64"}, input, inputUse{})
	if err != nil || chosen.subject != amd64Image || chosen.buildDigest != amd64Build || chosen.version != "v1.2.3" {
		t.Fatalf("selected %+v, %v", chosen, err)
	}
}

// Staging refuses an archive that is not the bound image.
func TestImageStagingRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeRun)
		code   e.Code
	}{
		{"other-manifest", func(r *fakeRun) { r.manifests["nvke-controller linux/arm64"] = amd64Image }, e.CodeVerifyFailed},
		{"write-refused", func(r *fakeRun) { r.archiveErr = e.New(e.CodeEngineCapability, "no child") }, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := imageRun(), []string{}
			bound, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = bound.Close() })
			tc.mutate(run)
			fake := &fakeExecutor{t: t}
			result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
			catalogCode(t, err, tc.code)
			if result.Status != StatusExecutionError || len(fake.commands) != 0 {
				t.Fatalf("refused staging ran: %+v %d", result, len(fake.commands))
			}
		})
	}
}

// A repeated child for the platform is ambiguous.
func TestImageIndexRepeatedChild(t *testing.T) {
	d := imageRun().provenance
	d.Outputs[1].Children = append(d.Outputs[1].Children, d.Outputs[1].Children[1])
	input := RegistrationInput{Output: "nvke-controller", Component: "nvke-controller", Format: lifecycle.OutputOCI, VersionStamp: new("BUILD_VERSION")}
	_, err := selectProducer(d.Outputs[1], "linux/arm64", input, inputUse{})
	catalogCode(t, err, e.CodeAmbiguous)
}

// A single-platform image binds its own manifest, which the checked Run must
// hold for the suite's platform and component.
func TestSingleImageIsBound(t *testing.T) {
	single := func() *fakeRun {
		r := imageRun()
		out := &r.description.Outputs[1]
		out.ImageIndex, out.Digest, out.BuildDigest, out.OS, out.Arch = nil, arm64Image, arm64Build, "linux", "arm64"
		p := &r.provenance.Outputs[1]
		p.Digest, p.BuildDigest, p.Platform, p.Producers, p.Children = arm64Image, arm64Build, "linux/arm64", p.Children[1].Producers, nil
		return r
	}
	run, opened := single(), []string{}
	bound, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	if got := bound.Suites()[0].Inputs["controller"]; got.Digest != arm64Image || got.OutputDigest != arm64Image || got.BuildDigest != arm64Build {
		t.Fatalf("single image binding %+v", got)
	}
	_ = bound.Close()
	for name, mutate := range map[string]func(*fakeRun){
		"platform-differs":  func(r *fakeRun) { r.description.Outputs[1].Arch = "amd64" },
		"component-missing": func(r *fakeRun) { r.description.Outputs[1].Components = []string{"other"} },
	} {
		t.Run(name, func(t *testing.T) {
			run := single()
			mutate(run)
			_, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			catalogCode(t, err, e.CodeVerifyFailed)
		})
	}
}

// Build-first selects image index children from the preview, so an image
// version that cannot tag the archive is refused before anything is built.
func TestImageInputBuildFirst(t *testing.T) {
	for _, tc := range []struct {
		version string
		code    e.Code
	}{{"v1.2.3", ""}, {"1.0_x", ""}, {"v1.2.3+build", e.CodeEngineCapability},
		// A tag Docker and containerd refuse to import, though it parses as a tag.
		{"-rc1", e.CodeEngineCapability}, {".1", e.CodeEngineCapability}} {
		t.Run(tc.version, func(t *testing.T) {
			run := imageRun()
			for i := range run.provenance.Outputs[1].Children {
				run.provenance.Outputs[1].Children[i].Producers[0].VersionStamps["BUILD_VERSION"] = tc.version
			}
			build, planned, opened := fixtureBuild(), []BuildRequest{}, []string{}
			build.preview = run.provenance
			build.preview.ContentSubject = ""
			bound, err := imagePrepared(t, controllerStamp).build(t.Context(), fixtureBuildRequest(), planner(build, &planned), opener(run, &opened))
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				_ = bound.Close()
				return
			}
			catalogCode(t, err, tc.code)
			if build.executed != 0 {
				t.Fatal("refused image was built")
			}
		})
	}
}
