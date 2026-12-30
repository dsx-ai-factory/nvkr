// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"slices"
	"sort"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// PublishedSource is a source one output was built from, as the output's own
// SBOM records it. Tag is the exact git tag the pin resolved, module prefix
// included. Platform is the platform of the image-index child the SBOM describes,
// and is empty for an output with no platform children, so an index whose
// children were built from different revisions keeps each one apart. The SBOM is
// bound to the output by the signed root, but it is not verified here beyond that
// binding.
type PublishedSource struct {
	Component string `json:"component"`
	Platform  string `json:"platform,omitempty"`
	Repo      string `json:"repo"`
	Tag       string `json:"tag"`
	Commit    string `json:"commit"`
	TreeHash  string `json:"treeHash"`
}

// PublishedOutput is one output the release's signed metadata lists, which is
// what the producing Run published and not what its Plan declared. Its
// reference and digest are pinned by the verified root, but the output's own
// signature and evidence are not verified here. Reference is the subject a pull
// checks, and the digest inside it is the one a pull compares. Digest is the
// output's release-content identity. It equals the digest in Reference except
// for semantic kinds such as apt-repository, whose Digest is not the manifest
// digest, so a caller pulls by the digest in Reference and never by Digest.
// Platform names a native output; Platforms lists the child platforms of an
// executable or OCI image index in their declared order.
// Components names what the output was built from, and Sources names the
// source each of its from-source components resolved. Sources is sorted by
// component and omits components that were not built from source. PublishedOutput keeps its JSON tags because it is the part of a
// ReleaseBuild a caller may serialize.
type PublishedOutput struct {
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Reference  string            `json:"reference"`
	Digest     string            `json:"digest"`
	Platform   string            `json:"platform,omitempty"`
	Platforms  []string          `json:"platforms,omitempty"`
	Components []string          `json:"components,omitempty"`
	Sources    []PublishedSource `json:"sources,omitempty"`

	// PayloadDigest is the digest of the raw QCOW2 bytes, for a disk output. The
	// signed metadata states it separately from Digest, which identifies the
	// deliverable as published.
	PayloadDigest string `json:"payloadDigest,omitempty"`
}

// ReleaseBuild is what a published release published and what each output was
// built from, both read from the metadata the verified root binds. It is not a
// receipt, so a ReleaseBuild grants no verification, qualification or release
// authority.
type ReleaseBuild struct {
	// Release is the reference the build was read for.
	Release string

	// PlanDigest is the digest of the Plan the signed root states.
	PlanDigest string

	Outputs []PublishedOutput
}

// releaseRootClaims are the facts the release root's signed metadata states.
type releaseRootClaims struct {
	PlanDigest string
	Outputs    []PublishedOutput
}

// authenticateRootFunc verifies the release root under a trust policy and
// returns what its metadata claims.
type authenticateRootFunc func(context.Context, string, VerificationPolicy) (releaseRootClaims, error)

// ReadReleaseBuild reads what a published release published and the sources
// each output was built from, without verifying each output.
//
// It verifies the release root's signature under the policy's producer identity
// and reads the metadata that root binds. The sources come from the per-component
// SBOMs the root binds to each output, so no CI artifact is needed and a release
// can be read for as long as it exists. The check costs one signature
// verification and the metadata pull, where the artifact check verifies every
// output.
//
// A source whose SBOM does not record its repository, tag, commit and tree hash
// fails the read with CodeProvenanceMissing, which is how a release built before
// SBOMs recorded the tag presents.
func ReadReleaseBuild(ctx context.Context, reference, policyPath string, options QualificationRuntimeOptions) (ReleaseBuild, error) {
	policy, consumer, err := prepareQualificationReference(ctx, reference, policyPath, options, refuseTektonPolicy)
	if err != nil {
		return ReleaseBuild{}, err
	}
	return readReleaseBuildWithPolicy(ctx, reference, policy, consumer.authenticateRoot)
}

// refuseTektonPolicy refuses a policy that names no hosted producer workflow. The
// release root is verified against that workflow, so a Tekton policy has nothing
// to verify it against.
func refuseTektonPolicy(policy QualificationPolicy) error {
	if policy.Tekton != nil {
		return e.New(e.CodeEngineCapability, "release build reading verifies a GitHub hosted producer and cannot use a Tekton qualification policy")
	}
	return nil
}

