// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// The lifecycle aliases are the SDK's public product vocabulary. Compiler
// plans, graphs, inventories, and authority receipts remain behind methods.
type Definition = lifecycle.Definition
type Environment = lifecycle.Environment
type Run = lifecycle.Run
type Artifact = lifecycle.Artifact
type Release = lifecycle.Release
type VerificationPolicy = lifecycle.VerificationPolicy
type DiskEvidenceRequirement = lifecycle.DiskEvidenceRequirement
type ReleaseConsumerOptions = lifecycle.ConsumerOptions
type DefinitionInput = lifecycle.DefinitionInput
type MemberIdentity = lifecycle.MemberIdentity
type MemberReleaseView = lifecycle.MemberReleaseView
type DefinitionPinReport = lifecycle.DefinitionPinReport

const (
	DiskEvidenceGuestInventory = lifecycle.DiskEvidenceGuestInventory
	// DiskEvidenceStrict is retained for the deferred qualified lane. Pipeline
	// consumers must use DiskEvidenceGuestInventory for guest package evidence.
	DiskEvidenceStrict = lifecycle.DiskEvidenceStrict
	// DiskEvidencePackages is a legacy spelling rejected by current policies.
	// Migrate package-inventory requirements to DiskEvidenceGuestInventory.
	DiskEvidencePackages        = lifecycle.DiskEvidencePackages
	DiskEvidenceBuildProvenance = lifecycle.DiskEvidenceBuildProvenance
)

type LocalRunOptions = lifecycle.LocalOptions
type PreparationOptions = lifecycle.PreparationOptions
type PreparedRun = lifecycle.PreparedRun

func (c *Client) LoadDefinition(ctx context.Context, path string) (Definition, error) {
	if err := c.ready(ctx, "definition load"); err != nil {
		return Definition{}, err
	}
	return lifecycle.LoadDefinition(ctx, path)
}

// LoadDefinitionInput admits a plain or composite Definition through the same
// owner as the CLI. A composite's Definition field is its effective Definition.
func (c *Client) LoadDefinitionInput(ctx context.Context, path string) (DefinitionInput, error) {
	if err := c.ready(ctx, "definition load"); err != nil {
		return DefinitionInput{}, err
	}
	return lifecycle.LoadDefinitionInput(ctx, path)
}

// PinDefinition recomputes a composite's member digests; check writes nothing.
func (c *Client) PinDefinition(ctx context.Context, path string, check bool) (DefinitionPinReport, error) {
	if err := c.ready(ctx, "definition pin"); err != nil {
		return DefinitionPinReport{}, err
	}
	return lifecycle.PinDefinition(ctx, path, check)
}

func (c *Client) LoadEnvironment(ctx context.Context, path string) (Environment, error) {
	if err := c.ready(ctx, "environment load"); err != nil {
		return Environment{}, err
	}
	return lifecycle.LoadEnvironment(ctx, path)
}

// PrepareLifecycleRun resolves and freezes one new attempt without exposing its
// generated compiler plan to the caller. Set preparation.DryRun for previews;
// source-dependent authentication then refuses before acquisition.
func (c *Client) PrepareLifecycleRun(ctx context.Context, definitionPath, environmentPath, generatorVersion, attempt string, preparation PreparationOptions) (*PreparedRun, error) {
	if err := c.ready(ctx, "lifecycle run preparation"); err != nil {
		return nil, err
	}
	return lifecycle.PrepareFiles(ctx, definitionPath, environmentPath, generatorVersion, attempt, preparation)
}

func (c *Client) ExecuteLifecycleRun(ctx context.Context, prepared *PreparedRun, options LocalRunOptions) (*Run, error) {
	if err := c.ready(ctx, "lifecycle run execution"); err != nil {
		return nil, err
	}
	if options.Runtime == "" {
		options.Runtime = c.runtime
	}
	return lifecycle.ExecuteLocal(ctx, prepared, options)
}

// GenerateLifecycleRun renders or checks one hosted run while keeping its
// generated Plan internal. The returned digest identifies that exact plan.
func (c *Client) GenerateLifecycleRun(ctx context.Context, definitionPath, environmentPath, generatorVersion, engine, root string, check bool) (string, error) {
	if err := c.ready(ctx, "lifecycle run generation"); err != nil {
		return "", err
	}
	return lifecycle.GenerateFiles(ctx, definitionPath, environmentPath, generatorVersion, engine, root, check)
}

func (c *Client) VerifyRelease(ctx context.Context, reference string, policy VerificationPolicy) (*lifecycle.VerifiedRelease, error) {
	if err := c.ready(ctx, "release verification"); err != nil {
		return nil, err
	}
	if c.lifecycleConsumer == nil {
		return nil, e.New(e.CodeEngineCapability, "release verification requires a configured consumer")
	}
	return c.lifecycleConsumer.Verify(ctx, reference, policy)
}

// AuthenticateRelease verifies the signed metadata and evidence closure without
// downloading artifact payloads. The returned capability cannot authorize payload
// export or exact-input verification. Its caller owns the obligation to Close it.
func (c *Client) AuthenticateRelease(ctx context.Context, reference string, policy VerificationPolicy) (*lifecycle.AuthenticatedRelease, error) {
	if err := c.ready(ctx, "release authentication"); err != nil {
		return nil, err
	}
	if c.lifecycleConsumer == nil {
		return nil, e.New(e.CodeEngineCapability, "release authentication requires a configured consumer")
	}
	return c.lifecycleConsumer.Authenticate(ctx, reference, policy)
}
