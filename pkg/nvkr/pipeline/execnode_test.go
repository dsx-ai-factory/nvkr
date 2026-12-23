// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestExecNodeDryRun(t *testing.T) {
	var buf bytes.Buffer
	toolchain := "registry.example/toolchain@sha256:" + repeatHex("c")
	fetch := testFetchNode("fetch-kubernetes", "https://example.test/kubernetes", testSourceCommit, testSourceTree, "kubernetes", toolchain, "sha256:"+repeatHex("d"))
	n := completeTestBuild(ir.Node{
		ID: "build-kubelet", Kind: ir.KindBuild, Component: "kubelet",
		BuilderType: "oci-hermetic", Command: []string{"make", "kubelet"},
		Toolchain: toolchain, ArtifactPath: "_output/kubelet", WriteDir: "_output",
	}, fetch)
	if _, err := (Local{}).ExecNode(n, RunOptions{Ctx: context.Background(), DryRun: true, Stdout: &buf}); err != nil {
		t.Fatalf("dry-run exec-node must succeed: %v", err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("exec-node:kubelet")) {
		t.Fatalf("dry-run did not describe the node:\n%s", buf.String())
	}
}

func TestExecNodeRefusesDeclaredBuildWithoutEnforceableIsolation(t *testing.T) {
	toolchain := "registry.example/toolchain@sha256:" + repeatHex("c")
	fetch := testFetchNode("fetch-kubernetes", "https://example.test/kubernetes", testSourceCommit, testSourceTree, "kubernetes", toolchain, "sha256:"+repeatHex("d"))
	base := completeTestBuild(ir.Node{
		ID: "build-kubelet", Kind: ir.KindBuild, Component: "kubelet",
		BuilderType: "oci-hermetic", Command: []string{"make", "kubelet"},
		Toolchain: toolchain, ArtifactPath: "_output/kubelet", WriteDir: "_output",
	}, fetch)
	for _, mutation := range []func(*ir.Node){
		func(n *ir.Node) { n.SourceReadOnly = false },
		func(n *ir.Node) { n.WriteDir = "" },
	} {
		n := base
		mutation(&n)
		if _, err := (Local{}).ExecNode(n, RunOptions{Ctx: context.Background(), DryRun: true}); code(err) != "NVKR-E-ENGINE-CAPABILITY" {
			t.Fatalf("unisolated build must fail closed, got %v", err)
		}
	}
}

func TestExecNodeBuildAsCaller(t *testing.T) {
	toolchain := "registry.example/toolchain@sha256:" + repeatHex("c")
	fetch := testFetchNode("fetch-source", "https://example.test/source", testSourceCommit, testSourceTree, "source", toolchain, "sha256:"+repeatHex("d"))
	build := completeTestBuild(ir.Node{ID: "build-test", Kind: ir.KindBuild, Component: "test"}, fetch)
	for _, tc := range []struct {
		name   string
		node   ir.Node
		launch bool
		allow  bool
	}{
		{"isolated", build, true, os.Getuid() != 0},
		{"direct", build, false, false},
		{"fetch", fetch, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (Local{}).ExecNode(tc.node, RunOptions{Ctx: t.Context(), Launch: tc.launch, DryRun: true, BuildAsCaller: true})
			if tc.allow && err != nil || !tc.allow && code(err) != e.CodeEngineCapability {
				t.Fatalf("allow=%t, got %v", tc.allow, err)
			}
		})
	}
	_, err := (Local{}).ExecNode(build, RunOptions{Ctx: t.Context(), Launch: true, DryRun: true, BuildAsCaller: true, Runtime: "podman"})
	if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "rootful Docker") {
		t.Fatalf("expected Docker-only refusal, got %v", err)
	}
}

