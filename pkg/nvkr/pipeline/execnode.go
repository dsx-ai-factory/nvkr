// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/containerruntime"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// nestedBuildDeadline caps source materialization, private-volume preparation,
// build execution and output collection after the nested admission probe.
// Cleanup retains its independent bounded context.
const nestedBuildDeadline = 90 * time.Minute

// callerDaemonProbeTimeout bounds the docker info call behind caller-identity admission.
const callerDaemonProbeTimeout = 30 * time.Second

func admitBuildAsCaller(n ir.Node, opts RunOptions, uid int, securityOptions func() ([]byte, error)) error {
	if !opts.Launch || n.Kind != ir.KindBuild || n.BuilderType != ir.BuilderOCIHermetic || !n.SourceReadOnly || n.WriteDir == "" {
		return e.New(e.CodeEngineCapability, "caller identity requires a launched, isolated OCI build")
	}
	if filepath.Base(containerruntime.Default(opts.Runtime)) != "docker" {
		return e.New(e.CodeEngineCapability, "caller identity requires rootful Docker without user namespace remapping, got %q", opts.Runtime)
	}
	if err := admitIsolatedUser(uid); err != nil {
		return err
	}
	if opts.DryRun {
		return nil // a dry run launches nothing, so it needs no daemon
	}
	return admitCallerDaemon(opts.ctx(), securityOptions)
}

// AdmitCallerIdentityRuntime refuses, before a caller starts any producer, a
// runtime whose daemon would map the caller UID away from the output owner.
// ExecNode repeats the check for each caller-identity build.
func AdmitCallerIdentityRuntime(ctx context.Context, runtime string) error {
	if err := requireRunContext(ctx, "caller identity admission"); err != nil {
		return err
	}
	if filepath.Base(containerruntime.Default(runtime)) != "docker" {
		return e.New(e.CodeEngineCapability, "caller identity requires rootful Docker without user namespace remapping, got %q", runtime)
	}
	return admitCallerDaemon(ctx, dockerSecurityOptions(RunOptions{Ctx: ctx, Runtime: runtime}))
}

// Rootless and userns-remap daemons map the caller UID away from the output
// mount owner. Docker reports both in its security options.
func admitCallerDaemon(ctx context.Context, securityOptions func() ([]byte, error)) error {
	raw, err := securityOptions()
	if err != nil {
		return mapCancellation(ctx, e.Wrap(e.CodeEngineCapability, err, "reading Docker security options"), "reading Docker security options")
	}
	var options []string
	if raw = bytes.TrimSpace(raw); !bytes.HasPrefix(raw, []byte("[")) || json.Unmarshal(raw, &options) != nil {
		return e.New(e.CodeEngineCapability, "Docker reported no readable security options")
	}
	for _, option := range options {
		for _, field := range strings.Split(option, ",") {
			if field == "name=rootless" || field == "name=userns" {
				return e.New(e.CodeEngineCapability, "caller identity requires rootful Docker without user namespace remapping, got %s", field)
			}
		}
	}
	return nil
}

// dockerSecurityOptions reads the daemon security options with a bounded call.
func dockerSecurityOptions(opts RunOptions) func() ([]byte, error) {
	return func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(opts.ctx(), callerDaemonProbeTimeout)
		defer cancel()
		bounded := opts
		bounded.Ctx = ctx
		cmd := execCmd(bounded, containerruntime.Default(opts.Runtime), "info", "--format", "{{json .SecurityOptions}}")
		return outputOwnedCommand(ctx, cmd)
	}
}

