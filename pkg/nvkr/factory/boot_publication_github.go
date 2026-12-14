// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

// BootReaderTokenEnv carries the serving bearer token on boot phase jobs only.
const BootReaderTokenEnv = "NVKR_BOOT_READER_TOKEN"

// BootPublicationSources is the descriptive input of one compiled boot phase.
// Every reference and invocation is an expectation; lifecycle authenticates it
// against signed publications before any copy or completion.
type BootPublicationSources struct {
	Signing  sign.CosignOCIOptions
	Registry delivery.RegistryOptions
	// Outputs maps each selected output to its output-local reference (preparation only).
	Outputs map[string]string
	// Release and Invocation describe the aggregate (final phase only).
	Release, Invocation string
	// Preparation is the preliminary description (final phase only).
	Preparation []byte
	// Record is the path of this phase's single output record.
	Record string
}

// RunGitHubBootPublicationNode uses the normal hosted admission, operation
// accounting and reporting around a lifecycle-owned boot phase callback.
func RunGitHubBootPublicationNode(ctx context.Context, plan *Plan, nodeID string, options GitHubStepOptions, execute func(context.Context, *Plan, Node, GitHubStepOptions) error) error {
	if execute == nil {
		return e.New(e.CodeUsage, "boot publication requires its lifecycle executor")
	}
	if _, _, err := BootPhaseForNode(plan, nodeID); err != nil {
		return err
	}
	return runGitHubNode(ctx, plan, nodeID, options, execute)
}

// BootPublicationSourcesFor rederives the complete Plan and reads the exact
// planned carriers of one boot phase from the generated workspace.
func BootPublicationSourcesFor(ctx context.Context, workspace string, plan *Plan, nodeID string) (BootPublicationSources, error) {
	if err := snapshotContext(ctx); err != nil {
		return BootPublicationSources{}, err
	}
	request, final, err := BootPhaseForNode(plan, nodeID)
	if err != nil {
		return BootPublicationSources{}, err
	}
	local, err := relocateFactoryPlan(plan, workspace)
	if err != nil {
		return BootPublicationSources{}, err
	}
	nodes, artifacts := planIndex(local)
	node := nodes[nodeID]
	if len(node.Outputs) != 1 {
		return BootPublicationSources{}, e.New(e.CodePipelineDrift, "boot phase has no exact output record")
	}
	signing, registry, err := objectSourceOptions(plan, artifacts)
	if err != nil {
		return BootPublicationSources{}, err
	}
	sources := BootPublicationSources{Signing: signing, Registry: registry, Record: artifacts[node.Outputs[0]].Path}
	if !final {
		sources.Outputs = map[string]string{}
		for _, name := range bootSelectedNames(request.Selection) {
			route := outputPublicationRoute(name)
			subject, err := readPublicationSubject(ctx, artifacts["publication/"+route].Path)
			if err != nil {
				return BootPublicationSources{}, err
			}
			if !strings.HasPrefix(subject.Ref, plan.Targets[route].Ref+"@") {
				return BootPublicationSources{}, e.New(e.CodeVerifyFailed, "selected output reference differs from its planned repository")
			}
			sources.Outputs[name] = subject.Ref
		}
		return sources, nil
	}
	subject, err := readPublicationSubject(ctx, artifacts["publication/release"].Path)
	if err != nil {
		return BootPublicationSources{}, err
	}
	if !strings.HasPrefix(subject.Ref, plan.Targets["release"].Ref+"@") {
		return BootPublicationSources{}, e.New(e.CodeVerifyFailed, "boot aggregate differs from its planned repository")
	}
	inspection, err := delivery.InspectMetadata(ctx, artifacts["metadata/release"].Path)
	if err != nil {
		return BootPublicationSources{}, err
	}
	if inspection.RootDigest != subject.Digest || inspection.Root.Release == nil {
		return BootPublicationSources{}, e.New(e.CodeVerifyFailed, "boot aggregate metadata differs from its publication")
	}
	sources.Release, sources.Invocation = subject.Ref, inspection.Root.Release.InvocationID
	sources.Preparation, err = readSmallFactoryFile(ctx, artifacts["boot-preparation/"+request.Destination.Name].Path, "boot preparation description")
	if err != nil {
		return BootPublicationSources{}, err
	}
	return sources, nil
}

