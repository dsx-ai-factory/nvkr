// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

const BuilderReleaseInventory = "release-inventory"

func validateInventoryNode(n Node) error {
	if err := rejectUnexpectedNodeFields(n, allowFields("component", "builderType", "platform", "network", "outputType", "artifactPath", "inventory")); err != nil {
		return err
	}
	if !canonicalNodeID.MatchString(n.Component) || n.ID != "build-"+n.Component || len(n.Needs) != 0 || n.Inventory == nil || n.Network != NetworkNone || n.OutputType != OutputFile || n.ArtifactPath != "inventory.yaml" || (n.Platform != "linux/amd64" && n.Platform != "linux/arm64") {
		return e.New(e.CodeInvalidCatalog, "inventory producer requires one native file output and its exact publication binding")
	}
	return n.Inventory.Validate()
}
