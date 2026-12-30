// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Keep the authored matrix in its own package so its race and coverage run
// does not share the lifecycle integration suite's per-package timeout.
package inputcontract_test

import (
	"bytes"
	"cmp"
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
	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

type compilePair struct {
	Definition  string `json:"definition"`
	Environment string `json:"environment"`
}

// compilePairs reads the authored matrix strictly, rejecting malformed JSON,
// case aliases and unknown fields. The maintained selections keep their plain
// decoding but must use the inputs/ prefixes. Pairs are offline, then NVKE, then
// maintained, with no duplicates; offline counts the leading offline pairs.
func compilePairs(matrixJSON, maintainedJSON []byte) (pairs []compilePair, offline int, err error) {
	var matrix struct {
		Offline []compilePair `json:"offline"`
		NVKE    []compilePair `json:"nvke"`
	}
	if err := canonical.ValidateJSONDocument(matrixJSON); err != nil {
		return nil, 0, err
	}
	if err := canonical.RejectFieldAliases(matrixJSON, &matrix); err != nil {
		return nil, 0, err
	}
	decoder := json.NewDecoder(bytes.NewReader(matrixJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&matrix); err != nil {
		return nil, 0, err
	}
	pairs = slices.Concat(matrix.Offline, matrix.NVKE)
	var maintained []compilePair
	if err := json.Unmarshal(maintainedJSON, &maintained); err != nil {
		return nil, 0, fmt.Errorf("maintained selections: %w", err)
	}
	for _, selection := range maintained {
		def, okDef := strings.CutPrefix(selection.Definition, "inputs/definitions/")
		env, okEnv := strings.CutPrefix(selection.Environment, "inputs/environments/")
		if !okDef || !okEnv {
			return nil, 0, fmt.Errorf("unexpected maintained input paths: %+v", selection)
		}
		pairs = append(pairs, compilePair{def, env})
	}
	seen := make(map[compilePair]bool)
	for _, p := range pairs {
		if seen[p] {
			return nil, 0, fmt.Errorf("duplicate compile pair: %s with %s", p.Definition, p.Environment)
		}
		seen[p] = true
	}
	return pairs, len(matrix.Offline), nil
}

func TestCompilePairsRejectInvalidMatrices(t *testing.T) {
	const maintained = `[{"definition":"inputs/definitions/m.yaml","environment":"inputs/environments/e.yaml"}]`
	for _, tc := range []struct {
		name, matrix, want string
		maintained         string // Defaults to maintained.
	}{
		{name: "valid", matrix: `{"offline":[{"definition":"a.yaml","environment":"e.yaml"}],"nvke":[{"definition":"n.yaml","environment":"e.yaml"}]}`},
		{"malformed maintained", `{}`, "maintained selections: unexpected end of JSON input", `[`},
		{"maintained without prefix", `{}`, "unexpected maintained input paths", `[{"definition":"m.yaml","environment":"inputs/environments/e.yaml"}]`},
		{"malformed", `{"offline":[`, "unexpected end of JSON input", ""},
		{"duplicate member", `{"offline":[],"offline":[]}`, "duplicate", ""},
		{"case alias", `{"offline":[{"Definition":"a.yaml","environment":"e.yaml"}]}`, "Definition", ""},
		{"unknown field", `{"offline":[{"definition":"a.yaml","environment":"e.yaml","extra":1}]}`, "unknown field", ""},
		{"duplicate pair", `{"offline":[{"definition":"a.yaml","environment":"e.yaml"}],"nvke":[{"definition":"a.yaml","environment":"e.yaml"}]}`, "duplicate compile pair", ""},
		{"duplicate maintained pair", `{"nvke":[{"definition":"m.yaml","environment":"e.yaml"}]}`, "duplicate compile pair", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selections := cmp.Or(tc.maintained, maintained)
			pairs, offline, err := compilePairs([]byte(tc.matrix), []byte(selections))
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				want := []compilePair{{"a.yaml", "e.yaml"}, {"n.yaml", "e.yaml"}, {"m.yaml", "e.yaml"}}
				if offline != 1 || !slices.Equal(pairs, want) {
					t.Fatalf("offline = %d, pairs = %+v; want 1, %+v", offline, pairs, want)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v; want %q", err, tc.want)
			}
		})
	}
}

func TestCompileAuthoredDefinitions(t *testing.T) {
	t.Chdir("../../../..")
	const matrixPath = "inputs/policies/compile-pairs.json"
	matrixJSON, err := os.ReadFile(matrixPath)
	if err != nil {
		t.Fatal(err)
	}
	maintainedJSON, err := os.ReadFile("inputs/policies/maintained-generation.json")
	if err != nil {
		t.Fatal(err)
	}
	pairs, offline, err := compilePairs(matrixJSON, maintainedJSON)
	if err != nil {
		t.Fatalf("%s: %v", matrixPath, err)
	}
	for _, p := range pairs {
		for _, name := range []string{"inputs/definitions/" + p.Definition, "inputs/environments/" + p.Environment} {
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
			if !slices.ContainsFunc(pairs, func(p compilePair) bool { return p.Definition == name }) {
				t.Errorf("inputs/definitions/%s has no Environment; add a pair to %s", name, matrixPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Compile every pair locally. The extended matrix substitutes the actual
	// locked NVKE commits for the local deploy fixture, sharing only transport.
	var fixture string
	if !testutil.Extended() {
		fixture = nvkefixture.Root(t)
		nvkefixture.RebindNightly(t, fixture)
	}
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
		t.Run(tc.Definition+"/"+tc.Environment, func(t *testing.T) {
			if slices.Contains(pairs[:offline], tc) || tc.Definition == "nvidia-workload-identity/imds-agent.yaml" {
				t.Setenv("PATH", t.TempDir()) // Offline rows must not need Git.
			} else if fixture != "" {
				t.Chdir(fixture)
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
			plan, err := lifecycle.CompileFiles(t.Context(), "inputs/definitions/"+tc.Definition, "inputs/environments/"+tc.Environment, "test")
			if tc.Definition == "nvke/management.yaml" {
				// The core member supplies the shared provisioned-provider chart
				// runtime. The seed chart cannot run without that composite edge.
				coded, ok := errors.AsType[*e.Error](err)
				if plan != nil || !ok || coded.Code != e.CodeEngineCapability ||
					err.Error() != `[NVKR-E-ENGINE-CAPABILITY] source producer "seed-postgresql-chart" lacks its native runtime producer` {
					t.Fatalf("want standalone management member refusal, got %v", err)
				}
				return
			}
			if tc.Definition == "demo/tools/darwin-arm64.json" {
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
