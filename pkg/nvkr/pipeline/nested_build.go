// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// NestedBuildAdmission is a process-local receipt for one exact instruction,
// native daemon and image after a bounded namespace probe. It is not artifact
// verification or a continuing grant over mutable daemon state.
type NestedBuildAdmission struct {
	instruction []byte
	runtime     string
	image       *PreparedImage
}

// AdmitNestedBuild requires both the producer request and independent Environment
// policy before any image preparation. Factory calls it before source acquisition
// and again at the build boundary; source and package bytes confer no privilege.
func AdmitNestedBuild(ctx context.Context, node ir.Node, runtime string, profiles []string, access ImageAccess) (*NestedBuildAdmission, error) {
	if err := requireRunContext(ctx, "nested-build admission"); err != nil {
		return nil, err
	}
	if err := execution.ValidateBuildKitProfiles(profiles); err != nil {
		return nil, err
	}
	if node.BuildKitProfile == "" || node.BuildKitProfileGrant != node.BuildKitProfile ||
		!slices.Contains(profiles, node.BuildKitProfile) || filepath.Base(runtime) != "docker" ||
		(access != ImageAnonymous && access != ImagePreparedOnly) {
		return nil, e.New(e.CodeEngineCapability, "nested-build requires an explicitly allowed producer and credential-free Docker route")
	}
	if err := node.Validate(); err != nil {
		return nil, err
	}
	if !node.SourceReadOnly || node.WriteDir == "" || len(node.Materials) != 0 || node.ToolchainProducer != nil {
		return nil, e.New(e.CodeEngineCapability, "nested-build requires isolated source/output and its pinned rootless service")
	}
	// Image preparation checks the daemon's native architecture before pulling.
	image, err := PrepareContainerImage(ctx, runtime, node.Toolchain, node.Platform, access)
	if err != nil {
		return nil, err
	}
	if err := probeNestedNamespaces(ctx, runtime, image); err != nil {
		return nil, err
	}
	raw, err := canonical.Marshal(node)
	if err != nil {
		return nil, err
	}
	return &NestedBuildAdmission{instruction: raw, runtime: runtime, image: image}, nil
}

func probeNestedNamespaces(ctx context.Context, runtime string, image *PreparedImage) error {
	return probeNestedNamespacesWithTimeout(ctx, runtime, image, time.Minute)
}

func probeNestedNamespacesWithTimeout(ctx context.Context, runtime string, image *PreparedImage, timeout time.Duration) error {
	name := containerName(ir.Node{ID: "nested-preflight"})
	args := []string{"run", "--rm", "--name", name, "--platform", image.platform, "--network=none"}
	args = append(args, buildKitRuntimeArgs(runtime)...)
	// A shell inside the container starts rootlesskit. On the one Ubuntu 24.04 host
	// exercised, which restricts unprivileged user namespaces, the host's AppArmor
	// profile for rootlesskit applies only then; as the container's first process
	// rootlesskit is refused.
	args = append(args, image.subject, "sh", "-ec",
		"exec rootlesskit unshare -Urnm sh -ec 'mount -t tmpfs tmpfs /tmp; umount /tmp'")
	run := func(opts RunOptions, args ...string) error {
		opts.Runtime, opts.preparedImage = runtime, image
		return runContainerRuntime(opts, args...)
	}
	cleanup := func(ctx context.Context, grace time.Duration, _ string, names []string) error {
		return removeIsolatedContainer(ctx, grace, runtime, names)
	}
	if err := runBoundedContainer(ctx, name, timeout, args, io.Discard, io.Discard, run, cleanup); err != nil {
		// The runner classifies the execution before independent cleanup, so
		// preserve caller cancellation and the probe's own deadline alike.
		var coded *e.Error
		if errors.As(err, &coded) && coded.Code == e.CodeTimeout {
			return e.Wrap(e.CodeTimeout, err, "nested-build namespace probe canceled")
		}
		return e.Wrap(e.CodeEngineCapability, err, "nested-build user/mount namespace probe failed")
	}
	return nil
}

func (receipt *NestedBuildAdmission) require(node ir.Node, runtime string) error {
	raw, err := canonical.Marshal(node)
	if err != nil {
		return err
	}
	if receipt == nil || receipt.image == nil || receipt.runtime != runtime ||
		!bytes.Equal(receipt.instruction, raw) {
		return e.New(e.CodeEngineCapability, "nested-build requires its original instruction and namespace admission receipt")
	}
	return nil
}

// This changes only the daemon's inner entitlement allowlist. The outer UID,
// namespace options and source/output transport remain the ordinary rootless
// settings. The recipe must also request the entitlement on its build client.
func (receipt *NestedBuildAdmission) runtimeArgs() []string {
	return buildKitArgsWithDaemonFlags(receipt.runtime, buildKitDaemonFlags+" --allow-insecure-entitlement security.insecure")
}
