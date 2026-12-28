// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkequalify

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvke/release/pkg/qualification"
	"github.com/dsx-ai-factory/nvke/release/pkg/resolve"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan/internal/nvkefixture"
)

// authoredConfig is the planner configuration the repository ships, so these
// tests exercise the inputs that are reviewed and not a copy of them.
const authoredConfig = "../../../../inputs/testing/planners/nvke-qualify/planner.json"

const releaseReference = "registry.example.test/nvkr/releases@sha256:" +
	"1111111111111111111111111111111111111111111111111111111111111111"

func digest(c string) string { return "sha256:" + strings.Repeat(c, 64) }

// release holds the outputs the shipped registry names, each with its own
// digest, so a swapped output changes the plan.
func release(t *testing.T) validationplan.Release {
	t.Helper()
	repo := nvkefixture.Repo(t)
	outputs := []struct{ name, kind, platform, c string }{
		{"nvke-controller", "oci", "", "a"},
		{"cluster-api-provider-provisioned", "oci", "", "b"},
		{"nvkectl", "executable", "", "c"},
		{"nvke-node-image-amd64", "disk-image", "linux/amd64", "e"},
		{"nvke-node-image-arm64", "disk-image", "linux/arm64", "f"},
	}
	r := validationplan.Release{Reference: releaseReference}
	for _, o := range outputs {
		r.Outputs = append(r.Outputs, validationplan.Output{
			Name: o.name, Kind: o.kind, Platform: o.platform,
			Reference: "registry.example.test/nvkr/" + o.name + "@" + digest(o.c),
			Digest:    digest(o.c),
			Version:   "v0.23.0",
		})
	}
	// A node image is built from components at different source tags, so it has
	// no version of its own, and its operating system image component carries the
	// NVKE tag. The arm64 output takes that component under another name.
	for i := range r.Outputs {
		switch r.Outputs[i].Name {
		case "nvke-controller":
			r.Outputs[i].Components = []string{"nvke-controller"}
		case "cluster-api-provider-provisioned":
			r.Outputs[i].Components = []string{"capi-component"}
		case "nvkectl":
			r.Outputs[i].Platforms = []string{"linux/amd64", "linux/arm64"}
			r.Outputs[i].Components = []string{"nvkectl-module-tags"}
		case "nvke-node-image-amd64":
			r.Outputs[i].Version = ""
			r.Outputs[i].PayloadDigest = digest("7")
			r.Outputs[i].Components = []string{"nvke-node-image-amd64", "nvke-cni-ovn"}
			r.Outputs[i].ComponentVersions = map[string]string{"nvke-node-image-amd64": "v0.23.0", "nvke-cni-ovn": "v2.4.2"}
		case "nvke-node-image-arm64":
			r.Outputs[i].Version = ""
			r.Outputs[i].PayloadDigest = digest("8")
			r.Outputs[i].Components = []string{"nvke-node-image", "nvke-cni-ovn"}
			r.Outputs[i].ComponentVersions = map[string]string{"nvke-node-image": "v0.23.0", "nvke-cni-ovn": "v2.4.2"}
		}
	}
	// The sources the SBOMs record. The cluster API provider comes from
	// its own repository, so a stream can take its tests from another one.
	r.Sources = []validationplan.BuiltSource{
		{Repo: repo.Dir, Commit: repo.Commit, TreeHash: repo.Tree, Tag: "v0.23.0",
			Components: []string{"nvke-controller", "nvkectl-module-tags", "nvke-node-image-amd64", "nvke-node-image"}},
		{Repo: "https://example.test/capi", Commit: strings.Repeat("3", 40), TreeHash: strings.Repeat("5", 40), Tag: "v1.0.0", Components: []string{"capi-component"}},
		{Repo: "https://example.test/ovn", Commit: strings.Repeat("4", 40), TreeHash: strings.Repeat("6", 40), Tag: "v2.4.2", Components: []string{"nvke-cni-ovn"}},
	}
	// Each output's own build resolved the same sources, except where a test
	// gives one output another.
	for i := range r.Outputs {
		r.Outputs[i].Sources = r.Sources
	}
	return r
}

// nvkeTree is a repository holding the part of an NVKE tree the strategies
// read, at the commit release(t) records only when that release was built from
// the same repository.
func nvkeTree(t *testing.T) string {
	t.Helper()
	return nvkefixture.Repo(t).Dir
}

func input(t *testing.T, rel validationplan.Release, set map[string]string) validationplan.Input {
	t.Helper()
	if set == nil {
		set = map[string]string{}
	}
	return validationplan.Input{Release: rel, Config: authoredConfig, Vars: set}
}

func absolute(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func codeOf(t *testing.T, err error) e.Code {
	t.Helper()
	var coded *e.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error %v carries no code", err)
	}
	return coded.Code
}

func decodePlan(t *testing.T, pp validationplan.PlannerPlan) qualification.Plan {
	t.Helper()
	var plan qualification.Plan
	if err := json.Unmarshal(pp.Plan, &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func find(t *testing.T, plan qualification.Plan, name string) qualification.ComponentVersion {
	t.Helper()
	c := plan.Combinations[0]
	for _, list := range [][]qualification.ComponentVersion{c.Components, c.Dependencies} {
		for _, v := range list {
			if v.Name == name {
				return v
			}
		}
	}
	t.Fatalf("plan has no %q", name)
	return qualification.ComponentVersion{}
}

func TestPlanMakesOneTargetPerStream(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Plans) != 1 || result.Plans[0].Planner != Name {
		t.Fatalf("plans = %+v, want one %s plan", result.Plans, Name)
	}
	var ids []string
	for _, target := range result.Targets {
		ids = append(ids, target.ID)
		if target.Source.Planner != Name || target.Source.PlannerPlanDigest != result.Plans[0].Digest {
			t.Errorf("target %s source = %+v", target.ID, target.Source)
		}
		if target.Inputs.Suite != "nvke/e2e" || target.Inputs.TestEnv == "" {
			t.Errorf("target %s inputs = %+v", target.ID, target.Inputs)
		}
		for name, c := range map[string]string{"controller": "a", "cli-arm64": "c"} {
			got := target.Inputs.Components[name]
			if got.Origin != validationplan.OriginRelease || got.Version != "v0.23.0" || !strings.HasSuffix(got.Reference, "@"+digest(c)) {
				t.Errorf("target %s component %s = %+v, want the release output %s", target.ID, name, got, digest(c))
			}
		}
		if got := target.Inputs.Components["cni-ovn"]; got.Origin != validationplan.OriginResolved || got.Version != "2.4.2" {
			t.Errorf("target %s cni-ovn = %+v, want the version the lock files hold", target.ID, got)
		}
		if got := target.Inputs.Components["kind"]; got.Origin != validationplan.OriginResolved || got.Version != "v0.31.0" {
			t.Errorf("target %s kind = %+v, want the NVKE pin", target.ID, got)
		}
	}
	want := []string{"e2e/forge-gb200-amd64-ubuntu-26.04-kube-1.36", "e2e/forge-gb200-arm64-ubuntu-26.04-kube-1.36"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("target ids = %v, want %v", ids, want)
	}
}

func TestPlanResolvesReleaseComponentsToTheirSourceTagsAndReferences(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	plan := decodePlan(t, result.Plans[0])
	if plan.Subject != "nvkr" || plan.Version != digest("1") {
		t.Errorf("subject/version = %s/%s, want nvkr and the release digest", plan.Subject, plan.Version)
	}
	for name, c := range map[string]string{"controller": "a", "capi-provisioned": "b", "cli-amd64": "c", "cli-arm64": "c"} {
		got := find(t, plan, name)
		if got.Version != "v0.23.0" {
			t.Errorf("%s version = %q, want the source tag", name, got.Version)
		}
		if !strings.HasSuffix(got.URL, "@"+digest(c)) {
			t.Errorf("%s url = %q, want the output reference", name, got.URL)
		}
	}
	for name, hex := range map[string]string{"os-image-amd64": amd64Hex, "os-image-arm64": arm64Hex} {
		got := find(t, plan, name)
		if got.Version != "" || !strings.HasPrefix(got.URL, cdnBase+"/") || !strings.HasSuffix(got.URL, "/blobs/sha256/"+hex) {
			t.Errorf("%s = %+v, want a CDN location carrying the raw digest and no version", name, got)
		}
	}
	if got := find(t, plan, "kind"); got.Version != "v0.31.0" || got.VersionStrategy != "makeVar" {
		t.Errorf("kind = %+v, want the NVKE pin through makeVar", got)
	}
}

func TestPlanReadsKubeAndOVNFromTheLockFilesAtTheReleasesCommit(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	plan := decodePlan(t, result.Plans[0])
	if got := find(t, plan, "cni-ovn"); got.Version != "2.4.2" || got.VersionStrategy != "lockedPackage" {
		t.Errorf("cni-ovn = %+v, want 2.4.2 through lockedPackage", got)
	}
	streams := plan.Combinations[0].Streams
	if len(streams) != 2 {
		t.Fatalf("streams = %d, want 2", len(streams))
	}
	for _, stream := range streams {
		var kube *qualification.ComponentVersion
		for i := range stream.Dependencies {
			if stream.Dependencies[i].Name == "kube" {
				kube = &stream.Dependencies[i]
			}
		}
		if kube == nil || kube.Version != "1.36.3" || kube.VersionStrategy != "lockedPackage" || stream.Capabilities["kube"] != "1.36" {
			t.Errorf("%s kube = %+v, want 1.36.3 for the stream's minor %q", stream.Name, kube, stream.Capabilities["kube"])
		}
	}
}

func TestPlanKeepsADigestBoundPlan(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	pp := result.Plans[0]
	plan := decodePlan(t, pp)
	want, err := canonical.Digest(canonical.KindPlannerPlan, plan)
	if err != nil {
		t.Fatal(err)
	}
	if pp.Digest != want {
		t.Fatalf("digest = %s, want %s", pp.Digest, want)
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(pp.Plan) {
		t.Fatal("the planner plan is not in canonical encoding")
	}
}

func TestPlanIsDeterministic(t *testing.T) {
	rel := release(t)
	first, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
	if err != nil {
		t.Fatal(err)
	}
	second, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) {
		t.Fatal("two plans of the same release differ")
	}
}

func TestPlanDifferentReleasesGiveDifferentDigests(t *testing.T) {
	// Only an output's digest and reference change. The release's own reference
	// stays, so a difference in the plan can only come from the output.
	other := release(t)
	other.Outputs[0].Digest = digest("9")
	other.Outputs[0].Reference = "registry.example.test/nvkr/nvke-controller@" + digest("9")
	a, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Planner{}.Plan(context.Background(), input(t, other, nil))
	if err != nil {
		t.Fatal(err)
	}
	if a.Plans[0].Digest == b.Plans[0].Digest {
		t.Fatal("a swapped output left the plan digest unchanged")
	}
}

func TestPlanServedImageOverridesTheLocation(t *testing.T) {
	served := "https://images.example.test/nvkr/node-amd64.qcow2"
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "os-image-amd64=" + served}))
	if err != nil {
		t.Fatal(err)
	}
	plan := decodePlan(t, result.Plans[0])
	got := find(t, plan, "os-image-amd64")
	if got.URL != served {
		t.Errorf("url = %q, want the served URL", got.URL)
	}
	if got.Version != "" {
		t.Errorf("version = %q, want none for a location-only entry", got.Version)
	}
	if len(plan.Overrides) != 1 || plan.Overrides[0] != "os-image-amd64" {
		t.Errorf("overrides = %v, want os-image-amd64 recorded", plan.Overrides)
	}
}

