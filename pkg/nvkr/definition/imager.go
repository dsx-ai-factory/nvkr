// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

// ImagerOutput requests inspected packaging of one producer as an EFI
// member. The profile is the producer's declaration, never inferred from a
// publication consumer. Inspection does not establish profile compatibility.
type ImagerOutput struct {
	Member  string `json:"member"`
	Profile string `json:"profile"`
}

func (output DefinitionOutput) validateImager() error {
	if output.Imager == nil {
		return nil
	}
	if output.Format != OutputExecutable || len(output.Components) != 1 || output.Derived != nil || len(output.Platforms) != 0 {
		return e.New(e.CodeInvalidCatalog, "imager output %q requires one executable producer on one Linux platform", output.Name)
	}
	return (BootImager{Output: output.Name, Member: output.Imager.Member, Profile: output.Imager.Profile, Platform: output.Platform}).Validate()
}
