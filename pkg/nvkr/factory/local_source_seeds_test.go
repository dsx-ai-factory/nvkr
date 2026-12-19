// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

type failingSeedSessionCloser struct{ err error }

func (closer failingSeedSessionCloser) Close()                {}
func (closer failingSeedSessionCloser) CloseWithError() error { return closer.err }

func TestFinishLocalRunSeedCleanupFailureClosesPayload(t *testing.T) {
	for _, completed := range []bool{false, true} {
		t.Run(fmt.Sprint(completed), func(t *testing.T) {
			seedErr, payloadErr := errors.New("seed cleanup"), errors.New("payload cleanup")
			payload := &fakeDiskProducerResult{closeErr: payloadErr}
			result := &LocalRunResult{}
			if err := result.recordDiskCompletion(diskProducerCompletion{NodeID: "build-image", Payload: fakeDiskPayload(payload)}); err != nil {
				t.Fatal(err)
			}
			var primary error
			if !completed {
				primary = e.New(e.CodeBuildFailed, "producer failed")
			}
			err := finishLocalRun(result, failingSeedSessionCloser{err: seedErr}, completed, primary)
			if !payload.closed || !errors.Is(err, seedErr) || !errors.Is(err, payloadErr) {
				t.Fatalf("closed=%t error=%v; want payload closed and both cleanup errors", payload.closed, err)
			}
			want := e.CodeInternal
			if primary != nil {
				want = e.CodeBuildFailed
			}
			if factoryErrorCode(err) != want {
				t.Fatalf("error=%v, want %s", err, want)
			}
		})
	}
}

func TestLocalSeedCompilationIdentity(t *testing.T) {
	plan := buildOnlyPlan(t, "")
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Plan=%s", digest)
	if digest != "sha256:271da9c7e1b24a2642b9b2caa051886517f9a3cd8abadcfb20aef6d408958f66" {
		t.Fatalf("Plan differs from main b715b19af: %s", digest)
	}
	for _, build := range plan.Builds {
		t.Logf("Build %s=%s", build.Name, build.BuildDigest)
		if build.BuildDigest != "sha256:3602e567c35b827dffe583591078bb8c2b8e04f1ae1f42e5a2dc2b3e94281255" {
			t.Fatalf("Build differs from main b715b19af: %s", build.BuildDigest)
		}
	}
}

func TestLocalRunSharesFetchesAcrossTargets(t *testing.T) {
	for _, jobs := range []int{1, 4} {
		t.Run(fmt.Sprint(jobs), func(t *testing.T) {
			base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
			if err != nil {
				t.Fatal(err)
			}
			remote := t.TempDir()
			if err := os.WriteFile(filepath.Join(remote, "input"), []byte("pinned input\n"), 0644); err != nil {
				t.Fatal(err)
			}
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			runGit := func(args ...string) string {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), git, append([]string{"-C", remote, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
				raw, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("fixture git %v: %v: %s", args, err, raw)
				}
				return strings.TrimSpace(string(raw))
			}
			runGit("init", "-q")
			runGit("add", ".")
			runGit("commit", "-qm", "fixture")
			commit, tree := runGit("rev-parse", "HEAD"), runGit("rev-parse", "HEAD^{tree}")
			for _, name := range []string{"containerd", "kubelet"} {
				component := base.Components[name]
				component.Repo, component.Commit, component.TreeHash = "https://example.test/shared", commit, tree
				component.VendorCommand = nil
				base.Components[name] = component
			}
			stack, err := catalog.ApplyStack(base)
			if err != nil {
				t.Fatal(err)
			}
			definition, environment := fixtureInputs("local-seed", "first", "")
			second := definition.Outputs[0]
			second.Name = "second"
			definition.Outputs = append(definition.Outputs, second)
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			before, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(t.TempDir())
			tools := t.TempDir()
			counter := filepath.Join(tools, "fetches")
			// The local Git owner admits this explicit local repository redirect.
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "url."+remote+".insteadOf")
			t.Setenv("GIT_CONFIG_VALUE_0", "https://example.test/shared")
			script := fmt.Sprintf("#!/bin/sh\nfor arg do\n [ \"$arg\" != fetch ] || printf 'fetch\\n' >> %q\ndone\nexec %q \"$@\"\n", counter, git)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			deps := localRunDeps{
				prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil },
				executeNode: func(ctx context.Context, plan *Plan, node Node, options LocalRunOptions, runners map[string]string) error {
					if node.Kind == NodeFetch {
						return executeLocalFactoryNode(ctx, plan, node, options, runners)
					}
					return nil // Producer and utility work are outside this acquisition test.
				},
			}
			result, err := runLocal(t.Context(), plan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/run", Jobs: jobs, Stdout: io.Discard, Stderr: io.Discard}), deps)
			if err != nil {
				t.Fatal(err)
			}
			defer result.Close()
			raw, err := os.ReadFile(counter)
			if err != nil {
				t.Fatal(err)
			}
			count := strings.Count(string(raw), "fetch\n")
			t.Logf("local factory Run jobs=%d remote fetches=%d", jobs, count)
			if count != 1 {
				t.Fatalf("remote fetches=%d, want 1", count)
			}
			after, err := canonical.Marshal(plan)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("local execution changed Plan bytes: %v", err)
			}
			seeds, err := filepath.Glob(".nvkr/run/.source-seed-*")
			if err != nil || len(seeds) != 0 {
				t.Fatalf("Run retained source seeds: %v: %v", seeds, err)
			}
		})
	}
}