func TestPlanCopiesEachStreamsCapabilitiesAndParameters(t *testing.T) {
	// A copy of the shipped inputs whose first stream names run settings.
	dir := t.TempDir()
	shipped := filepath.Dir(authoredConfig)
	for _, name := range []string{"planner.json", "subject.yaml", "registry.yaml", "policy.yaml"} {
		raw, err := os.ReadFile(filepath.Join(shipped, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == "policy.yaml" {
			text := strings.Replace(string(raw),
				`kube: "1.36"}`+"\n    - name: forge-gb200-arm64",
				`kube: "1.36"}`+"\n      parameters: {environment: forge-nightly, tenantWorkers: 2, suiteTimeoutMinutes: 90, testGridGroup: nvkr-nightly}\n    - name: forge-gb200-arm64", 1)
			if text == string(raw) {
				t.Fatal("the policy fixture did not take the parameters")
			}
			raw = []byte(text)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in := input(t, release(t), nil)
	in.Config = filepath.Join(dir, "planner.json")
	result, err := Planner{}.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range result.Targets {
		switch target.Inputs.TestEnv {
		case "forge-gb200-amd64-ubuntu-26.04-kube-1.36":
			want := map[string]string{"environment": "forge-nightly", "tenantWorkers": "2", "suiteTimeoutMinutes": "90", "testGridGroup": "nvkr-nightly"}
			if len(target.Inputs.TestParams) != len(want) {
				t.Fatalf("testParams = %v, want %v", target.Inputs.TestParams, want)
			}
			for k, v := range want {
				if target.Inputs.TestParams[k] != v {
					t.Errorf("testParams[%s] = %q, want %q", k, target.Inputs.TestParams[k], v)
				}
			}
			if target.Inputs.Capabilities["arch"] != "amd64" || target.Inputs.Capabilities["provider"] != "forge" || target.Inputs.Capabilities["kube"] != "1.36" {
				t.Errorf("capabilities = %v", target.Inputs.Capabilities)
			}
		case "forge-gb200-arm64-ubuntu-26.04-kube-1.36":
			if target.Inputs.TestParams != nil {
				t.Errorf("a stream with no parameters carries testParams %v", target.Inputs.TestParams)
			}
			if target.Inputs.Capabilities["arch"] != "arm64" {
				t.Errorf("capabilities = %v", target.Inputs.Capabilities)
			}
		default:
			t.Errorf("unexpected stream %q", target.Inputs.TestEnv)
		}
	}
	// No two targets share a capabilities map.
	result.Targets[0].Inputs.Capabilities["arch"] = "changed"
	if result.Targets[1].Inputs.Capabilities["arch"] == "changed" {
		t.Error("two targets share one capabilities map")
	}
}

const (
	cdnBase  = "https://d1veq6e8nuk2fy.cloudfront.net"
	cdnPath  = "nvkr-packages/os-image"
	amd64Hex = "7777777777777777777777777777777777777777777777777777777777777777"
	arm64Hex = "8888888888888888888888888888888888888888888888888888888888888888"
)

func TestNodeImagesAreAssumedOnTheCDNAndCarryTheirReleaseIdentity(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]validationplan.Component{
		"os-image-amd64": {
			Origin: validationplan.OriginRelease, Version: "v0.23.0",
			Reference:     "registry.example.test/nvkr/nvke-node-image-amd64@" + digest("e"),
			URL:           cdnBase + "/" + cdnPath + "/blobs/sha256/" + amd64Hex,
			PayloadDigest: digest("7"),
		},
		"os-image-arm64": {
			Origin: validationplan.OriginRelease, Version: "v0.23.0",
			Reference:     "registry.example.test/nvkr/nvke-node-image-arm64@" + digest("f"),
			URL:           cdnBase + "/" + cdnPath + "/blobs/sha256/" + arm64Hex,
			PayloadDigest: digest("8"),
		},
	}
	for _, target := range result.Targets {
		for name, w := range want {
			if got := target.Inputs.Components[name]; got != w {
				t.Errorf("target %s %s = %+v, want %+v", target.ID, name, got, w)
			}
		}
	}
}

func TestAServedURLReplacesTheCDNLocationAndKeepsTheReleaseIdentity(t *testing.T) {
	served := "https://images.example.test/node-amd64.qcow2"
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "os-image-amd64=" + served}))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range result.Targets {
		got := target.Inputs.Components["os-image-amd64"]
		if got.URL != served || got.Version != "v0.23.0" || got.PayloadDigest != digest("7") || !strings.HasSuffix(got.Reference, "@"+digest("e")) || got.Origin != validationplan.OriginRelease {
			t.Errorf("target %s os-image-amd64 = %+v, want the served URL with the release's identity", target.ID, got)
		}
		other := target.Inputs.Components["os-image-arm64"]
		if !strings.HasPrefix(other.URL, cdnBase+"/") {
			t.Errorf("target %s os-image-arm64 = %+v, want the CDN location", target.ID, other)
		}
	}
}

func TestACDNLocationFailsClosedWithoutWhatItsKeyNeeds(t *testing.T) {
	noDigest := release(t)
	for i := range noDigest.Outputs {
		if noDigest.Outputs[i].Name == "nvke-node-image-amd64" {
			noDigest.Outputs[i].PayloadDigest = ""
		}
	}
	_, err := Planner{}.Plan(context.Background(), input(t, noDigest, nil))
	if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "nvke-node-image-amd64") {
		t.Errorf("a release with no raw payload digest: err = %v, want a refusal naming the output", err)
	}
}

func TestNodeImagesTakeTheTagOfTheirOperatingSystemImageComponent(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range result.Targets {
		for _, name := range []string{"os-image-amd64", "os-image-arm64"} {
			got := target.Inputs.Components[name]
			if got.Version != "v0.23.0" || got.Origin != validationplan.OriginRelease || !strings.Contains(got.Reference, "@sha256:") {
				t.Errorf("target %s %s = %+v, want the NVKE tag with its digest-pinned reference", target.ID, name, got)
			}
		}
	}
}

// A monorepo tags each module under a prefix, and the suite compares the version
// a component reports with the version it was given, so it is given the module
// tag NVKR stamped and not the exact tag.
func TestAPrefixedSourceTagReachesTheSuiteAsItsModuleTag(t *testing.T) {
	prefixed := release(t)
	for i := range prefixed.Outputs {
		o := &prefixed.Outputs[i]
		switch o.Name {
		case "nvke-controller", "cluster-api-provider-provisioned", "nvkectl":
			o.Version = "controller/v0.23.0"
		case "nvke-node-image-amd64":
			o.ComponentVersions = map[string]string{"nvke-node-image-amd64": "images/v0.23.0", "nvke-cni-ovn": "v2.4.2"}
		case "nvke-node-image-arm64":
			o.ComponentVersions = map[string]string{"nvke-node-image": "images/v0.23.0", "nvke-cni-ovn": "v2.4.2"}
		}
	}
	// The recorded sources carry the exact tags, module prefix included.
	for i := range prefixed.Sources {
		prefixed.Sources[i].Tag = "mod/" + prefixed.Sources[i].Tag
	}
	result, err := Planner{}.Plan(context.Background(), input(t, prefixed, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range result.Targets {
		// The test origin keeps the exact tag, and the source ref component, which
		// the suite is given like any other release component, takes the module tag.
		if got := target.Inputs.TestOrigin.Tag; got != "mod/v0.23.0" {
			t.Errorf("target %s test origin tag = %q, want the exact tag", target.ID, got)
		}
		for _, name := range []string{"controller", "capi-provisioned", "cli-amd64", "cli-arm64", "os-image", "os-image-amd64", "os-image-arm64"} {
			if got := target.Inputs.Components[name].Version; got != "v0.23.0" {
				t.Errorf("target %s %s version = %q, want the module tag v0.23.0", target.ID, name, got)
			}
		}
	}
}

func TestNodeImageWithNoTaggedOperatingSystemComponentFailsClosed(t *testing.T) {
	untagged := release(t)
	for i := range untagged.Outputs {
		if untagged.Outputs[i].Name == "nvke-node-image-arm64" {
			untagged.Outputs[i].ComponentVersions = map[string]string{"nvke-cni-ovn": "v2.4.2"}
		}
	}
	_, err := Planner{}.Plan(context.Background(), input(t, untagged, nil))
	if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "nvke-node-image") {
		t.Fatalf("err = %v, want a refusal naming the missing component", err)
	}
}

func TestPlanRefusesAReleaseOutputWithNoSingleSourceVersion(t *testing.T) {
	untagged := release(t)
	untagged.Outputs[0].Version = ""
	_, err := Planner{}.Plan(context.Background(), input(t, untagged, nil))
	if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "no single source version") {
		t.Fatalf("err = %v, want a refusal naming the missing version", err)
	}
}

