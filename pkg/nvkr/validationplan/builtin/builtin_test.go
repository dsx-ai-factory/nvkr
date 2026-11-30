// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package builtin

import (
	"context"
	"strings"
	"testing"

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
		{"nvkectl-linux-arm64", "executable", "d"},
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
	return r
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
		plan, err := validationplan.Build(context.Background(), validationplan.Request{
			Release:     rel,
			PlannersDir: shippedPlanners,
			Vars: map[string]map[string]string{nvkequalify.Name: {
				nvkequalify.VarOverrides: "os-image-amd64=https://images.example.test/node-amd64.qcow2",
			}},
		}, Planners())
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
		if target.Source.PlanDigest != plan.PlannerPlans[0].Digest {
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
