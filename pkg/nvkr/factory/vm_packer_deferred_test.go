// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

type deferredResolverFunc func(context.Context, *Plan, *pipeline.NodeSession, vmDriverRunConfig) (vmDriverExecutor, error)

func (resolve deferredResolverFunc) Admit(ctx context.Context, plan *Plan, session *pipeline.NodeSession, config vmDriverRunConfig) (vmDriverExecutor, error) {
	return resolve(ctx, plan, session, config)
}

type waitingPackerExecutor struct {
	started, release chan struct{}
	closed           atomic.Bool
}

func (executor *waitingPackerExecutor) RunPacker(ctx context.Context, _ *VMRuntime, _ string, _ ir.Node, _ *vmPackerMaterials) (*pipeline.PackerArtifact, *pipeline.ArtifactResult, error) {
	close(executor.started)
	select {
	case <-executor.release:
		return nil, nil, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func (executor *waitingPackerExecutor) Close() error {
	executor.closed.Store(true)
	return nil
}

func TestDeferredPackerCloseJoinsScheduledCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	inner := &waitingPackerExecutor{started: make(chan struct{}), release: make(chan struct{})}
	executor := &deferredLocalPackerExecutor{
		resolver: deferredResolverFunc(func(context.Context, *Plan, *pipeline.NodeSession, vmDriverRunConfig) (vmDriverExecutor, error) {
			return inner, nil
		}),
		nodes: map[string]Node{"subject": {ID: "disk/build-image", IRNode: "build-image"}},
	}
	finished, closed := make(chan error, 1), make(chan error, 1)
	var workers sync.WaitGroup
	t.Cleanup(func() { cancel(); workers.Wait() })
	workers.Add(1)
	go func() {
		defer workers.Done()
		_, _, err := executor.RunPacker(ctx, nil, "subject", ir.Node{ID: "build-image"}, nil)
		finished <- err
	}()
	select {
	case <-inner.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	workers.Add(1)
	go func() { defer workers.Done(); closed <- executor.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned before scheduled work and cleanup: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(inner.release)
	for _, done := range []<-chan error{finished, closed} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if !inner.closed.Load() {
		t.Fatal("Close returned before executor cleanup")
	}
	_, _, err := executor.RunPacker(ctx, nil, "subject", ir.Node{ID: "build-image"}, nil)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
}

func TestDeferredPackerBindsOwnerAndClosesScheduledExecutor(t *testing.T) {
	for _, tc := range []struct {
		name             string
		runErr, closeErr error
		wrongSubject     bool
	}{
		{name: "success"},
		{name: "run failure", runErr: e.New(e.CodeBuildFailed, "fixture build failure")},
		{name: "close failure", closeErr: errors.New("fixture close failure")},
		{name: "wrong subject", wrongSubject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := &Plan{}
			owner := &LocalRunResult{}
			inner := &fakeVMDriverExecutor{err: tc.runErr, closeErr: tc.closeErr}
			resolver := &fakeVMDriverResolver{executor: inner}
			executor := &deferredLocalPackerExecutor{resolver: resolver, plan: plan, config: vmDriverRunConfig{Owner: owner, Runtime: "docker", DeferProduced: true}, nodes: map[string]Node{"subject": {ID: "disk/build-image", IRNode: "build-image"}}}
			if resolver.calls != 0 {
				t.Fatal("borrowed runtime before scheduled invocation")
			}
			subject := "subject"
			if tc.wrongSubject {
				subject = "sibling"
			}
			artifact, _, err := executor.RunPacker(t.Context(), nil, subject, ir.Node{ID: "build-image"}, nil)
			if artifact != nil {
				_ = artifact.Close()
			}
			if tc.wrongSubject {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				if resolver.calls != 0 {
					t.Fatal("wrong subject reached resolver")
				}
				return
			}
			if resolver.calls != 1 || resolver.config.Owner != owner || resolver.plan != plan || resolver.config.NodeID != "disk/build-image" || resolver.config.DeferProduced || !inner.closed {
				t.Fatalf("lost scheduled owner or cleanup: %+v", resolver)
			}
			if tc.runErr != nil {
				assertFactoryErrorCode(t, err, e.CodeBuildFailed)
			} else if tc.closeErr != nil {
				assertFactoryErrorCode(t, err, e.CodeInternal)
			} else if err != nil {
				t.Fatal(err)
			}
			if err := executor.Close(); err != nil {
				t.Fatal(err)
			}
			_, _, err = executor.RunPacker(t.Context(), nil, subject, ir.Node{ID: "build-image"}, nil)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if resolver.calls != 1 {
				t.Fatal("closed executor reached runtime admission")
			}
		})
	}
}

func TestLocalPackerPreflightDefersUnproducedRuntime(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runtime-backed Packer requires native Linux; exercised by Linux CI")
	}
	_, plan := internalRuntimePlanFixture(t, "linux/"+runtime.GOARCH)
	session, err := pipeline.NewNodeSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	root, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	diagnostics, err := pipeline.NewPackerDiagnosticSink(t.Context(), root)
	_ = root.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer diagnostics.Close()
	digest, err := plan.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	owner := &LocalRunResult{PlanDigest: digest}
	defer owner.Close()
	config := vmDriverRunConfig{Owner: owner, Runtime: "docker", Diagnostics: diagnostics, DeferProduced: true}
	executor, err := (localVMPackerResolver{}).Admit(t.Context(), plan, session, config)
	if err != nil {
		t.Fatal(err)
	}
	defer executor.Close()
	if _, ok := executor.(*deferredLocalPackerExecutor); !ok {
		t.Fatalf("preflight executor = %T", executor)
	}
	// Realization still refuses missing original production. Deferring cannot
	// turn a declared runtime into image authority or bypass evidence admission.
	config.DeferProduced = false
	realized, err := (localVMPackerResolver{}).Admit(t.Context(), plan, session, config)
	assertFactoryErrorCode(t, err, e.CodeGateUnmet)
	if realized != nil {
		t.Fatal("unproduced runtime yielded an executor")
	}
}
