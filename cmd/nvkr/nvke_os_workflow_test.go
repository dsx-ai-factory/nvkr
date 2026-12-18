// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestOSWorkflowUpstreamPushGuard(t *testing.T) {
	const want = "github.event_name != 'push' || github.repository == 'dsx-ai-factory/nvkr'"
	if got := osValidationWorkflow(t)["select"].If; got != want {
		t.Fatalf("selection guard = %q, want %q to skip fork pushes while allowing manual dispatch", got, want)
	}
}

func TestOSWorkflowBootSmokePublishedRepo(t *testing.T) {
	var smoke osWorkflowStep
	for _, step := range osValidationWorkflow(t)["validate-full"].Steps {
		if step.Name == "Run source-owned boot smoke" {
			smoke = step
		}
	}
	if smoke.Run == "" {
		t.Fatal("missing source-owned boot smoke step")
	}
	pythonErr := exec.CommandContext(t.Context(), "python3", "-c", "import sys; sys.exit(sys.version_info < (3, 12))").Run()
	for _, arch := range []string{"amd64", "arm64"} {
		for _, scenario := range []string{"published tree", "missing archive", "missing tree", "traversal", "oversize"} {
			t.Run(arch+"/"+scenario, func(t *testing.T) {
				if scenario != "missing archive" && pythonErr != nil {
					t.Skip("boot smoke extraction requires Python 3.12 or later")
				}
				root := t.TempDir()
				// Spaces exercise quoting in both extraction and Docker bind arguments.
				candidate := filepath.Join(root, "candidate workspace")
				evidence := filepath.Join(candidate, ".nvkr/evidence")
				if err := os.MkdirAll(evidence, 0700); err != nil {
					t.Fatal(err)
				}
				for name, content := range map[string]string{
					"attempt-" + arch:                 "fixture-attempt\n",
					"toolchain-" + arch + ".image-id": "sha256:" + strings.Repeat("a", 64) + "\n",
				} {
					if err := os.WriteFile(filepath.Join(evidence, name), []byte(content), 0600); err != nil {
						t.Fatal(err)
					}
				}
				files := map[string]string{"debs/dists/binary-" + arch + "/Packages": "fixture\n"}
				// A different attempt must never satisfy the selected attempt.
				if scenario == "missing archive" {
					decoy := filepath.Join(candidate, ".nvkr/runs/other-attempt/nvke-node-image-"+arch+"/out/nvke-image-inputs-diagnostic")
					if err := os.MkdirAll(decoy, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(decoy, "image-inputs.tar"), nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if scenario != "missing archive" {
					archive := filepath.Join(candidate, ".nvkr/runs/fixture-attempt/nvke-node-image-"+arch+"/out/nvke-image-inputs-diagnostic/image-inputs.tar")
					if err := os.MkdirAll(filepath.Dir(archive), 0700); err != nil {
						t.Fatal(err)
					}
					f, err := os.Create(archive)
					if err != nil {
						t.Fatal(err)
					}
					tw := tar.NewWriter(f)
					// Match the source composer's explicit directory entries.
					if scenario != "missing tree" {
						if err := tw.WriteHeader(&tar.Header{Name: "debs/", Typeflag: tar.TypeDir, Mode: 0755}); err != nil {
							t.Fatal(err)
						}
						for name, content := range files {
							if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(content))}); err != nil {
								t.Fatal(err)
							}
							if _, err := tw.Write([]byte(content)); err != nil {
								t.Fatal(err)
							}
						}
						if scenario == "traversal" {
							if err := tw.WriteHeader(&tar.Header{Name: "debs/../../escape", Mode: 0644}); err != nil {
								t.Fatal(err)
							}
						}
					}
					if err := tw.Close(); err != nil {
						t.Fatal(err)
					}
					if scenario == "oversize" {
						if err := f.Truncate((8 << 30) + 1); err != nil {
							t.Fatal(err)
						}
					}
					if err := f.Close(); err != nil {
						t.Fatal(err)
					}
				}
				tools := filepath.Join(root, "tools")
				if err := os.Mkdir(tools, 0700); err != nil {
					t.Fatal(err)
				}
				for name, body := range map[string]string{
					"stat":   "printf '123\\n'\n", // /dev/kvm group lookup, including on macOS.
					"docker": "printf '%s\\0' \"$@\" >\"$DOCKER_ARGS\"\n",
				} {
					if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
						t.Fatal(err)
					}
				}
				argsPath := filepath.Join(root, "docker-args")
				cmd := exec.CommandContext(t.Context(), "bash", "-c", smoke.Run)
				cmd.Dir = candidate
				cmd.Env = append(os.Environ(), "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
					"ARCH="+arch, "GITHUB_WORKSPACE="+root, "DOCKER_ARGS="+argsPath)
				output, runErr := cmd.CombinedOutput()
				raw, readErr := os.ReadFile(argsPath)
				if scenario != "published tree" {
					if runErr == nil || !os.IsNotExist(readErr) {
						t.Fatalf("missing bake input must fail before Docker: run=%v, args=%v, output=%s", runErr, readErr, output)
					}
					return
				}
				if runErr != nil || readErr != nil {
					t.Fatalf("boot smoke shell: run=%v, args=%v: %s", runErr, readErr, output)
				}
				args := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
				joined := "\x00" + strings.Join(args, "\x00") + "\x00"
				for _, want := range []string{
					"--rm", "--pull=never", "--network=none", "--read-only", "--cap-drop=all",
					"--security-opt\x00no-new-privileges", "--device\x00/dev/kvm", "--group-add\x00123",
					"--user\x00" + fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--tmpfs\x00/tmp:rw,nosuid,nodev",
					"--volume\x00" + root + "/.trusted/nvke:/nvke:ro",
					"--env\x00ARCH=" + arch,
					"--env\x00NVKE_PUBLISHED_REPO=/nvke-published-repo",
				} {
					if !strings.Contains(joined, "\x00"+want+"\x00") {
						t.Errorf("boot smoke must retain %q; args=%q", want, args)
					}
				}
				const destination = ",dst=/nvke-published-repo,readonly"
				var repo string
				for i, arg := range args {
					if i > 0 && args[i-1] == "--mount" && strings.HasPrefix(arg, "type=bind,src=") && strings.HasSuffix(arg, destination) {
						repo = strings.TrimSuffix(strings.TrimPrefix(arg, "type=bind,src="), destination)
					}
				}
				if repo == "" {
					t.Fatal("boot smoke did not mount the published repository read-only")
				}
				for i, arg := range args {
					if i > 0 && args[i-1] == "--volume" && strings.HasSuffix(arg, ":/work:rw") {
						work := strings.TrimSuffix(arg, ":/work:rw")
						if repo == work || strings.HasPrefix(repo, work+string(filepath.Separator)) {
							t.Fatal("published repository is also exposed through the writable work mount")
						}
					}
				}
				for name, want := range files {
					got, err := os.ReadFile(filepath.Join(repo, strings.TrimPrefix(name, "debs/")))
					if err != nil || string(got) != want {
						t.Fatalf("mounted repository must contain exact bake input %s: %q, %v", name, got, err)
					}
				}
			})
		}
	}
}