func TestPlanFailsClosed(t *testing.T) {
	missingOutput := release(t)
	missingOutput.Outputs = missingOutput.Outputs[1:]
	duplicate := release(t)
	duplicate.Outputs = append(duplicate.Outputs, duplicate.Outputs[0])
	noSources := release(t)
	noSources.Sources = nil

	tests := []struct {
		name string
		rel  validationplan.Release
		set  map[string]string
		want e.Code
	}{
		{"a release that lists no sources", noSources, nil, e.CodeUsage},
		{"the removed nvke-root variable", release(t), map[string]string{"nvke-root": "./tree"}, e.CodeUsage},
		{"a variable the planner does not take", release(t), map[string]string{"nvke-rot": "./tree"}, e.CodeUsage},
		{"an override NVKE's subject does not list", release(t), map[string]string{VarOverrides: "not-a-component=x"}, e.CodeUsage},
		{"an override of a version the release supplies", release(t), map[string]string{VarOverrides: "controller=v1.0.0"}, e.CodeUsage},
		{"a served image that is not https", release(t), map[string]string{VarOverrides: "os-image-amd64=http://images.example.test/a.qcow2"}, e.CodeUsage},
		{"an override that is not name=value", release(t), map[string]string{VarOverrides: "os-image-amd64"}, e.CodeUsage},
		{"an override named twice", release(t), map[string]string{VarOverrides: "kind=v1,kind=v2"}, e.CodeUsage},
		{"an output the registry names is absent", missingOutput, nil, e.CodeUsage},
		{"two outputs share a name", duplicate, nil, e.CodeUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			set := tc.set
			if set == nil {
				set = map[string]string{}
			}
			result, err := Planner{}.Plan(context.Background(), validationplan.Input{Release: tc.rel, Config: authoredConfig, Vars: set})
			if err == nil {
				t.Fatalf("a plan was made: %+v", result)
			}
			if got := codeOf(t, err); got != tc.want {
				t.Fatalf("code = %s, want %s (%v)", got, tc.want, err)
			}
			if len(result.Targets) != 0 || len(result.Plans) != 0 {
				t.Fatalf("a failure returned partial output: %+v", result)
			}
		})
	}
}

func TestPlanRefusesACanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Planner{}.Plan(ctx, input(t, release(t), nil))
	if err == nil || codeOf(t, err) != e.CodeTimeout {
		t.Fatalf("err = %v, want a timeout", err)
	}
}

func TestDeclaredStrategy(t *testing.T) {
	factory := strategies(release(t)).Version[StrategyDeclared]
	r, err := factory(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		inputs map[string]string
		want   string
		fail   bool
	}{
		{"a constraint", map[string]string{"constraint": "1.36"}, "1.36", false},
		{"a value", map[string]string{"value": "2.4.2"}, "2.4.2", false},
		{"an override replaces the declaration", map[string]string{"constraint": "1.36", "override": "1.37"}, "1.37", false},
		{"nothing declared", map[string]string{}, "", true},
		{"a constraint and a value", map[string]string{"constraint": "1", "value": "2"}, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.Resolve(tc.inputs)
			if tc.fail {
				if err == nil {
					t.Fatalf("resolved %v", got)
				}
				return
			}
			if err != nil || got["version"] != tc.want {
				t.Fatalf("got %v, %v, want %q", got, err, tc.want)
			}
		})
	}
	t.Run("validation refuses what it cannot answer", func(t *testing.T) {
		v, ok := r.(resolve.Validator)
		if !ok {
			t.Fatal("the declared resolver does not validate its declarations")
		}
		if err := v.Validate(map[string]string{}); err == nil {
			t.Error("an empty declaration was accepted")
		}
		if err := v.Validate(map[string]string{"releases": "1,2", "constraint": "1"}); err == nil {
			t.Error("a releases list was accepted")
		}
		if err := v.Validate(map[string]string{"constraint": "1.36"}); err != nil {
			t.Errorf("a constraint was refused: %v", err)
		}
	})
	t.Run("a key that is not a version prefix is refused", func(t *testing.T) {
		if _, err := factory(map[string]string{"output": "x"}, ""); err == nil {
			t.Fatal("a with key was accepted")
		}
	})
}

func TestDeclaredStrategyTable(t *testing.T) {
	factory := strategies(release(t)).Version[StrategyDeclared]

	t.Run("a minor resolves to its declared patch", func(t *testing.T) {
		r, err := factory(map[string]string{"1.36": "1.36.3", "1.35": "1.35.3"}, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Resolve(map[string]string{"constraint": "1.35"})
		if err != nil || got["version"] != "1.35.3" {
			t.Fatalf("got %v, %v, want 1.35.3", got, err)
		}
	})

	r, err := factory(map[string]string{"1.36": "1.36.3"}, "")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		inputs map[string]string
	}{
		{"a minor the table does not list", map[string]string{"constraint": "1.37"}},
		{"no constraint", map[string]string{}},
		{"a value in place of a constraint", map[string]string{"value": "1.36.3"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := r.Resolve(tc.inputs); err == nil {
				t.Fatalf("resolved %v", got)
			}
		})
	}
	t.Run("an override still replaces the declaration", func(t *testing.T) {
		got, err := r.Resolve(map[string]string{"constraint": "1.36", "override": "1.36.9"})
		if err != nil || got["version"] != "1.36.9" {
			t.Fatalf("got %v, %v", got, err)
		}
	})

	refused := []struct {
		name  string
		table map[string]string
	}{
		{"a key that is not a version prefix", map[string]string{"latest": "1.36.3"}},
		{"a value with a leading v", map[string]string{"1.36": "v1.36.3"}},
		{"a value that is not exact", map[string]string{"1.36": "1.36"}},
		{"a value under another key", map[string]string{"1.36": "1.35.3"}},
		{"a value that only shares digits with its key", map[string]string{"1.3": "1.36.3"}},
	}
	for _, tc := range refused {
		t.Run("a table with "+tc.name, func(t *testing.T) {
			if _, err := factory(tc.table, ""); err == nil {
				t.Fatalf("table %v was accepted", tc.table)
			}
		})
	}
}