// ExecNode executes one validated producer instruction. Launch selects the same
// pinned-container mechanics used by the factory executor; otherwise the instruction runs in
// the current environment. Shared execution code does not establish qualification:
// runtime observations and terminal artifact receipts remain separate gates.
func (l Local) ExecNode(n ir.Node, opts RunOptions) (*ArtifactResult, error) {
	if err := requireRunContext(opts.Ctx, "exec-node"); err != nil {
		return nil, err
	}
	if err := n.Validate(); err != nil {
		return nil, err
	}
	if opts.BuildAsCaller {
		if err := admitBuildAsCaller(n, opts, os.Getuid(), dockerSecurityOptions(opts)); err != nil {
			return nil, err
		}
	}
	if n.ToolchainProducer == nil && opts.RuntimeTool != nil {
		return nil, e.New(e.CodeEngineCapability, "undeclared produced runtime")
	}
	if n.ProducedToolchain != nil {
		// Produced-runtime fetches launch directly below; reject unrelated
		// nested-build receipts before acquiring the runtime image.
		if err := admitBuildKit(n, opts); err != nil {
			return nil, err
		}
		if !opts.Launch || opts.DryRun || (n.BuilderType != ir.BuilderOCIHermetic && n.Kind != ir.KindFetch) {
			return nil, e.New(e.CodeEngineCapability, "produced runtime requires a launched native container consumer")
		}
		projected, binding, release, err := opts.RuntimeImage.acquireToolchain(opts.Ctx, n)
		if err != nil {
			return nil, err
		}
		defer release()
		if withDefaults(opts).Runtime != opts.RuntimeImage.state.runtime {
			return nil, e.New(e.CodeVerifyFailed, "consumer changes its produced runtime daemon")
		}
		opts.RuntimeImage, opts.ImageAccess = nil, ImagePreparedOnly
		if n.Kind == ir.KindFetch {
			if opts.SourceWorkspace == nil || opts.SourceSeed != nil {
				return nil, e.New(e.CodeEngineCapability, "produced vendor requires its held original source workspace")
			}
			return l.execNodeLaunch(projected, withDefaults(opts))
		}
		result, err := l.ExecNode(projected, opts)
		if err == nil && result != nil {
			result.Toolchain, result.RuntimeImage = n.Toolchain, &binding
		}
		return result, err
	}
	if opts.RuntimeImage != nil {
		return nil, e.New(e.CodeEngineCapability, "runtime image capability supplied to an undeclared consumer")
	}
	if n.ToolchainProducer != nil && (!opts.Launch || opts.RuntimeTool == nil || opts.ImageAccess != "") {
		return nil, e.New(e.CodeEngineCapability, "Run-built runtime requires its original receipt and no image-access bypass")
	}
	if err := admitNativeGo(n, opts); err != nil {
		return nil, err
	}
	if opts.SourceWorkspace != nil && (n.Kind != ir.KindFetch || !opts.Launch) {
		return nil, e.New(e.CodeEngineCapability, "held source workspace requires launched source fetching")
	}
	if opts.SourceGitEnvironment != nil && opts.SourceWorkspace == nil {
		return nil, e.New(e.CodeEngineCapability, "source Git environment requires its held source workspace")
	}
	if opts.SourceSeed != nil && opts.SourceWorkspace == nil {
		return nil, e.New(e.CodeEngineCapability, "shared source requires its held source workspace")
	}
	if err := rejectUnsupportedExecutionRequirements([]ir.Node{n}, "exec-node"); err != nil {
		return nil, err
	}
	if n.BuilderType == ir.BuilderPinnedTool && !opts.Launch {
		return nil, e.New(e.CodeEngineCapability, "pinned-tool build %q requires launched execution", n.ID)
	}
	if n.BuilderType == ir.BuilderBuildKit && (!opts.Launch || opts.Package) {
		return nil, e.New(e.CodeEngineCapability, "rootless BuildKit requires launched OCI export execution")
	}
	opts = withDefaults(opts)
	if err := admitBuildKit(n, opts); err != nil {
		return nil, err
	}
	if opts.NestedBuild != nil {
		// Bound the build and source materialization; cleanup is independently bounded.
		var cancel context.CancelFunc
		opts.Ctx, cancel = context.WithTimeout(opts.Ctx, nestedBuildDeadline)
		defer cancel()
		opts.preparedImage = opts.NestedBuild.image
	}
	if err := opts.ctx().Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "exec-node %q canceled", n.ID)
	}
	if opts.Launch {
		return l.execNodeLaunch(n, opts)
	}
	var (
		artifact *ArtifactResult
		err      error
	)
	switch n.Kind {
	case ir.KindFetch:
		err = l.execFetch(n, opts)
	case ir.KindPull:
		artifact, err = l.pull(n, opts)
	case ir.KindBuild:
		artifact, err = l.execBuild(n, opts)
	case ir.KindVerify:
		return nil, nil // the terminal verify is orchestration, not a per-node exec
	default:
		return nil, e.New(e.CodeInternal, "exec-node: unknown node kind %q", n.Kind)
	}
	return artifact, mapCancellation(opts.ctx(), err, fmt.Sprintf("exec-node %q", n.ID))
}