// Remove this two-pin exception test; tracked in
// https://github.com/dsx-ai-factory/nvkr/issues/839.
func TestOSWorkflowNVKESourceHandoffPreservesBothPins(t *testing.T) {
	for _, tool := range []string{"git", "jq", "timeout", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("source handoff requires %s", tool)
		}
	}
	jobs := osValidationWorkflow(t)
	workspace := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	var fetch, pack, unpack string
	for _, step := range jobs["fetch-nvke-source"].Steps {
		switch step.Name {
		case "Check out exact pinned NVKE source":
			fetch = step.Run
		case "Authenticate and package credential-free source":
			pack = step.Run
		}
	}
	for _, step := range jobs["validate-full"].Steps {
		if step.Name == "Authenticate and unpack pinned NVKE source" {
			unpack = step.Run
		}
	}
	if fetch == "" || pack == "" || unpack == "" {
		t.Fatal("missing source handoff steps")
	}
	seed := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", seed}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_COUNT=0")
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, raw)
		}
		return strings.TrimSpace(string(raw))
	}
	git("init")
	var pins []map[string]string
	for _, content := range []string{"release", "imds"} {
		if err := os.WriteFile(filepath.Join(seed, "source"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "source")
		git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--no-gpg-sign", "-m", content)
		pins = append(pins, map[string]string{"commit": git("rev-parse", "HEAD"), "treeHash": git("rev-parse", "HEAD^{tree}")})
	}
	for _, scenario := range []string{"both exact pins", "wrong release tree"} {
		t.Run(scenario, func(t *testing.T) {
			selected := []map[string]string{{"commit": pins[0]["commit"], "treeHash": pins[0]["treeHash"]}, pins[1]}
			if scenario == "wrong release tree" {
				selected[0]["treeHash"] = strings.Repeat("a", 40)
			}
			raw, err := json.Marshal(selected)
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			script := strings.ReplaceAll(fetch, "https://github.com/dsx-ai-factory/nvke", `"${TEST_NVKE_REPOSITORY}"`) + "\n" + pack
			cmd := exec.CommandContext(t.Context(), "bash", "-ec", script)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_COUNT=0",
				"GITHUB_WORKSPACE="+workspace,
				"TEST_NVKE_REPOSITORY="+seed, "NVKE_REF="+pins[1]["commit"], "NVKE_COMMIT="+pins[1]["commit"],
				"NVKE_TREE="+pins[1]["treeHash"], "NVKE_SOURCES="+string(raw), "GITHUB_OUTPUT="+filepath.Join(root, "output"))
			output, err := cmd.CombinedOutput()
			if scenario == "wrong release tree" {
				if err == nil {
					t.Fatal("wrong release tree was handed off")
				}
				if _, err := os.Stat(filepath.Join(root, ".handoff/nvke-source.tar")); !os.IsNotExist(err) {
					t.Fatal("invalid source produced an archive")
				}
				return
			}
			if err != nil {
				t.Fatalf("two-commit handoff: %v: %s", err, output)
			}
			archive, err := os.ReadFile(filepath.Join(root, ".handoff/nvke-source.tar"))
			if err != nil {
				t.Fatal(err)
			}
			outputs, err := os.ReadFile(filepath.Join(root, "output"))
			if err != nil {
				t.Fatal(err)
			}
			digest, ok := strings.CutPrefix(strings.TrimSpace(string(outputs)), "archive_digest=")
			if !ok || len(digest) != 64 {
				t.Fatal("source package omitted its archive digest")
			}
			for _, receive := range []string{"valid archive", "wrong archive digest", "wrong other pin tree"} {
				t.Run(receive, func(t *testing.T) {
					// Transfer only the archive and its declared digest to a clean receiver;
					// the validator comes from the runner's trusted workflow checkout.
					receiver := t.TempDir()
					if err := os.Mkdir(filepath.Join(receiver, ".trusted-transfer"), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(receiver, ".trusted-transfer/nvke-source.tar"), archive, 0600); err != nil {
						t.Fatal(err)
					}
					receivedDigest, receivedPins := digest, string(raw)
					if receive == "wrong archive digest" {
						receivedDigest = "0" + digest[1:]
						if receivedDigest == digest {
							receivedDigest = "1" + digest[1:]
						}
					}
					if receive == "wrong other pin tree" {
						// Keep the selected IMDS HEAD/tree and archive digest correct;
						// only the other (release) pin's tree is substituted.
						receivedPins = strings.Replace(string(raw), pins[0]["treeHash"], pins[1]["treeHash"], 1)
					}
					cmd := exec.CommandContext(t.Context(), "bash", "-ec", unpack)
					cmd.Dir = receiver
					cmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+workspace,
						"NVKE_COMMIT="+pins[1]["commit"], "NVKE_TREE="+pins[1]["treeHash"],
						"NVKE_SOURCES="+receivedPins, "SOURCE_ARCHIVE_DIGEST="+receivedDigest)
					output, err := cmd.CombinedOutput()
					if receive != "valid archive" {
						if err == nil {
							t.Fatal("receiver accepted unauthenticated source")
						}
						if receive == "wrong archive digest" {
							if !strings.Contains(string(output), "FAILED") {
								t.Fatalf("receiver did not reject the checksum: %v: %s", err, output)
							}
							if _, err := os.Stat(filepath.Join(receiver, ".trusted")); !os.IsNotExist(err) {
								t.Fatal("receiver extracted an archive with the wrong digest")
							}
							return
						}
						cmd = exec.CommandContext(t.Context(), "git", "-C", filepath.Join(receiver, ".trusted/nvke"), "rev-parse", "HEAD", "HEAD^{tree}")
						cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_COUNT=0")
						output, err = cmd.CombinedOutput()
						if err != nil || strings.TrimSpace(string(output)) != pins[1]["commit"]+"\n"+pins[1]["treeHash"] {
							t.Fatalf("wrong-other-tree control did not retain the correct selected HEAD/tree: %v: %s", err, output)
						}
						return
					}
					if err != nil {
						t.Fatalf("two-commit unpack: %v: %s", err, output)
					}
					for _, pin := range pins {
						consumer := t.TempDir()
						for _, args := range [][]string{
							{"init"},
							{"-c", "protocol.file.allow=always", "fetch", "--depth=1", "file://" + filepath.Join(receiver, ".trusted/nvke"), pin["commit"]},
							{"rev-parse", "FETCH_HEAD^{tree}"},
						} {
							cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", consumer}, args...)...)
							cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_COUNT=0")
							output, err := cmd.CombinedOutput()
							if err != nil {
								t.Fatalf("consumer fetch: %v: %s", err, output)
							}
							if args[0] == "rev-parse" && strings.TrimSpace(string(output)) != pin["treeHash"] {
								t.Fatalf("consumer received another tree: %s", output)
							}
						}
					}
				})
			}
		})
	}
}

