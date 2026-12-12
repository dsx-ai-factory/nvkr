// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestOSPlanQueriesSelectDiskAndEmitLoadableOverlay(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("OS wrapper requires jq")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			raw, plan := nvkeOSScriptPlan(t, arch)
			rootRaw, err := runOSPlanQuery(t, raw, "disk_root")
			if err != nil {
				t.Fatalf("disk root query: %v: %s", err, rootRaw)
			}
			var root string
			if err := json.Unmarshal(rootRaw, &root); err != nil {
				t.Fatal(err)
			}
			build := plan.Builds[0]
			baseline := build.CatalogSnapshot.Components[root].ToolchainImages[arch]
			var components []string
			var disk ir.Node
			for _, node := range build.Graph.Nodes {
				if node.Kind == ir.KindBuild && node.BuilderType == ir.BuilderVMImage {
					disk = node
				}
			}
			if disk.Component != root {
				t.Fatalf("query selected %q, want %q", root, disk.Component)
			}
			for _, name := range build.Components {
				component := build.CatalogSnapshot.Components[name]
				if component.FromSource && component.ToolchainImages[arch] == baseline {
					components = append(components, name)
				}
			}
			encodedComponents, err := json.Marshal(components)
			if err != nil {
				t.Fatal(err)
			}
			image := "sha256:" + strings.Repeat("e", 64)
			overlayRaw, err := runOSPlanQuery(t, nil,
				"toolchain_overlay($arch; $from; $to; $digest; $components)", "-n",
				"--arg", "arch", arch, "--arg", "from", baseline, "--arg", "to", image,
				"--arg", "digest", build.CatalogDigest, "--argjson", "components", string(encodedComponents))
			if err != nil {
				t.Fatalf("overlay emission: %v: %s", err, overlayRaw)
			}
			path := filepath.Join(t.TempDir(), "overlay.json")
			if err := os.WriteFile(path, overlayRaw, 0o600); err != nil {
				t.Fatal(err)
			}
			overlay, err := catalog.LoadOverlayContext(t.Context(), path)
			if err != nil {
				t.Fatalf("script overlay cannot be loaded: %v", err)
			}
			stack, err := catalog.ApplyStack(build.CatalogSnapshot, overlay)
			if err != nil || stack.Catalog.Components[root].ToolchainImages[arch] != image {
				t.Fatalf("script overlay cannot bind the observed image: %v", err)
			}
			for _, test := range []struct {
				name  string
				count int
			}{
				{name: "missing disk"},
				{name: "ambiguous disks", count: 2},
			} {
				t.Run(test.name, func(t *testing.T) {
					graph := *build.Graph
					graph.Nodes = slices.DeleteFunc(slices.Clone(graph.Nodes), func(node ir.Node) bool {
						return node.Kind == ir.KindBuild && node.BuilderType == ir.BuilderVMImage
					})
					for range test.count {
						graph.Nodes = append(graph.Nodes, disk)
					}
					changed := *plan
					changed.Builds = slices.Clone(plan.Builds)
					changed.Builds[0].Graph = &graph
					payload, err := json.Marshal(changed)
					if err != nil {
						t.Fatal(err)
					}
					output, err := runOSPlanQuery(t, payload, "disk_root")
					var exit *exec.ExitError
					if !errors.As(err, &exit) || exit.ExitCode() != 5 || !strings.Contains(string(output), "expected exactly one disk root") {
						t.Fatalf("query did not reject %d disk roots as ambiguous: %v: %s", test.count, err, output)
					}
				})
			}
		})
	}
}

