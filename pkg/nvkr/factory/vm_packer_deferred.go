// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"sync"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// A deferred executor retains only the validated selection and original Run
// owner. It holds no image or native bundle: each scheduled disk invocation
// acquires and closes its own executor after runtime evidence is available.
type deferredLocalPackerExecutor struct {
	mu       sync.Mutex
	active   sync.WaitGroup
	closed   bool
	resolver vmDriverResolver
	plan     *Plan
	session  *pipeline.NodeSession
	config   vmDriverRunConfig
	nodes    map[string]Node
}

func (executor *deferredLocalPackerExecutor) RunPacker(ctx context.Context, runtime *VMRuntime,
	subject string, node ir.Node, materials *vmPackerMaterials,
) (artifact *pipeline.PackerArtifact, result *pipeline.ArtifactResult, returnedErr error) {
	executor.mu.Lock()
	if executor.closed {
		executor.mu.Unlock()
		return nil, nil, e.New(e.CodeEngineCapability, "deferred Packer executor is closed")
	}
	executor.active.Add(1)
	executor.mu.Unlock()
	defer executor.active.Done()
	selected, ok := executor.nodes[subject]
	if !ok || selected.IRNode != node.ID {
		return nil, nil, e.New(e.CodePipelineDrift, "deferred Packer subject has no exact admitted node")
	}
	config := executor.config
	config.NodeID, config.DeferProduced = selected.ID, false
	admitted, err := executor.resolver.Admit(ctx, executor.plan, executor.session, config)
	if err != nil {
		return nil, nil, err
	}
	if admitted == nil {
		return nil, nil, e.New(e.CodeEngineCapability, "deferred Packer resolver returned no executor")
	}
	defer func() {
		returnedErr = joinFactoryCleanupError(returnedErr, admitted.Close(), "closing scheduled Packer executor")
	}()
	return admitted.RunPacker(ctx, runtime, subject, node, materials)
}

func (executor *deferredLocalPackerExecutor) Close() error {
	executor.mu.Lock()
	executor.closed = true
	executor.mu.Unlock()
	executor.active.Wait()
	return nil
}