// Keep these validation checks after the temporary two-pin exception is removed.
// TestOSWorkflowTransfersExactSourceCommit covers the permanent single-pin handoff.
func TestOSWorkflowNVKESourceHandoffRejectsInvalidLists(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("source handoff requires jq")
	}
	jobs := osValidationWorkflow(t)
	workspace := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	valid := `[{"commit":"` + strings.Repeat("a", 40) + `","treeHash":"` + strings.Repeat("b", 40) + `"}]`
	for _, boundary := range []struct{ job, step string }{
		{"fetch-nvke-source", "Check out exact pinned NVKE source"},
		{"fetch-nvke-source", "Authenticate and package credential-free source"},
		{"validate-full", "Authenticate and unpack pinned NVKE source"},
	} {
		t.Run(boundary.step, func(t *testing.T) {
			var script string
			for _, step := range jobs[boundary.job].Steps {
				if step.Name == boundary.step {
					script = step.Run
				}
			}
			if script == "" {
				t.Fatal("missing source handoff step")
			}
			for _, row := range []struct {
				name, sources string
			}{
				{"malformed JSON", "["},
				{"empty array", "[]"},
				{"empty input", ""},
				{"two valid arrays", valid + "\n" + valid},
				{"valid then empty array", valid + "\n[]"},
				{"empty then valid array", "[]\n" + valid},
				{"failed iteration", "null"},
				{"object instead of array", `{ "commit": "` + strings.Repeat("a", 40) + `", "treeHash": "` + strings.Repeat("b", 40) + `" }`},
				{"missing fields", `[{}]`},
				{"non-string commit", `[{"commit":1,"treeHash":"` + strings.Repeat("b", 40) + `"}]`},
				{"commit trailing newline", `[{"commit":"` + strings.Repeat("a", 40) + `\n","treeHash":"` + strings.Repeat("b", 40) + `"}]`},
				{"tree trailing newline", `[{"commit":"` + strings.Repeat("a", 40) + `","treeHash":"` + strings.Repeat("b", 40) + `\n"}]`},
				{"valid then malformed row", `[{"commit":"` + strings.Repeat("a", 40) + `","treeHash":"` + strings.Repeat("b", 40) + `"},{"commit":"invalid","treeHash":null}]`},
			} {
				t.Run(row.name, func(t *testing.T) {
					root := t.TempDir()
					cmd := exec.CommandContext(t.Context(), "bash", "-ec", script)
					cmd.Dir = root
					cmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+workspace, "NVKE_SOURCES="+row.sources)
					output, err := cmd.CombinedOutput()
					if exit, ok := err.(*exec.ExitError); !ok || (exit.ExitCode() != 4 && exit.ExitCode() != 5) {
						t.Fatalf("source-list failure must stop the step with jq status: %v: %s", err, output)
					}
					entries, err := os.ReadDir(root)
					if err != nil || len(entries) != 0 {
						t.Fatalf("invalid list performed handoff work: %v, %v", entries, err)
					}
				})
			}
		})
	}
}

