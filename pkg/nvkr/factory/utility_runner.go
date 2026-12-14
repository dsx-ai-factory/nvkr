// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// utilityRunnerLocation describes only the two maintained helper transports.
// Runtime, image, network and platform come from the admitted execution owner;
// these private paths are not another authored execution contract.
type utilityRunnerLocation struct {
	runtime                  string
	imageAccess              pipeline.ImageAccess
	mountSource, mountTarget string
	helper, plan, planDigest string
	user                     string
	home                     bool
	publicationRunContext    bool
	developmentRunContext    bool
	internalToolSBOM         bool
	runtimeImage             *pipeline.ProducedImage
	packageProfile           *definition.PackageInspectionProfile
	// localRun crosses to the helper so a contained package names the Run-wide
	// local profile invocation.
	localRun time.Time
	// local marks a helper its local Run launched; see ExecuteLocalNode.
	local bool
}

// localRunEnvironment names a local profile Run's start to its contained helper,
// which localRunFromEnvironment reads back.
func (location utilityRunnerLocation) localRunEnvironment() []string {
	if location.localRun.IsZero() {
		return nil
	}
	return []string{"-e", localRunStartedVariable + "=" + location.localRun.Format(time.RFC3339Nano)}
}

// executeUtilityNode is shared by local orchestration and hosted helper steps.
// The caller validates its complete Plan before invoking this private launcher.
func executeUtilityNode(ctx context.Context, node Node, location utilityRunnerLocation, stdout, stderr io.Writer) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "utility execution requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "utility execution canceled")
	}
	if location.runtimeImage != nil {
		image := location.runtimeImage
		location.runtimeImage = nil
		location.imageAccess = pipeline.ImagePreparedOnly
		return image.Use(ctx, location.runtime, node.Platform, func(reference string) error {
			node.Container = reference
			return executeUtilityNode(ctx, node, location, stdout, stderr)
		})
	}
	prepared, err := pipeline.PrepareContainerImage(ctx, location.runtime, node.Container, node.Platform, location.imageAccess)
	if err != nil {
		return err
	}
	network := "bridge"
	if node.Network == ir.NetworkNone {
		network = "none"
	}
	name := "nvkr-factory-" + sanitizeLocalNodeID(node.ID) + "-" + strconv.Itoa(os.Getpid())
	args := []string{"run", "--rm", "--name", name, "--network", network, "--platform", node.Platform}
	if profile := location.packageProfile; profile != nil {
		if node.Network != ir.NetworkNone {
			return e.New(e.CodeEngineCapability, "package scanner requires offline execution")
		}
		if err := profile.Validate(node.Platform); err != nil {
			return err
		}
		bounded, cancel := context.WithTimeout(ctx, time.Duration(profile.TimeoutSeconds)*time.Second)
		defer cancel()
		ctx = bounded
		args = append(args, "--cap-drop=ALL", "--security-opt=no-new-privileges", "--memory", strconv.FormatUint(profile.Resources.MemoryMiB, 10)+"m",
			"--cpu-period=100000", "--cpu-quota", strconv.FormatUint(profile.Resources.CPUMillis*100, 10),
			"--tmpfs", "/tmp:rw,nosuid,nodev,size="+strconv.FormatUint(profile.Resources.EphemeralStorageMiB, 10)+"m")
	}
	if location.publicationRunContext {
		// Only public runner identity crosses this offline packaging boundary.
		for _, key := range []string{"GITHUB_ACTIONS", "GITHUB_SERVER_URL", "GITHUB_REPOSITORY", "GITHUB_WORKFLOW_REF", "GITHUB_RUN_ID", "GITHUB_RUN_ATTEMPT"} {
			args = append(args, "-e", key)
		}
	}
	args = append(args, location.localRunEnvironment()...)
	if location.developmentRunContext {
		for _, key := range []string{"GITHUB_EVENT_NAME", "GITHUB_REF"} {
			args = append(args, "-e", key)
		}
	}
	if location.home {
		args = append(args, "-e", "HOME=/tmp")
	}
	if location.user != "" {
		args = append(args, "--user", location.user)
	}
	args = append(args, "-v", location.mountSource+":"+location.mountTarget, "-w", "/workspace",
		node.Container, location.helper, "factory", "execute-node", "--plan", location.plan, "--node", node.ID, "--workspace", ".nvkr/factory")
	if location.internalToolSBOM {
		args = append(args, "--internal-tool-sbom")
	}
	if location.local {
		args = append(args, "--local")
	}
	if location.planDigest != "" {
		args = append(args, "--plan-digest", location.planDigest)
	}
	if err := prepared.RequireFor(ctx, location.runtime, node.Container, node.Platform); err != nil {
		return err
	}
	args = append([]string{args[0], "--pull=never"}, args[1:]...)
	cmd := exec.CommandContext(ctx, location.runtime, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runErr := ownedcmd.Run(ctx, cmd)
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, _ = ownedcmd.CombinedOutput(cleanupCtx, location.runtime, "rm", "-f", name)
	cancel()
	return classifyContext(ctx, runErr)
}
