// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package derivedoutput

import (
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ProducerEvidence describes the exact packages observed by one inventory
// component. It confers authority only when joined to authenticated membership.
type ProducerEvidence struct {
	Component string           `json:"component"`
	Binding   *ProducerBinding `json:"binding"`
	Materials []Material       `json:"materials"`
}

func CloneProducerEvidence(source []ProducerEvidence) []ProducerEvidence {
	result := slices.Clone(source)
	for i := range result {
		result[i].Binding = source[i].Binding.Clone()
		result[i].Materials = slices.Clone(source[i].Materials)
	}
	return result
}

func ValidateProducerEvidence(producers []ProducerEvidence, components []string) error {
	previous := ""
	for _, producer := range producers {
		if producer.Component <= previous || !slices.Contains(components, producer.Component) || producer.Binding == nil {
			return e.New(e.CodeVerifyFailed, "inventory evidence requires exact sorted producer membership")
		}
		previous = producer.Component
		if err := producer.Binding.Validate(); err != nil {
			return err
		}
		if len(producer.Materials) != len(producer.Binding.Inputs) {
			return e.New(e.CodeReleaseIncomplete, "inventory evidence lacks exact package subjects")
		}
		for i, input := range producer.Binding.Inputs {
			material := producer.Materials[i]
			if material.Name != input.Output || !canonical.IsDigest(material.Digest) {
				return e.New(e.CodeVerifyFailed, "inventory evidence substitutes a named package subject")
			}
		}
	}
	return nil
}