func TestOSPlanSourceClosureRejectsAliasAndPinDrift(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("OS validation requires jq")
	}
	_, plan := nvkeOSScriptPlan(t, "amd64")
	pins := nvkeOSQueryPins(t)
	const repository = "https://github.com/dsx-ai-factory/nvke.git"
	var source ir.Node
	for _, node := range plan.Builds[0].Graph.Nodes {
		if node.Kind == ir.KindFetch && node.Repo == repository {
			source = node
			break
		}
	}
	if source.Commit == "" {
		t.Fatal("fixture lost its NVKE source")
	}
	for _, test := range []struct {
		name, repo string
		drift      bool
		want       bool
	}{
		{name: "canonical", repo: repository, want: true},
		{name: "canonical at another commit", repo: repository, drift: true},
		{name: "without suffix", repo: "https://github.com/dsx-ai-factory/nvke"},
		{name: "case alias", repo: "HTTPS://GITHUB.COM/DSX-AI-FACTORY/NVKE.git", drift: true},
		{name: "trailing slash", repo: repository + "/", drift: true},
		{name: "repeated trailing slash", repo: repository + "//", drift: true},
		{name: "query suffix", repo: repository + "?x", drift: true},
		{name: "fragment suffix", repo: repository + "#main", drift: true},
		{name: "HTTPS port", repo: "https://github.com:443/dsx-ai-factory/nvke.git", drift: true},
		{name: "www host", repo: "https://www.github.com/dsx-ai-factory/nvke.git", drift: true},
		{name: "same project on another host", repo: "https://example.test/dsx-ai-factory/nvke.git", drift: true},
		{name: "ssh URL", repo: "ssh://git@github.com/dsx-ai-factory/nvke.git", drift: true},
		{name: "SSH port", repo: "ssh://git@github.com:22/dsx-ai-factory/nvke.git", drift: true},
		{name: "scp URL", repo: "git@github.com:dsx-ai-factory/nvke.git", drift: true},
		{name: "git URL", repo: "git://github.com/dsx-ai-factory/nvke.git", drift: true},
		{name: "unrelated source", repo: "https://github.com/ovn-kubernetes/ovn-kubernetes", drift: true, want: true},
		{name: "prefix sibling repository", repo: "https://github.com/dsx-ai-factory/nvke-mirror.git", drift: true, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			graph := *plan.Builds[0].Graph
			graph.Nodes = slices.Clone(graph.Nodes)
			additional := source
			additional.Repo = test.repo
			if test.drift {
				additional.Commit = strings.Repeat("a", 40)
			}
			graph.Nodes = append(graph.Nodes, additional)
			changed := *plan
			changed.Builds = slices.Clone(plan.Builds)
			changed.Builds[0].Graph = &graph
			raw, err := json.Marshal(changed)
			if err != nil {
				t.Fatal(err)
			}
			output, err := runOSPlanQuery(t, raw, "nvke_source_closure($pins)", "--argjson", "pins", pins)
			if (err == nil) != test.want {
				t.Fatalf("source closure=%s, error=%v, want accepted=%t", output, err, test.want)
			}
			if !test.want {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.TrimSpace(string(output)) != "false" {
					t.Fatalf("source closure failed outside its rejection predicate: %v: %s", err, output)
				}
			}
		})
	}
}

