// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cosignrun

import (
	"path/filepath"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

// QualifiedEnvironment removes loader injection and ambient cosign, Sigstore,
// TUF and verification-time controls while preserving explicit workload identity.
func QualifiedEnvironment(base []string) []string {
	base = heldfile.SanitizedEnvironment(base)
	out := make([]string, 0, len(base))
	for _, entry := range base {
		name := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			name = entry[:i]
		}
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "COSIGN_") || strings.HasPrefix(upper, "SIGSTORE_") ||
			strings.HasPrefix(upper, "TUF_") || upper == "SOURCE_DATE_EPOCH" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// RegistryScrubbedEnvironment also removes ambient Docker and Podman registry
// configuration, selecting the private configuration and home when supplied.
func RegistryScrubbedEnvironment(base []string, dockerConfigDir string) []string {
	scrubbed := QualifiedEnvironment(base)
	out := make([]string, 0, len(scrubbed))
	for _, entry := range scrubbed {
		name := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			name = entry[:i]
		}
		switch strings.ToUpper(name) {
		case "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR":
			if dockerConfigDir != "" {
				continue
			}
		case "DOCKER_CONFIG", "DOCKER_AUTH_CONFIG", "REGISTRY_AUTH_FILE", "REGISTRY_AUTH_TOKEN":
			continue
		}
		out = append(out, entry)
	}
	if dockerConfigDir != "" {
		out = append(out, "HOME="+filepath.Dir(dockerConfigDir), "DOCKER_CONFIG="+dockerConfigDir)
	}
	return out
}
