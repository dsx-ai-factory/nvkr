// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"reflect"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func guestScannerDigest(build BuildPlan, root string) (string, error) {
	for _, node := range build.Graph.Nodes {
		if node.Component != root || node.Kind != ir.KindBuild {
			continue
		}
		if node.Packer == nil || node.Packer.GuestSBOMFile == "" {
			return "", e.New(e.CodeProvenanceMissing, "guest inventory requires its declared Packer report")
		}
		for _, binding := range node.Materials {
			if binding.Binding != node.Packer.GuestScannerBinding {
				continue
			}
			for _, scanner := range build.Graph.Nodes {
				if scanner.ID == binding.Producer && scanner.Kind == ir.KindPull && scanner.ExecutableArchive != nil && scanner.Platform == build.Platform {
					return scanner.Digest, nil
				}
			}
		}
	}
	return "", e.New(e.CodeProvenanceMissing, "guest inventory requires a pinned native scanner executable material")
}

func (owner *LocalRunResult) originalGuestInventory(ctx context.Context, plan *Plan, expected LifecycleOutputPlan) ([]byte, string, error) {
	if ctx == nil || plan == nil {
		return nil, "", e.New(e.CodeUsage, "guest inventory requires its context and Plan")
	}
	if err := ctx.Err(); err != nil {
		return nil, "", e.Wrap(e.CodeTimeout, err, "guest inventory canceled")
	}
	identity, err := plan.IdentityDigest()
	if err != nil {
		return nil, "", err
	}
	if owner == nil || identity != owner.PlanDigest {
		return nil, "", e.New(e.CodeVerifyFailed, "guest inventory belongs to another Run")
	}
	selected := false
	for _, output := range plan.LifecycleOutputs {
		if output.Name == expected.Name && reflect.DeepEqual(output, expected) {
			selected = true
		}
	}
	if !selected {
		return nil, "", e.New(e.CodeVerifyFailed, "guest inventory changes its named output selection")
	}
	release, err := owner.acquireDiskPermit(ctx)
	if err != nil {
		return nil, "", err
	}
	defer release()
	_, artifacts := planIndex(plan)
	root := artifacts[expected.ArtifactID]
	owner.diskMu.Lock()
	closed := owner.diskClosed || owner.diskClosing
	payload := selectGuestInventoryCompletion(owner.diskCompletions, identity, root.Producer)
	owner.diskMu.Unlock()
	if closed || payload == nil {
		return nil, "", e.New(e.CodeGateUnmet, "guest inventory has no original open Packer attempt")
	}
	return readOriginalGuestInventory(ctx, plan, expected, root, payload)
}

// The caller supplies only the selected original Packer capability while holding
// the Run permit. This private seam cannot populate a Run or issue a receipt.
type guestInventorySource interface {
	GuestSBOMContext(context.Context) ([]byte, string, error)
}

func readOriginalGuestInventory(ctx context.Context, plan *Plan, expected LifecycleOutputPlan, root Artifact, payload guestInventorySource) ([]byte, string, error) {
	raw, scanner, err := payload.GuestSBOMContext(ctx)
	if err != nil {
		return nil, "", err
	}
	for _, build := range plan.Builds {
		if build.Name != expected.Name || build.BuildDigest != expected.BuildDigest {
			continue
		}
		want, err := guestScannerDigest(build, root.Component)
		if err != nil {
			return nil, "", err
		}
		if want != scanner {
			return nil, "", e.New(e.CodeVerifyFailed, "guest scanner differs from its pinned material")
		}
		return raw, scanner, nil
	}
	return nil, "", e.New(e.CodePipelineDrift, "guest inventory has no selected Build")
}

// Selection is descriptive; GuestSBOMContext still authenticates the selected
// live Packer capability. The caller holds diskMu while inspecting completions.
func selectGuestInventoryCompletion(completions []diskProducerCompletion, planDigest, nodeID string) *pipeline.PackerArtifact {
	var payload *pipeline.PackerArtifact
	for _, completion := range completions {
		if completion.NodeID == nodeID && completion.PlanDigest == planDigest && completion.Payload != nil {
			payload, _ = completion.Payload.content.(*pipeline.PackerArtifact)
		}
	}
	return payload
}

func validateGuestDiskDocument(plan *Plan, output, component, subject string, bom *sbom.BOM, runtimes ...sbom.RuntimeToolchain) error {
	_, artifacts := planIndex(plan)
	var root Artifact
	for _, binding := range plan.LifecycleOutputs {
		if binding.Name == output {
			root = artifacts[binding.ArtifactID]
		}
	}
	if component != root.Component {
		return validateDiskBuildDocument(plan, output, component, subject, bom, runtimes...)
	}
	if err := sbom.ValidateDiskGuestInventory(bom); err != nil {
		return err
	}
	for _, build := range plan.Builds {
		if build.Name != output {
			continue
		}
		scanner, err := guestScannerDigest(build, component)
		if err != nil {
			return err
		}
		var selected []catalog.NamedComponent
		for _, source := range build.ResolvedComponents {
			if source.Name == component {
				selected = append(selected, source)
			}
		}
		sources, _, err := sbom.PerArtifact(&buildgraph.Resolved{Platform: build.Platform, Components: selected}, build.BuildDigest, map[string]string{component: subject}, runtimes...)
		if err != nil {
			return err
		}
		source := sources[component]
		if source == nil {
			return e.New(e.CodeProvenanceMissing, "guest inventory lacks its source subject")
		}
		expected, err := sbom.WithSourceSubject(bom, source)
		if err != nil {
			return err
		}
		expected.Metadata.Component.Type = "operating-system"
		actual := bom.Metadata.Component
		actual.BOMRef = expected.Metadata.Component.BOMRef
		if !reflect.DeepEqual(actual, expected.Metadata.Component) {
			return e.New(e.CodeVerifyFailed, "guest inventory changes its source or final QCOW2 subject")
		}
		props := map[string]string{}
		for _, p := range bom.Metadata.Props {
			props[p.Name] = p.Value
		}
		if props["nvkr:buildDigest"] != build.BuildDigest || props["nvkr:artifact"] != component || props["nvkr:dependencyScannerDigest"] != scanner {
			return e.New(e.CodeVerifyFailed, "guest inventory changes its Build, component or scanner")
		}
		return nil
	}
	return e.New(e.CodeProvenanceMissing, "guest inventory lacks its selected Build")
}
