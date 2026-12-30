// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"net/url"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

const inventoryDependencyPrefix = "nvkr:inventory/"

func inventoryDependencyURI(output string, producer derivedoutput.ProducerEvidence, input derivedoutput.ProducerInput) string {
	return inventoryDependencyPrefix + output + "/" + producer.Component + "/" + input.Name + "?" + url.Values{"output": {input.Output}, "kind": {input.Kind}, "build": {input.BuildDigest}, "schema": {producer.Binding.Schema}, "repository": {producer.Binding.RepositoryPrefix + "/" + input.Output}}.Encode()
}

func inventoryMaterialDependencies(output string, producers []derivedoutput.ProducerEvidence) ([]provenance.Dependency, error) {
	var components []string
	for _, producer := range producers {
		components = append(components, producer.Component)
	}
	if err := derivedoutput.ValidateProducerEvidence(producers, components); err != nil {
		return nil, err
	}
	var result []provenance.Dependency
	for _, producer := range producers {
		for i, input := range producer.Binding.Inputs {
			result = append(result, provenance.Dependency{URI: inventoryDependencyURI(output, producer, input), Digest: map[string]string{"sha256": strings.TrimPrefix(producer.Materials[i].Digest, "sha256:")}})
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].URI < result[j].URI })
	return result, nil
}
