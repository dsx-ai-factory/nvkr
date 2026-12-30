// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"path/filepath"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/containerruntime"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func admitBuildKit(node ir.Node, opts RunOptions) error {
	if opts.CollectImagerInventory && (node.BuildKitProfile == "" || node.BuilderType != ir.BuilderBuildKit) {
		return e.New(e.CodeEngineCapability, "mkosi inventory requires the nested imager producer")
	}
	if node.BuildKitProfile != "" {
		if err := opts.NestedBuild.require(node, opts.Runtime); err != nil {
			return err
		}
	} else if opts.NestedBuild != nil {
		return e.New(e.CodeEngineCapability, "undeclared nested-build admission")
	}
	if node.BuilderType != ir.BuilderBuildKit {
		return nil
	}
	if opts.Package {
		return e.New(e.CodeEngineCapability, "rootless BuildKit does not support legacy packaging")
	}
	if !node.SourceReadOnly || node.WriteDir == "" || len(node.Materials) != 0 {
		return e.New(e.CodeEngineCapability, "rootless BuildKit requires isolated source/output and does not support material inputs")
	}
	if err := containerruntime.Validate(opts.Runtime); err != nil {
		return e.New(e.CodeEngineCapability,
			"rootless BuildKit requires the Docker or Podman runtime adapter")
	}
	return nil
}

const buildKitDaemonFlags = "--oci-worker-snapshotter=overlayfs"

// The outer BuildKit container runs as UID 1000 with its documented
// rootless namespace permissions. It gets neither a host runtime socket nor
// credentials. Overlayfs avoids copying entire source/toolchain trees for each
// Dockerfile step and requires a kernel supporting unprivileged overlay mounts.
// It needs no /dev/fuse; an unsupported host fails rather than falling back to
// the native snapshotter's unbounded full-tree copies. Rootless Podman on an
// SELinux host also needs label separation disabled for this container so the
// nested BuildKit worker can mount proc and devpts. This grants no host device,
// runtime socket, credential, or privileged-container access.
func buildKitRuntimeArgs(runtime string) []string {
	return buildKitArgsWithDaemonFlags(runtime, buildKitDaemonFlags)
}

func buildKitArgsWithDaemonFlags(runtime, daemonFlags string) []string {
	args := []string{"--user", "1000:1000", "--security-opt", "seccomp=unconfined",
		"--security-opt", "apparmor=unconfined", "--security-opt", "systempaths=unconfined",
	}
	if filepath.Base(runtime) == "podman" {
		args = append(args, "--security-opt", "label=disable")
	}
	return append(args, "--entrypoint", "", "-e", "BUILDKITD_FLAGS="+daemonFlags)
}