func TestOSWorkflowToolchainLockGate(t *testing.T) {
	var source osWorkflowStep
	for _, step := range osValidationWorkflow(t)["select"].Steps {
		if step.Name == "Resolve the recipe-owned NVKE source pin" {
			source = step
		}
	}
	// Execute the actual workflow expression, not a second implementation of
	// its trust policy. These delimiters identify its existing literal jq input.
	const invocation = "jq -n -e --slurpfile candidate \"${candidate_lock}\" \\\n  --slurpfile reviewed toolchains/nvkr-packer/toolchain.lock.json '\n"
	_, gateAndRemainder, invocationFound := strings.Cut(source.Run, invocation)
	if !invocationFound {
		t.Fatal("workflow lock gate must invoke jq -n -e with the actual candidate and reviewed files")
	}
	// Stop before candidate catalog resolution: this fixture supplies lock files,
	// not a candidate checkout. Catalog layouts have separate shell-execution tests.
	gateTail, _, gateFound := strings.Cut(gateAndRemainder, "catalog_dir=\"$(bash scripts/nvke-os-catalog-dir.sh")
	if !gateFound {
		t.Fatal("workflow lock gate boundary is missing")
	}
	gateScript := invocation + gateTail
	_, tail, found := strings.Cut(source.Run, "--slurpfile reviewed toolchains/nvkr-packer/toolchain.lock.json '\n")
	if !found {
		t.Fatal("workflow lock gate is missing")
	}
	expression, _, found := strings.Cut(tail, "' >/dev/null || {")
	if !found {
		t.Fatal("workflow lock gate closing delimiter is missing")
	}
	root := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	reviewed := filepath.Join(root, "toolchains/nvkr-packer/toolchain.lock.json")
	raw, err := os.ReadFile(reviewed)
	if err != nil {
		t.Fatal(err)
	}
	validID := "sha256:" + strings.Repeat("a", 64)
	for _, row := range []struct {
		name       string
		mutate     func(map[string]any)
		duplicate  bool
		accept     bool
		diagnostic string
	}{
		{name: "checked-in Docker-only lock", accept: true},
		{name: "observed native Docker IDs", mutate: func(lock map[string]any) {
			lock["localDockerImages"] = map[string]any{"amd64": validID, "arm64": validID}
		}, accept: true},
		{name: "missing Docker IDs", mutate: func(lock map[string]any) { delete(lock, "localDockerImages") }, diagnostic: "missing localDockerImages"},
		{name: "missing native architecture", mutate: func(lock map[string]any) {
			lock["localDockerImages"] = map[string]any{"arm64": validID}
		}, diagnostic: "expected exactly amd64 and arm64"},
		{name: "additional architecture", mutate: func(lock map[string]any) {
			lock["localDockerImages"] = map[string]any{"amd64": nil, "arm64": nil, "riscv64": nil}
		}, diagnostic: "expected exactly amd64 and arm64"},
		{name: "malformed image ID", mutate: func(lock map[string]any) {
			lock["localDockerImages"] = map[string]any{"amd64": nil, "arm64": "mutable:tag"}
		}, diagnostic: "image IDs must be null or exact sha256 digests"},
		{name: "non-string image ID", mutate: func(lock map[string]any) {
			lock["localDockerImages"] = map[string]any{"amd64": nil, "arm64": 1}
		}, diagnostic: "image IDs must be null or exact sha256 digests"},
		{name: "legacy Podman IDs", mutate: func(lock map[string]any) {
			lock["localPodmanImages"] = map[string]any{"amd64": nil, "arm64": nil}
		}, diagnostic: "legacy localPodmanImages is unsupported"},
		{name: "legacy local IDs", mutate: func(lock map[string]any) {
			delete(lock, "localDockerImages")
			lock["localImages"] = map[string]any{"amd64": nil, "arm64": nil}
		}, diagnostic: "legacy localImages is unsupported"},
		{name: "mixed legacy local IDs", mutate: func(lock map[string]any) {
			lock["localImages"] = map[string]any{"amd64": nil, "arm64": nil}
		}, diagnostic: "legacy localImages is unsupported"},
		{name: "source pin substitution", mutate: func(lock map[string]any) {
			lock["validatedNVKE"].(map[string]any)["commit"] = strings.Repeat("a", 40)
		}, diagnostic: "mismatched locked fields: validatedNVKE"},
		{name: "archive pin substitution", mutate: func(lock map[string]any) {
			lock["go"].(map[string]any)["archives"].(map[string]any)["arm64"] = validID
		}, diagnostic: "mismatched locked fields: go"},
		{name: "additional trusted field", mutate: func(lock map[string]any) { lock["unknown"] = true }, diagnostic: "mismatched locked fields: unknown"},
		{name: "duplicate document", duplicate: true, diagnostic: "exactly one JSON document"},
	} {
		t.Run(row.name, func(t *testing.T) {
			var lock map[string]any
			if err := json.Unmarshal(raw, &lock); err != nil {
				t.Fatal(err)
			}
			if row.mutate != nil {
				row.mutate(lock)
			}
			candidateBytes, err := json.Marshal(lock)
			if err != nil {
				t.Fatal(err)
			}
			if row.duplicate {
				candidateBytes = append(append(candidateBytes, '\n'), candidateBytes...)
			}
			candidate := filepath.Join(t.TempDir(), "candidate.json")
			if err := os.WriteFile(candidate, candidateBytes, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "jq", "-n", "-e", "--slurpfile", "candidate", candidate,
				"--slurpfile", "reviewed", reviewed, expression)
			output, err := cmd.CombinedOutput()
			if (err == nil) != row.accept {
				t.Fatalf("workflow gate accepted=%t, want %t: %v: %s", err == nil, row.accept, err, output)
			}
			if !row.accept {
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || strings.TrimSpace(string(output)) != "false" {
					t.Fatalf("gate did not reject by policy: %v: %s", err, output)
				}
			}
			// Execute the real shell invocation and its diagnostic handler too.
			// Policy rows alone cannot detect a missing workflow jq -e flag.
			cmd = exec.CommandContext(t.Context(), "bash", "-euc", gateScript)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "candidate_lock="+candidate)
			output, err = cmd.CombinedOutput()
			if (err == nil) != row.accept || row.diagnostic != "" && !strings.Contains(string(output), row.diagnostic) {
				t.Fatalf("workflow invocation/diagnostic accepted=%t, want %t, diagnostic=%q: %v: %s", err == nil, row.accept, row.diagnostic, err, output)
			}
			for _, line := range strings.Split(string(output), "\n") {
				if strings.TrimSpace(line) == "mismatched locked fields:" {
					t.Fatal("workflow printed an empty locked-field mismatch diagnostic")
				}
			}
		})
	}
}

