// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestBorrowInternalImageRejectsUnownedCapabilities(t *testing.T) {
	_, plan := internalRuntimePlanFixture(t, "linux/amd64")
	identity, err := plan.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	tool := plan.InternalTools[0]
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"nil context", e.CodeUsage}, {"nil owner", e.CodeUsage}, {"nil Plan", e.CodeUsage},
		{"foreign Plan", e.CodeVerifyFailed}, {"unselected tool", e.CodePipelineDrift},
		{"missing production", e.CodeGateUnmet}, {"closed owner", e.CodeGateUnmet}, {"closing owner", e.CodeGateUnmet},
		{"forged image", e.CodeVerifyFailed}, {"serialized description", e.CodeGateUnmet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := &LocalRunResult{PlanDigest: identity}
			ctx, selected, name := t.Context(), plan, tool.Name
			switch tc.name {
			case "nil context":
				ctx = nil
			case "nil owner":
				owner = nil
			case "nil Plan":
				selected = nil
			case "foreign Plan":
				owner.PlanDigest = "sha256:" + strings.Repeat("f", 64)
			case "unselected tool":
				name = "unselected"
			case "closed owner":
				owner.diskClosed = true
			case "closing owner":
				owner.diskClosing = true
			case "forged image":
				owner.internalImages = map[string]*pipeline.ProducedImage{name: {}}
			case "serialized description":
				owner.DiskRuntimeImages = map[string]pipeline.ProducedImageBinding{name: {BuildDigest: tool.BuildDigest, Component: tool.Component, Platform: tool.Platform}}
				raw, err := canonical.Marshal(owner)
				if err != nil {
					t.Fatal(err)
				}
				var restored LocalRunResult
				if err := canonical.UnmarshalExact(raw, &restored); err != nil {
					t.Fatal(err)
				}
				owner = &restored
			}
			image, err := owner.borrowInternalImage(ctx, selected, name)
			assertFactoryErrorCode(t, err, tc.code)
			if image != nil {
				t.Fatal("unowned runtime escaped admission")
			}
		})
	}
}

func TestOriginalGuestInventoryRejectsSubstitutedOwnership(t *testing.T) {
	plan := diskPublicationPlanFixture(t, "linux/amd64")
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"nil context", e.CodeUsage}, {"nil Plan", e.CodeUsage}, {"nil owner", e.CodeVerifyFailed},
		{"canceled", e.CodeTimeout}, {"foreign Plan", e.CodeVerifyFailed},
		{"foreign output", e.CodeVerifyFailed}, {"foreign Build", e.CodeVerifyFailed}, {"foreign artifact", e.CodeVerifyFailed},
		{"closed owner", e.CodeGateUnmet}, {"missing completion", e.CodeGateUnmet},
		{"described payload", e.CodeGateUnmet}, {"forged Packer receipt", e.CodeGateUnmet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := githubDiskBuildOwner(t, plan)
			ctx, selected, output := t.Context(), plan, plan.LifecycleOutputs[0]
			switch tc.name {
			case "nil context":
				ctx = nil
			case "nil Plan":
				selected = nil
			case "nil owner":
				owner = nil
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "foreign Plan":
				owner.PlanDigest = "sha256:" + strings.Repeat("f", 64)
			case "foreign output":
				output.Name += "-sibling"
			case "foreign Build":
				output.BuildDigest = "sha256:" + strings.Repeat("f", 64)
			case "foreign artifact":
				output.ArtifactID += "-sibling"
			case "closed owner":
				if err := owner.Close(); err != nil {
					t.Fatal(err)
				}
			case "missing completion":
				owner.diskCompletions = nil
			case "forged Packer receipt":
				owner.diskCompletions[0].Payload.content = &pipeline.PackerArtifact{}
			}
			raw, scanner, err := owner.originalGuestInventory(ctx, selected, output)
			assertFactoryErrorCode(t, err, tc.code)
			if raw != nil || scanner != "" {
				t.Fatal("substituted owner yielded guest evidence")
			}
		})
	}
}

func TestGuestInventoryCompletionSelection(t *testing.T) {
	// Distinct opaque placeholders test selection only, never evidence issuance.
	exact, foreign := &pipeline.PackerArtifact{}, &pipeline.PackerArtifact{}
	for _, tc := range []struct {
		name, plan, node string
		want             *pipeline.PackerArtifact
	}{
		{"exact", "plan", "node", exact},
		{"foreign Plan", "other-plan", "node", nil},
		{"foreign node", "plan", "other-node", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			completions := []diskProducerCompletion{
				{PlanDigest: "plan", NodeID: "node", Payload: &diskPayload{content: exact}},
				{PlanDigest: "foreign-plan", NodeID: "node", Payload: &diskPayload{content: foreign}},
				{PlanDigest: "plan", NodeID: "foreign-node", Payload: &diskPayload{content: foreign}},
			}
			if got := selectGuestInventoryCompletion(completions, tc.plan, tc.node); got != tc.want {
				t.Fatalf("selected %p, want %p", got, tc.want)
			}
		})
	}
}