// readReleaseBuildWithPolicy keeps ownership and exact-binding checks in one
// production path. Its private callback cannot issue public authority.
func readReleaseBuildWithPolicy(ctx context.Context, reference string, policy QualificationPolicy,
	authenticateRoot authenticateRootFunc,
) (ReleaseBuild, error) {
	if ctx == nil {
		return ReleaseBuild{}, e.New(e.CodeUsage, "release build reading requires context")
	}
	if err := authenticityContext(ctx); err != nil {
		return ReleaseBuild{}, err
	}
	if err := admitQualificationReference(reference); err != nil {
		return ReleaseBuild{}, err
	}
	if err := policy.Validate(); err != nil {
		return ReleaseBuild{}, err
	}
	if err := refuseTektonPolicy(policy); err != nil {
		return ReleaseBuild{}, err
	}
	if authenticateRoot == nil {
		return ReleaseBuild{}, e.New(e.CodeInternal, "release build dependencies are incomplete")
	}
	claims, err := authenticateRoot(ctx, reference, hostedProducerTrust(policy))
	if err != nil {
		return ReleaseBuild{}, err
	}
	if !canonical.IsDigest(claims.PlanDigest) {
		return ReleaseBuild{}, e.New(e.CodeProvenanceMissing, "authenticated publication root omits its plan digest")
	}
	if err := authenticityContext(ctx); err != nil {
		return ReleaseBuild{}, err
	}
	return ReleaseBuild{Release: reference, PlanDigest: claims.PlanDigest, Outputs: claims.Outputs}, nil
}

