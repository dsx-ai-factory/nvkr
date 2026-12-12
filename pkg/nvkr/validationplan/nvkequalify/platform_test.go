// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkequalify

import (
	"testing"

	"github.com/dsx-ai-factory/nvke/release/pkg/resolve"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

func TestReleaseLocationRequiresRequestedPlatform(t *testing.T) {
	for _, tc := range []struct {
		name, native, requested string
		platforms               []string
		wantErr                 bool
	}{
		{name: "native", native: "linux/arm64", requested: "linux/arm64"},
		{name: "index", platforms: []string{"linux/amd64", "linux/arm64"}, requested: "linux/arm64"},
		{name: "singleton index", platforms: []string{"linux/arm64"}, requested: "linux/arm64"},
		{name: "wrong native", native: "linux/amd64", requested: "linux/arm64", wantErr: true},
		{name: "missing child", platforms: []string{"linux/amd64"}, requested: "linux/arm64", wantErr: true},
		{name: "unknown platform", requested: "linux/arm64", wantErr: true},
		{name: "empty request", native: "linux/arm64", wantErr: true},
		{name: "unsupported", native: "darwin/arm64", requested: "darwin/arm64", wantErr: true},
		{name: "ambiguous shape", native: "linux/amd64", platforms: []string{"linux/arm64"}, requested: "linux/arm64", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rel := validationplan.Release{Outputs: []validationplan.Output{{Name: "cli", Platform: tc.native, Platforms: tc.platforms, Reference: "registry.example.test/cli@" + digest("1")}}}
			resolver, err := strategies(rel).Location[StrategyLocation](map[string]string{"output": "cli", "platform": tc.requested}, resolve.Options{})
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			got, err := resolver.Resolve(nil)
			if err != nil || got["url"] != rel.Outputs[0].Reference {
				t.Fatalf("location = %v, %v", got, err)
			}
		})
	}
}