func TestOSPlanSPIRERequiresReleaseSource(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("OS validation requires jq")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, scenario := range []string{"release", "changed commit", "changed tree", "retired SPIRE exception", "third differing source", "candidate-declared exception"} {
				t.Run(scenario, func(t *testing.T) {
					_, plan := nvkeOSScriptPlan(t, arch)
					pins := nvkeOSQueryPins(t)
					graph := plan.Builds[0].Graph
					var destination string
					for _, node := range graph.Nodes {
						if node.Kind == ir.KindBuild && node.Component == "nvke-spire-agent" {
							destination = node.SourceDest
						}
					}
					var source *ir.Node
					for i := range graph.Nodes {
						node := &graph.Nodes[i]
						if node.Kind == ir.KindFetch && destination != "" && node.Dest == destination {
							source = node
						}
					}
					if source == nil {
						t.Fatal("fixture omits the SPIRE source edge")
					}
					switch scenario {
					case "changed commit":
						source.Commit = strings.Repeat("a", 40)
					case "changed tree":
						source.TreeHash = strings.Repeat("a", 40)
					case "retired SPIRE exception":
						source.Commit = "726f76944404e1106626b8333d3576bdf67b575b"
						source.TreeHash = "3d6ea77f85d5da2648038425f805a598e23464ba"
					case "third differing source", "candidate-declared exception":
						// Remove the [nvke-os, nvke-spire-agent-source] exception
						// once an NVKE rc includes https://github.com/dsx-ai-factory/nvke/pull/2419.
						// A third source cannot borrow even the approved IMDS identity.
						for _, node := range graph.Nodes {
							if node.Kind == ir.KindBuild && node.Component == "nvke-cni-calico-diagnostic" {
								destination = node.SourceDest
							}
						}
						changed := false
						for i := range graph.Nodes {
							if node := &graph.Nodes[i]; node.Kind == ir.KindFetch && node.Dest == destination {
								node.Commit, node.TreeHash = source.Commit, source.TreeHash
								changed = true
							}
						}
						if !changed {
							t.Fatal("missing third NVKE source")
						}
						if scenario == "candidate-declared exception" {
							// SourceComponents' loaded-catalog control covers rebinding
							// this producer. The gate intentionally consumes that candidate
							// membership instead of a trusted fixed component allowlist.
							var projection struct {
								Release    json.RawMessage `json:"release"`
								Exceptions map[string]struct {
									Commit     string   `json:"commit"`
									TreeHash   string   `json:"treeHash"`
									Components []string `json:"components"`
								} `json:"exceptions"`
							}
							if err := json.Unmarshal([]byte(pins), &projection); err != nil {
								t.Fatal(err)
							}
							binding := projection.Exceptions["nvke-os"]
							binding.Components = append(binding.Components, "nvke-cni-calico-diagnostic")
							projection.Exceptions["nvke-os"] = binding
							raw, err := json.Marshal(projection)
							if err != nil {
								t.Fatal(err)
							}
							pins = string(raw)
						}
					}
					changed, err := json.Marshal(plan)
					if err != nil {
						t.Fatal(err)
					}
					output, err := runOSPlanQuery(t, changed, "nvke_source_closure($pins)", "--argjson", "pins", pins)
					if scenario == "release" || scenario == "candidate-declared exception" {
						if err != nil || strings.TrimSpace(string(output)) != "true" {
							t.Fatalf("release source rejected: %v: %s", err, output)
						}
						return
					}
					var exit *exec.ExitError
					if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.TrimSpace(string(output)) != "false" {
						t.Fatalf("source mismatch not rejected: %v: %s", err, output)
					}
				})
			}
		})
	}
}

func TestOSPlanSysconfigRequiresOwnSource(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("OS validation requires jq")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, scenario := range []string{"exact", "changed commit", "changed tree", "release pin", "OS config pin", "missing exception", "extra exception", "missing membership", "ambiguous membership", "other consumer"} {
			t.Run(arch+"/"+scenario, func(t *testing.T) {
				_, plan := nvkeOSScriptPlan(t, arch)
				type sourcePin struct {
					Commit     string   `json:"commit"`
					TreeHash   string   `json:"treeHash"`
					Components []string `json:"components"`
				}
				var pins struct {
					Release    sourcePin            `json:"release"`
					Exceptions map[string]sourcePin `json:"exceptions"`
				}
				if err := json.Unmarshal([]byte(nvkeOSQueryPins(t)), &pins); err != nil {
					t.Fatal(err)
				}
				const sourceName = "nvke-node-sysconfig-source"
				graph := plan.Builds[0].Graph
				var destination string
				for i := range graph.Nodes {
					node := &graph.Nodes[i]
					if node.Kind == ir.KindBuild && node.Component == "nvke-node-sysconfig" {
						destination = node.SourceDest
						if scenario == "other consumer" {
							node.Component = "nvke-cni-calico-diagnostic"
						}
					}
				}
				var source *ir.Node
				for i := range graph.Nodes {
					node := &graph.Nodes[i]
					if node.Kind == ir.KindFetch && destination != "" && node.Dest == destination {
						source = node
					}
				}
				if source == nil {
					t.Fatal("fixture omits the sysconfig source edge")
				}
				switch scenario {
				case "changed commit":
					source.Commit = strings.Repeat("a", 40)
				case "changed tree":
					source.TreeHash = strings.Repeat("a", 40)
				case "release pin":
					source.Commit, source.TreeHash = pins.Release.Commit, pins.Release.TreeHash
				case "OS config pin":
					pin := pins.Exceptions["nvke-os"]
					source.Commit, source.TreeHash = pin.Commit, pin.TreeHash
				case "missing exception":
					delete(pins.Exceptions, sourceName)
				case "extra exception":
					pins.Exceptions["foreign"] = pins.Exceptions[sourceName]
				case "missing membership":
					pin := pins.Exceptions[sourceName]
					pin.Components = nil
					pins.Exceptions[sourceName] = pin
				case "ambiguous membership":
					pin := pins.Exceptions["nvke-os"]
					pin.Components = append(pin.Components, "nvke-node-sysconfig")
					pins.Exceptions["nvke-os"] = pin
				}
				raw, err := json.Marshal(plan)
				if err != nil {
					t.Fatal(err)
				}
				pinJSON, err := json.Marshal(pins)
				if err != nil {
					t.Fatal(err)
				}
				output, err := runOSPlanQuery(t, raw, "nvke_source_closure($pins)", "--argjson", "pins", string(pinJSON))
				// The sysconfig source shares the nvke-os pin, so borrowing it is accepted.
				if scenario == "exact" || scenario == "OS config pin" {
					if err != nil || strings.TrimSpace(string(output)) != "true" {
						t.Fatalf("sysconfig source rejected: %v: %s", err, output)
					}
					return
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.TrimSpace(string(output)) != "false" {
					t.Fatalf("sysconfig source mismatch not rejected: %v: %s", err, output)
				}
			})
		}
	}
}