// authenticateRoot verifies the release root's signature under policy and reads
// the claims of the metadata it binds. It does not verify any output signature,
// evidence bundle or payload, so its result is not an AuthenticatedRelease and
// cannot stand in for one.
func (consumer *Consumer) authenticateRoot(ctx context.Context, reference string, policy VerificationPolicy) (releaseRootClaims, error) {
	if ctx == nil {
		return releaseRootClaims{}, e.New(e.CodeUsage, "release root authentication requires a context")
	}
	if err := authenticityContext(ctx); err != nil {
		return releaseRootClaims{}, err
	}
	if err := policy.Validate(); err != nil {
		return releaseRootClaims{}, err
	}
	if policy.Lane != LanePipeline || policy.Scope != ScopeAuthenticity {
		return releaseRootClaims{}, e.New(e.CodeEngineCapability, "release root authentication requires pipeline-attested authenticity scope")
	}
	if consumer == nil || (consumer.verifier == nil && consumer.verifierFor == nil) {
		return releaseRootClaims{}, e.New(e.CodeEngineCapability, "release root authentication requires a configured signature adapter")
	}
	if err := consumer.inspection.Registry.Validate(); err != nil {
		return releaseRootClaims{}, err
	}
	verifier := consumer.verifier
	if verifier == nil {
		var err error
		if verifier, err = consumer.verifierFor(policy); err != nil {
			return releaseRootClaims{}, err
		}
	}
	timeout := consumer.inspection.Timeout
	if timeout < 0 {
		return releaseRootClaims{}, e.New(e.CodeUsage, "release root authentication timeout must be positive")
	}
	if timeout == 0 {
		timeout = defaultInspectionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := authenticateReleaseSubject(ctx, verifier, reference, policy); err != nil {
		return releaseRootClaims{}, err
	}
	// A nil evidence callback reads the metadata the verified root binds by
	// digest without verifying each evidence bundle.
	metadata, err := inspectReleaseMetadata(ctx, reference, consumer.inspection, nil)
	if err != nil {
		return releaseRootClaims{}, err
	}
	if err := authenticityContext(ctx); err != nil {
		return releaseRootClaims{}, err
	}
	outputs, err := rootOutputs(metadata.Outputs, metadata.Evidence)
	if err != nil {
		return releaseRootClaims{}, err
	}
	return releaseRootClaims{PlanDigest: metadata.Metadata.PlanDigest, Outputs: outputs}, nil
}

// rootOutputs lists the outputs the verified root's metadata binds, sorted by
// name. An output with no name, no reference or no digest is refused, because a
// pull by digest needs all three.
func rootOutputs(listed []delivery.PublicationOutput, evidence []delivery.PublicationEvidence) ([]PublishedOutput, error) {
	sources, err := evidenceSources(listed, evidence)
	if err != nil {
		return nil, err
	}
	outputs := make([]PublishedOutput, 0, len(listed))
	seen := map[string]bool{}
	for _, o := range listed {
		if o.Name == "" || o.Reference == "" || !canonical.IsDigest(o.Digest) {
			return nil, e.New(e.CodeProvenanceMissing, "release output %q lacks a name, a reference or a digest", o.Name)
		}
		if seen[o.Name] {
			return nil, e.New(e.CodeAmbiguous, "the release lists output %q more than once", o.Name)
		}
		seen[o.Name] = true
		output := PublishedOutput{Name: o.Name, Kind: o.Kind, Reference: o.Reference, Digest: o.Digest, Components: slices.Clone(o.Components), Sources: sources[o.Name]}
		if o.OS != "" && o.Arch != "" {
			output.Platform = o.OS + "/" + o.Arch
		}
		if o.ExecutableIndex != nil {
			output.Platforms = slices.Clone(o.ExecutableIndex.Description.RequiredPlatforms)
		} else if o.ImageIndex != nil {
			for _, child := range o.ImageIndex.Children {
				output.Platforms = append(output.Platforms, child.Platform)
			}
		}
		if o.Disk != nil {
			output.PayloadDigest = o.Disk.PayloadDigest
		}
		outputs = append(outputs, output)
	}
	sort.Slice(outputs, func(i, j int) bool { return outputs[i].Name < outputs[j].Name })
	return outputs, nil
}

// The evidence stages and subject kinds evidenceSources tells apart. A bundle or
// Helm bundle output keeps a source-build stage for the archive it was built from
// and a packaging stage for the packaged files.
const (
	evidenceStageSourceBuild  = "source-build"
	evidenceStagePackaging    = "packaging"
	evidenceSubjectBundle     = "bundle"
	evidenceSubjectHelmBundle = "helm-bundle"
)

// packagedFilesStage reports whether binding is the packaging stage of a bundle or
// Helm bundle. That stage describes the packaged files, and the source of what
// they were built from is recorded by the source-build stage.
func packagedFilesStage(binding delivery.EvidenceBinding) bool {
	return binding.Stage == evidenceStagePackaging &&
		(binding.SubjectKind == evidenceSubjectBundle || binding.SubjectKind == evidenceSubjectHelmBundle)
}

// evidenceSources reads the source each from-source component of each output
// resolved from the SBOMs the root binds to that output. The same component can
// resolve to another source in a sibling output's build, and in another platform
// child of one image index, so a source is kept per output and platform and never
// merged across either. A component's SBOM appears once for each evidence stage,
// and the stages of one output, platform and component must agree, including on
// whether the component was built from a source at all. There is one exception.
// The packaging stage of a bundle or Helm bundle output describes the packaged
// files and records no source by design, while its source-build stage records
// the source of the archive it was built from. That silence is accepted only when
// the source comes from the source-build stage, and any other stage that records
// none, or any other source, is still a disagreement. It reads a complete
// inspection, in which an evidence object with no source describes a component
// that was not built from one, and not evidence that was left unchecked.
func evidenceSources(listed []delivery.PublicationOutput, evidence []delivery.PublicationEvidence) (map[string][]PublishedSource, error) {
	names := make(map[string]bool, len(listed))
	for _, o := range listed {
		names[o.Name] = true
	}
	type slot struct{ output, platform, component string }
	// recorded is what the stages of one slot say. A stage that records no
	// source is kept, so a slot whose stages disagree about having one is refused.
	type recorded struct {
		built           bool
		source          PublishedSource
		fromSourceBuild bool // a stage that records the source is the source-build stage
		differ          bool // two stages record different sources
		bare            bool // a stage records no source and is not a packaging stage of a bundle
		packaged        bool // a packaging stage of a bundle records no source, as it does by design
	}
	found := map[slot]*recorded{}
	for _, item := range evidence {
		component, platform := item.Binding.Component, item.Binding.Platform
		var source PublishedSource
		if item.Source != nil {
			source = PublishedSource{
				Component: component, Platform: platform,
				Repo: item.Source.Repo, Tag: item.Source.Tag, Commit: item.Source.Commit, TreeHash: item.Source.TreeHash,
			}
			if component == "" || source.Repo == "" || source.Tag == "" || source.Commit == "" || source.TreeHash == "" {
				return nil, e.New(e.CodeProvenanceMissing, "the SBOM of component %q does not record its source repository, tag, commit and tree hash", component)
			}
		}
		for _, output := range item.Binding.Outputs {
			if !names[output] {
				return nil, e.New(e.CodeVerifyFailed, "the SBOM of component %q is bound to output %q, which the release does not list", component, output)
			}
			key := slot{output, platform, component}
			state := found[key]
			if state == nil {
				state = &recorded{}
				found[key] = state
			}
			switch {
			case item.Source != nil:
				if state.built && state.source != source {
					state.differ = true
				}
				state.built, state.source = true, source
				state.fromSourceBuild = state.fromSourceBuild || item.Binding.Stage == evidenceStageSourceBuild
			case packagedFilesStage(item.Binding):
				state.packaged = true
			default:
				state.bare = true
			}
		}
	}
	// The slots are checked in order, so the same evidence is refused for the same slot.
	keys := make([]slot, 0, len(found))
	for key := range found {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].output != keys[j].output {
			return keys[i].output < keys[j].output
		}
		if keys[i].component != keys[j].component {
			return keys[i].component < keys[j].component
		}
		return keys[i].platform < keys[j].platform
	})
	out := map[string][]PublishedSource{}
	for _, key := range keys {
		state := found[key]
		if state.differ || (state.built && state.bare) || (state.built && state.packaged && !state.fromSourceBuild) {
			return nil, e.New(e.CodeVerifyFailed, "output %q has two SBOMs for component %q on platform %q that disagree about the source it was built from", key.output, key.component, key.platform)
		}
		if state.built {
			out[key.output] = append(out[key.output], state.source)
		}
	}
	for _, list := range out {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Component != list[j].Component {
				return list[i].Component < list[j].Component
			}
			return list[i].Platform < list[j].Platform
		})
	}
	return out, nil
}
