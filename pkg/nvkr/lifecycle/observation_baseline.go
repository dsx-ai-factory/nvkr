// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"maps"
	"sort"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ObservationBaseline is an immutable authenticity projection issued only by
// lifecycle. It proves publisher claims, not payload integrity, deployment,
// qualification, freshness or capture completeness. Zero values are refused.
type ObservationBaseline struct {
	description *ObservationBaselineDescription
}

// ObservationBaselineDescription is detached data and cannot restore a receipt.
type ObservationBaselineDescription struct {
	ReleaseID           string
	PolicyDigest        string
	Artifacts           []Artifact
	ChartArchiveDigests map[string]string
}

// ObservationBaseline freezes the exact authenticated selection while this
// receipt is open. The issued independent projection survives Close on its source.
// No caller-supplied description or selection can issue this capability.
func (authenticated *AuthenticatedRelease) ObservationBaseline() (*ObservationBaseline, error) {
	if authenticated == nil || authenticated.state == nil {
		return nil, e.New(e.CodeUnverifiedRef, "observation baseline requires a lifecycle-authenticated Release")
	}
	state := authenticated.state
	state.mu.RLock()
	defer state.mu.RUnlock()
	if !state.valid {
		return nil, e.New(e.CodeUnverifiedRef, "observation baseline requires an open lifecycle-authenticated Release")
	}
	d := state.description
	if d.Subject == "" || d.PolicyDigest == "" || len(d.Artifacts) == 0 {
		return nil, e.New(e.CodeUnverifiedRef, "authenticated Release has no baseline selection")
	}
	seen := map[string]bool{}
	for _, a := range d.Artifacts {
		if err := a.Validate(); err != nil {
			return nil, e.Wrap(e.CodeUnverifiedRef, err, "invalid authenticated baseline output")
		}
		if a.Kind == OutputHelm && !canonical.IsDigest(state.chartArchiveDigests[a.Name]) {
			return nil, e.New(e.CodeUnverifiedRef, "authenticated chart omits its exact archive identity")
		}
		if seen[a.Name] {
			return nil, e.New(e.CodeUnverifiedRef, "duplicate authenticated baseline output")
		}
		seen[a.Name] = true
	}
	d.Artifacts = cloneArtifacts(d.Artifacts)
	sort.Slice(d.Artifacts, func(i, j int) bool { return d.Artifacts[i].Name < d.Artifacts[j].Name })
	return &ObservationBaseline{description: &ObservationBaselineDescription{ReleaseID: d.Subject, PolicyDigest: d.PolicyDigest, Artifacts: cloneArtifacts(d.Artifacts), ChartArchiveDigests: maps.Clone(state.chartArchiveDigests)}}, nil
}

func (b *ObservationBaseline) Description() (ObservationBaselineDescription, error) {
	if b == nil || b.description == nil {
		return ObservationBaselineDescription{}, e.New(e.CodeUnverifiedRef, "observation baseline was not issued by lifecycle")
	}
	d := *b.description
	d.Artifacts = cloneArtifacts(d.Artifacts)
	d.ChartArchiveDigests = maps.Clone(d.ChartArchiveDigests)
	return d, nil
}