func TestExecNodeBuildAsCallerAdmission(t *testing.T) {
	// Vary one condition at a time, independently of IR validation and host UID.
	for _, tc := range []struct {
		name   string
		mutate func(*ir.Node, *RunOptions)
		uid    int
		allow  bool
		info   string
	}{
		{"default Docker", nil, 1001, true, ""},
		{"Docker path", func(_ *ir.Node, o *RunOptions) { o.Runtime = "/usr/bin/docker" }, 1001, true, ""},
		{"Podman", func(_ *ir.Node, o *RunOptions) { o.Runtime = "/usr/bin/podman" }, 1001, false, ""},
		{"unknown", func(_ *ir.Node, o *RunOptions) { o.Runtime = "other" }, 1001, false, ""},
		{"direct", func(_ *ir.Node, o *RunOptions) { o.Launch = false }, 1001, false, ""},
		{"fetch", func(n *ir.Node, _ *RunOptions) { n.Kind = ir.KindFetch }, 1001, false, ""},
		{"BuildKit", func(n *ir.Node, _ *RunOptions) { n.BuilderType = ir.BuilderBuildKit }, 1001, false, ""},
		{"writable source", func(n *ir.Node, _ *RunOptions) { n.SourceReadOnly = false }, 1001, false, ""},
		{"no output", func(n *ir.Node, _ *RunOptions) { n.WriteDir = "" }, 1001, false, ""},
		{"root", nil, 0, false, ""},
		{"rootless daemon", nil, 1001, false, `["name=seccomp,profile=builtin","name=rootless"]`},
		{"remapped daemon", nil, 1001, false, `["name=userns","name=cgroupns"]`},
		{"no security options", nil, 1001, false, "null"},
		{"unreadable daemon", nil, 1001, false, "error"},
		{"empty security options", nil, 1001, true, "[]"},
		{"object answer", nil, 1001, false, `{"name":"rootless"}`},
		{"non-string option", nil, 1001, false, "[1]"},
		{"dry run skips the daemon", func(_ *ir.Node, o *RunOptions) { o.DryRun = true }, 1001, true, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := ir.Node{Kind: ir.KindBuild, BuilderType: ir.BuilderOCIHermetic, SourceReadOnly: true, WriteDir: "out"}
			opts := RunOptions{Launch: true, BuildAsCaller: true}
			if tc.mutate != nil {
				tc.mutate(&n, &opts)
			}
			info := tc.info
			if info == "" {
				info = `["name=seccomp,profile=builtin","name=cgroupns"]`
			}
			err := admitBuildAsCaller(n, opts, tc.uid, func() ([]byte, error) {
				if info == "error" {
					return nil, fmt.Errorf("daemon unavailable")
				}
				return []byte(info + "\n"), nil
			})
			if tc.allow && err != nil || !tc.allow && code(err) != e.CodeEngineCapability {
				t.Fatalf("allow=%t, got %v", tc.allow, err)
			}
		})
	}
}

func TestExecNodeBuildAsCallerArgs(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(fmt.Sprintf("caller=%t", caller), func(t *testing.T) {
			fetch, dir, opts := pristineClosureFixture(t)
			opts = withDefaults(opts)
			fetch.VendorSpecDigest, _ = fetchVendorSpecDigest(fetch)
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
			// Capture the actual launcher argv and supply only its expected output.
			const script = `#!/bin/sh
set -eu
printf '%s\n' "$@" >&2
for arg do
  case "$arg" in *:/src/out) printf artifact > "${arg%:/src/out}/fixture"; exit 0 ;; esac
done
exit 1
`
			opts.Runtime = filepath.Join(t.TempDir(), "docker")
			if err := os.WriteFile(opts.Runtime, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			opts.Stderr, opts.BuildAsCaller, opts.Launch = &stderr, caller, true
			opts.reap = newReaper(t.Context(), opts.Runtime)
			defer opts.reap.close()
			if _, err := (Local{}).build(build, opts); err != nil {
				t.Fatalf("build: %v (%s)", err, &stderr)
			}
			args := strings.Split(stderr.String(), "\n")
			i := slices.Index(args, "--user")
			if !caller && i != -1 || caller && (i < 0 || i >= slices.Index(args, build.Toolchain) ||
				args[i+1] != fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()) || slices.Contains(args[i+1:], "--user")) {
				t.Fatalf("unexpected Docker arguments: %q", args)
			}
		})
	}
}

func TestExecNodeVerifyIsNoop(t *testing.T) {
	res, err := (Local{}).ExecNode(ir.Node{ID: "verify", Kind: ir.KindVerify}, RunOptions{Ctx: context.Background()})
	if err != nil || res != nil {
		t.Fatalf("verify node is orchestration, exec-node should no-op: %v %v", res, err)
	}
}

func TestAdmitCallerIdentityRuntime(t *testing.T) {
	if err := AdmitCallerIdentityRuntime(t.Context(), "/usr/bin/podman"); code(err) != e.CodeEngineCapability {
		t.Fatalf("expected Docker-only refusal, got %v", err)
	}
	//nolint:staticcheck // the nil context is the case under test
	if err := AdmitCallerIdentityRuntime(nil, ""); err == nil {
		t.Fatal("nil context admitted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := admitCallerDaemon(ctx, func() ([]byte, error) { return nil, ctx.Err() })
	if code(err) != e.CodeTimeout {
		t.Fatalf("canceled probe: want %s, got %v", e.CodeTimeout, err)
	}
}
