// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"os"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestNVKEOVNPackagedValuesUseClusterLookup(t *testing.T) {
	for _, catalog := range []string{"node-images", "ovn/nvidia", "ovn/upstream"} {
		t.Run(catalog, func(t *testing.T) {
			path := "../../../inputs/catalogs/" + catalog + "/scripts/build-nvke-cni-ovn.sh.tmpl"
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			_, heredoc, ok := strings.Cut(string(raw), `cat >"$charts/etc/dgx/ovn-kubernetes/values-nke.yaml" <<`)
			if !ok {
				t.Fatal("missing packaged values heredoc")
			}
			marker, body, ok := strings.Cut(heredoc, "\n")
			if !ok {
				t.Fatal("missing packaged values body")
			}
			marker = strings.Trim(marker, "'\"")
			values, _, ok := strings.Cut(body, "\n"+marker+"\n")
			if !ok {
				t.Fatal("missing packaged values terminator")
			}
			var packaged struct {
				SkipCallToK8s bool `yaml:"skipCallToK8s"`
				Global        struct {
					SkipCallToK8s bool `yaml:"skipCallToK8s"`
				} `yaml:"global"`
			}
			if err := yaml.Unmarshal([]byte(values), &packaged); err != nil {
				t.Fatalf("decode packaged values: %v", err)
			}
			if packaged.SkipCallToK8s || packaged.Global.SkipCallToK8s {
				t.Fatal("packaged values must allow cluster lookup at both skipCallToK8s keys")
			}
		})
	}
}