func TestReleaseStrategies(t *testing.T) {
	s := strategies(release(t))
	version := s.Version[StrategyVersion]
	location := s.Location[StrategyLocation]

	t.Run("version of the release itself", func(t *testing.T) {
		r, err := version(nil, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Resolve(nil)
		if err != nil || got["version"] != digest("1") {
			t.Fatalf("got %v, %v, want the release digest", got, err)
		}
	})
	t.Run("a key the strategies do not take", func(t *testing.T) {
		if _, err := version(map[string]string{"outptu": "nvkectl"}, ""); err == nil {
			t.Fatal("a misspelled key was accepted")
		}
		if _, err := location(map[string]string{"outptu": "nvkectl"}, resolve.Options{}); err == nil {
			t.Fatal("a misspelled key was accepted")
		}
	})
	t.Run("a location names an output", func(t *testing.T) {
		if _, err := location(nil, resolve.Options{}); err == nil {
			t.Fatal("a location with no output was accepted")
		}
	})
	t.Run("a version override is refused", func(t *testing.T) {
		r, err := version(map[string]string{"output": "nvkectl"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Resolve(map[string]string{"override": "v1"}); err == nil {
			t.Fatal("an override replaced an authenticated version")
		}
	})
}

// plannersWith copies the shipped planner inputs and merges extra into
// planner.json, so a test can change the authored configuration.
func plannersWith(t *testing.T, extra map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	shipped := filepath.Dir(authoredConfig)
	for _, name := range []string{"subject.yaml", "registry.yaml", "policy.yaml"} {
		raw, err := os.ReadFile(filepath.Join(shipped, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(authoredConfig)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	for k, v := range extra {
		cfg[k] = v
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "planner.json"), out, 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "planner.json")
}

func TestTestOriginDefaultsToTheControllersSource(t *testing.T) {
	rel := release(t)
	result, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
	if err != nil {
		t.Fatal(err)
	}
	nvke := rel.Sources[0]
	want := validationplan.TestOrigin{Repo: nvke.Repo, Commit: nvke.Commit, TreeHash: nvke.TreeHash, Tag: "v0.23.0", Component: "controller"}
	for _, target := range result.Targets {
		if target.Inputs.TestOrigin == nil || *target.Inputs.TestOrigin != want {
			t.Errorf("target %s testOrigin = %+v, want %+v", target.ID, target.Inputs.TestOrigin, want)
		}
	}
}

func TestAStreamCanTakeItsTestsFromAnotherComponentsSource(t *testing.T) {
	rel := release(t)
	in := input(t, rel, nil)
	in.Config = plannersWith(t, map[string]any{"streams": map[string]any{
		"forge-gb200-arm64-ubuntu-26.04-kube-1.36": map[string]any{"testOrigin": map[string]any{"fromInput": "capi-provisioned"}},
	}})
	result, err := Planner{}.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range result.Targets {
		repo := target.Inputs.TestOrigin.Repo
		switch target.Inputs.TestEnv {
		case "forge-gb200-arm64-ubuntu-26.04-kube-1.36":
			if repo != "https://example.test/capi" || target.Inputs.TestOrigin.Commit != strings.Repeat("3", 40) || target.Inputs.TestOrigin.Component != "capi-provisioned" {
				t.Errorf("arm64 testOrigin = %+v, want the cluster API provider's source and its component", target.Inputs.TestOrigin)
			}
		default:
			if repo != rel.Sources[0].Repo {
				t.Errorf("%s testOrigin = %+v, want the default controller source", target.Inputs.TestEnv, target.Inputs.TestOrigin)
			}
		}
	}
}

func TestTestOriginIsConfiguredForEveryStreamAtOnce(t *testing.T) {
	in := input(t, release(t), nil)
	in.Config = plannersWith(t, map[string]any{"testOrigin": map[string]any{"fromInput": "capi-provisioned"}})
	result, err := Planner{}.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range result.Targets {
		if target.Inputs.TestOrigin.Repo != "https://example.test/capi" {
			t.Errorf("%s testOrigin = %+v", target.ID, target.Inputs.TestOrigin)
		}
	}
}

func TestTestOriginFailsClosed(t *testing.T) {
	noSource := release(t)
	// The controller's own build resolved nothing from a recorded source.
	noSource.Outputs[0].Sources = nil
	tests := []struct {
		name string
		rel  validationplan.Release
		cfg  map[string]any
		want string
	}{
		{"a component the registry does not have", release(t), map[string]any{"testOrigin": map[string]any{"fromInput": "nonesuch"}}, "no component"},
		{"a component built from no release output", release(t), map[string]any{"testOrigin": map[string]any{"fromInput": "kube"}}, "not built from a release output"},
		{"an output built from several sources", release(t), map[string]any{"testOrigin": map[string]any{"fromInput": "os-image-amd64"}}, "single source"},
		{"an output whose source the Plan does not record", noSource, nil, "no source"},
		{"a stream the plan does not contain", release(t), map[string]any{"streams": map[string]any{"forge-nonesuch": map[string]any{"testOrigin": map[string]any{"fromInput": "controller"}}}}, "does not contain"},
		{"a testOrigin with no input", release(t), map[string]any{"testOrigin": map[string]any{"fromInput": ""}}, "fromInput"},
		{"a stream with no testOrigin", release(t), map[string]any{"streams": map[string]any{"forge-gb200-amd64-ubuntu-26.04-kube-1.36": map[string]any{}}}, "requires testOrigin"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := input(t, tc.rel, nil)
			if tc.cfg != nil {
				in.Config = plannersWith(t, tc.cfg)
			}
			result, err := Planner{}.Plan(context.Background(), in)
			if err == nil {
				t.Fatalf("a plan was made: %+v", result)
			}
			if codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a usage error mentioning %q", err, tc.want)
			}
			if len(result.Targets) != 0 {
				t.Fatalf("a failure returned targets: %+v", result)
			}
		})
	}
}

func TestTheSourceTreeIsFetchedFromTheReleaseAndRemoved(t *testing.T) {
	rel := release(t)
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	result, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
	if err != nil {
		t.Fatal(err)
	}
	// The values come from the fixture commit's own files.
	want := map[string]string{"kind": "v0.31.0", "clusterctl": "v1.11.0", "nerdctl": "2.2.0", "kube": "1.36.3", "cni-ovn": "2.4.2", "os-image": "v0.23.0"}
	for name, version := range want {
		if got := result.Targets[0].Inputs.Components[name]; got.Version != version {
			t.Errorf("%s = %+v, want version %s from the release's source", name, got, version)
		}
	}
	left, err := os.ReadDir(scratch)
	if err != nil || len(left) != 0 {
		t.Fatalf("the fetched tree was left behind: %v, %v", left, err)
	}
}

func TestANamedTreeIsRefused(t *testing.T) {
	in := input(t, release(t), map[string]string{"nvke-root": nvkeTree(t)})
	result, err := Planner{}.Plan(context.Background(), in)
	if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "nvke-root") {
		t.Fatalf("err = %v, want a refusal of the variable that named a tree", err)
	}
	if len(result.Targets) != 0 {
		t.Fatalf("a refusal returned targets: %+v", result)
	}
}

func TestAnUnfetchableOrMismatchedSourceFailsClosed(t *testing.T) {
	wrongTree := release(t)
	wrongTree.Sources[0].TreeHash = strings.Repeat("0", 40)
	noCommit := release(t)
	noCommit.Sources[0].Commit = strings.Repeat("f", 40)
	noTree := release(t)
	noTree.Sources[0].TreeHash = ""
	missingRepo := release(t)
	missingRepo.Sources[0].Repo = filepath.Join(t.TempDir(), "absent")
	for name, rel := range map[string]validationplan.Release{"a tree hash that differs": wrongTree, "a commit the repository lacks": noCommit, "no tree hash": noTree, "a repository that is absent": missingRepo} {
		t.Run(name, func(t *testing.T) {
			scratch := t.TempDir()
			t.Setenv("TMPDIR", scratch)
			result, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
			if err == nil {
				t.Fatalf("a plan was made: %+v", result)
			}
			var coded *e.Error
			if !errors.As(err, &coded) {
				t.Fatalf("error %v carries no code", err)
			}
			if name == "no tree hash" && coded.Code != e.CodeProvenanceMissing {
				t.Fatalf("code = %s, want %s, so the refusal is the one for a missing tree hash and not a failed import", coded.Code, e.CodeProvenanceMissing)
			}
			if len(result.Targets) != 0 {
				t.Fatalf("a failure returned targets: %+v", result)
			}
			if left, _ := os.ReadDir(scratch); len(left) != 0 {
				t.Fatalf("a failed fetch left %v behind", left)
			}
		})
	}
}

func TestATreeThatLacksTheNodeImagesCommitFailsClosed(t *testing.T) {
	rel := release(t)
	// The cluster API provider is built from its own repository. Resolving
	// against that repository would leave the node image's commit absent from the
	// tree, so the plan is refused before any tree is fetched.
	capi := nvkefixture.RepoWith(t, "KIND_VERSION ?= v7.7.7\nCAPI_VERSION ?= v1.11.0\nNERDCTL_VERSION ?= 2.2.0\n")
	rel.Sources[1].Repo, rel.Sources[1].Commit, rel.Sources[1].TreeHash = capi.Dir, capi.Commit, capi.Tree

	in := input(t, rel, nil)
	in.Config = plannersWith(t, map[string]any{"sourceTree": map[string]any{"fromInput": "capi-provisioned"}})
	result, err := Planner{}.Plan(context.Background(), in)
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeAmbiguous || !strings.Contains(err.Error(), "lock files are read from one tree") {
		t.Fatalf("err = %v, want an ambiguity refusal naming the commits the lock files are read at", err)
	}
	if len(result.Targets) != 0 {
		t.Fatalf("a failure returned targets: %+v", result)
	}
}

func TestTheSourceTreeConfigurationFailsClosed(t *testing.T) {
	for name, tree := range map[string]string{"an empty fromInput": "", "a component with no release output": "kube", "a component the registry lacks": "nonesuch"} {
		t.Run(name, func(t *testing.T) {
			in := input(t, release(t), nil)
			in.Config = plannersWith(t, map[string]any{"sourceTree": map[string]any{"fromInput": tree}})
			result, err := Planner{}.Plan(context.Background(), in)
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("err = %v, want a usage error", err)
			}
			if len(result.Targets) != 0 {
				t.Fatalf("a failure returned targets: %+v", result)
			}
		})
	}
}

func TestSourceRefStrategy(t *testing.T) {
	rel := release(t)
	factory := strategies(rel).Version[StrategySourceRef]
	r, err := factory(map[string]string{withOutput: "nvke-node-image-amd64", withComponent: "nvke-node-image-amd64"}, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Resolve(map[string]string{})
	if err != nil || got[resolve.ResultVersionKey] != "v0.23.0" || got[resolve.ResultRefKey] != rel.Sources[0].Commit {
		t.Fatalf("got %v, %v, want the source's tag and commit", got, err)
	}
	if _, err := r.Resolve(map[string]string{resolve.InputOverrideKey: "v1"}); err == nil {
		t.Error("an override was accepted for a source the release records")
	}
	bad := map[string]map[string]string{
		"no output":                   {withComponent: "nvke-node-image-amd64"},
		"no component":                {withOutput: "nvke-node-image-amd64"},
		"a component not in it":       {withOutput: "nvke-node-image-amd64", withComponent: "nonesuch"},
		"an output the release lacks": {withOutput: "nonesuch", withComponent: "x"},
		"another key":                 {withOutput: "nvke-node-image-amd64", withComponent: "nvke-node-image-amd64", "extra": "x"},
	}
	for name, with := range bad {
		if _, err := factory(with, ""); err == nil {
			t.Errorf("%s: a strategy was built", name)
		}
	}
	two := release(t)
	for i := range two.Outputs {
		if two.Outputs[i].Name == "nvke-node-image-amd64" {
			two.Outputs[i].Sources = append(append([]validationplan.BuiltSource{}, two.Outputs[i].Sources...),
				validationplan.BuiltSource{Repo: "https://example.test/other", Commit: strings.Repeat("5", 40), Tag: "v1", Components: []string{"nvke-node-image-amd64"}})
		}
	}
	r, err = strategies(two).Version[StrategySourceRef](map[string]string{withOutput: "nvke-node-image-amd64", withComponent: "nvke-node-image-amd64"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(map[string]string{}); err == nil {
		t.Error("a component built from two sources gave a ref")
	}
}

// plannersEdited copies the shipped planner inputs, changing the named file's
// text, and returns the planner configuration's path.
func plannersEdited(t *testing.T, file string, edit func(string) string) string {
	t.Helper()
	dir := t.TempDir()
	shipped := filepath.Dir(authoredConfig)
	for _, name := range []string{"planner.json", "subject.yaml", "registry.yaml", "policy.yaml"} {
		raw, err := os.ReadFile(filepath.Join(shipped, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if name == file {
			text = edit(text)
			if text == string(raw) {
				t.Fatalf("the edit left %s unchanged", file)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "planner.json")
}

func TestMalformedOrAmbiguousPlannerJSONEmitsNoPlan(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"a dangling closing bracket": func(s string) string { return s + "]\n" },
		"a repeated member": func(s string) string {
			return strings.Replace(s, `"suite": "nvke/e2e"`, `"suite": "nvke/e2e", "suite": "other"`, 1)
		},
		"a second document":      func(s string) string { return s + "{}\n" },
		"member names that fold": func(s string) string { return strings.Replace(s, `"suite"`, `"suite": "nvke/e2e", "SUITE"`, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			in := input(t, release(t), nil)
			in.Config = plannersEdited(t, "planner.json", edit)
			result, err := Planner{}.Plan(context.Background(), in)
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("err = %v, want a usage error", err)
			}
			if len(result.Targets) != 0 {
				t.Fatalf("a malformed configuration emitted targets: %+v", result)
			}
		})
	}
}

func TestAnExplicitlyEmptyOutputSelectorIsRefused(t *testing.T) {
	in := input(t, release(t), nil)
	in.Config = plannersEdited(t, "registry.yaml", func(s string) string {
		s = strings.Replace(s, `version:  {strategy: nvkrReleaseVersion,  with: {output: cluster-api-provider-provisioned}}`, `version:  {strategy: nvkrReleaseVersion,  with: {output: ""}}`, 1)
		return strings.Replace(s, "        location: {strategy: nvkrReleaseLocation, with: {output: cluster-api-provider-provisioned}}\n", "", 1)
	})
	result, err := Planner{}.Plan(context.Background(), in)
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err = %v, want a refusal of the empty output selector", err)
	}
	if len(result.Targets) != 0 {
		t.Fatalf("a failure returned targets: %+v", result)
	}
}

func TestServedURLsAreRefusedWithoutEchoingCredentials(t *testing.T) {
	for name, served := range map[string]string{
		"credentials": "https://user:hunter2@images.example.test/a.qcow2",
		"no host":     "https://:443/a.qcow2",
		"a query":     "https://images.example.test/a.qcow2?token=hunter2",
		"a fragment":  "https://images.example.test/a.qcow2#frag",
		"http":        "http://images.example.test/a.qcow2",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "os-image-amd64=" + served}))
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("err = %v, want a usage error", err)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("the error echoes the credential: %v", err)
			}
		})
	}
}

func TestADownloadURLNeverEntersTheReferenceField(t *testing.T) {
	in := input(t, release(t), nil)
	in.Config = plannersEdited(t, "registry.yaml", func(s string) string {
		return strings.Replace(s, "base: https://d1veq6e8nuk2fy.cloudfront.net", "base: http://d1veq6e8nuk2fy.cloudfront.net", 1)
	})
	_, err := Planner{}.Plan(context.Background(), in)
	if err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want a usage error for a location that is not https", err)
	}
}

