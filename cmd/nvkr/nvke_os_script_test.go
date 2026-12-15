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
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestOSPlanQueriesSelectDisk(t *testing.T) {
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
			var disk ir.Node
			for _, node := range build.Graph.Nodes {
				if node.Kind == ir.KindBuild && node.BuilderType == ir.BuilderVMImage {
					disk = node
				}
			}
			if disk.Component != root {
				t.Fatalf("query selected %q, want %q", root, disk.Component)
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
		for _, scenario := range []string{"exact", "changed commit", "changed tree", "release pin", "OS config pin", "split exception", "split exception tree", "missing exception", "extra exception", "missing membership", "ambiguous membership", "other consumer"} {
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
				case "split exception", "split exception tree":
					// Keep the exception and its fetch consumers internally consistent.
					// Only the equality with nvke-os must reject this split group.
					pin := pins.Exceptions[sourceName]
					if scenario == "split exception" {
						pin.Commit = strings.Repeat("a", 40)
					} else {
						pin.TreeHash = strings.Repeat("a", 40)
					}
					pins.Exceptions[sourceName] = pin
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
				"bin/docker": "#!/bin/sh\nexit 99\n",
				"bin/uname":  "#!/bin/sh\ncase \"$1\" in -s) echo Linux;; -m) echo \"$TEST_MACHINE\";; *) exit 99;; esac\n",
				"bin/make":   "#!/bin/sh\nprintf '%s' \"$TMPDIR\" >\"$TEST_TMP_RECORD\"\nexit 42\n",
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
				t.Fatalf("did not reach runner compilation: %v\n%s", err, output)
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

// Runner compilation is substituted; the launcher must hand the maintained
// selection to Run without building a container image beforehand.
func TestOSBootstrapSelectsRuntimeProducingRecipe(t *testing.T) {
	source, err := os.ReadFile(demoScript(t, "nvke-os-local.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, ubuntu := range []string{"26.04", "24.04"} {
			t.Run(arch+"/"+ubuntu, func(t *testing.T) {
				root := t.TempDir()
				definition := "inputs/definitions/diagnostics/os-" + arch + ".yaml"
				if ubuntu == "24.04" {
					definition = "inputs/definitions/diagnostics/ubuntu24/definition-" + arch + ".yaml"
				}
				environment := "inputs/environments/local-linux-" + arch + "-kvm.yaml"
				writeOSBootstrapFixture(t, root, "scripts/nvke-os-local.sh", string(source))
				writeOSBootstrapFixture(t, root, definition, "selected definition")
				writeOSBootstrapFixture(t, root, environment, "selected environment")
				writeOSBootstrapFixture(t, root, "bin/uname", "#!/bin/sh\ncase \"$1\" in -s) echo Linux;; -m) echo \"$TEST_MACHINE\";; *) exit 99;; esac\n")
				writeOSBootstrapFixture(t, root, "bin/docker", "#!/bin/sh\ntouch \"$TEST_RUNTIME_MARKER\"\nexit 99\n")
				writeOSBootstrapFixture(t, root, "bin/make", `#!/bin/sh
set -eu
test "$GOENV" = off
test "$GOWORK" = off
test "$GOFLAGS" = ''
test "$GOTOOLCHAIN" = local
for argument in "$@"; do
  case "$argument" in
    BIN=*) cp "$TEST_RUNNER" "${argument#BIN=}"; exit 0 ;;
  esac
done
exit 99
`)
				writeOSBootstrapFixture(t, root, "runner", "#!/bin/sh\nprintf '%s\\n' \"$@\" >\"$TEST_RUN_RECORD\"\n")
				machine := "aarch64"
				if arch == "amd64" {
					machine = "x86_64"
				}
				record := filepath.Join(root, "run-record")
				marker := filepath.Join(root, "runtime-called")
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				command := exec.CommandContext(ctx, "bash", filepath.Join(root, "scripts/nvke-os-local.sh"), "test-attempt", "3")
				command.Env = append(os.Environ(), "PATH="+filepath.Join(root, "bin")+":"+os.Getenv("PATH"),
					"GOENV=ambient", "GOWORK=ambient", "GOFLAGS=-tags=ambient", "GOTOOLCHAIN=auto",
					"CONTAINER_RUNTIME=docker", "NVKE_OS_ARCH="+arch, "NVKE_OS_UBUNTU_VERSION="+ubuntu, "NVKE_LOCAL_CLONE=",
					"TEST_MACHINE="+machine, "TEST_RUNNER="+filepath.Join(root, "runner"), "TEST_RUN_RECORD="+record, "TEST_RUNTIME_MARKER="+marker)
				if output, err := command.CombinedOutput(); err != nil {
					t.Fatalf("launch selected recipe: %v\n%s", err, output)
				}
				raw, err := os.ReadFile(record)
				if err != nil {
					t.Fatal(err)
				}
				want := []string{"run", "local", "--definition", definition, "--environment", environment,
					"--attempt", "test-attempt", "--attempts-root", ".nvkr/runs", "--runner-source", ".", "--jobs", "3", "--runtime", "docker", "--ui=plain"}
				if got := strings.Fields(string(raw)); !slices.Equal(got, want) {
					t.Fatalf("Run selection = %q, want %q", got, want)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("launcher performed container work before Run: %v", err)
				}
			})
		}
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
