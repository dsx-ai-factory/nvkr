// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"fmt"
	"strings"
	"testing"

	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func TestTimeoutOnlyBuildRequirementsDecode(t *testing.T) {
	for _, tc := range []struct {
		name, request string
		want          uint64
		code          nvkrerr.Code
	}{
		{"one", "{timeoutSeconds: 1}", 1, ""},
		{"ten minutes", "{timeoutSeconds: 600}", 600, ""},
		{"one hour", "{timeoutSeconds: 3600}", 3600, ""},
		{"factory owns ceiling", "{timeoutSeconds: 3601}", 3601, ""},
		{"empty", "{}", 0, nvkrerr.CodeInvalidCatalog},
		{"zero", "{timeoutSeconds: 0}", 0, nvkrerr.CodeInvalidCatalog},
		{"unknown", "{timeoutSeconds: 600, future: 1}", 0, nvkrerr.CodeInvalidCatalog},
		{"negative", "{timeoutSeconds: -1}", 0, nvkrerr.CodeInvalidCatalog},
		{"fractional", "{timeoutSeconds: 1.5}", 0, nvkrerr.CodeInvalidCatalog},
		{"string", `{timeoutSeconds: "600"}`, 0, nvkrerr.CodeInvalidCatalog},
		{"null", "{timeoutSeconds: null}", 0, nvkrerr.CodeInvalidCatalog},
		{"overflow", "{timeoutSeconds: 18446744073709551616}", 0, nvkrerr.CodeInvalidCatalog},
		{"maximum uint64", "{timeoutSeconds: 18446744073709551615}", 0, nvkrerr.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := fmt.Sprintf(`apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
sources:
  source:
    repo: https://example.test/source
    toolchainImage: %s
components:
  artifact:
    platforms: [linux/amd64]
    fromSource: true
    source: source
    outputType: raw
    buildRequirements: %s
    buildCommand: [make]
    writeDir: out
    artifactPath: out/artifact
`, goodImage, tc.request)
			lock := fmt.Sprintf(`apiVersion: nvkr.dev/lock/v1
kind: PinLock
pins:
  source:
    tag: v1.0.0
    commit: %s
    treeHash: %s
    sourceDateEpoch: 1733939955
`, goodCommit, goodTree)
			cat, err := LoadContext(t.Context(), bytesProvider{RegistryFile: []byte(registry), LockFile: []byte(lock)})
			if tc.code != "" {
				if catalogErrorCode(err) != tc.code {
					t.Fatalf("error=%v, want %s", err, tc.code)
				}
				return
			}
			if err != nil || cat.Components["artifact"].BuildRequirements.TimeoutSeconds != tc.want {
				t.Fatalf("catalog=%+v, error=%v", cat, err)
			}
		})
	}
}

