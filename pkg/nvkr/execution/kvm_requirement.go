// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package execution

// RequiresKVM resolves the required-device predicate shared by VM placement and admission.
func RequiresKVM(requirements *Requirements) bool {
	if requirements == nil {
		return false
	}
	for _, capability := range requirements.Capabilities {
		if capability.Name == CapabilityKVM && capability.Policy == CapabilityRequired {
			return true
		}
	}
	return false
}
