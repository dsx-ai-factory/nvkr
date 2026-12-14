// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

// NativeE2EObserveArgs constructs the nightly native NVKE E2E observation command
// after the executable name. The caller supplies the frozen namespace scope.
func NativeE2EObserveArgs(config, pin, context, clusterUID, destination string, namespaces []string) []string {
	args := []string{"observe", "--kubeconfig", config, "--kubeconfig-digest", pin,
		"--context", context, "--expected-cluster-uid", clusterUID,
		// Allow 64 namespaces and both Node lists, with room for pagination.
		"--max-requests", "256", "--collection-timeout", "1m", "--timeout", "90s", "--format", "json", "--out-dir", destination}
	for _, namespace := range namespaces {
		args = append(args, "--namespace", namespace)
	}
	return args
}