func TestBuildRequirementsLoadStrictlyAndAffectCatalogIdentity(t *testing.T) {
	registry := `apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
sources:
  source:
    repo: https://example.test/source
    toolchainImage: ` + goodImage + `
components:
  artifact:
    platforms: [linux/amd64, linux/arm64]
    fromSource: true
    source: source
    outputType: raw
    buildRequirements:
      resources:
        cpuMillis: 2000
        memoryMiB: 4096
        ephemeralStorageMiB: 8192
      allowedHostPlatforms:
        - linux/amd64
        - linux/arm64
      capabilities:
        - name: kvm
          policy: preferred
      timeoutSeconds: 7200
    buildCommand:
      - make
    writeDir: out
    artifactPath: out/artifact
`
	lock := `apiVersion: nvkr.dev/lock/v1
kind: PinLock
pins:
  source:
    tag: v1.0.0
    commit: ` + goodCommit + `
    treeHash: ` + goodTree + `
    sourceDateEpoch: 1733939955
`
	load := func(t *testing.T, authored string) *Catalog {
		t.Helper()
		cat, err := LoadContext(context.Background(), bytesProvider{
			RegistryFile: []byte(authored), LockFile: []byte(lock),
		})
		if err != nil {
			t.Fatal(err)
		}
		return cat
	}

	cat := load(t, registry)
	got := cat.Components["artifact"].BuildRequirements
	want := &execution.Requirements{
		Resources: &execution.ResourceRequest{
			CPUMillis: 2000, MemoryMiB: 4096, EphemeralStorageMiB: 8192,
		},
		AllowedHostPlatforms: []execution.HostPlatform{
			execution.HostPlatformLinuxAMD64, execution.HostPlatformLinuxARM64,
		},
		Capabilities: []execution.CapabilityRequirement{{
			Name: execution.CapabilityKVM, Policy: execution.CapabilityPreferred,
		}},
		TimeoutSeconds: 7200,
	}
	if !execution.Equal(got, want) {
		t.Fatalf("loaded build requirements = %#v, want %#v", got, want)
	}
	unknown := strings.Replace(registry, "cpuMillis: 2000", "cpuMillis: 2000\n        futureResource: 1", 1)
	if _, err := LoadContext(context.Background(), bytesProvider{
		RegistryFile: []byte(unknown), LockFile: []byte(lock),
	}); catalogErrorCode(err) != nvkrerr.CodeInvalidCatalog || !strings.Contains(err.Error(), "futureResource") {
		t.Fatalf("unknown nested buildRequirements field was not rejected strictly: %v", err)
	}
	unknownCapabilityField := strings.Replace(registry, "name: kvm", "name: kvm\n          device: /dev/kvm", 1)
	if _, err := LoadContext(context.Background(), bytesProvider{
		RegistryFile: []byte(unknownCapabilityField), LockFile: []byte(lock),
	}); catalogErrorCode(err) != nvkrerr.CodeInvalidCatalog || !strings.Contains(err.Error(), "device") {
		t.Fatalf("unknown nested capability field was not rejected strictly: %v", err)
	}

	before, err := cat.SnapshotDigest()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, old, replacement string
	}{
		{name: "resource", old: "memoryMiB: 4096", replacement: "memoryMiB: 8192"},
		{name: "host platform", old: "\n        - linux/arm64", replacement: ""},
		{name: "capability policy", old: "policy: preferred", replacement: "policy: required"},
		{name: "timeout", old: "timeoutSeconds: 7200", replacement: "timeoutSeconds: 3600"},
	} {
		t.Run(test.name+" changes snapshot identity", func(t *testing.T) {
			changed := load(t, strings.Replace(registry, test.old, test.replacement, 1))
			after, err := changed.SnapshotDigest()
			if err != nil {
				t.Fatal(err)
			}
			if before == after {
				t.Fatalf("%s did not affect catalog snapshot identity", test.name)
			}
		})
	}
}

func TestBuildRequirementsValidation(t *testing.T) {
	request := &execution.Requirements{
		Resources: &execution.ResourceRequest{
			CPUMillis: 2000, MemoryMiB: 4096, EphemeralStorageMiB: 8192,
		},
		AllowedHostPlatforms: []execution.HostPlatform{
			execution.HostPlatformLinuxAMD64, execution.HostPlatformLinuxARM64,
		},
		Capabilities: []execution.CapabilityRequirement{{
			Name: execution.CapabilityKVM, Policy: execution.CapabilityPreferred,
		}},
		TimeoutSeconds: 7200,
	}
	for _, test := range []struct {
		name string
		edit func(*Component)
	}{
		{name: "empty requirements", edit: func(component *Component) {
			component.BuildRequirements = &execution.Requirements{}
		}},
		{name: "empty resources", edit: func(component *Component) {
			component.BuildRequirements = &execution.Requirements{Resources: &execution.ResourceRequest{}}
		}},
		{name: "non-source component", edit: func(component *Component) {
			component.FromSource = false
			component.ExclusionReason = "not built"
			component.BuildRequirements = execution.Clone(request)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			component := goodComponent()
			test.edit(&component)
			if err := base(component).Validate(); catalogErrorCode(err) != nvkrerr.CodeInvalidCatalog {
				t.Fatalf("invalid build requirements returned %v", err)
			}
		})
	}

}