func TestAComponentWhoseVersionAndLocationAreOfDifferentKindsIsRefused(t *testing.T) {
	_, err := component(qualification.ComponentVersion{Name: "x", Version: "v1", URL: "https://cdn.example.test/x", VersionStrategy: StrategyVersion, LocationStrategy: "url"})
	if err == nil || !strings.Contains(err.Error(), "same kind of source") {
		t.Fatalf("err = %v, want a refusal of mixed provenance", err)
	}
	if _, err := component(qualification.ComponentVersion{Name: "x", Version: "v1", URL: "ftp://cdn.example.test/x"}); err == nil {
		t.Fatal("a location that is not https or a registry reference was accepted")
	}
	for _, ok := range []qualification.ComponentVersion{
		{Name: "a", Version: "v1", URL: "registry.example.test/a@sha256:" + strings.Repeat("1", 64), VersionStrategy: StrategyVersion, LocationStrategy: StrategyLocation},
		{Name: "b", Version: "v1", VersionStrategy: "makeVar"},
		{Name: "c", URL: "https://cdn.example.test/c", LocationStrategy: "url"},
	} {
		if _, err := component(ok); err != nil {
			t.Errorf("%s: %v", ok.Name, err)
		}
	}
}

func TestARegistryThatPairsOneOutputsVersionWithAnotherLocationIsRefused(t *testing.T) {
	in := input(t, release(t), nil)
	in.Config = plannersEdited(t, "registry.yaml", func(s string) string {
		return strings.Replace(s, `location: {strategy: nvkrReleaseLocation, with: {output: nvke-controller}}`, `location: {strategy: nvkrReleaseLocation, with: {output: nvkectl}}`, 1)
	})
	_, err := Planner{}.Plan(context.Background(), in)
	if err == nil || codeOf(t, err) != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "pairs the version of output nvke-controller") {
		t.Fatalf("err = %v, want a refusal naming the two outputs", err)
	}
}

func TestAVersionSuppliedForTheRunIsRecordedAsAnOverride(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "kind=v9.9.9"}))
	if err != nil {
		t.Fatal(err)
	}
	got := result.Targets[0].Inputs.Components["kind"]
	if got.Version != "v9.9.9" || got.Origin != validationplan.OriginOverride {
		t.Fatalf("kind = %+v, want the supplied version with origin override", got)
	}
	if other := result.Targets[0].Inputs.Components["clusterctl"]; other.Origin != validationplan.OriginResolved {
		t.Fatalf("clusterctl = %+v, want an untouched component to keep its origin", other)
	}
}

func TestARegistryThatPairsASourceRefWithAnotherOutputsLocationIsRefused(t *testing.T) {
	in := input(t, release(t), nil)
	in.Config = plannersEdited(t, "registry.yaml", func(s string) string {
		return strings.Replace(s, "    - name: os-image-amd64\n      resolve:\n", "    - name: os-image-amd64\n      resolve:\n        version: {strategy: nvkrSourceRef, with: {output: nvke-node-image-arm64, component: nvke-node-image}}\n", 1)
	})
	_, err := Planner{}.Plan(context.Background(), in)
	if err == nil || codeOf(t, err) != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "pairs the version of output nvke-node-image-arm64 with the location of output nvke-node-image-amd64") {
		t.Fatalf("err = %v, want a refusal naming the two outputs", err)
	}
}

func TestADeclaredBootloaderURLIsHeldToTheServedURLRule(t *testing.T) {
	for name, served := range map[string]string{
		"a query":     "https://images.example.test/boot.efi?token=hunter2",
		"credentials": "https://user:hunter2@images.example.test/boot.efi",
		"a fragment":  "https://images.example.test/boot.efi#frag",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "os-image-bootloader-amd64=" + served}))
			if err == nil {
				t.Fatal("a plan was made with a URL the contract forbids")
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("the error echoes the secret: %v", err)
			}
		})
	}
}

func TestAnUppercaseHTTPSSchemeIsTreatedAsHTTPS(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "os-image-amd64=HTTPS://images.example.test/node-amd64.qcow2"}))
	if err != nil {
		t.Fatal(err)
	}
	got := result.Targets[0].Inputs.Components["os-image-amd64"]
	if got.URL != "https://images.example.test/node-amd64.qcow2" || got.PayloadDigest != digest("7") || !strings.HasSuffix(got.Reference, "@"+digest("e")) {
		t.Fatalf("os-image-amd64 = %+v, want the lower-case URL with the release's reference and payload digest", got)
	}
}

func TestNodeImagesBuiltAtDifferentCommitsAreRefusedBeforeAnyFetch(t *testing.T) {
	rel := release(t)
	for i := range rel.Outputs {
		if rel.Outputs[i].Name != "nvke-node-image-arm64" {
			continue
		}
		moved := append([]validationplan.BuiltSource(nil), rel.Outputs[i].Sources...)
		moved[0].Commit = strings.Repeat("9", 40)
		rel.Outputs[i].Sources = moved
	}
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	result, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
	if err == nil || codeOf(t, err) != e.CodeAmbiguous || !strings.Contains(err.Error(), "lock files are read from one tree") {
		t.Fatalf("err = %v, want an ambiguity refusal, since one tree cannot serve both images", err)
	}
	if len(result.Targets) != 0 {
		t.Fatalf("a failure returned targets: %+v", result)
	}
	if left, _ := os.ReadDir(scratch); len(left) != 0 {
		t.Fatalf("a refusal made before any fetch left %v behind", left)
	}
}

// nodeImagesAtAnotherCommit makes a release whose controller is built at the commit of a repository the planner
// imports as the source tree, and whose node images were built at a later commit of the same repository.
func nodeImagesAtAnotherCommit(t *testing.T, parent, nodeImages nvkefixture.Repository) validationplan.Release {
	t.Helper()
	rel := release(t)
	rel.Sources = []validationplan.BuiltSource{
		{Repo: parent.Dir, Commit: parent.Commit, TreeHash: parent.Tree, Tag: "v0.23.0",
			Components: []string{"nvke-controller", "nvkectl-module-tags"}},
		{Repo: parent.Dir, Commit: nodeImages.Commit, TreeHash: nodeImages.Tree, Tag: "v0.23.0",
			Components: []string{"nvke-node-image-amd64", "nvke-node-image"}},
		rel.Sources[1], rel.Sources[2],
	}
	for i := range rel.Outputs {
		rel.Outputs[i].Sources = rel.Sources
	}
	return rel
}

func TestPlanReadsTheLockFilesAtTheNodeImagesCommitWhenTheSourceTreeIsAnother(t *testing.T) {
	// The controller's commit locks kube 1.36.3 and OVN 2.4.2. The node images were built at a later commit of the
	// same repository, which locks 1.36.5 and 2.4.3, and that is what they carry.
	parent := nvkefixture.RepoWith(t, nvkefixture.ToolVersions)
	later := parent.Child(t, map[string][]string{
		"os-image/packages/kubeadm-distro/lock": {"v1.35.3", "v1.36.5"},
		"os-image/packages/cni-ovn/lock":        {"2.4.3"},
	})
	if parent.Commit == later.Commit {
		t.Fatal("the fixture's two commits are the same commit")
	}
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	result, err := Planner{}.Plan(context.Background(), input(t, nodeImagesAtAnotherCommit(t, parent, later), nil))
	if err != nil {
		t.Fatal(err)
	}
	plan := decodePlan(t, result.Plans[0])
	if got := find(t, plan, "cni-ovn"); got.Version != "2.4.3" {
		t.Errorf("cni-ovn = %+v, want 2.4.3 from the node images' commit, not 2.4.2 from the source tree's", got)
	}
	streams := plan.Combinations[0].Streams
	if len(streams) != 2 {
		t.Fatalf("streams = %d, want 2", len(streams))
	}
	for _, stream := range streams {
		var kube string
		for _, dependency := range stream.Dependencies {
			if dependency.Name == "kube" {
				kube = dependency.Version
			}
		}
		if kube != "1.36.5" {
			t.Errorf("%s kube = %q, want 1.36.5 from the node images' commit, not 1.36.3 from the source tree's", stream.Name, kube)
		}
	}
	// The tool versions are still those of the source tree's own commit, and nothing is left behind.
	if got := find(t, plan, "kind"); got.Version != "v0.31.0" {
		t.Errorf("kind = %+v, want v0.31.0 from the source tree", got)
	}
	if left, _ := os.ReadDir(scratch); len(left) != 0 {
		t.Fatalf("planning left %v behind", left)
	}
}

func TestANodeImageCommitTheTreeCannotGainFailsClosed(t *testing.T) {
	parent := nvkefixture.RepoWith(t, nvkefixture.ToolVersions)
	later := parent.Child(t, map[string][]string{"os-image/packages/kubeadm-distro/lock": {"v1.36.5"}})
	for _, test := range []struct {
		name   string
		commit string
		tree   string
		code   e.Code
	}{
		{"a commit the repository does not hold", strings.Repeat("9", 40), later.Tree, e.CodeFetchFailed},
		{"a tree hash that is not the commit's", later.Commit, parent.Tree, e.CodeFetchFailed},
		{"no tree hash recorded", later.Commit, "", e.CodeProvenanceMissing},
	} {
		t.Run(test.name, func(t *testing.T) {
			rel := nodeImagesAtAnotherCommit(t, parent, later)
			rel.Sources[1].Commit, rel.Sources[1].TreeHash = test.commit, test.tree
			scratch := t.TempDir()
			t.Setenv("TMPDIR", scratch)
			result, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
			if err == nil || codeOf(t, err) != test.code {
				t.Fatalf("err = %v, want code %s", err, test.code)
			}
			if len(result.Targets) != 0 {
				t.Fatalf("a failure returned targets: %+v", result)
			}
			if left, _ := os.ReadDir(scratch); len(left) != 0 {
				t.Fatalf("a failed fetch left %v behind", left)
			}
		})
	}
}

func TestAWhitespaceSuiteIsRefused(t *testing.T) {
	in := input(t, release(t), nil)
	in.Config = plannersWith(t, map[string]any{"suite": "  "})
	_, err := Planner{}.Plan(context.Background(), in)
	if err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want a usage error", err)
	}
}

func TestAServedURLWithNoReleaseDigestIsRecordedAsAnOverride(t *testing.T) {
	served := "https://boot.example.test/qcow-imager.efi"
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "os-image-bootloader-amd64=" + served}))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range result.Targets {
		got := target.Inputs.Components["os-image-bootloader-amd64"]
		if got.URL != served || got.Origin != validationplan.OriginOverride || got.PayloadDigest != "" || got.Reference != "" {
			t.Errorf("target %s bootloader = %+v, want the typed URL recorded as an override", target.ID, got)
		}
	}
}