func nvkeOSQueryPins(t *testing.T) string {
	t.Helper()
	read := func(name string) json.RawMessage {
		raw, err := runCLIWithCapturedStdout(t, newApp(), "nvkr", "catalog", "source-pin",
			"--components", "--data", "inputs/catalogs/node-images", name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// Remove the nvke-os, nvke-spire-agent-source and nvke-node-sysconfig-source exceptions
	// once an NVKE rc includes https://github.com/dsx-ai-factory/nvke/pull/2442.
	exceptions := map[string]json.RawMessage{}
	for _, name := range []string{"nvke-node-sysconfig-source", "nvke-os", "nvke-spire-agent-source"} {
		exceptions[name] = read(name)
	}
	raw, err := json.Marshal(map[string]any{"release": read("nvke-cni-calico-source"), "exceptions": exceptions})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func nvkeOSScriptPlan(t *testing.T, arch string) ([]byte, *factory.Plan) {
	t.Helper()
	root := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	t.Chdir(root)
	input := "inputs"
	raw, err := runCLIWithCapturedStdout(t, newApp(), "nvkr", "run", "plan",
		"--definition", filepath.Join(input, "definitions/diagnostics/os-"+arch+".yaml"),
		"--environment", filepath.Join(input, "environments/local-linux-"+arch+"-kvm.yaml"), "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var plan factory.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	return raw, &plan
}

func runOSPlanQuery(t *testing.T, input []byte, query string, args ...string) ([]byte, error) {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate query module")
	}
	scripts := filepath.Join(filepath.Dir(source), "..", "..", "scripts")
	args = append([]string{"-L", scripts, "-e"}, args...)
	cmd := exec.CommandContext(t.Context(), "jq", append(args, `include "nvke-os-plan"; `+query)...)
	cmd.Stdin = bytes.NewReader(input)
	return cmd.CombinedOutput()
}

func TestNVKETransportOverrideDoesNotRewriteSiblingRepository(t *testing.T) {
	source, err := os.ReadFile(demoScript(t, "nvke-os-local.sh"))
	if err != nil {
		t.Fatal(err)
	}
	const repository = "https://github.com/dsx-ai-factory/nvke.git"
	if !strings.Contains(string(source), `export GIT_CONFIG_VALUE_0="`+repository+`"`) {
		t.Fatal("bootstrap does not use the canonical NVKE transport URL")
	}
	checkout := t.TempDir()
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+checkout+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", repository)
	for _, test := range []struct{ name, repository, want string }{
		{name: "NVKE", repository: repository, want: checkout},
		{name: "sibling", repository: "https://github.com/dsx-ai-factory/nvkr.git", want: "https://github.com/dsx-ai-factory/nvkr.git"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "git", "ls-remote", "--get-url", test.repository)
			output, err := cmd.CombinedOutput()
			if err != nil || strings.TrimSpace(string(output)) != test.want {
				t.Fatalf("transport URL=%q, error=%v, want %q", output, err, test.want)
			}
		})
	}
}

func TestOSDockerBootstrapUsesPrivateSharedTemporaryDirectory(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("OS wrapper requires jq")
	}
	source, err := os.ReadFile(demoScript(t, "nvke-os-local.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]string{
				"scripts/nvke-os-local.sh":                                       string(source),
				"inputs/definitions/diagnostics/os-" + arch + ".yaml":            "fixture",
				"inputs/environments/local-linux-" + arch + "-kvm.yaml":          "fixture",
				"inputs/catalogs/node-images/registry.yaml":                      "fixture",
				"inputs/catalogs/node-images/pins.lock.yaml":                     "fixture",
				"inputs/catalogs/shared/node-images.yaml":                        "fixture",
				"inputs/catalogs/node-images/variants/diagnostic-arm64-kvm.yaml": "fixture",
				"bin/docker":                      "#!/bin/sh\nexit 99\n",
				"bin/uname":                       "#!/bin/sh\ncase \"$1\" in -s) echo Linux;; -m) echo \"$TEST_MACHINE\";; *) exit 99;; esac\n",
				"toolchains/nvkr-packer/build.sh": "#!/bin/sh\nprintf '%s' \"$TMPDIR\" >\"$TEST_TMP_RECORD\"\nexit 42\n",
			}
			for path, contents := range files {
				path = filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			machine := "aarch64"
			if arch == "amd64" {
				machine = "x86_64"
			}
			record := filepath.Join(root, "tmpdir-record")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "scripts/nvke-os-local.sh"), "test-attempt")
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(root, "bin")+":"+os.Getenv("PATH"),
				"CONTAINER_RUNTIME=docker", "NVKE_OS_ARCH="+arch, "NVKE_OS_UBUNTU_VERSION=26.04", "NVKE_LOCAL_CLONE=",
				"TEST_MACHINE="+machine, "TEST_TMP_RECORD="+record)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 42 {
				t.Fatalf("did not reach toolchain preparation: %v\n%s", err, output)
			}
			raw, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(root, ".nvkr/bootstrap/test-attempt/tmp")
			if strings.TrimSpace(string(raw)) != want {
				t.Fatalf("TMPDIR = %q, want %q", raw, want)
			}
			info, err := os.Stat(want)
			if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Fatalf("temporary directory is not private: info=%v, err=%v", info, err)
			}
		})
	}
}

