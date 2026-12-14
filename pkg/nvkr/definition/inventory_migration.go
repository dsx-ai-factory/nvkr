// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

// ValidateAuthored admits current authored selections. Validate remains the
// historical record validator: old saved bytes never acquire producer semantics.
func (definition Definition) ValidateAuthored() error {
	for _, output := range definition.Outputs {
		if output.Derived != nil {
			return e.New(e.CodeInvalidCatalog, "output %q uses retired derived.encoding; select a release-inventory component", output.Name)
		}
	}
	return definition.Validate()
}

func (composite CompositeDefinition) ValidateAuthored() error {
	if len(composite.DerivedOutputs) != 0 {
		return e.New(e.CodeInvalidCatalog, "derivedOutputs is retired; declare ordinary composite outputs with release-inventory components")
	}
	return composite.Validate()
}
