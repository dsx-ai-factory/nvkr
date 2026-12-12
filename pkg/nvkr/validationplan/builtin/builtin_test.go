// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan/internal/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan/nvkequalify"
)

// shippedPlanners is the authored directory the repository ships, so this test
// runs the reviewed inputs through the same path the command takes.
const shippedPlanners = "../../../../inputs/testing/planners"

func digest(c string) string { return "sha256:" + strings.Repeat(c, 64) }

func release(t *testing.T) validationplan.Release {
	t.Helper()
	repo := nvkefixture.Repo(t)
	names := []struct{ name, kind, c string }{
		{"nvke-controller", "oci", "a"},
		{"cluster-api-provider-provisioned", "oci", "b"},
		{"nvkectl", "executable", "c"},
		{"nvke-node-image-amd64", "disk-image", "e"},
		{"nvke-node-image-arm64", "disk-image", "f"},
	}
	r := validationplan.Release{Reference: "registry.example.test/nvkr/releases@" + digest("1")}
	for _, n := range names {
		r.Outputs = append(r.Outputs, validationplan.Output{
			Name: n.name, Kind: n.kind,
			Reference: "registry.example.test/nvkr/" + n.name + "@" + digest(n.c), Digest: digest(n.c), Version: "v0.23.0",
		})
	}
	r.Sources = []validationplan.BuiltSource{{
		Repo: repo.Dir, Commit: repo.Commit, TreeHash: repo.Tree, Tag: "v0.23.0",
		Components: []string{"nvke-controller", "nvke-node-image-amd64", "nvke-node-image"},
	}}
	for i := range r.Outputs {
		switch r.Outputs[i].Name {
		case "nvkectl":
			r.Outputs[i].Platforms = []string{"linux/amd64", "linux/arm64"}
		case "nvke-controller":
			r.Outputs[i].Components = []string{"nvke-controller"}
		case "nvke-node-image-amd64":
			r.Outputs[i].Platform, r.Outputs[i].PayloadDigest = "linux/amd64", digest("7")
			r.Outputs[i].Components = []string{"nvke-node-image-amd64"}
			r.Outputs[i].ComponentVersions = map[string]string{"nvke-node-image-amd64": "v0.23.0"}
		case "nvke-node-image-arm64":
			r.Outputs[i].Platform, r.Outputs[i].PayloadDigest = "linux/arm64", digest("8")
			r.Outputs[i].Components = []string{"nvke-node-image"}
			r.Outputs[i].ComponentVersions = map[string]string{"nvke-node-image": "v0.23.0"}
		}
	}
	for i := range r.Outputs {
		r.Outputs[i].Sources = r.Sources
	}
	return r
}

// buildFrom admits the planners directory, builds a plan from the admission and
// closes it, as the command does.
func buildFrom(ctx context.Context, release validationplan.Release, dir string, vars map[string]map[string]string) (*validationplan.Plan, error) {
	admission, err := validationplan.Admit(dir, vars, Planners())
	if err != nil {
		return nil, err
	}
	defer func() { _ = admission.Close() }()
	return validationplan.Build(ctx, validationplan.Request{Release: release, Admission: admission})
}

func TestPlannersListsTheNVKEPlanner(t *testing.T) {
	planners := Planners()
	if _, ok := planners[nvkequalify.Name]; !ok || len(planners) != 1 {
		t.Fatalf("planners = %v, want only %s", planners, nvkequalify.Name)
	}
}

// TestShippedInputsBuildAPlan runs the reviewed inputs and the built-in planners
// end to end over a synthetic release. It proves the shipped configuration, the
// planner and the builder agree. It does not prove anything about a real
// published release.
func TestShippedInputsBuildAPlan(t *testing.T) {
	rel := release(t)
	build := func() *validationplan.Plan {
		plan, err := buildFrom(context.Background(), rel, shippedPlanners, map[string]map[string]string{nvkequalify.Name: {
			nvkequalify.VarOverrides: "os-image-amd64=https://images.example.test/node-amd64.qcow2",
		}})
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	plan := build()

	if plan.QualificationAuthority != validationplan.AuthorityNone {
		t.Fatalf("authority = %q", plan.QualificationAuthority)
	}
	if len(plan.Targets) != 2 || len(plan.PlannerPlans) != 1 {
		t.Fatalf("targets = %d, plans = %d, want 2 and 1", len(plan.Targets), len(plan.PlannerPlans))
	}
	for _, target := range plan.Targets {
		if target.Executor != validationplan.ExecutorNVKEE2EGoTest {
			t.Errorf("%s executor = %q", target.ID, target.Executor)
		}
		if o := target.Inputs.TestOrigin; o == nil || o.Repo != rel.Sources[0].Repo || o.Commit != rel.Sources[0].Commit {
			t.Errorf("%s testOrigin = %+v, want the controller's source by default", target.ID, o)
		}
		if target.Source.PlannerPlanDigest != plan.PlannerPlans[0].Digest {
			t.Errorf("%s does not point at the planner plan", target.ID)
		}
	}

	first, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	second, err := build().Encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("two plans of the same release and inputs differ")
	}
}