func TestOSBootstrapRejectsUnsupportedRoutesBeforeOutput(t *testing.T) {
	source, err := os.ReadFile(demoScript(t, "nvke-os-local.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, runtime, os, machine, arch, ubuntu, message string
		code                                              int
	}{
		{"removed runtime", "podman", "Linux", "aarch64", "arm64", "26.04", "CONTAINER_RUNTIME must be docker", 2},
		{"macOS requires laptop launcher", "docker", "Darwin", "arm64", "arm64", "26.04", "requires native Linux with Docker and KVM", 1},
		{"crossed architecture", "docker", "Linux", "x86_64", "arm64", "26.04", "requires a native arm64 host", 1},
		{"unsupported Ubuntu", "docker", "Linux", "aarch64", "arm64", "22.04", "NVKE_OS_UBUNTU_VERSION must be 24.04 or 26.04", 2},
		{"Ubuntu point release is not a selector", "docker", "Linux", "aarch64", "arm64", "24.04.5", "NVKE_OS_UBUNTU_VERSION must be 24.04 or 26.04", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{
				"scripts/nvke-os-local.sh": string(source),
				"bin/docker":               "#!/bin/sh\ntouch \"$TEST_RUNTIME_MARKER\"\nexit 99\n",
				"bin/uname":                "#!/bin/sh\ncase \"$1\" in -s) echo \"$TEST_HOST_OS\";; -m) echo \"$TEST_MACHINE\";; *) exit 99;; esac\n",
			}
			for path, contents := range files {
				path = filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), 0700); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(root, "runtime-called")
			cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "scripts/nvke-os-local.sh"), "test-attempt")
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(root, "bin")+":"+os.Getenv("PATH"),
				"CONTAINER_RUNTIME="+test.runtime, "NVKE_OS_ARCH="+test.arch,
				"NVKE_OS_UBUNTU_VERSION="+test.ubuntu,
				"TEST_HOST_OS="+test.os, "TEST_MACHINE="+test.machine, "TEST_RUNTIME_MARKER="+marker)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != test.code || !strings.Contains(string(output), test.message) {
				t.Fatalf("route admission: %v: %s", err, output)
			}
			for _, path := range []string{marker, filepath.Join(root, ".nvkr")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("unsupported route performed work at %s: %v", path, err)
				}
			}
		})
	}
}

