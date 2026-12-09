// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build nvkrbootmock

package factory

// This file exists only in the test-only nvkrbootmock binary. It replaces the
// KVM Packer producer of a local publication profile Run with a synthetic QCOW2
// header so selective boot publication runs end to end without a KVM host.
// Packaging, evidence, signing, publication and boot phases stay production
// code; only their native ARC admission is widened, for every local-profile Plan
// in this build.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const localBootMockBuild = true

func applyLocalBootMock(plan *Plan, options *LocalRunOptions, deps *localRunDeps) {
	if !localBootMock(plan) {
		return
	}
	options.vmResolver = mockVMResolver{}
	deps.admitVMBuilds = func(context.Context, *Plan, string) (map[string]vmAdmission, error) {
		return map[string]vmAdmission{}, nil
	}
	deps.makeDisk = mockDiskProducer
}

// localBootMockBinding names the selected imager's member and profile from the
// Environment's own boot selection without inspecting the synthetic imager. The
// production binding, which inspects the UKI, is bootImagerBinding.
func localBootMockBinding(plan *Plan, output string) *delivery.BinaryBootBinding {
	if !localBootMock(plan) || plan.Environment.Publication.BootSelection == nil {
		return nil
	}
	for _, imager := range plan.Environment.Publication.BootSelection.Imagers {
		if imager.Output == output {
			return &delivery.BinaryBootBinding{Member: imager.Member, Profile: imager.Profile}
		}
	}
	return nil
}

type mockVMResolver struct{}

func (mockVMResolver) Admit(context.Context, *Plan, *pipeline.NodeSession, vmDriverRunConfig) (vmDriverExecutor, error) {
	return mockVMExecutor{}, nil
}

type mockVMExecutor struct{}

func (mockVMExecutor) RunPacker(context.Context, *VMRuntime, string, ir.Node, *vmPackerMaterials) (*pipeline.PackerArtifact, *pipeline.ArtifactResult, error) {
	return nil, nil, e.New(e.CodeEngineCapability, "the mock disk producer never runs Packer")
}

func (mockVMExecutor) Close() error { return nil }

// mockDiskProducer writes a minimal QCOW2 v3 header into the workspace and
// holds it as the producer's artifact, recorded like a real VM build.
func mockDiskProducer(plan *Plan, options *LocalRunOptions) diskProducerCallback {
	return func(ctx context.Context, selected Node, instruction ir.Node) (*pipeline.PackerArtifact, *pipeline.ArtifactResult, error) {
		if selected.IRNode != instruction.ID || instruction.BuilderType != ir.BuilderVMImage || len(instruction.Materials) != 0 {
			return nil, nil, e.New(e.CodeEngineCapability, "the mock disk producer accepts only a material-free vm-image root")
		}
		payload := make([]byte, 512)
		copy(payload[:4], qcow2Magic)
		binary.BigEndian.PutUint32(payload[4:8], 3)
		binary.BigEndian.PutUint32(payload[20:24], 9)
		binary.BigEndian.PutUint64(payload[24:32], 1<<20)
		binary.BigEndian.PutUint32(payload[100:104], qcow2Version3HeaderLen)
		directory := filepath.Join(options.Workspace, "mock-disk")
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return nil, nil, e.Wrap(e.CodeBuildFailed, err, "creating mock disk directory")
		}
		path := filepath.Join(directory, sanitizeLocalNodeID(selected.ID)+".qcow2")
		if err := os.WriteFile(path, payload, 0o600); err != nil {
			return nil, nil, e.Wrap(e.CodeBuildFailed, err, "writing mock disk")
		}
		artifact, err := pipeline.MockPackerArtifact(path)
		if err != nil {
			return nil, nil, err
		}
		input := sha256.Sum256([]byte("nvkr-mock-disk:" + instruction.ID))
		result := &pipeline.ArtifactResult{Component: instruction.Component, OutputType: instruction.OutputType,
			Qualification: pipeline.ArtifactUnqualified, Toolchain: instruction.Toolchain, BuilderType: ir.BuilderVMImage,
			EngineClass: ir.BuilderVMImage, InputDigest: "sha256:" + hex.EncodeToString(input[:]), Path: instruction.ArtifactPath,
			SHA256: artifact.Digest(), Size: artifact.Size()}
		if err := options.materialOwner.recordProducerConsumption(ctx, plan, selected, instruction, result, nil); err != nil {
			return nil, nil, joinFactoryCleanupError(err, artifact.Close(), "closing mock disk artifact")
		}
		return artifact, result, nil
	}
}

// localMockDiskNode returns the in-process role of a mock disk operation:
// "evidence", "package" or "publication", with that output's lifecycle binding.
func localMockDiskNode(plan *Plan, node Node) (LifecycleOutputPlan, string) {
	if !localBootMock(plan) {
		return LifecycleOutputPlan{}, ""
	}
	_, artifacts := planIndex(plan)
	for _, expected := range plan.LifecycleOutputs {
		if expected.Kind != PackageDiskImage {
			continue
		}
		switch node.ID {
		case artifacts["sbom/"+expected.Name].Producer:
			return expected, "evidence"
		case artifacts["package/"+expected.Name].Producer:
			return expected, "package"
		case "package/" + outputPublicationPackage(expected.Name):
			return expected, "publication"
		}
	}
	return LifecycleOutputPlan{}, ""
}

// completeLocalMockDisk runs a mock disk's evidence, package and output-local
// publication package in process, as the ARC grouped executor does. The
// build-provenance packager writes the package with the evidence set, so it
// runs at the evidence operation and the package operation keeps its outputs.
func completeLocalMockDisk(ctx context.Context, plan *Plan, node Node, workspace string, owner *LocalRunResult, stdout io.Writer) error {
	expected, role := localMockDiskNode(plan, node)
	if role == "package" {
		return nil
	}
	relocated, err := relocateFactoryPlan(plan, workspace)
	if err != nil {
		return err
	}
	switch role {
	case "evidence":
		if err := CompleteHostedDiskPublication(ctx, relocated, expected, owner, nil); err != nil {
			return err
		}
		// The local scheduler records both operations itself as each finishes.
		_, artifacts := planIndex(plan)
		owner.diskMu.Lock()
		owner.Nodes = slices.DeleteFunc(owner.Nodes, func(previous LocalNodeResult) bool {
			return previous.ID == node.ID || previous.ID == artifacts["package/"+expected.Name].Producer
		})
		owner.diskMu.Unlock()
		return nil
	case "publication":
		_, artifacts := planIndex(relocated)
		return executePackage(ctx, relocated, planNode(relocated, node.ID), artifacts, stdout)
	default:
		return e.New(e.CodeInternal, "not a mock disk operation")
	}
}
