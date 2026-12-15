// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Keep the authored matrix in its own package so its race and coverage run
// does not share the lifecycle integration suite's per-package timeout.
package inputcontract_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func TestCompileAuthoredDefinitions(t *testing.T) {
	t.Chdir("../../../..")
	type pair struct{ definition, environment string }
	nvke := []pair{
		{"accelerated-clusters/definition.yaml", "aicr-local-arm64.yaml"},
		{"accelerated-clusters/nvke-gb200.yaml", "aicr-local-arm64.yaml"},
		{"demo/amd64-nvidia-local-kvm.json", "local-amd64-kvm.json"},
		{"demo/arm64-nvidia-local-kvm-conformance.json", "local-arm64-kvm.json"},
		{"demo/arm64-nvidia-local-kvm.json", "local-arm64-kvm.json"},
		{"demo/arm64-nvidia-tcg.json", "local-arm64-tcg.json"},
		{"demo/arm64-upstream-local-kvm-conformance.json", "local-arm64-kvm.json"},
		{"demo/arm64-upstream-local-kvm.json", "local-arm64-kvm.json"},
		{"demo/arm64-upstream-tcg.json", "local-arm64-tcg.json"},
		{"demo/native-linux/definition-components-upstream-ovn.json", "local-arm64-kvm.json"},
		{"demo/native-linux/definition-components.json", "local-arm64-kvm.json"},
		{"diagnostics/capnico-controller-amd64.yaml", "capnico-build-amd64.yaml"},
		{"diagnostics/controller-amd64.yaml", "local-linux-amd64-kvm.yaml"},
		{"diagnostics/controller-arm64.yaml", "local-linux-arm64-kvm.yaml"},
		{"diagnostics/controller-profiles.yaml", "local-arm64-tcg.json"},
		{"diagnostics/demo-arm64/components.json", "local-arm64-tcg.json"},
		{"diagnostics/demo-arm64/os-kvm.json", "local-arm64-kvm.json"},
		{"diagnostics/demo-arm64/os.json", "local-arm64-tcg.json"},
		{"diagnostics/demo-arm64/profiles.json", "local-arm64-tcg.json"},
		{"diagnostics/demo-arm64/providers.json", "local-arm64-tcg.json"},
		{"diagnostics/demo-arm64/site.json", "local-arm64-tcg.json"},
		{"diagnostics/fde-amd64.yaml", "github-diagnostics.yaml"},
		{"diagnostics/ovn.yaml", "github-ovn-diagnostics.yaml"},
		{"diagnostics/ubuntu24/definition-github-fde-amd64.yaml", "github-ubuntu24-amd64.yaml"},
		{"diagnostics/ubuntu24/definition-github-fde-arm64.yaml", "github-ubuntu24-arm64.yaml"},
		{"diagnostics/ubuntu24/definition-github-image-amd64.yaml", "github-ubuntu24-amd64.yaml"},
		{"diagnostics/ubuntu24/definition-github-image-arm64.yaml", "github-ubuntu24-arm64.yaml"},
		{"management-clusters/site-capnico-local-arm64.json", "local-management-arm64.json"},
		{"nvke/core.yaml", "github-nvke-core.yaml"},
		{"nvke/definition.yaml", "github-release.yaml"},
		{"nvke/disks-ubuntu24.yaml", "github-nvke-disks-ubuntu24.yaml"},
		{"nvke/disks.yaml", "github-nvke-disks.yaml"},
		{"nvke/management.yaml", "github-nvke.yaml"},
		{"nvke/services.yaml", "github-nvke-services.yaml"},
	}
	offline := []pair{
		{"demo/native-mac-tools/definition.json", "local-native-mac.json"},
		{"demo/native-mac/definition-runtime-images.json", "local-native-mac.json"},
		{"demo/tools/darwin-arm64.json", "local-native-mac.json"},
		{"demo/tools/linux-amd64.json", "local-amd64-kvm.json"},
		{"demo/tools/linux-arm64.json", "local-arm64-kvm.json"},
		{"diagnostics/demo-arm64/simulator.json", "local-arm64-tcg.json"},
		{"diagnostics/demo-arm64/tools.json", "local-arm64-tcg.json"},
		{"diagnostics/os-amd64.yaml", "local-linux-amd64-kvm.yaml"},
		{"diagnostics/os-arm64.yaml", "local-linux-arm64-kvm.yaml"},
		{"diagnostics/ubuntu24/definition-amd64.yaml", "local-linux-amd64-kvm.yaml"},
		{"diagnostics/ubuntu24/definition-arm64.yaml", "local-linux-arm64-kvm.yaml"},
		{"kubernetes-conformance-arm64/definition.yaml", "local-conformance-tools-arm64.yaml"},
		{"kubernetes-conformance-arm64/demo-1.34/definition.yaml", "local-conformance-tools-arm64.yaml"},
		{"kubernetes-conformance-arm64/demo-1.37/definition.yaml", "local-conformance-tools-arm64.yaml"},
		{"nvsentinel/binaries-amd64.yaml", "nvsentinel/image-amd64.yaml"},
		{"nvsentinel/binaries-arm64.yaml", "nvsentinel/image-arm64.yaml"},
		{"nvsentinel/debian-ubuntu-24.04-amd64.yaml", "nvsentinel/ubuntu-24.04-amd64.yaml"},
		{"nvsentinel/debian-ubuntu-24.04-arm64.yaml", "nvsentinel/ubuntu-24.04-arm64.yaml"},
		{"nvsentinel/debian-ubuntu-26.04-amd64.yaml", "nvsentinel/ubuntu-26.04-amd64.yaml"},
		{"nvsentinel/debian-ubuntu-26.04-arm64.yaml", "nvsentinel/ubuntu-26.04-arm64.yaml"},
		{"nvsentinel/helm-amd64.yaml", "nvsentinel/image-amd64.yaml"},
		{"nvsentinel/helm-arm64.yaml", "nvsentinel/image-arm64.yaml"},
		{"nvsentinel/image-amd64.yaml", "nvsentinel/image-amd64.yaml"},
		{"nvsentinel/image-arm64.yaml", "nvsentinel/image-arm64.yaml"},
		{"nvsentinel/images-amd64.yaml", "nvsentinel/image-amd64.yaml"},
		{"nvsentinel/images-arm64.yaml", "nvsentinel/image-arm64.yaml"},
	}

	raw, err := os.ReadFile("inputs/policies/maintained-generation.json")
	if err != nil {
		t.Fatal(err)
	}
	var maintained []struct{ Definition, Environment string }
	if err := json.Unmarshal(raw, &maintained); err != nil {
		t.Fatal(err)
	}
	pairs := slices.Concat(offline, nvke)
	for _, selection := range maintained {
		def, okDef := strings.CutPrefix(selection.Definition, "inputs/definitions/")
		env, okEnv := strings.CutPrefix(selection.Environment, "inputs/environments/")
		if !okDef || !okEnv {
			t.Fatalf("unexpected maintained input paths: %+v", selection)
		}
		pairs = append(pairs, pair{def, env})
	}
	seen := make(map[pair]bool)
	for _, p := range pairs {
		if seen[p] {
			t.Fatalf("duplicate compile pair: %s with %s", p.definition, p.environment)
		}
		seen[p] = true
		for _, name := range []string{"inputs/definitions/" + p.definition, "inputs/environments/" + p.environment} {
			if !fs.ValidPath(name) {
				t.Fatalf("invalid input path %q", name)
			}
			info, err := os.Lstat(name)
			if err != nil || !info.Mode().IsRegular() {
				t.Fatalf("expected regular input file %q: %v", name, err)
			}
		}
	}
	err = fs.WalkDir(os.DirFS("inputs/definitions"), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		switch strings.ToLower(path.Ext(name)) {
		case ".json", ".yaml", ".yml":
			if !slices.ContainsFunc(pairs, func(p pair) bool { return p.definition == name }) {
				t.Errorf("inputs/definitions/%s has no Environment in the compile table", name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Share only Git transport. The catalog still verifies both locked trees
	// and derives the chart pins on every compile. A filtered offline run
	// must not fetch, and a failed fetch must not retry once per row.
	const repo = "https://github.com/dsx-ai-factory/nvke"
	mirror := t.TempDir()
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	fetch := sync.OnceValue(func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		lock, err := catalog.LoadLockContext(ctx, "inputs/catalogs/nvke")
		if err != nil {
			return err
		}
		if _, err := ownedcmd.Output(ctx, "git", "init", "--bare", "--template=", "-q", mirror); err != nil {
			return fmt.Errorf("initialize NVKE mirror: %w", err)
		}
		args := []string{"-C", mirror, "fetch", "-q", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", repo + ".git"}
		for _, name := range []string{"nvke", "nvke-deploy"} {
			pin, ok := lock.Pins[name]
			if !ok {
				return fmt.Errorf("missing NVKE source pin %q", name)
			}
			args = append(args, pin.Commit+":refs/heads/"+name)
		}
		if _, err := ownedcmd.Output(ctx, "git", args...); err != nil {
			return fmt.Errorf("fetch locked NVKE commits: %w", err)
		}
		return nil
	})
	for _, tc := range pairs {
		t.Run(tc.definition+"/"+tc.environment, func(t *testing.T) {
			if slices.Contains(offline, tc) || tc.definition == "nvidia-workload-identity/imds-agent.yaml" {
				t.Setenv("PATH", t.TempDir()) // Offline rows must not need Git.
			} else {
				if err := fetch(); err != nil {
					t.Fatal(err)
				}
				t.Setenv("GIT_ALLOW_PROTOCOL", "file")
				t.Setenv("GIT_CONFIG_COUNT", "2")
				t.Setenv("GIT_CONFIG_KEY_0", "url."+mirror+".insteadOf")
				t.Setenv("GIT_CONFIG_VALUE_0", repo)
				t.Setenv("GIT_CONFIG_KEY_1", "url."+mirror+".insteadOf")
				t.Setenv("GIT_CONFIG_VALUE_1", repo+".git")
			}
			// CompileFiles uses both lifecycle loaders for plain inputs and captures
			// pinned members for composites, which LoadDefinition alone refuses.
			plan, err := lifecycle.CompileFiles(t.Context(), "inputs/definitions/"+tc.definition, "inputs/environments/"+tc.environment, "test")
			if tc.definition == "nvke/management.yaml" {
				// This composite member is compiled through nvke-release.composite.yaml.
				coded, ok := errors.AsType[*e.Error](err)
				if plan != nil || !ok || coded.Code != e.CodeInvalidCatalog ||
					err.Error() != `[NVKR-E-INVALID-CATALOG] internal tool "management-runtime" has no selected consumer` {
					t.Fatalf("want standalone management member refusal, got %v", err)
				}
				return
			}
			if tc.definition == "demo/tools/darwin-arm64.json" {
				// The simulator needs CGO, which the unprepared Darwin OCI route refuses.
				coded, ok := errors.AsType[*e.Error](err)
				if plan != nil || !ok || coded.Code != e.CodeNoMatch ||
					!strings.Contains(err.Error(), `component "nico-sim" requires a pinned executable acquisition or CGO-free OCI build for target "darwin/arm64"`) {
					t.Fatalf("want Darwin simulator refusal, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, disk := range plan.Definition.Outputs {
				if disk.Format != lifecycle.OutputDiskImage {
					continue
				}
				t.Run(disk.Name+"/cross-host", func(t *testing.T) {
					index := slices.IndexFunc(plan.Builds, func(b factory.BuildPlan) bool { return b.Name == disk.Name })
					if index < 0 {
						t.Fatalf("missing disk build %q", disk.Name)
					}
					build := plan.Builds[index]
					host := map[string]string{"linux/amd64": "arm64", "linux/arm64": "amd64"}[disk.Platform]
					env, err := lifecycle.LoadEnvironment(t.Context(), "inputs/environments/local-arm64-tcg.json")
					if err != nil {
						t.Fatal(err)
					}
					if len(env.ExecutionClasses) != 1 {
						t.Fatalf("expected one TCG execution class, got %d", len(env.ExecutionClasses))
					}
					class := &env.ExecutionClasses[0]
					class.HostPlatform = execution.HostPlatform("linux/" + host)
					class.Name, class.RunsOn = host+"-tcg", "local-linux-"+host+"-docker-tcg"

					// KVM and Run-built runtimes require native execution. Recompile
					// this disk's material closure with TCG and distinct test pins.
					snapshot := *build.CatalogSnapshot
					snapshot.Components = maps.Clone(snapshot.Components)
					pins := map[string]string{
						"amd64": "golang@sha256:" + strings.Repeat("a", 64),
						"arm64": "golang@sha256:" + strings.Repeat("b", 64),
					}
					for _, name := range build.Components {
						c := snapshot.Components[name]
						if c.ToolchainFromRun || c.BuilderType == catalog.BuilderVMImage {
							c.ToolchainFromRun, c.ToolchainImage, c.ToolchainImages = false, "", pins
						}
						if c.BuilderType == catalog.BuilderVMImage {
							c.BuildRequirements = execution.Clone(c.BuildRequirements)
							c.BuildRequirements.AllowedHostPlatforms = []execution.HostPlatform{"linux/amd64", "linux/arm64"}
							c.BuildRequirements.Capabilities = []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: execution.CapabilityForbidden}}
						}
						snapshot.Components[name] = c
					}
					stack, err := catalog.ApplyStack(&snapshot)
					if err != nil {
						t.Fatal(err)
					}
					disk.Catalog, disk.RuntimeTools = nil, nil
					input := lifecycle.Definition{
						APIVersion: lifecycle.DefinitionAPIVersion, Kind: lifecycle.DefinitionKind, Metadata: plan.Definition.Metadata,
						Catalog: lifecycle.Catalog{Base: "catalog"}, Outputs: []lifecycle.DefinitionOutput{disk},
					}
					split, err := factory.Compile(t.Context(), input, env, stack, "test")
					if err != nil {
						t.Fatal(err)
					}
					uses, err := split.ImageUses("local")
					if err != nil {
						t.Fatal(err)
					}
					// Timed material producers may share the TCG class. Identify the
					// VM consumer by its IR reference: its local image inventory must
					// select the host pin even for a foreign guest.
					var vmUses []factory.ImageUse
					for _, node := range split.Builds[0].Graph.Nodes {
						if node.Kind != ir.KindBuild || node.BuilderType != ir.BuilderVMImage {
							continue
						}
						for _, use := range uses {
							if use.ConsumerID == split.Builds[0].Name+"/"+node.ID && use.Role == "producer" {
								vmUses = append(vmUses, use)
							}
						}
					}
					if len(vmUses) != 1 {
						t.Fatalf("expected one VM producer image use, got %d", len(vmUses))
					}
					use := vmUses[0]
					if split.Builds[0].Platform != disk.Platform || use.Placement != class.RunsOn || use.Platform != "linux/"+host || use.Reference != pins[host] {
						t.Fatalf("want guest %s on linux/%s at %s, got build %s and image use %+v", disk.Platform, host, class.RunsOn, split.Builds[0].Platform, use)
					}
				})
			}
		})
	}
}