func TestARegistryThatNamesAnotherStrategyIsRefused(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"a strategy outside the set": func(s string) string {
			return strings.Replace(s, "{strategy: makeVar, with: {var: KIND_VERSION}}", "{strategy: aptPackage, with: {package: kind}}", 1)
		},
		"a makeVar that names a file": func(s string) string {
			return strings.Replace(s, "{strategy: makeVar, with: {var: KIND_VERSION}}", "{strategy: makeVar, with: {var: KIND_VERSION, path: ../outside.mk}}", 1)
		},
		"a location strategy outside the set": func(s string) string {
			return strings.Replace(s, "location: {strategy: url, with: {source: artifact-cdn}}", "location: {strategy: releaseAsset, with: {repo: example}}", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := input(t, release(t), nil)
			in.Config = plannersEdited(t, "registry.yaml", edit)
			result, err := Planner{}.Plan(context.Background(), in)
			if err == nil || codeOf(t, err) != e.CodeInvalidCatalog {
				t.Fatalf("err = %v, want a refusal of the registry", err)
			}
			if strings.Contains(name, "location") && !strings.Contains(err.Error(), "resolves its location with") {
				t.Fatalf("err = %v, want the planner's own refusal of the location strategy", err)
			}
			if len(result.Targets) != 0 {
				t.Fatalf("a refusal returned targets: %+v", result)
			}
		})
	}
}

func TestATestOriginComponentTheStreamDoesNotUseIsRefused(t *testing.T) {
	in := input(t, release(t), nil)
	in.Config = plannersWith(t, map[string]any{"testOrigin": map[string]any{"fromInput": "unusedentry"}})
	registry := filepath.Join(filepath.Dir(in.Config), "registry.yaml")
	raw, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	extra := "\n    - {name: unusedentry, resolve: {version: {strategy: nvkrReleaseVersion, with: {output: nvke-controller}}}}\n"
	if err := os.WriteFile(registry, append(raw, extra...), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := Planner{}.Plan(context.Background(), in)
	if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "no component") {
		t.Fatalf("err = %v, want a refusal, since the stream takes nothing from that entry", err)
	}
	if len(result.Targets) != 0 {
		t.Fatalf("a refusal returned targets: %+v", result)
	}
}

func TestACommitMismatchNamesNoCredentials(t *testing.T) {
	rel := release(t)
	for i := range rel.Outputs {
		if rel.Outputs[i].Name != "nvke-node-image-arm64" {
			continue
		}
		moved := append([]validationplan.BuiltSource(nil), rel.Outputs[i].Sources...)
		moved[0].Repo = "https://user:hunter2@git.example.test/nvke"
		moved[0].Commit = strings.Repeat("9", 40)
		rel.Outputs[i].Sources = moved
	}
	_, err := Planner{}.Plan(context.Background(), input(t, rel, nil))
	if err == nil || codeOf(t, err) != e.CodeAmbiguous {
		t.Fatalf("err = %v, want an ambiguity refusal", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("the error prints a credential: %v", err)
	}
}

func TestATestOriginComponentSuppliedForTheRunIsRefused(t *testing.T) {
	for _, origin := range []string{
		validationplan.OriginRelease,
		validationplan.OriginDeclared,
		validationplan.OriginResolved,
		validationplan.OriginOverride,
	} {
		t.Run(origin, func(t *testing.T) {
			err := checkTestOriginComponent("forge-a", "controller", validationplan.Component{Origin: origin})
			if origin != validationplan.OriginOverride {
				if err != nil {
					t.Fatalf("origin %s was refused: %v", origin, err)
				}
				return
			}
			if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "supplied for this run") {
				t.Fatalf("err = %v, want a usage refusal naming a value supplied for this run", err)
			}
		})
	}
}

// childFlag starts the child on its command line, for a test that runs it with
// the closed environment a real child gets and so cannot pass a variable.
var childFlag = flag.Bool("nvkr.child", false, "run as the child process of the planner tests")