type osWorkflowStep struct {
	Name, Run, Uses, ID, If string
	Env                     map[string]string
}

type osWorkflowJob struct {
	If          string
	Permissions map[string]string
	Steps       []osWorkflowStep
}

func osValidationWorkflow(t *testing.T) map[string]osWorkflowJob {
	t.Helper()
	root := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "nvke-os-validation.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]osWorkflowJob
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow.Jobs
}

func TestOSWorkflowPreflightSelection(t *testing.T) {
	jobs := osValidationWorkflow(t)
	var selection, preflight, full string
	var requiresKVMTest bool
	for _, step := range jobs["select"].Steps {
		if step.Name == "Validate selection" {
			selection = step.Run
		}
	}
	for _, step := range jobs["validate-kvm"].Steps {
		if step.Uses != "" {
			t.Fatal("permission probe must not check out source or invoke an external action")
		}
		if step.Name == "Admit native KVM runner" {
			preflight = step.Run
		}
	}
	for _, step := range jobs["validate-full"].Steps {
		if step.Name == "Admit native KVM runner" {
			full = step.Run
		}
		if step.Name == "Check guarded Packer dispatch on the admitted KVM runner" {
			requiresKVMTest = step.Env["NVKR_REQUIRE_KVM_TEST"] == "1" &&
				strings.Contains(step.Run, "^TestRunPackerContainerClassifiesBuildExit$")
		}
	}
	if selection == "" || preflight == "" || preflight != full {
		t.Fatal("probe and full build must execute the same KVM admission script")
	}
	if !requiresKVMTest {
		t.Fatal("full validation must require the guarded Packer dispatch cases to execute")
	}
	probe := jobs["validate-kvm"]
	if probe.If != "needs.select.outputs.mode == 'preflight'" || probe.Permissions == nil || len(probe.Permissions) != 0 {
		t.Fatal("permission probe must be preflight-only with no token permissions")
	}
	if jobs["fetch-nvke-source"].If != "needs.select.outputs.mode == 'full'" ||
		jobs["validate-full"].If != "needs.select.outputs.mode == 'full'" {
		t.Fatal("preflight must not admit a source-credential job or image build")
	}
	// A PR-gating checkout can be shallow and have no origin/main. Model the
	// selection history locally instead of depending on the caller's Git refs.
	repo := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	git("config", "user.name", "Workflow Test")
	git("config", "user.email", "workflow@example.invalid")
	git("-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "main fixture")
	main := git("rev-parse", "HEAD")
	git("update-ref", "refs/remotes/origin/main", main)
	git("-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "candidate fixture")
	head := git("rev-parse", "HEAD")
	for _, test := range []struct {
		name, mode, ref, commit, event, mirror, retain, workflow string
		want                                                     bool
	}{
		{name: "exact branch probe", mode: "preflight", ref: "refs/heads/probe", commit: head, want: true},
		{name: "different workflow commit", mode: "preflight", ref: "refs/heads/probe", commit: main},
		{name: "full from branch", mode: "full", ref: "refs/heads/probe", commit: head},
		{name: "toolchain from branch", mode: "toolchain", ref: "refs/heads/probe", commit: head},
		{name: "tag probe", mode: "preflight", ref: "refs/tags/probe", commit: head},
		{name: "mirror probe", mode: "preflight", ref: "refs/heads/probe", commit: head, mirror: "59"},
		{name: "image upload probe", mode: "preflight", ref: "refs/heads/probe", commit: head, retain: "true"},
		{name: "main full dispatch", mode: "full", ref: "refs/heads/main", commit: main, want: true},
		{name: "trusted full image retention", mode: "full", ref: "refs/heads/main", commit: main, workflow: main, retain: "true", want: true},
		{name: "candidate image retention", mode: "full", ref: "refs/heads/main", commit: main, workflow: head, retain: "true"},
		{name: "main merge push", ref: "refs/heads/main", commit: main, event: "push", want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := test.event
			if event == "" {
				event = "workflow_dispatch"
			}
			retain := test.retain
			if retain == "" {
				retain = "false"
			}
			eventSHA := head
			if event == "push" {
				eventSHA = main
			}
			workflowSHA := test.workflow
			if workflowSHA == "" {
				workflowSHA = eventSHA
			}
			cmd := exec.CommandContext(t.Context(), "bash", "-c", selection)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "EVENT_NAME="+event, "EVENT_REF="+test.ref, "EVENT_SHA="+eventSHA, "WORKFLOW_SHA="+workflowSHA,
				"DISPATCH_COMMIT="+test.commit, "DISPATCH_MODE="+test.mode, "DISPATCH_ARCH=both",
				"DISPATCH_MIRROR_PR="+test.mirror, "DISPATCH_RETAIN_QCOW2="+retain,
				"GH_TOKEN=", "REPOSITORY=dsx-ai-factory/nvkr", "GITHUB_OUTPUT="+filepath.Join(t.TempDir(), "outputs"))
			output, err := cmd.CombinedOutput()
			if (err == nil) != test.want {
				t.Fatalf("selection error=%v, want accepted=%t: %s", err, test.want, output)
			}
			if test.name == "candidate image retention" && !strings.Contains(string(output), "NVKR-E-ENGINE-CAPABILITY") {
				t.Fatalf("candidate retention was not rejected by the capability gate: %s", output)
			}
		})
	}
}