// execNodeLaunch is the ADR-18 §8 execution: rather than running the node's work
// directly and trusting an ambient engine-provided container, the helper launches the
// pinned toolchain container itself (fetch/vendor with network; build with
// --network=none) through l.fetch/l.build/l.pull. It owns a
// container-cleanup reaper for the duration so a canceled job leaves no live containers.
// Isolation is enforced by the flag the verified helper passes, portable to any generic
// runner — no engine-native container block, no bespoke network-none runner tag.
func (l Local) execNodeLaunch(n ir.Node, opts RunOptions) (*ArtifactResult, error) {
	if n.ToolchainProducer != nil {
		var err error
		opts.preparedImage, err = prepareProducedRuntime(n, opts)
		if err != nil {
			return nil, err
		}
	}
	if opts.ImageAccess != "" && !opts.DryRun && opts.SourceWorkspace == nil && opts.preparedImage == nil {
		image, platform := n.Toolchain, localToolchainPlatform(n)
		if n.Kind == ir.KindFetch {
			image, platform = n.VendorImage, "linux/"+runtime.GOARCH
			if len(n.VendorCmd) == 0 {
				image = ""
			}
		}
		if image != "" && (n.Kind == ir.KindBuild || n.Kind == ir.KindFetch) {
			var err error
			opts.preparedImage, err = PrepareContainerImage(opts.ctx(), opts.Runtime, image, platform, opts.ImageAccess)
			if err != nil {
				return nil, err
			}
		}
	}

	if opts.progress == nil {
		opts.progress = &progressSink{w: opts.Stdout}
	}
	if opts.reap == nil {
		opts.reap = newReaper(opts.ctx(), opts.Runtime)
		defer opts.reap.close()
	}
	var (
		artifact *ArtifactResult
		err      error
	)
	switch n.Kind {
	case ir.KindFetch:
		err = l.fetch(n, opts)
	case ir.KindPull:
		artifact, err = l.pull(n, opts)
	case ir.KindBuild:
		artifact, err = l.build(n, opts)
	case ir.KindVerify:
		return nil, nil // the terminal verify is orchestration, not a per-node exec
	default:
		return nil, e.New(e.CodeInternal, "exec-node --launch: unknown node kind %q", n.Kind)
	}
	return artifact, mapCancellation(opts.ctx(), err, fmt.Sprintf("exec-node --launch %q", n.ID))
}

