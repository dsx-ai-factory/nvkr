// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package inventoryidentity owns the pure logical inventory binding.
// Runtime package evidence and archive I/O belong to derivedoutput.
package inventoryidentity

import (
	"regexp"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
)

const InventoryV1 = "aicr-inventory-v1"

var outputName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?$`)

// IsOutputName checks name syntax only. Callers own length and ordering limits.
func IsOutputName(value string) bool {
	return outputName.MatchString(value)
}

// ProducerInput binds an inventory name to one exact named output requirement.
// Names remain distinct even when two outputs have the same Build Digest.
type ProducerInput struct {
	Name        string `json:"name"`
	Output      string `json:"output"`
	Kind        string `json:"kind"`
	BuildDigest string `json:"buildDigest"`
}

// ProducerBinding is the logical input of an in-process inventory producer.
// Package subjects are runtime observations, never logical build inputs.
type ProducerBinding struct {
	Schema           string          `json:"schema"`
	RepositoryPrefix string          `json:"repositoryPrefix"`
	Inputs           []ProducerInput `json:"inputs"`
}

func (b *ProducerBinding) Clone() *ProducerBinding {
	if b == nil {
		return nil
	}
	copy := *b
	copy.Inputs = slices.Clone(b.Inputs)
	return &copy
}

func (b ProducerBinding) Validate() error {
	if b.Schema != InventoryV1 || len(b.Inputs) == 0 || len(b.Inputs) > 10000 {
		return e.New(e.CodeInvalidCatalog, "inventory producer requires a supported schema and explicit bounded materials")
	}
	repository, err := name.NewRepository(b.RepositoryPrefix, name.StrictValidation)
	if err != nil || repository.Name() != b.RepositoryPrefix || strings.ContainsAny(b.RepositoryPrefix, "@?#") {
		return e.New(e.CodeVerifyFailed, "inventory producer requires an exact publication namespace")
	}
	seen := make(map[string]bool, len(b.Inputs))
	previous := ""
	for _, input := range b.Inputs {
		if len(input.Name) > 128 || len(input.Output) > 128 || !IsOutputName(input.Name) || !IsOutputName(input.Output) || input.Name <= previous || seen[input.Output] {
			return e.New(e.CodeInvalidCatalog, "inventory producer materials require sorted unique names and exact unique outputs")
		}
		if (input.Kind != "helm-oci" && input.Kind != "oci") || !canonical.IsDigest(input.BuildDigest) {
			return e.New(e.CodeVerifyFailed, "inventory producer requires exact chart/image build identities")
		}
		seen[input.Output], previous = true, input.Name
	}
	return nil
}