// BootInventoryLocator names one destination's committed selective inventory.
// It is a transport locator for consumers to pin, never a selected-artifact
// receipt: independent verification still authenticates every object.
type BootInventoryLocator struct {
	Destination string `json:"destination"`
	Key         string `json:"key"`
	SHA256      string `json:"sha256"`
	MediaType   string `json:"mediaType"`
	Size        int64  `json:"size"`
	VersionID   string `json:"versionId,omitempty"`
	ETag        string `json:"etag,omitempty"`
}

// StoredObject is the provider observation the locator describes.
func (locator BootInventoryLocator) StoredObject() delivery.StoredObject {
	return delivery.StoredObject{Object: delivery.Object{Key: locator.Key, SHA256: locator.SHA256, MediaType: locator.MediaType, Size: locator.Size},
		VersionID: locator.VersionID, ETag: locator.ETag}
}

// Validate checks the locator's own shape: a pinned, size-bounded JSON inventory
// at its content-addressed key. Binding the key to the exact aggregate root belongs
// to HostedBootInventories and independent verification.
func (locator BootInventoryLocator) Validate() error {
	root, name, _ := strings.Cut(strings.TrimPrefix(locator.Key, "boot-publications/"), "/")
	if locator.Destination == "" || !canonical.IsDigest(locator.SHA256) || !canonical.IsDigest("sha256:"+root) ||
		locator.Key != "boot-publications/"+root+"/"+name || name != strings.TrimPrefix(locator.SHA256, "sha256:")+".json" ||
		locator.MediaType != "application/json" || locator.Size <= 0 || locator.Size > delivery.MaxBootInventoryBytes ||
		delivery.ValidateBootPin(locator.StoredObject()) != nil {
		return e.New(e.CodeVerifyFailed, "boot inventory locator is not an exact pinned inventory")
	}
	return nil
}

// HostedBootInventories reads every compiled destination's restored completion
// record, which must name that destination. Callers first require
// provider-observed success of every job and the authenticated aggregate; a
// missing, foreign or relabeled record fails the Run.
func HostedBootInventories(ctx context.Context, workspace string, plan *Plan) ([]BootInventoryLocator, error) {
	if err := snapshotContext(ctx); err != nil {
		return nil, err
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if plan.BootPublication == nil {
		return nil, nil
	}
	local, err := relocateFactoryPlan(plan, workspace)
	if err != nil {
		return nil, err
	}
	_, artifacts := planIndex(local)
	subject, err := readPublicationSubject(ctx, artifacts["publication/release"].Path)
	if err != nil {
		return nil, err
	}
	var locators []BootInventoryLocator
	for _, bounds := range plan.BootPublication.Destinations {
		raw, err := readSmallFactoryFile(ctx, artifacts["object-publication/"+bounds.Name].Path, "selective boot inventory locator")
		if err != nil {
			return nil, e.Wrap(e.CodeProvenanceMissing, err, "selective boot destination %q has no completion record", bounds.Name)
		}
		var locator BootInventoryLocator
		if err := canonical.UnmarshalExact(raw, &locator); err != nil {
			return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding selective boot inventory locator")
		}
		if locator.Destination != bounds.Name {
			return nil, e.New(e.CodeVerifyFailed, "selective boot completion record for %q names another destination", bounds.Name)
		}
		if err := delivery.ValidateBootInventoryAttempt(subject.Ref, locator.StoredObject()); err != nil {
			return nil, err
		}
		if err := locator.Validate(); err != nil {
			return nil, err
		}
		locators = append(locators, locator)
	}
	return locators, nil
}