// execBuild runs a build node's command DIRECTLY (no docker), with the node's pinned
// env, in the checked-out source dir, then collects + hashes the artifact. This is the
// in-container half of a build: the engine (or the local orchestrator) has supplied
// the pinned toolchain, so exec-node just runs the command the IR pins.
func (l Local) execBuild(n ir.Node, opts RunOptions) (*ArtifactResult, error) {
	if len(n.Command) == 0 {
		return nil, e.New(e.CodeBuildFailed, "exec-node build %q has no command", n.Component)
	}
	if !n.SourceReadOnly || n.WriteDir == "" {
		return nil, e.New(e.CodeEngineCapability, "exec-node build %q requires sourceReadOnly=true and an explicit writeDir", n.Component)
	}
	if len(n.Materials) != 0 {
		return nil, e.New(e.CodeEngineCapability,
			"exec-node build %q with material inputs requires --launch", n.Component)
	}
	if opts.DryRun {
		fmt.Fprintf(opts.Stdout, "[exec-node:%s] materialize authenticated source; apply %d patch(es); sandbox=%s; (%s) %v\n", n.Component, len(n.Patches), ExecutionSandboxMode, n.BuilderType, n.Command)
		return nil, nil
	}
	snapshot, err := materializeSource(n, opts)
	if err != nil {
		return nil, err
	}
	defer snapshot.cleanup()
	workdir, err := sourceWorkdir(snapshot.Dir, n.Workdir)
	if err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "resolving exec-node workdir for %s", n.Component)
	}
	writeDir, err := pathWithin(snapshot.Dir, n.WriteDir)
	if err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "resolving exec-node output dir for %s", n.Component)
	}
	if err := os.MkdirAll(writeDir, 0o755); err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "creating exec-node output dir for %s", n.Component)
	}
	sandboxState := filepath.Join(writeDir, ".nvkr-sandbox")
	sandboxEnv := map[string]string{
		"HOME":       filepath.Join(sandboxState, "home"),
		"TMPDIR":     filepath.Join(sandboxState, "tmp"),
		"GOCACHE":    filepath.Join(sandboxState, "go-build"),
		"GOPATH":     filepath.Join(sandboxState, "go-path"),
		"GOMODCACHE": filepath.Join(sandboxState, "go-mod"),
	}
	for _, dir := range sandboxEnv {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, e.Wrap(e.CodeBuildFailed, err, "creating private sandbox state for %s", n.Component)
		}
	}

	self, err := os.Executable()
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "resolving runner executable for sandboxed build %s", n.Component)
	}
	sandboxArgs := []string{"sandbox-exec", "--write-root", writeDir, "--"}
	sandboxArgs = append(sandboxArgs, n.Command...)
	fmt.Fprintf(opts.Stdout, "\n=== exec-node build %s (%s, sandbox=%s) ===\n", n.Component, n.BuilderType, ExecutionSandboxMode)
	cmd := execCmd(opts, self, sandboxArgs...)
	cmd.Dir = workdir
	cmd.Env = deterministicExecEnv(n.Env, sandboxEnv)
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	if err := runOwnedCommand(opts.ctx(), cmd); err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "exec-node building %s", n.Component)
	}

	artPath := artifactHostPath(opts, n)
	if err := os.RemoveAll(privOutDir(opts, n)); err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "resetting exec-node output for %s", n.Component)
	}
	if err := copyCollectedArtifactContext(opts.ctx(), snapshot.Dir, n.ArtifactPath, artPath); err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "persisting exec-node artifact for %s", n.Component)
	}
	sum, size, _, err := hashRegularBeneathContext(opts.ctx(), privOutDir(opts, n), artifactOutputRelative(n))
	if err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "exec-node collecting artifact for %s", n.Component)
	}
	return &ArtifactResult{
		Component: n.Component, OutputType: n.OutputType,
		Qualification: ArtifactUnqualified, Toolchain: n.Toolchain,
		InputDigest: snapshot.InputDigest,
		// Direct exec-node cannot observe its engine-provided container manifest from
		// inside a generic CI job. Without a provider attestation adapter this result is
		// deliberately unqualified: it must never copy the declared builder into the
		// observed engineClass field.
		BuilderType: n.BuilderType,
		Path:        n.ArtifactPath, SHA256: sum, Size: size, AbsPath: artPath,
	}, nil
}

