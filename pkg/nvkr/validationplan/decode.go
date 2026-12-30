// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"bytes"
	"encoding/json"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// MaxPlanBytes bounds a validation plan document a reader will decode.
const MaxPlanBytes = 16 << 20

// DecodePlan reads a validation plan as Encode writes it: canonical JSON and one
// final newline, of this schema version, holding a plan that Validate admits. It
// refuses any other encoding of the same plan, so the bytes a reader checked are
// the plan it acts on. A plan read back holds no planner plans, which are
// separate files, so the links from its targets to them are not checked here.
// Bytes that are not one JSON object with distinct member names and a string or
// absent schemaVersion are CodeVerifyFailed. An object of another schema version,
// or of none, is CodeUnsupported, even when it holds fields this version does not
// know. Bytes of this version that are not its encoding are CodeVerifyFailed, and
// a plan Validate refuses keeps Validate's code.
func DecodePlan(raw []byte) (plan Plan, err error) {
	if len(raw) > MaxPlanBytes {
		return Plan{}, e.New(e.CodeVerifyFailed, "a validation plan is larger than %d bytes", MaxPlanBytes)
	}
	body, ok := bytes.CutSuffix(raw, []byte("\n"))
	if !ok {
		return Plan{}, e.New(e.CodeVerifyFailed, "a validation plan does not end with the newline its writer adds")
	}
	// The bytes must be one JSON object with distinct member names before its
	// schema version is trusted, so neither null nor a repeated schemaVersion is
	// taken for a later schema.
	if err := canonical.ValidateJSONDocument(body); err != nil || !bytes.HasPrefix(body, []byte("{")) {
		return Plan{}, e.New(e.CodeVerifyFailed, "a validation plan is not one JSON object with distinct member names")
	}
	// The schema version is read next, so a plan of a later schema is reported as
	// unsupported and not as an unknown field of this one.
	// The member is read raw, because decoding null into a string leaves it empty
	// without an error, and a present schemaVersion must be a string.
	var header struct {
		SchemaVersion json.RawMessage `json:"schemaVersion"`
	}
	var version string
	if err := json.Unmarshal(body, &header); err != nil {
		return Plan{}, e.New(e.CodeVerifyFailed, "a validation plan is not one JSON object with distinct member names")
	}
	if header.SchemaVersion != nil {
		if !bytes.HasPrefix(header.SchemaVersion, []byte(`"`)) || json.Unmarshal(header.SchemaVersion, &version) != nil {
			return Plan{}, e.New(e.CodeVerifyFailed, "a validation plan's schemaVersion is not a string")
		}
	}
	if version != SchemaVersion {
		return Plan{}, e.New(e.CodeUnsupported, "validation plan schema %q is unsupported", version)
	}
	if err := canonical.UnmarshalExact(body, &plan); err != nil {
		return Plan{}, e.New(e.CodeVerifyFailed, "a validation plan is not in canonical encoding")
	}
	// Encode always writes the targets as a list, so null is not its encoding.
	if plan.Targets == nil {
		return Plan{}, e.New(e.CodeVerifyFailed, "a validation plan's targets are not a list")
	}
	if err := plan.Validate(); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// Target returns the plan's target with the given id, and whether there is one.
func (p Plan) Target(id string) (target Target, ok bool) {
	for _, t := range p.Targets {
		if t.ID == id {
			return t, true
		}
	}
	return Target{}, false
}
