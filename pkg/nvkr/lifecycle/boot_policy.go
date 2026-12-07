// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

// admitSelectedBootPolicy admits keyless pipeline-attested selection, or the
// local publication profile's key in the local lane; Validate pins that key to
// its fixed identity and issuer.
func admitSelectedBootPolicy(policy VerificationPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	keyless := policy.Lane == LanePipeline && policy.PublicKey == "" && policy.KeyIdentity == ""
	local := policy.Lane == LaneLocalExecution && policy.PublicKey != ""
	if policy.Scope != ScopeSelectedBootArtifacts || !keyless && !local {
		return e.New(e.CodeEngineCapability, "selective boot verification requires keyless pipeline-attested or local-key selected-boot-artifacts scope")
	}
	return nil
}
