// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// Fixed container paths of an isolated command.
const (
	IsolatedSourcePath = "/src"
	IsolatedCachePath  = "/cache"
	IsolatedInputsPath = "/inputs"
	// IsolatedReportsPath holds a writable report directory, when the caller gives one.
	IsolatedReportsPath = "/reports"
	isolatedTempPath    = "/tmp"
)

// IsolatedMount mounts one host file or directory read-only at a container
// path beneath /inputs.
type IsolatedMount struct {
	Source, Target string
}

// IsolatedCommand runs one argument vector in a pinned image under fixed
// isolation: the invoking non-root user's UID and GID, a read-only root filesystem, all
// capabilities dropped, no new privileges and a private /tmp. Source is mounted
// read-only at /src and Cache writable at /cache; Inputs are read-only beneath
// /inputs, and Reports, when set, is writable at /reports. Offline removes all
// network access. Callers choose the command, environment, inputs, report
// directory and network for each phase; they cannot add other mounts, devices
// or privileges. The caller establishes and admits the image pin: Image is
// passed to the runtime unchanged, must already be a digest-qualified
// reference and present, and is never pulled at launch.
type IsolatedCommand struct {
	Image, Platform string
	Source, Cache   string
	// WorkingDirectory is relative to /src; empty runs from /src.
	WorkingDirectory string
	Inputs           []IsolatedMount
	// Reports is an optional host directory the command may write reports to.
	Reports string
	Command []string
	// Environment holds NAME=value bindings.
	Environment []string
	Offline     bool
	Timeout     time.Duration
}

var isolatedEnvironmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// AdmitIsolatedCommandUser refuses to run isolated commands as root. They run
// as the invoking UID, and without user-namespace remapping UID 0 in the
// container is root on the host if the container is ever escaped.
func AdmitIsolatedCommandUser() error { return admitIsolatedUser(os.Getuid()) }

func admitIsolatedUser(uid int) error {
	if uid == 0 {
		return e.New(e.CodeEngineCapability, "isolated commands must not run as root; run NVKR as an unprivileged user")
	}
	return nil
}

// RunIsolatedCommand runs the command to completion or its timeout. It refuses
// root before any runtime work. A started container is registered for bounded
// force-removal before it starts. A process exit status is preserved for
// errors.As; timeout and cancellation are CodeTimeout.
func RunIsolatedCommand(ctx context.Context, command IsolatedCommand, stdout, stderr io.Writer) error {
	if err := AdmitIsolatedCommandUser(); err != nil {
		return err
	}
	err := runIsolatedCommand(ctx, containerName(ir.Node{ID: "validation"}), command, stdout, stderr, runContainerRuntime, removeIsolatedContainer)
	var coded *e.Error
	if err == nil || errors.As(err, &coded) {
		return err
	}
	return e.Wrap(e.CodeBuildFailed, err, "running isolated command")
}

func runIsolatedCommand(ctx context.Context, name string, command IsolatedCommand, stdout, stderr io.Writer,
	run func(RunOptions, ...string) error, cleanup reaperCleanupCommand) error {
	if ctx == nil || !command.valid() {
		return e.New(e.CodeUsage, "invalid isolated command")
	}
	if ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, stopCause(ctx), "isolated command canceled")
	}
	return runBoundedContainer(ctx, name, command.Timeout, command.arguments(name), stdout, stderr, run, cleanup)
}

func (c IsolatedCommand) valid() bool {
	if (c.Platform != "linux/amd64" && c.Platform != "linux/arm64") || c.Image == "" || strings.HasPrefix(c.Image, "-") ||
		!filepath.IsAbs(c.Source) || !filepath.IsAbs(c.Cache) || (c.Reports != "" && !filepath.IsAbs(c.Reports)) || len(c.Command) == 0 || c.Command[0] == "" || c.Timeout <= 0 {
		return false
	}
	if c.WorkingDirectory != "" && (path.IsAbs(c.WorkingDirectory) || path.Clean(c.WorkingDirectory) != c.WorkingDirectory ||
		c.WorkingDirectory == ".." || strings.HasPrefix(c.WorkingDirectory, "../")) {
		return false
	}
	for _, binding := range c.Environment {
		if !isolatedEnvironmentName.MatchString(binding) {
			return false
		}
	}
	targets := map[string]bool{}
	for _, input := range c.Inputs {
		target := input.Target
		if !filepath.IsAbs(input.Source) || path.Clean(target) != target || !strings.HasPrefix(target, IsolatedInputsPath+"/") || targets[target] {
			return false
		}
		targets[target] = true
	}
	return true
}

// dockerProxyVariables are the variables the Docker client fills from its
// configured proxies when a container does not set them.
var dockerProxyVariables = []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy",
	"FTP_PROXY", "ftp_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"}

