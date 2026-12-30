// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cosignrun

import (
	"slices"
	"testing"
)

func TestEnvironments(t *testing.T) {
	base := []string{
		"PATH=/synthetic/bin", "LD_PRELOAD=unsafe", "COSIGN_PASSWORD=unsafe", "sigstore_root=unsafe", "TUF_ROOT=unsafe", "SOURCE_DATE_EPOCH=0",
		"HOME=/ambient", "DOCKER_CONFIG=/ambient/docker", "DOCKER_AUTH_CONFIG=unsafe", "REGISTRY_AUTH_FILE=unsafe", "REGISTRY_AUTH_TOKEN=unsafe",
		"USERPROFILE=/ambient", "HOMEDRIVE=ambient", "HOMEPATH=ambient", "XDG_CONFIG_HOME=/ambient/config", "XDG_RUNTIME_DIR=/ambient/run",
		"ACTIONS_ID_TOKEN_REQUEST_URL=synthetic", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=synthetic", "PLAIN",
	}
	original := slices.Clone(base)
	for _, tc := range []struct {
		name, directory string
		qualified       bool
		want            []string
	}{
		{name: "qualified", qualified: true, want: append([]string{"PATH=/synthetic/bin"}, base[6:]...)},
		{name: "registry without workspace", want: []string{"PATH=/synthetic/bin", "HOME=/ambient", "USERPROFILE=/ambient", "HOMEDRIVE=ambient", "HOMEPATH=ambient", "XDG_CONFIG_HOME=/ambient/config", "XDG_RUNTIME_DIR=/ambient/run", "ACTIONS_ID_TOKEN_REQUEST_URL=synthetic", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=synthetic", "PLAIN"}},
		{name: "registry private workspace", directory: "/private/workspace/docker", want: []string{"PATH=/synthetic/bin", "ACTIONS_ID_TOKEN_REQUEST_URL=synthetic", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=synthetic", "PLAIN", "HOME=/private/workspace", "DOCKER_CONFIG=/private/workspace/docker"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			if tc.qualified {
				got = QualifiedEnvironment(base)
			} else {
				got = RegistryScrubbedEnvironment(base, tc.directory)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("environment = %q, want %q", got, tc.want)
			}
			if !slices.Equal(base, original) {
				t.Fatal("scrubbing mutated caller's environment")
			}
		})
	}
}
