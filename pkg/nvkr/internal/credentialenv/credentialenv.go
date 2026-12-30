// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package credentialenv identifies credential names shared by isolated routes.
package credentialenv

import "strings"

// Common reports the case-sensitive credential names rejected by both routes.
func Common(name string) bool {
	return name == "NVKR_CREDENTIAL" || name == "NVKR_REGISTRY_USER" || name == "GITHUB_TOKEN" || name == "GH_TOKEN" ||
		name == "DOCKER_CONFIG" || name == "REGISTRY_AUTH_FILE" || strings.HasPrefix(name, "NVKR_PIN_SOURCE_TOKEN_")
}