func (c IsolatedCommand) arguments(name string) []string {
	// The caller admitted the image; launching never pulls, so an evicted or
	// replaced image cannot be materialized implicitly.
	args := []string{"run", "--pull", "never", "--name", name, "--rm", "--init", "--platform", c.Platform,
		"--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--workdir", path.Join(IsolatedSourcePath, c.WorkingDirectory),
		"--tmpfs", isolatedTempPath + ":rw,exec,mode=1777", "--mount", isolatedMount(c.Source, IsolatedSourcePath, true),
		"--mount", isolatedMount(c.Cache, IsolatedCachePath, false)}
	if c.Offline {
		args = append(args, "--network", "none")
	}
	if c.Reports != "" {
		args = append(args, "--mount", isolatedMount(c.Reports, IsolatedReportsPath, false))
	}
	for _, input := range c.Inputs {
		args = append(args, "--mount", isolatedMount(input.Source, input.Target, true))
	}
	set := map[string]bool{}
	for _, binding := range c.Environment {
		set[strings.SplitN(binding, "=", 2)[0]] = true
		args = append(args, "--env", binding)
	}
	// Bind every proxy variable the command did not set to empty, so the
	// Docker client cannot inject its configured proxies, which may carry
	// credentials, into either phase.
	for _, name := range dockerProxyVariables {
		if !set[name] {
			args = append(args, "--env", name+"=")
		}
	}
	// The command's executable replaces the image's entrypoint and default
	// command, so an image entrypoint cannot run in place of the command.
	args = append(args, IsolatedEntrypointFlag+c.Command[0], c.Image)
	return append(args, c.Command[1:]...)
}

// IsolatedEntrypointFlag prefixes the command's executable in one container
// engine argument, which callers bounding argument lengths must count.
const IsolatedEntrypointFlag = "--entrypoint="

// ErrCommandTimedOut marks an isolated command stopped by its own timeout, as
// opposed to its caller's cancellation or deadline.
var ErrCommandTimedOut = fmt.Errorf("isolated command exceeded its timeout: %w", context.DeadlineExceeded)

// ErrContainerNotRemoved marks an error whose container could not be confirmed
// removed after a failed, timed-out or canceled run. The run's own error stays
// primary; errors.Is reports this cleanup failure separately.
var ErrContainerNotRemoved = errors.New("container removal not confirmed")

// removeIsolatedContainer force-removes the containers with their anonymous
// volumes, which an image's VOLUME declaration can create, and, when removal
// reports an error, confirms each is gone. `--rm` has usually removed a container
// whose process exited, so `docker rm -fv` then fails although nothing is left.
func removeIsolatedContainer(ctx context.Context, grace time.Duration, docker string, names []string) error {
	remove := execCmd(RunOptions{Ctx: ctx}, docker, append([]string{"rm", "-fv"}, names...)...)
	remove.WaitDelay = grace
	removeErr := runOwnedCommand(ctx, remove)
	if removeErr == nil {
		return nil
	}
	for _, name := range names {
		cmd := execCmd(RunOptions{Ctx: ctx}, docker, "ps", "--all", "--filter", "name="+name, "--format", "{{.Names}}")
		cmd.WaitDelay = grace
		out, err := outputOwnedCommand(ctx, cmd)
		if err != nil || slices.Contains(strings.Fields(string(out)), name) {
			return errors.Join(removeErr, err)
		}
	}
	return nil
}

// runBoundedContainer uses the existing runtime boundary and cleanup registry.
// Registration precedes process start, and the timeout starts once the container
// is registered; cleanup has an independent bounded context and is joined
// before returning. A command that returned successfully stays successful even
// if cancellation arrives before cleanup. A container that could not be confirmed removed
// is reported with ErrContainerNotRemoved alongside the run's own error.
func runBoundedContainer(ctx context.Context, name string, timeout time.Duration, args []string, stdout, stderr io.Writer,
	run func(RunOptions, ...string) error, cleanup reaperCleanupCommand) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	owned, release := context.WithCancelCause(ctx)
	defer release(nil)
	reap := newReaperWithCleanup(owned, "docker", cleanup)
	defer reap.close()
	if err := registerContainer(RunOptions{Ctx: owned, reap: reap}, name); err != nil {
		return err
	}
	bounded, cancel := context.WithTimeoutCause(owned, timeout, ErrCommandTimedOut)
	defer cancel()
	// The command's timeout also starts the registered container's cleanup.
	stopLink := context.AfterFunc(bounded, func() { release(context.Cause(bounded)) })
	defer stopLink()
	opts := RunOptions{Ctx: bounded, Runtime: "docker", Stdout: stdout, Stderr: stderr, reap: reap}
	err := run(opts, args...)
	// Classify a failed execution before independently bounded cleanup, whose
	// deadline must not turn an already-completed failure into a timeout. The
	// cause records which stopped it first: this command's timeout
	// (ErrCommandTimedOut) or the caller's cancellation or deadline.
	var executionErr error
	if err != nil && bounded.Err() != nil {
		executionErr = stopCause(bounded)
	}
	if err == nil {
		reap.forget(name)
	}
	cancel()
	release(nil)
	reap.close()
	if executionErr != nil {
		err = e.Wrap(e.CodeTimeout, executionErr, "container execution canceled")
	}
	removal := reap.removalError()
	if removal == nil {
		return err
	}
	// Keep the cleanup cause as text only: an exit status of `docker rm` or
	// `docker ps` must never be read as the run's own exit status.
	removal = fmt.Errorf("%w: %s", ErrContainerNotRemoved, removal.Error())
	if err == nil {
		return e.Wrap(e.CodeBuildFailed, removal, "removing container %s", name)
	}
	return errors.Join(err, removal)
}

// isolatedMount renders one --mount value; CSV quoting keeps commas and quotes in paths literal.
func isolatedMount(source, target string, readonly bool) string {
	var output strings.Builder
	writer := csv.NewWriter(&output)
	fields := []string{"type=bind", "src=" + source, "dst=" + target}
	if readonly {
		fields = append(fields, "readonly")
	}
	_ = writer.Write(fields)
	writer.Flush()
	return strings.TrimSuffix(output.String(), "\n")
}
