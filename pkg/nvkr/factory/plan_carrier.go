// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// A carrier changes transport bytes only. The expanded Plan remains the input
// to validation, Plan/Build identity, projection and evidence.
const packedPlanStorage = "nvkr-plan-packed-v1"

type packedPlanCarrier struct {
	Storage  string          `json:"storage"`
	Plan     json.RawMessage `json:"plan"`
	Catalogs planFields      `json:"catalogs"`
}

// marshalPlanCarrier interns build catalogs without changing the Plan schema.
// Callers admit the Plan and their execution capability before rendering.
func marshalPlanCarrier(ctx context.Context, plan *Plan) ([]byte, error) {
	if ctx == nil || plan == nil {
		return nil, e.New(e.CodeUsage, "Plan carrier requires a context and Plan")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "packing Plan canceled")
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > MaxPlanBytes {
		return nil, e.New(e.CodePipelineDrift, "expanded Plan exceeds its size bound")
	}
	var root planFields
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "packing Plan")
	}
	var builds []planFields
	if err := json.Unmarshal(root["builds"], &builds); err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "packing Plan builds")
	}
	if len(builds) == 0 {
		return nil, e.New(e.CodePipelineDrift, "Plan carrier has no builds")
	}
	carrier := packedPlanCarrier{Storage: packedPlanStorage, Catalogs: planFields{}}
	for _, build := range builds {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "packing Plan builds canceled")
		}
		var digest string
		if json.Unmarshal(build["catalogDigest"], &digest) != nil || !canonical.IsDigest(digest) {
			return nil, e.New(e.CodePipelineDrift, "Plan carrier build has no catalog identity")
		}
		snapshot := build["catalogSnapshot"]
		if len(snapshot) == 0 || bytes.Equal(snapshot, []byte("null")) {
			return nil, e.New(e.CodePipelineDrift, "Plan carrier build has no catalog snapshot")
		}
		if previous, found := carrier.Catalogs[digest]; found && !bytes.Equal(previous, snapshot) {
			return nil, e.New(e.CodePipelineDrift, "Plan carrier catalog identity names different snapshots")
		}
		carrier.Catalogs[digest] = snapshot
		delete(build, "catalogSnapshot")
	}
	root["builds"], err = json.Marshal(builds)
	if err != nil {
		return nil, err
	}
	carrier.Plan, err = json.Marshal(root)
	if err != nil {
		return nil, err
	}
	packed, err := canonical.Marshal(carrier)
	if err != nil {
		return nil, err
	}
	if int64(len(packed)) > MaxPlanBytes {
		return nil, e.New(e.CodePipelineDrift, "Plan carrier exceeds its size bound")
	}
	return packed, nil
}

// decodePackedPlan validates compact carriers and legacy canonical Plans.
// The returned bytes always describe the complete canonical Plan, never the
// carrier; callers must not substitute transport integrity for Plan identity.
// Its results are descriptions, not execution or artifact receipts. It accepts
// already captured bytes so held-file readers need not reopen an untrusted path.
func decodePackedPlan(ctx context.Context, raw []byte) (*Plan, []byte, error) {
	if ctx == nil {
		return nil, nil, e.New(e.CodeUsage, "Plan carrier requires a context")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, e.Wrap(e.CodeTimeout, err, "decoding Plan carrier canceled")
	}
	if int64(len(raw)) > MaxPlanBytes {
		return nil, nil, e.New(e.CodePipelineDrift, "packed Plan exceeds its size bound")
	}
	var header struct {
		Storage string `json:"storage"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, nil, e.Wrap(e.CodePipelineDrift, err, "reading Plan carrier")
	}
	if header.Storage != "" {
		var err error
		raw, err = expandPlanCarrier(ctx, raw, MaxPlanBytes)
		if err != nil {
			return nil, nil, err
		}
	}
	var plan Plan
	if err := canonical.UnmarshalExact(raw, &plan); err != nil {
		return nil, nil, e.Wrap(e.CodePipelineDrift, err, "decoding packed Plan")
	}
	if err := plan.Validate(); err != nil {
		return nil, nil, err
	}
	return &plan, raw, nil
}

// Account for each repeated snapshot before allocating the expanded document.
// The bound is on canonical executable bytes even when transport is smaller.
func expandPlanCarrier(ctx context.Context, raw []byte, limit int64) ([]byte, error) {
	var carrier packedPlanCarrier
	if int64(len(raw)) > limit {
		return nil, e.New(e.CodePipelineDrift, "Plan carrier exceeds its size bound")
	}
	if err := canonical.UnmarshalExact(raw, &carrier); err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "decoding Plan carrier")
	}
	if carrier.Storage != packedPlanStorage || len(carrier.Catalogs) == 0 {
		return nil, e.New(e.CodePipelineDrift, "unsupported or empty Plan carrier")
	}
	var root planFields
	if err := json.Unmarshal(carrier.Plan, &root); err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "decoding carrier Plan")
	}
	var builds []planFields
	if err := json.Unmarshal(root["builds"], &builds); err != nil || len(builds) == 0 {
		return nil, e.New(e.CodePipelineDrift, "Plan carrier has no builds")
	}
	// Exact decoding established canonical bytes; each restored snapshot adds
	// only its field name, comma and canonical value to the compact Plan.
	size := int64(len(carrier.Plan))
	used := map[string]bool{}
	for _, build := range builds {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "expanding Plan carrier canceled")
		}
		var digest string
		if json.Unmarshal(build["catalogDigest"], &digest) != nil || !canonical.IsDigest(digest) {
			return nil, e.New(e.CodePipelineDrift, "Plan carrier has an invalid catalog reference")
		}
		snapshot, found := carrier.Catalogs[digest]
		if _, embedded := build["catalogSnapshot"]; embedded || !found {
			return nil, e.New(e.CodePipelineDrift, "Plan carrier has an embedded or missing catalog")
		}
		if bytes.Equal(snapshot, []byte("null")) {
			return nil, e.New(e.CodePipelineDrift, "Plan carrier has a null catalog")
		}
		size += int64(len(`,"catalogSnapshot":`) + len(snapshot))
		if size > limit {
			return nil, e.New(e.CodePipelineDrift, "expanded Plan exceeds its size bound")
		}
		build["catalogSnapshot"] = snapshot
		used[digest] = true
	}
	if len(used) != len(carrier.Catalogs) {
		return nil, e.New(e.CodePipelineDrift, "Plan carrier contains an unused catalog")
	}
	expanded, err := json.Marshal(builds)
	if err != nil {
		return nil, err
	}
	root["builds"] = expanded
	joined, err := canonical.Marshal(root)
	if err != nil {
		return nil, err
	}
	if int64(len(joined)) != size || int64(len(joined)) > limit {
		return nil, e.New(e.CodePipelineDrift, "expanded Plan size accounting differs")
	}
	return joined, nil
}