// The real CLI compiles both maintained and frozen inputs. Only the native
// toolchain build and final execution are substituted; no Docker or KVM runs.
func TestOSBootstrapFreezesSelectedUbuntuRecipe(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("OS wrapper requires jq")
	}
	repository := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, ubuntu := range []string{"", "24.04"} {
			t.Run(arch+"/"+ubuntu, func(t *testing.T) {
				root, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				for _, directory := range []string{"inputs/definitions/diagnostics", "inputs/environments", "inputs/catalogs/node-images", "inputs/catalogs/shared"} {
					if err := os.CopyFS(filepath.Join(root, directory), os.DirFS(filepath.Join(repository, directory))); err != nil {
						t.Fatal(err)
					}
				}
				for _, file := range []string{"scripts/nvke-os-local.sh", "scripts/nvke-os-plan.jq"} {
					raw, err := os.ReadFile(filepath.Join(repository, file))
					if err != nil {
						t.Fatal(err)
					}
					writeOSBootstrapFixture(t, root, file, string(raw))
				}
				image := "sha256:" + strings.Repeat("e", 64)
				writeOSBootstrapFixture(t, root, "toolchains/nvkr-packer/build.sh", "#!/bin/sh\nprintf '%s\\n' '"+image+"'\n")
				writeOSBootstrapFixture(t, root, "bin/uname", "#!/bin/sh\ncase \"$1\" in -s) echo Linux;; -m) echo \"$TEST_MACHINE\";; *) exit 99;; esac\n")
				writeOSBootstrapFixture(t, root, "bin/docker", `#!/bin/sh
cp "$TEST_RUNNER" .nvkr/bootstrap/test-attempt/nvkr
chmod 700 .nvkr/bootstrap/test-attempt/nvkr
`)
				writeOSBootstrapFixture(t, root, "runner", `#!/bin/sh
if [ "$1" = run ] && [ "$2" = local ]; then
  printf '%s\n' "$@" >"$TEST_RUN_RECORD"
  exit 0
fi
exec "$NVKR_AUTHORING_TEST_EXE" -test.run='^TestAuthoringLabCLIProcess$' -- "$@"
`)
				machine := "aarch64"
				if arch == "amd64" {
					machine = "x86_64"
				}
				ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "scripts/nvke-os-local.sh"), "test-attempt")
				record := filepath.Join(root, "run-record")
				cmd.Env = append(os.Environ(), "PATH="+filepath.Join(root, "bin")+":"+os.Getenv("PATH"),
					"CONTAINER_RUNTIME=docker", "NVKE_OS_ARCH="+arch, "NVKE_OS_UBUNTU_VERSION="+ubuntu, "NVKE_LOCAL_CLONE=",
					"TEST_MACHINE="+machine, "TEST_RUNNER="+filepath.Join(root, "runner"), "TEST_RUN_RECORD="+record,
					"NVKR_AUTHORING_TEST_HELPER=1", "NVKR_AUTHORING_TEST_EXE="+executable)
				if output, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("freezing selected recipe: %v\n%s", err, output)
				}
				raw, err := os.ReadFile(record)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(raw), ".nvkr/inputs/test-attempt/definition-attempt.json\n") {
					t.Fatalf("run did not receive frozen Definition: %s", raw)
				}
				// A later shared-declaration edit must not change an already frozen
				// attempt or force it to read outside its own input directory.
				if err := os.WriteFile(filepath.Join(root, "inputs/catalogs/shared/node-images.yaml"), []byte("changed after freezing\n"), 0600); err != nil {
					t.Fatal(err)
				}
				t.Chdir(root)
				planRaw, err := runCLIWithCapturedStdout(t, newApp(), "nvkr", "run", "plan",
					"--definition", ".nvkr/inputs/test-attempt/definition-attempt.json",
					"--environment", ".nvkr/inputs/test-attempt/environment-local.yaml", "--format", "json")
				if err != nil {
					t.Fatal(err)
				}
				var plan factory.Plan
				if err := json.Unmarshal(planRaw, &plan); err != nil {
					t.Fatal(err)
				}
				assertOSBootstrapImageAccess(t, &plan)
				build := plan.Builds[0]
				rootRaw, err := runOSPlanQuery(t, planRaw, "disk_root")
				if err != nil {
					t.Fatal(err)
				}
				var diskRoot string
				if err := json.Unmarshal(rootRaw, &diskRoot); err != nil {
					t.Fatal(err)
				}
				if build.CatalogSnapshot.Components[diskRoot].ToolchainImages[arch] != image {
					t.Fatal("frozen disk did not bind the observed Packer image")
				}
				agentName := "nvke-agent-diagnostic"
				if ubuntu == "24.04" {
					agentName = "nvke-agent"
				}
				agent := build.CatalogSnapshot.Components[agentName].ToolchainImages[arch]
				if ubuntu == "24.04" {
					if !strings.Contains(build.Name, "ubuntu24") || agent == image || agent != "docker.io/library/golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f" {
						t.Fatalf("Ubuntu 24 selection lost its compatible agent toolchain: output=%s, agent=%s", build.Name, agent)
					}
					// The frozen disk carries exactly the Packer version-pin patch: dropping it restores pins the toolchain refuses.
					if patches := build.CatalogSnapshot.Components[diskRoot].Patches; len(patches) != 1 || patches[0].SHA256 != "sha256:63343836aa3e1057769c19c1aaa1e63ef3b520174cdcf4b5a6bb5ce614c9c227" {
						t.Fatal("frozen disk must carry the Packer version-pin patch and no other source change")
					}
					for _, name := range []string{"native-toolchains.yaml", "ubuntu24.json"} {
						if _, err := os.Stat(filepath.Join(root, ".nvkr/inputs/test-attempt", name)); err != nil {
							t.Fatal(err)
						}
					}
				} else if strings.Contains(build.Name, "ubuntu24") || agent != image {
					t.Fatalf("default recipe changed: output=%s, agent=%s", build.Name, agent)
				}
			})
		}
	}
}

