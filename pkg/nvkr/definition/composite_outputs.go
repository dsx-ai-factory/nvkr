// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"reflect"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func cloneDefinitionOutputs(outputs []DefinitionOutput) []DefinitionOutput {
	return (Definition{Outputs: outputs}).Clone().Outputs
}

func validateCompositeOutputs(outputs []DefinitionOutput) error {
	if len(outputs) > 64 {
		return e.New(e.CodeInvalidCatalog, "composite outputs exceeds 64 declarations")
	}
	for i, output := range outputs {
		if output.Derived != nil || output.Catalog == nil || output.Catalog.Base == "" || i > 0 && outputs[i-1].Name >= output.Name {
			return e.New(e.CodeInvalidCatalog, "composite outputs require sorted unique ordinary declarations with explicit catalogs")
		}
		for _, locator := range append([]string{output.Catalog.Base}, output.Catalog.Overlays...) {
			if err := validateLocator(locator); err != nil {
				return err
			}
		}
		// Full cross-output Helm validation follows admission of the member union.
		one := output
		one.Helm = nil
		if err := (Definition{APIVersion: DefinitionAPIVersion, Kind: DefinitionKind, Metadata: Metadata{Name: "composite"}, Catalog: *output.Catalog, Outputs: []DefinitionOutput{one}}).Validate(); err != nil {
			return err
		}
	}
	return nil
}

func appendCompositeOutputs(effective *Definition, attribution *[]OutputAttribution, outputs []DefinitionOutput) error {
	effective.Outputs = append(effective.Outputs, cloneDefinitionOutputs(outputs)...)
	for _, output := range outputs {
		*attribution = append(*attribution, OutputAttribution{Output: output.Name})
	}
	slices.SortFunc(effective.Outputs, func(a, b DefinitionOutput) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(*attribution, func(a, b OutputAttribution) int { return strings.Compare(a.Output, b.Output) })
	return effective.Validate()
}

func (record CompositionRecord) validateOwnedEffective(effective Definition) error {
	for _, declared := range record.OwnedOutputs {
		index := slices.IndexFunc(effective.Outputs, func(output DefinitionOutput) bool { return output.Name == declared.Name })
		if index < 0 || !reflect.DeepEqual(effective.Outputs[index], declared) {
			return e.New(e.CodeUnverifiedRef, "effective Definition substitutes composite output %q", declared.Name)
		}
	}
	return nil
}