// TestAPlannersDirectoryThatLeadsOutsideItselfIsRefused links the planner's own
// directory to a copy kept elsewhere. The copy holds the same files and is
// refused, while the directory itself, copied in place, plans.
func TestAPlannersDirectoryThatLeadsOutsideItselfIsRefused(t *testing.T) {
	copyTree := func(from, to string) {
		err := filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(from, path)
			if d.IsDir() {
				return os.MkdirAll(filepath.Join(to, rel), 0o755)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(to, rel), raw, 0o644)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	plannersDir := t.TempDir()
	copyTree(shippedPlanners, plannersDir)
	build := func() error {
		_, err := buildFrom(context.Background(), release(t), plannersDir, nil)
		return err
	}
	if err := build(); err != nil {
		t.Fatalf("the copy in place: %v", err)
	}
	moved := t.TempDir()
	copyTree(filepath.Join(plannersDir, "nvke-qualify"), moved)
	if err := os.RemoveAll(filepath.Join(plannersDir, "nvke-qualify")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, filepath.Join(plannersDir, "nvke-qualify")); err != nil {
		t.Fatal(err)
	}
	if err := build(); err == nil {
		t.Fatal("a planner directory that links outside the planners directory was read")
	}
}

// publishedReceipt is what an earlier form of lifecycle.ReadReleaseBuild
// returned for a published NVKE release, captured as it was read, when the
// reader also reduced the Plan to its sources. It holds the release's real output
// names, kinds, platforms, references, digests and raw payload digests, the
// components each output was built from, and the sources each output's own build
// resolved, including an image index whose builds are its platform children and
// sibling variants that pin the same components differently.
const publishedReceipt = "../testdata/release-build-nvke-v0.23.0.json"

// receiptSource is a source as the receipt records it.
type receiptSource struct {
	Repo       string   `json:"repo"`
	Commit     string   `json:"commit"`
	TreeHash   string   `json:"treeHash,omitempty"`
	Tag        string   `json:"tag,omitempty"`
	Components []string `json:"components,omitempty"`
}

// receipt is the receipt's own shape: what was read from the release, already
// reduced to sources and outputs.
type receipt struct {
	Plan struct {
		SchemaVersion string                     `json:"schemaVersion"`
		Release       string                     `json:"release"`
		PlanDigest    string                     `json:"planDigest"`
		Origin        json.RawMessage            `json:"origin"`
		Sources       []receiptSource            `json:"sources"`
		OutputSources map[string][]receiptSource `json:"outputSources"`
	} `json:"plan"`
	Outputs []lifecycle.PublishedOutput `json:"outputs"`
}

func loadPublishedReceipt(t *testing.T) receipt {
	t.Helper()
	raw, err := os.ReadFile(publishedReceipt)
	if err != nil {
		t.Fatal(err)
	}
	var r receipt
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

// pointNVKEAtTheFixture moves every source of NVKE's own repository, in both
// spellings the build recorded, to the local fixture repository at its commit, so
// the planner fetches from disk and not from the network. Everything else in the
// receipt stays exactly as published.
func pointNVKEAtTheFixture(r *receipt, repo nvkefixture.Repository) {
	move := func(sources []receiptSource) {
		for i := range sources {
			if sources[i].Repo == "https://github.com/dsx-ai-factory/nvke" || sources[i].Repo == "https://github.com/dsx-ai-factory/nvke.git" {
				sources[i].Repo, sources[i].Commit, sources[i].TreeHash = repo.Dir, repo.Commit, repo.Tree
			}
		}
	}
	move(r.Plan.Sources)
	for _, sources := range r.Plan.OutputSources {
		move(sources)
	}
}

// build returns the release build a reader would return for the receipt: the
// published outputs, each with the sources its SBOMs would record for the
// components built from them. An output the receipt lists no sources for was
// built from none.
func (r receipt) build() lifecycle.ReleaseBuild {
	outputs := make([]lifecycle.PublishedOutput, len(r.Outputs))
	for i, o := range r.Outputs {
		o.Sources = nil
		for _, s := range r.Plan.OutputSources[o.Name] {
			for _, component := range s.Components {
				o.Sources = append(o.Sources, lifecycle.PublishedSource{Component: component, Repo: s.Repo, Tag: s.Tag, Commit: s.Commit, TreeHash: s.TreeHash})
			}
		}
		outputs[i] = o
	}
	return lifecycle.ReleaseBuild{Release: r.Plan.Release, PlanDigest: r.Plan.PlanDigest, Outputs: outputs}
}

// The historical release used one CLI output per architecture. Its original
// mapping still resolves those exact subjects; the index mapping must refuse it.
func TestPlannerPreservesHistoricalNativeCLIReceipt(t *testing.T) {
	published := loadPublishedReceipt(t)
	repo := nvkefixture.Repo(t)
	pointNVKEAtTheFixture(&published, repo)
	release, err := validationplan.ReleaseFromBuild(published.build(), published.Plan.Release)
	if err != nil {
		t.Fatal(err)
	}
	if len(release.Outputs) != 84 {
		t.Fatalf("the receipt has %d outputs, want the release's 84", len(release.Outputs))
	}
	if _, err := buildFrom(context.Background(), release, shippedPlanners, nil); err == nil || !strings.Contains(err.Error(), "requested platform") {
		t.Fatalf("index mapping accepted an old native CLI: %v", err)
	}
	plannersDir := t.TempDir()
	if err := os.CopyFS(plannersDir, os.DirFS(shippedPlanners)); err != nil {
		t.Fatal(err)
	}
	registryPath := filepath.Join(plannersDir, "nvke-qualify", "registry.yaml")
	registry, err := os.ReadFile(registryPath)
	if err != nil {
		t.Fatal(err)
	}
	legacy := string(registry)
	armEntry := "    - name: cli-arm64\n      resolve:\n        version:  {strategy: nvkrReleaseVersion,  with: {output: nvkectl}}\n        location: {strategy: nvkrReleaseLocation, with: {output: nvkectl, platform: linux/arm64}}"
	if !strings.Contains(legacy, armEntry) {
		t.Fatal("missing CLI registry entry")
	}
	legacy = strings.Replace(legacy, armEntry, strings.ReplaceAll(armEntry, "output: nvkectl", "output: nvkectl-linux-arm64"), 1)
	if err := os.WriteFile(registryPath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := buildFrom(context.Background(), release, plannersDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Targets) != 2 {
		t.Fatalf("targets = %d, want one for each stream", len(plan.Targets))
	}
	const nvke = "ghcr.io/dsx-ai-factory/nvkr/candidate/nvke/"
	for _, target := range plan.Targets {
		c := target.Inputs.Components
		// The exact output names and digests the release published.
		for name, want := range map[string]string{
			"controller":       nvke + "nvke-controller@sha256:7f2c336af3f3850a7403c4253b97bf19cd0bcbf48bba8cde4bca9379ad288a37",
			"capi-provisioned": nvke + "cluster-api-provider-provisioned@sha256:c20b9bb1435734cb14ae838747448e2ddb2a212e048bc92f5eeae1d2b51b5ec1",
			"cli-amd64":        nvke + "nvkectl@sha256:9129b45db88472a2d8b1963f49dbb4d6cbf77f627626b80f9f4e36fbcf771074",
			"cli-arm64":        nvke + "nvkectl-linux-arm64@sha256:56dc4f88b0b9b2abb9587bbe6f9daf644d3a5116acd08c76a2c1a1fd3511e64c",
			"os-image-amd64":   nvke + "nvke-node-image-amd64@sha256:1edf43c538129ef1852b002692431ac95f98cbfe9d8a5063005b48fecb240d9a",
			"os-image-arm64":   nvke + "nvke-node-image-arm64@sha256:73a20178cb478e070c06b16a9442a815692a0de919d5d5689d09681f4d372781",
		} {
			if c[name].Reference != want || c[name].Origin != validationplan.OriginRelease {
				t.Errorf("%s %s = %+v, want %s from the release", target.ID, name, c[name], want)
			}
		}
		// Every component the release builds from NVKE's source carries its tag,
		// including the controller, which is an image index with no build of its
		// own.
		for _, name := range []string{"controller", "capi-provisioned", "cli-amd64", "cli-arm64", "os-image-amd64", "os-image-arm64", "os-image"} {
			if c[name].Version != "v0.23.0" {
				t.Errorf("%s %s version = %q, want v0.23.0", target.ID, name, c[name].Version)
			}
		}
		// A node image is placed on the CDN by the raw digest of its own bytes, and
		// not by the digest of a sibling variant that pins the same components.
		for name, want := range map[string]string{
			"os-image-amd64": "sha256:3a5486e21c1abd76e59e382ad760894d8ef04654d8f20ac0ee78648b25803637",
			"os-image-arm64": "sha256:dbc330de3d3734c59a990f276b1fc9725752cb5c8fd4c624f8f916fbb1053450",
		} {
			hex := strings.TrimPrefix(want, "sha256:")
			wantURL := "https://d1veq6e8nuk2fy.cloudfront.net/nvkr-packages/os-image/blobs/sha256/" + hex
			if c[name].PayloadDigest != want || c[name].URL != wantURL {
				t.Errorf("%s %s = %+v, want payload digest %s at %s", target.ID, name, c[name], want, wantURL)
			}
		}
		for _, o := range release.Outputs {
			if o.Name == "nvke-node-image-ubuntu24-amd64" && (c["os-image-amd64"].PayloadDigest == o.PayloadDigest || strings.Contains(c["os-image-amd64"].URL, o.PayloadDigest[len("sha256:"):])) {
				t.Errorf("%s os-image-amd64 took the ubuntu24 variant's bytes", target.ID)
			}
		}
		if o := target.Inputs.TestOrigin; o == nil || o.Repo != repo.Dir || o.Commit != repo.Commit || o.Tag != "v0.23.0" {
			t.Errorf("%s testOrigin = %+v, want the controller's source", target.ID, o)
		}
		// What NVKE's own strategies read from the source the release records.
		for name, want := range map[string]string{"kube": "1.36.3", "cni-ovn": "2.4.2", "kind": "v0.31.0", "clusterctl": "v1.11.0", "nerdctl": "2.2.0"} {
			if c[name].Version != want || c[name].Origin != validationplan.OriginResolved {
				t.Errorf("%s %s = %+v, want %s read from the recorded source", target.ID, name, c[name], want)
			}
		}
	}
	first, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	again, err := buildFrom(context.Background(), release, plannersDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := again.Encode()
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("two plans of one receipt differ: %v", err)
	}
}

// A published release whose cli output was built at different commits for its
// platform children is refused by the shipped planner. The cli's version comes
// from its release output alone, and no lock file is read from its source, so
// the refusal comes from the version the output can have.
func TestTheShippedPlannerRefusesAnOutputBuiltAtDifferentCommitsPerPlatform(t *testing.T) {
	published := loadPublishedReceipt(t)
	repo := nvkefixture.Repo(t)
	pointNVKEAtTheFixture(&published, repo)
	build := published.build()
	split := false
	for i := range build.Outputs {
		if build.Outputs[i].Name != "nvkectl" || len(build.Outputs[i].Sources) == 0 {
			continue
		}
		// Model an index with divergent native source commits; keep the
		// historical fixture on disk unchanged.
		build.Outputs[i].Platform = ""
		build.Outputs[i].Platforms = []string{"linux/amd64", "linux/arm64"}
		moved := append([]lifecycle.PublishedSource(nil), build.Outputs[i].Sources...)
		other := moved[0]
		other.Platform, other.Commit = "linux/arm64", strings.Repeat("9", 40)
		build.Outputs[i].Sources = append(moved, other)
		split = true
	}
	if !split {
		t.Fatal("the receipt has no nvkectl output with a recorded source")
	}
	release, err := validationplan.ReleaseFromBuild(build, published.Plan.Release)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildFrom(context.Background(), release, shippedPlanners, nil); err == nil || !strings.Contains(err.Error(), "no single source version") {
		t.Fatalf("err = %v, want a refusal because the output has no single source version", err)
	}
}