// Read expected consumers from producer IR and utility instructions, rather
// than duplicating the Environment's roots or the access inventory's traversal.
func assertOSBootstrapImageAccess(t *testing.T, plan *factory.Plan) {
	t.Helper()
	type subject struct{ role, image string }
	want := map[string]subject{}
	for _, build := range plan.Builds {
		for _, node := range build.Graph.Nodes {
			switch {
			case node.Kind == ir.KindBuild && node.Toolchain != "":
				want[build.Name+"/"+node.ID] = subject{"producer", node.Toolchain}
			case node.Kind == ir.KindFetch && node.VendorImage != "":
				want[build.Name+"/"+node.ID] = subject{"vendor", node.VendorImage}
			}
		}
	}
	for _, node := range plan.Graph.Nodes {
		if node.IRNode != "" || node.Container == "" {
			continue
		}
		role := "utility"
		if node.Kind == factory.NodeSBOM {
			role = "inspector"
		}
		want[node.ID] = subject{role, node.Container}
	}
	uses, err := plan.ImageUses("local")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]subject{}
	roles := map[string]int{}
	for _, use := range uses {
		if _, duplicate := got[use.ConsumerID]; duplicate {
			t.Fatalf("duplicate image consumer %q", use.ConsumerID)
		}
		got[use.ConsumerID] = subject{use.Role, use.Reference}
		roles[use.Role]++
		route := factory.ImageAnonymous
		if canonical.IsDigest(use.Reference) {
			route = factory.ImageMeasuredLocal
		}
		if use.Route != route || use.Reader != (definition.ToolchainReader{}) {
			t.Fatalf("OS bootstrap changed local/anonymous access: %+v", use)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("image inventory differs from producer IR and utility instructions: got %v, want %v", got, want)
	}
	for _, role := range []string{"producer", "vendor", "utility"} {
		if roles[role] == 0 {
			t.Errorf("OS bootstrap did not exercise %s image access", role)
		}
	}
	// These build-only disk selections deliberately omit SBOM inspection; do not
	// turn the adapter regression into a publication or qualification selection.
	if roles["inspector"] != 0 {
		t.Fatal("build-only OS bootstrap unexpectedly selected an inspector")
	}
}

func writeOSBootstrapFixture(t *testing.T, root, path, contents string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
}