// TestPlannerServesAChild is the child process of the test below. It is not a
// test when the variable is unset.
func TestPlannerServesAChild(t *testing.T) {
	if os.Getenv("NVKR_NVKEQUALIFY_CHILD") == "" && !*childFlag {
		t.Skip("runs only as a child process")
	}
	// The same steps as the command a real child runs: the Git variables leave
	// the process, and the planner is given them for source import alone.
	environment := validationplan.DetachGitEnvironment()
	if err := validationplan.ServeChild(context.Background(), os.Stdin, os.Stdout, map[string]validationplan.Planner{Name: Planner{SourceEnvironment: environment}}); err != nil {
		fmt.Fprint(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

func TestPlanThroughAChildProcessMatchesPlanInProcess(t *testing.T) {
	in := input(t, release(t), nil)
	// The child runs in its own directory, so it is given an absolute path.
	in.Config = absolute(t, in.Config)
	want, err := Planner{}.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	child := validationplan.Child{
		Name:    Name,
		Command: []string{os.Args[0], "-test.run=^TestPlannerServesAChild$"},
		Timeout: 2 * time.Minute,
		Local:   Planner{},
		Env:     append(validationplan.ChildEnvironment(os.Environ()), "NVKR_NVKEQUALIFY_CHILD=1"),
	}
	got, err := child.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("the child's plan differs from the in-process plan\nchild:      %.400s\nin process: %.400s", gotJSON, wantJSON)
	}
	if len(got.Targets) == 0 || got.Targets[0].Source.PlannerPlanDigest == "" {
		t.Fatalf("the child returned no targets or no planner plan digest: %+v", got.Targets)
	}
	// An error the planner raises keeps its code across the boundary.
	// It is the same input with one value supplied for the component the tests
	// come from, which the planner refuses.
	refused := in
	refused.Vars = map[string]string{VarOverrides: "controller=v1.0.0"}
	_, err = child.Plan(context.Background(), refused)
	if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "cannot be overridden") {
		t.Fatalf("err = %v, want the override refusal", err)
	}
}

func TestAdmitChecksThePlannersOwnFilesBeforeAnyRelease(t *testing.T) {
	root := filepath.Dir(authoredConfig)
	if err := (Planner{}).Admit(root, authoredConfig, nil); err != nil {
		t.Fatalf("the shipped inputs were refused: %v", err)
	}
	broken := func(t *testing.T, edit func(dir string)) (string, string) {
		t.Helper()
		config := plannersWith(t, nil)
		dir := filepath.Dir(config)
		edit(dir)
		return dir, config
	}
	tests := []struct {
		name string
		do   func(t *testing.T) error
		want e.Code
	}{
		{"a document the configuration names is missing", func(t *testing.T) error {
			dir, config := broken(t, func(dir string) {
				if err := os.Remove(filepath.Join(dir, "registry.yaml")); err != nil {
					t.Fatal(err)
				}
			})
			return Planner{}.Admit(dir, config, nil)
		}, e.CodeUsage},
		{"a document that is not a registry", func(t *testing.T) error {
			dir, config := broken(t, func(dir string) {
				if err := os.WriteFile(filepath.Join(dir, "registry.yaml"), []byte("not: [a registry"), 0o644); err != nil {
					t.Fatal(err)
				}
			})
			return Planner{}.Admit(dir, config, nil)
		}, e.CodeUsage},
		{"a document that is not a subject", func(t *testing.T) error {
			dir, config := broken(t, func(dir string) {
				if err := os.WriteFile(filepath.Join(dir, "subject.yaml"), []byte("not: [a subject"), 0o644); err != nil {
					t.Fatal(err)
				}
			})
			return Planner{}.Admit(dir, config, nil)
		}, e.CodeUsage},
		{"a registry that names a strategy outside the admitted set", func(t *testing.T) error {
			config := plannersEdited(t, "registry.yaml", func(s string) string {
				return strings.Replace(s, "{strategy: makeVar, with: {var: KIND_VERSION}}", "{strategy: aptPackage, with: {package: kind}}", 1)
			})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeInvalidCatalog},
		{"a scope the policy does not define", func(t *testing.T) error {
			config := plannersWith(t, map[string]any{"scope": "nonesuch"})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeUsage},
		{"a subject the subject file does not describe", func(t *testing.T) error {
			config := plannersWith(t, map[string]any{"subject": "another"})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeUsage},
		{"a value for a name the subject does not list", func(t *testing.T) error {
			return Planner{}.Admit(root, authoredConfig, map[string]string{VarOverrides: "nonesuch=1.0"})
		}, e.CodeUsage},
		{"a misspelled key in a release strategy", func(t *testing.T) error {
			config := plannersEdited(t, "registry.yaml", func(s string) string {
				return strings.Replace(s, "version:  {strategy: nvkrReleaseVersion,  with: {output: nvkectl}}", "version:  {strategy: nvkrReleaseVersion,  with: {outptu: nvkectl}}", 1)
			})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeInvalidCatalog},
		{"a misspelled key in a location strategy", func(t *testing.T) error {
			config := plannersEdited(t, "registry.yaml", func(s string) string {
				return strings.Replace(s, "location: {strategy: nvkrReleaseLocation, with: {output: nvkectl, platform: linux/amd64}}", "location: {strategy: nvkrReleaseLocation, with: {output: nvkectl, vesion: x}}", 1)
			})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeInvalidCatalog},
		{"a source for the tests that takes nothing from the release", func(t *testing.T) error {
			config := plannersWith(t, map[string]any{"testOrigin": map[string]any{"fromInput": "kind"}})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeUsage},
		{"a source for the tree that the registry does not have", func(t *testing.T) error {
			config := plannersWith(t, map[string]any{"sourceTree": map[string]any{"fromInput": "nonesuch"}})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeUsage},
		{"a document that holds an expansion", func(t *testing.T) error {
			// With the variable set, NVKE's loader would expand it and accept the
			// document, so only the planner's own refusal fails this row.
			t.Setenv("NVKR_SOURCE_TOKEN", "set-in-this-process")
			config := plannersEdited(t, "registry.yaml", func(s string) string {
				return strings.Replace(s, "# SPDX-License-Identifier: Apache-2.0", "# SPDX-License-Identifier: Apache-2.0\n# ${NVKR_SOURCE_TOKEN}", 1)
			})
			return Planner{}.Admit(filepath.Dir(config), config, nil)
		}, e.CodeUsage},
		{"a variable the planner does not take", func(t *testing.T) error {
			return Planner{}.Admit(root, authoredConfig, map[string]string{"nvke-root": "/tmp"})
		}, e.CodeUsage},
		{"a configuration outside the planners directory", func(t *testing.T) error {
			return Planner{}.Admit(root, filepath.Join(t.TempDir(), "planner.json"), nil)
		}, e.CodeUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.do(t)
			if err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
		})
	}
}

// The registry's default component is needed only by a selection that takes the
// default, so a registry that names its source component otherwise needs no
// entry called controller.
func TestAdmitNeedsTheDefaultComponentOnlyWhereASelectionTakesIt(t *testing.T) {
	rename := func(s string) string {
		return strings.Replace(s, "    - name: controller\n", "    - name: controller-alt\n", 1)
	}
	alt := map[string]any{"fromInput": "controller-alt"}
	config := plannersEdited(t, "registry.yaml", rename)
	if err := (Planner{}).Admit(filepath.Dir(config), config, nil); err == nil || codeOf(t, err) != e.CodeUsage {
		t.Errorf("a selection that takes the default of a registry without it: err = %v, want a usage error", err)
	}
	for name, selection := range map[string]map[string]any{
		"the tree and the tests named":     {"sourceTree": alt, "testOrigin": alt},
		"the tree named, no testOrigin":    {"sourceTree": alt},
		"the tests named, the tree is not": {"testOrigin": alt},
	} {
		config := plannersWith(t, selection)
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(config), "registry.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(config), "registry.yaml"), []byte(rename(string(raw))), 0o644); err != nil {
			t.Fatal(err)
		}
		err = Planner{}.Admit(filepath.Dir(config), config, nil)
		if name == "the tree and the tests named" && err != nil {
			t.Errorf("%s: err = %v, want admission", name, err)
		}
		if name != "the tree and the tests named" && (err == nil || codeOf(t, err) != e.CodeUsage) {
			t.Errorf("%s: err = %v, want a usage error for the default that remains", name, err)
		}
	}
}

// A configuration that names the tests' source for every stream the policy
// declares never takes the default, so the registry needs no entry for it.
func TestAdmitNeedsNoDefaultWhenEveryStreamNamesItsOrigin(t *testing.T) {
	alt := map[string]any{"fromInput": "controller-alt"}
	streams := map[string]any{}
	policy, err := qualification.LoadPolicy(filepath.Join(filepath.Dir(authoredConfig), "policy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range policy.Spec.Streams {
		streams[s.Name] = map[string]any{"testOrigin": alt}
	}
	config := plannersWith(t, map[string]any{"sourceTree": alt, "streams": streams})
	dir := filepath.Dir(config)
	raw, err := os.ReadFile(filepath.Join(dir, "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	renamed := strings.Replace(string(raw), "    - name: controller\n", "    - name: controller-alt\n", 1)
	if renamed == string(raw) {
		t.Fatal("the registry has no controller entry to rename")
	}
	if err := os.WriteFile(filepath.Join(dir, "registry.yaml"), []byte(renamed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (Planner{}).Admit(dir, config, nil); err != nil {
		t.Errorf("every stream names its origin, and admission asked for the default: %v", err)
	}
	// One stream left to the default brings the requirement back.
	delete(streams, policy.Spec.Streams[0].Name)
	config = plannersWith(t, map[string]any{"sourceTree": alt, "streams": streams})
	if err := os.WriteFile(filepath.Join(filepath.Dir(config), "registry.yaml"), []byte(renamed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (Planner{}).Admit(filepath.Dir(config), config, nil); err == nil {
		t.Error("a stream left to the default was admitted by a registry without it")
	}
}

// An image index can bind one component at different revisions in its platform
// children. Tests are checked out from one source, so children at different
// commits name no single source, and children at one commit name that one.
func TestAComponentBuiltAtDifferentCommitsPerPlatformNamesNoSingleSource(t *testing.T) {
	tree := strings.Repeat("e", 40)
	source := func(platform, commit string) validationplan.BuiltSource {
		return validationplan.BuiltSource{Platform: platform, Repo: "https://example.test/nvke", Tag: "v1.0.0", Commit: strings.Repeat(commit, 40), TreeHash: tree, Components: []string{"svc"}}
	}
	output := func(sources ...validationplan.BuiltSource) validationplan.Output {
		return validationplan.Output{Name: "index", Components: []string{"svc"}, Sources: sources}
	}
	got, err := singleSource(output(source("linux/amd64", "1"), source("linux/arm64", "1")), []string{"svc"})
	if err != nil || got.Commit != strings.Repeat("1", 40) {
		t.Fatalf("one commit across platforms: %+v, %v, want that one source", got, err)
	}
	_, err = singleSource(output(source("linux/amd64", "1"), source("linux/arm64", "2")), []string{"svc"})
	if err == nil || codeOf(t, err) != e.CodeAmbiguous {
		t.Fatalf("two commits across platforms: err = %v, want an ambiguity error", err)
	}
}

// A real release records the NVKE repository as "https://github.com/dsx-ai-factory/nvke"
// for some outputs and with a ".git" suffix for others, at one commit. The two
// spellings name one repository, so they are one source, while another
// repository at the same commit is still another source.
func TestEquivalentRepositorySpellingsAreOneSource(t *testing.T) {
	commit := strings.Repeat("2", 40)
	source := func(repo string) validationplan.BuiltSource {
		return validationplan.BuiltSource{Platform: "linux/amd64", Repo: repo, Tag: "v1.0.0", Commit: commit, TreeHash: strings.Repeat("e", 40), Components: []string{"svc"}}
	}
	plain, suffixed := "https://github.com/dsx-ai-factory/nvke", "https://github.com/dsx-ai-factory/nvke.git"
	output := validationplan.Output{Name: "index", Components: []string{"svc"}, Sources: []validationplan.BuiltSource{source(plain), source(suffixed)}}

	if _, err := singleSource(output, []string{"svc"}); err != nil {
		t.Fatalf("one repository in two spellings: %v, want one source", err)
	}
	if _, err := (sourceRefResolver{sources: output.Sources, component: "svc"}).Resolve(map[string]string{}); err != nil {
		t.Fatalf("resolver, one repository in two spellings: %v, want one ref", err)
	}

	other := validationplan.Output{Name: "index", Components: []string{"svc"}, Sources: []validationplan.BuiltSource{source(plain), source("https://github.com/someone-else/nvke")}}
	if _, err := singleSource(other, []string{"svc"}); err == nil || codeOf(t, err) != e.CodeAmbiguous {
		t.Fatalf("two repositories at one commit: err = %v, want an ambiguity error", err)
	}
	if _, err := (sourceRefResolver{sources: other.Sources, component: "svc"}).Resolve(map[string]string{}); err == nil {
		t.Fatal("resolver, two repositories at one commit: want an error")
	}

	reg := &qualification.Registry{}
	reg.Spec.Components = []qualification.Component{{Name: "svc", Resolve: qualification.Resolve{Version: &qualification.Rule{Strategy: StrategySourceRef, With: map[string]string{withOutput: "index", withComponent: "svc"}}}}}
	rel := validationplan.Release{Outputs: []validationplan.Output{output}}
	if extra, err := checkLockCommits(reg, rel, source(suffixed)); err != nil || len(extra) != 0 {
		t.Fatalf("tree and output in two spellings: extra = %v, err = %v, want agreement and nothing to fetch", extra, err)
	}
	if _, err := checkLockCommits(reg, rel, source("https://github.com/someone-else/nvke")); err == nil || codeOf(t, err) != e.CodeAmbiguous {
		t.Fatalf("tree from another repository: err = %v, want an ambiguity error", err)
	}
}

func TestRepoKey(t *testing.T) {
	same := [][2]string{
		{"https://github.com/o/r", "https://github.com/o/r.git"},
		{"HTTPS://GitHub.com/o/r/", "https://github.com/o/r.git"},
		{"https://user:pw@github.com/o/r.git", "https://github.com/o/r"},
	}
	for _, c := range same {
		if repoKey(c[0]) != repoKey(c[1]) {
			t.Errorf("repoKey(%q) = %q, repoKey(%q) = %q, want equal", c[0], repoKey(c[0]), c[1], repoKey(c[1]))
		}
	}
	if repoKey("https://github.com/o/r") == repoKey("https://github.com/o/R") {
		t.Error("the path is case-sensitive, so these name different repositories")
	}
	if repoKey("/tmp/a") == repoKey("/tmp/a.git") {
		t.Error("a local path is compared as written")
	}
}

// NVKE's Git commands read the process environment, and Git honors GIT_DIR and
// its relatives ahead of the directory a command runs in. A planner in a child
// reads the verified tree whatever Git variables its caller had, and whatever
// Git variable it was handed, so the plan is the one the release's source gives.
func TestAPlanThroughAChildIgnoresGitVariablesThatPointElsewhere(t *testing.T) {
	in := input(t, release(t), nil)
	// The child runs in its own directory, so it is given an absolute path.
	in.Config = absolute(t, in.Config)
	want, err := Planner{}.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", other).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	elsewhere := filepath.Join(other, ".git")
	wantJSON, _ := json.Marshal(want)

	child := func(extra ...string) validationplan.Child {
		return validationplan.Child{
			Name:    Name,
			Command: []string{os.Args[0], "-test.run=^TestPlannerServesAChild$"},
			Timeout: 2 * time.Minute,
			Local:   Planner{},
			Env:     append(validationplan.ChildEnvironment(os.Environ()), append([]string{"NVKR_NVKEQUALIFY_CHILD=1"}, extra...)...),
		}
	}
	t.Run("a Git variable in the caller's environment", func(t *testing.T) {
		t.Setenv("GIT_DIR", elsewhere)
		// No environment is given, so the child gets the default closed one.
		withCaller := validationplan.Child{
			Name:    Name,
			Command: []string{os.Args[0], "-test.run=^TestPlannerServesAChild$", "-nvkr.child"},
			Timeout: 2 * time.Minute,
			Local:   Planner{},
		}
		got, err := withCaller.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if gotJSON, _ := json.Marshal(got); string(gotJSON) != string(wantJSON) {
			t.Fatalf("the plan changed with GIT_DIR set in the caller\nchild:      %.300s\nin process: %.300s", gotJSON, wantJSON)
		}
	})
	t.Run("a Git variable handed to the child", func(t *testing.T) {
		got, err := child("GIT_DIR="+elsewhere, "GIT_OBJECT_DIRECTORY="+filepath.Join(elsewhere, "objects")).Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if gotJSON, _ := json.Marshal(got); string(gotJSON) != string(wantJSON) {
			t.Fatalf("the plan changed with GIT_DIR handed to the child\nchild:      %.300s\nin process: %.300s", gotJSON, wantJSON)
		}
	})
}

// A component that names an output the release does not have is an error that
// is reported, and not a component that quietly has no identity.
func TestReleaseIdentitiesReportsAnOutputTheReleaseLacks(t *testing.T) {
	registry, err := qualification.LoadRegistry(filepath.Join(filepath.Dir(authoredConfig), "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	whole := release(t)
	identities, err := releaseIdentities(registry, whole)
	if err != nil || len(identities) == 0 {
		t.Fatalf("a release with every output: %d identities, %v", len(identities), err)
	}
	missing := whole
	missing.Outputs = nil
	for _, o := range whole.Outputs {
		if o.Name != "nvke-controller" {
			missing.Outputs = append(missing.Outputs, o)
		}
	}
	got, err := releaseIdentities(registry, missing)
	if err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("identities = %v, err = %v, want a usage error for the missing output", got, err)
	}
}

// A served copy of an image is refused by the resolver itself, with its own
// message and without echoing the value. The plan's own URL check refuses some of
// the same shapes later with the same code, so the code alone would not show that
// the resolver's check is still there.
func TestTheResolverRefusesAServedImageThatIsNotAnHTTPSObjectURL(t *testing.T) {
	for name, served := range map[string]string{
		"http":        "http://images.example.test/a.qcow2",
		"credentials": "https://user:hunter2@images.example.test/a.qcow2",
		"a query":     "https://images.example.test/a.qcow2?sig=hunter2",
		"a fragment":  "https://images.example.test/a.qcow2#hunter2",
		"no host":     "https:///a.qcow2",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Planner{}.Plan(context.Background(), input(t, release(t), map[string]string{VarOverrides: "os-image-amd64=" + served}))
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("err = %v, want a usage error", err)
			}
			if !strings.Contains(err.Error(), "a location override for nvke-node-image-amd64 must be an https URL") {
				t.Fatalf("err = %v, want the resolver's own refusal", err)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("err = %v, echoes the rejected value", err)
			}
		})
	}
}

// Two records of one commit under different tags name no single source, whatever
// order they are recorded in, because either tag could be the one the plan holds.
func TestOneCommitUnderTwoTagsNamesNoSingleSource(t *testing.T) {
	commit := strings.Repeat("2", 40)
	record := func(tag string) validationplan.BuiltSource {
		return validationplan.BuiltSource{Platform: "linux/amd64", Repo: "https://example.test/nvke", Tag: tag, Commit: commit, TreeHash: strings.Repeat("e", 40), Components: []string{"svc"}}
	}
	for name, sources := range map[string][]validationplan.BuiltSource{
		"one order":   {record("cli/v0.23.0"), record("os-image/v0.5.0")},
		"other order": {record("os-image/v0.5.0"), record("cli/v0.23.0")},
	} {
		t.Run(name, func(t *testing.T) {
			output := validationplan.Output{Name: "index", Components: []string{"svc"}, Sources: sources}
			if _, err := singleSource(output, []string{"svc"}); err == nil || codeOf(t, err) != e.CodeAmbiguous {
				t.Errorf("singleSource: err = %v, want an ambiguity error", err)
			}
			if _, err := (sourceRefResolver{sources: sources, component: "svc"}).Resolve(map[string]string{}); err == nil {
				t.Error("the source ref resolver took one of two tags")
			}
		})
	}
}

// A plan holds the repository a test origin names, so a credential in the
// release's record of it never reaches the plan.
func TestATestOriginNamesNoCredentials(t *testing.T) {
	rel := release(t)
	setRepo(&rel, "https://user:token@example.test/nvke.git")
	origin, err := testOrigin(planRegistry(t), rel, "controller")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(origin.Repo, "token") || strings.Contains(origin.Repo, "@") {
		t.Fatalf("test origin repo = %q, want no credentials", origin.Repo)
	}
}

func TestTheCDNPathRefusesDotAndEncodedSegments(t *testing.T) {
	output := validationplan.Output{Name: "image", PayloadDigest: "sha256:" + strings.Repeat("a", 64)}
	for path, ok := range map[string]bool{
		"nvkr-packages/os-image": true,
		"../../other":            false,
		"a/./b":                  false,
		"%2e%2e/x":               false,
		"a/%2E%2e/b":             false,
		"a%2Fb":                  false,
		"a//b":                   false,
	} {
		_, err := cdnURL(locationConfig{base: "https://cdn.example.test", path: path}, output)
		if (err == nil) != ok {
			t.Errorf("path %q: err = %v, want accepted = %v", path, err, ok)
		}
	}
}

// A failed import reports what Git said, bounded and with the credentials of any
// URL in it removed, and keeps the code it failed with.
func TestAFailedImportReportsWhyWithoutCredentials(t *testing.T) {
	cause := e.New(e.CodeFetchFailed, "importing diagnostic source: exit status 128")
	got := withGitOutput(cause, "fatal: unable to access 'https://user:s3cret@example.test/nvke.git/': Could not resolve host")
	if !strings.Contains(got.Error(), "Could not resolve host") || strings.Contains(got.Error(), "s3cret") || strings.Contains(got.Error(), "user:") {
		t.Errorf("error = %v, want Git's reason with no credential", got)
	}
	for _, url := range []string{"https://user:pa/ss@example.test/nvke.git", "https://user:p@ss@example.test/nvke.git"} {
		got := withGitOutput(cause, "fatal: unable to access '"+url+"': Could not resolve host")
		if strings.Contains(got.Error(), "pa/ss") || strings.Contains(got.Error(), "ss@") || !strings.Contains(got.Error(), "example.test/nvke.git") {
			t.Errorf("error = %v, want the host kept and the password removed from %s", got, url)
		}
	}
	if codeOf(t, got) != e.CodeFetchFailed || strings.Count(got.Error(), "[NVKR-E-FETCH-FAILED]") != 1 {
		t.Errorf("error = %v, want the code once", got)
	}
	if withGitOutput(cause, "") != error(cause) {
		t.Error("with nothing from Git, the error is unchanged")
	}
	var w boundedWriter
	w.limit = 8
	if n, err := w.Write([]byte("0123456789abcdef")); n != 16 || err != nil || w.String() != "01234567" {
		t.Errorf("bounded writer kept %q (n=%d, err=%v), want 8 bytes and a full write", w.String(), n, err)
	}

	// A cut that ends inside a password leaves no @ for the redaction to find.
	const failure = "fatal: unable to access 'https://user:s3cretpassword@example.test/nvke.git/': Could not resolve host"
	for cut := len("fatal: unable to access 'https://user:"); cut < len("fatal: unable to access 'https://user:s3cretpassword@"); cut++ {
		w := boundedWriter{limit: cut}
		_, _ = w.Write([]byte(failure))
		if got := withGitOutput(cause, w.String()).Error(); strings.Contains(got, "s3cr") || strings.Contains(got, "user:") {
			t.Errorf("a cut after %d bytes left a credential: %v", cut, got)
		}
	}

	missing := release(t)
	setRepo(&missing, filepath.Join(t.TempDir(), "absent"))
	_, err := Planner{}.Plan(context.Background(), input(t, missing, nil))
	if err == nil || !strings.Contains(err.Error(), "git reported") {
		t.Fatalf("err = %v, want the import's failure to say what Git reported", err)
	}
}

// setRepo records every source of the release at repo.
func setRepo(rel *validationplan.Release, repo string) {
	for i := range rel.Sources {
		rel.Sources[i].Repo = repo
	}
	for i := range rel.Outputs {
		sources := append([]validationplan.BuiltSource(nil), rel.Outputs[i].Sources...)
		for j := range sources {
			sources[j].Repo = repo
		}
		rel.Outputs[i].Sources = sources
	}
}

func planRegistry(t *testing.T) *qualification.Registry {
	t.Helper()
	registry, err := qualification.LoadRegistry(filepath.Join(filepath.Dir(authoredConfig), "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

// A URL a person supplies for an output the release holds no payload digest for
// is unauthenticated, so the plan records it as an override and pairs it with
// none of the release's identity for that output.
func TestAnOverrideCarriesNoReleaseIdentity(t *testing.T) {
	rel := release(t)
	for i := range rel.Outputs {
		if rel.Outputs[i].Name == "nvke-node-image-amd64" {
			rel.Outputs[i].PayloadDigest = ""
		}
	}
	in := input(t, rel, map[string]string{VarOverrides: "os-image-amd64=https://boot.example.test/image.raw"})
	in.Config = plannersEdited(t, "registry.yaml", func(s string) string {
		return strings.Replace(s, ", source: artifact-cdn, path: nvkr-packages/os-image}}", "}}", 1)
	})
	result, err := Planner{}.Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, target := range result.Targets {
		got, ok := target.Inputs.Components["os-image-amd64"]
		if !ok {
			continue
		}
		seen++
		if got.Origin != validationplan.OriginOverride || got.URL != "https://boot.example.test/image.raw" || got.Reference != "" || got.PayloadDigest != "" || got.Version != "" {
			t.Errorf("target %s os-image-amd64 = %+v, want the typed URL as an override with no reference, digest or version", target.ID, got)
		}
	}
	if seen == 0 {
		t.Fatal("no target lists os-image-amd64")
	}
}

// A plan of this planner's real targets decodes to the plan that was encoded,
// with each target found by its id, so a publisher reads the plan a run carried.
func TestPlanDecodesAsEncoded(t *testing.T) {
	result, err := Planner{}.Plan(context.Background(), input(t, release(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	targets := slices.Clone(result.Targets)
	for i := range targets {
		targets[i].Executor = validationplan.ExecutorNVKEE2EGoTest
	}
	slices.SortFunc(targets, func(a, b validationplan.Target) int { return strings.Compare(a.ID, b.ID) })
	plan := validationplan.Plan{SchemaVersion: validationplan.SchemaVersion, QualificationAuthority: validationplan.AuthorityNone,
		Release: validationplan.ReleaseRef{Reference: releaseReference}, Targets: targets, PlannerPlans: result.Plans}
	raw, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := validationplan.DecodePlan(raw)
	if err != nil {
		t.Fatal(err)
	}
	plan.PlannerPlans = nil
	if !reflect.DeepEqual(decoded, plan) || len(decoded.Targets) == 0 {
		t.Fatalf("decoded %d targets, want the %d encoded", len(decoded.Targets), len(plan.Targets))
	}
	for _, want := range targets {
		if got, ok := decoded.Target(want.ID); !ok || !reflect.DeepEqual(got, want) {
			t.Fatalf("target %s: %+v %v", want.ID, got, ok)
		}
	}
}