// execFetch acquires + pin-verifies source and vendors DIRECTLY (no docker), because
// exec-node already runs inside the engine-provided container (ADR-18 §3, no DinD).
// It mirrors Local.fetch but runs the vendor command in-process rather than launching
// a toolchain container.
func (l Local) execFetch(n ir.Node, opts RunOptions) error {
	if err := ir.ValidateSourcePreparation(n); err != nil {
		return err
	}
	opts.fetchInstruction = &n
	dir, err := pathWithin(opts.SourceRoot, n.Dest)
	if err != nil {
		return e.Wrap(e.CodeFetchFailed, err, "resolving exec-node fetch destination %q", n.Dest)
	}
	if opts.DryRun {
		fmt.Fprintf(opts.Stdout, "[exec-node:fetch] %s @ %s -> %s (verify tree %s)\n", n.Repo, abbrev(n.Commit), dir, abbrev(n.TreeHash))
		return nil
	}
	if head, err := sourceFetchGitOut(opts, dir, "rev-parse", "HEAD"); err != nil || head != n.Commit {
		if sourceGitBoundaryError(err) {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return e.Wrap(e.CodeFetchFailed, err, "creating source dir %s", dir)
		}
		for _, s := range [][]string{
			{"init", "-q"}, {"remote", "add", "origin", n.Repo},
			{"fetch", "-q", "--depth", "1", "origin", n.Commit},
			{"checkout", "-q", "--detach", "FETCH_HEAD"},
		} {
			if _, err := sourceFetchGitOut(opts, dir, s...); err != nil {
				if opts.ctx().Err() != nil || sourceGitBoundaryError(err) {
					return err
				}
				if s[0] != "remote" {
					return e.Wrap(e.CodeFetchFailed, err, "git %s in %s", strings.Join(s, " "), dir)
				}
			}
		}
	}
	if err := l.verifyTree(dir, n, opts); err != nil {
		return err
	}
	return ensureSourceClosure(n, dir, opts, func() error {
		fmt.Fprintf(opts.Stdout, "[exec-node:vendor] %v\n", n.VendorCmd)
		cmd := execCmd(opts, n.VendorCmd[0], n.VendorCmd[1:]...)
		cmd.Dir = dir
		cmd.Stdout, cmd.Stderr = opts.Stdout, opts.Stderr
		if err := runOwnedCommand(opts.ctx(), cmd); err != nil {
			return e.Wrap(e.CodeFetchFailed, err, "vendoring %s", n.Dest)
		}
		return nil
	})
}

// deterministicExecEnv keeps the pinned toolchain's small execution substrate and
// overlays the IR-owned variables. CI-injected secrets, locale, proxy, and arbitrary
// host variables never enter an offline build. The selected container image pins the
// meaning of the retained toolchain paths/flags.
func deterministicExecEnv(env []ir.EnvVar, overrides ...map[string]string) []string {
	allowed := map[string]bool{
		"PATH": true, "HOME": true, "TMPDIR": true,
		"GOROOT": true, "GOPATH": true, "GOCACHE": true, "GOMODCACHE": true,
		"CC": true, "CXX": true, "AR": true, "LD": true, "PKG_CONFIG_PATH": true,
		"CGO_CFLAGS": true, "CGO_CPPFLAGS": true, "CGO_CXXFLAGS": true, "CGO_LDFLAGS": true,
	}
	values := map[string]string{}
	for _, pair := range os.Environ() {
		name, value, ok := strings.Cut(pair, "=")
		if ok && allowed[name] {
			values[name] = value
		}
	}
	for _, ev := range env {
		values[ev.Name] = ev.Value
	}
	for _, override := range overrides {
		for name, value := range override {
			values[name] = value
		}
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+values[k])
	}
	return out
}

func sourceWorkdir(root, workdir string) (string, error) {
	if workdir == "" || workdir == "/src" {
		return root, nil
	}
	if !strings.HasPrefix(workdir, "/src/") {
		return "", fmt.Errorf("workdir %q is outside /src", workdir)
	}
	return pathWithin(root, strings.TrimPrefix(workdir, "/src/"))
}
