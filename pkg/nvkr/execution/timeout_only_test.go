// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package execution

import "testing"

func TestTimeoutOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  *Requirements
		want bool
	}{
		{"absent", nil, false},
		{"zero", &Requirements{}, false},
		{"positive", &Requirements{TimeoutSeconds: 1}, true},
		{"resource", &Requirements{TimeoutSeconds: 1, Resources: &ResourceRequest{CPUMillis: 1}}, false},
		{"empty resource", &Requirements{TimeoutSeconds: 1, Resources: &ResourceRequest{}}, false},
		{"empty hosts", &Requirements{TimeoutSeconds: 1, AllowedHostPlatforms: []HostPlatform{}}, false},
		{"host", &Requirements{TimeoutSeconds: 1, AllowedHostPlatforms: []HostPlatform{HostPlatformLinuxAMD64}}, false},
		{"empty capabilities", &Requirements{TimeoutSeconds: 1, Capabilities: []CapabilityRequirement{}}, false},
		{"capability", &Requirements{TimeoutSeconds: 1, Capabilities: []CapabilityRequirement{{Name: CapabilityKVM, Policy: CapabilityForbidden}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := TimeoutOnly(tc.req); got != tc.want {
				t.Fatalf("TimeoutOnly=%v, want %v", got, tc.want)
			}
		})
	}
}
