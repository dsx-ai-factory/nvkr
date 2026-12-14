// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// GitLabDiskOptions describes the current job. Native provider admission must
// authenticate it before any producer or carrier access.
type GitLabDiskOptions = GitLabNodeOptions

// RunGitLabDisk retains the original VM admission, material receipts and held
// QCOW2 through exact-byte export, then packs only payload/result carriers.
// Its outcomes describe unsigned, static-unqualified execution.
// Preparation includes toolchain pull; the completion reserve also covers QCOW2 packing and rehashing.
func RunGitLabDisk(ctx context.Context, plan *Plan, output string, options GitLabDiskOptions) (returnErr error) {
	return runGitLabDisk(ctx, plan, output, options, gitlabDiskRuntime{
		nativeLinux: true,
		admit:       admitGitLabJob,
		capture:     captureGitLabDiskPlan,
		prepare:     prepareGitLabDisk,
		pull:        pullGitLabDiskToolchain,
		probe:       probeGitLabDiskWorkspace,
		carriers:    newGitLabDiskCarriers,
	})
}

// Test seams replace native resources, never the public admission contract.
type gitlabDiskRuntime struct {
	nativeLinux bool
	admit       func(context.Context, *Plan, GitLabJobContext, string) (*GitLabFinalizer, error)
	capture     func(context.Context, *Plan, GitLabJobContext) (*Plan, error)
	prepare     func(context.Context, *Plan, gitlabOperation, *gitlabAdmission, GitLabDiskOptions) (*gitlabDiskExecution, error)
	pull        func(context.Context, *Plan, gitlabOperation, ir.Node, GitLabDiskOptions) error
	probe       func(context.Context, string, string, string) error
	carriers    func() (*gitlabDiskCarriers, error)
}

type gitlabDiskExecution struct {
	run   func(context.Context) error
	close func() error
}

func runGitLabDisk(ctx context.Context, plan *Plan, output string, options GitLabDiskOptions, native gitlabDiskRuntime) (returnErr error) {
	var carriers *gitlabDiskCarriers
	defer func() {
		if carriers != nil {
			returnErr = carriers.close(returnErr)
		}
	}()
	if err := ValidateGitLabPlan(ctx, plan); err != nil {
		return err
	}
	projection, err := projectGitLabGraph(ctx, plan)
	if err != nil {
		return err
	}
	var op gitlabOperation
	for _, candidate := range projection.Operations {
		if output != "" && candidate.DiskOutput == output {
			op = candidate
		}
	}
	if op.DiskOutput == "" {
		return e.New(e.CodeEngineCapability, "no admitted GitLab disk output %q", output)
	}
	if native.nativeLinux && runtime.GOOS != "linux" || options.Root != "" && options.Root != "." {
		return e.New(e.CodeEngineCapability, "GitLab disks require their native Linux checkout")
	}
	budget, err := gitlabDiskExecutionBudget(plan, op)
	if err != nil {
		return err
	}
	admissionCtx, stopAdmission := context.WithTimeout(ctx, budget+15*time.Minute)
	defer stopAdmission()
	providerOwner, err := native.admit(admissionCtx, plan, options.Job, op.Job)
	if err != nil {
		return err
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, providerOwner.Close(), "close GitLab disk provider")
	}()
	state := providerOwner.state
	preparationDeadline, jobDeadline, err := gitlabPhaseDeadlines(ctx, state.receipt.StartedAt(), time.Now(), budget)
	if err != nil {
		return err
	}
	jobCtx, stopJob := context.WithDeadline(state.lifetime, jobDeadline)
	defer stopJob()
	preparation, stopPreparation := context.WithDeadline(jobCtx, preparationDeadline)
	defer stopPreparation()
	bootstrapName := gitlabDiskBootstrapJob(op.Platform)
	bootstrap, ok := state.receipt.Job(bootstrapName)
	if !ok || bootstrap.Status != "success" {
		return e.New(e.CodeProvenanceMissing, "GitLab disk bootstrap is not current and successful")
	}
	state.acquired[bootstrapName] = bootstrap
	expected, err := native.capture(preparation, plan, options.Job)
	if err != nil {
		return err
	}
	digest, err := expected.Digest()
	if err != nil {
		return err
	}
	if digest != state.digest {
		return e.New(e.CodePipelineDrift, "GitLab disk differs from the authored Plan")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	_, artifacts := planIndex(plan)
	execution, err := native.prepare(preparation, plan, op, state, options)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			returnErr = joinFactoryCleanupError(returnErr, execution.close(), "close GitLab disk execution")
		}
	}()
	_, instruction, err := gitlabDiskRoot(plan, output)
	if err != nil {
		return err
	}
	if err := native.pull(preparation, plan, op, instruction, options); err != nil {
		return err
	}
	if err := native.probe(preparation, plan.Environment.RuntimeBinary(), op.Platform, instruction.Toolchain); err != nil {
		return err
	}
	if time.Until(jobDeadline) < budget+gitlabCompletionAllowance {
		return e.New(e.CodeTimeout, "GitLab disk preparation exhausted its reserve")
	}
	stopPreparation()
	bounded, cancel := context.WithTimeout(jobCtx, budget)
	defer cancel()
	runErr := execution.run(bounded)
	if runErr == nil {
		runErr = state.revalidateAcquired(jobCtx)
	}
	carriers, err = native.carriers()
	if err != nil {
		if runErr == nil {
			runErr = err
		} else {
			runErr = joinFactoryCleanupError(runErr, err, "hold GitLab carrier cleanup root")
		}
	}
	// Every node outcome binds the same native job. Intra-group edges do not
	// download carriers or reconstruct live material and disk capabilities.
	var outcomes []gitlabOutcome
	for _, node := range op.Nodes {
		outcome := gitlabOutcome{Ref: state.identity.Ref, Source: state.identity.Source, Schema: "nvkr.dev/gitlab-operation/v1", APIURL: state.identity.APIURL, ProjectID: options.Job.ProjectID, PipelineID: options.Job.PipelineID, JobID: options.Job.JobID, Commit: options.Job.Commit, Plan: state.digest, Node: node.ID, Status: "success", Carriers: []gitlabCarrier{}, Inputs: []gitlabInput{}}
		outcome.DiskBootstrapJobID = bootstrap.ID
		for _, id := range node.Inputs {
			jobID := options.Job.JobID
			producer := projection.Jobs[artifacts[id].Producer]
			if producer != op.Job {
				jobID = state.acquired[producer].ID
			}
			outcome.Inputs = append(outcome.Inputs, gitlabInput{Artifact: id, ProducerJobID: jobID})
		}
		if runErr == nil {
			for _, id := range gitlabTransportedNodeOutputs(plan, node, artifacts) {
				path := gitlabCarrierPath(node.ID, id)
				if err := carriers.pack(jobCtx, path, artifacts[id].Path); err != nil {
					runErr = err
					break
				}
				digest, size, err := transportarchive.Digest(jobCtx, path)
				if err != nil {
					runErr = err
					break
				}
				outcome.Carriers = append(outcome.Carriers, gitlabCarrier{Artifact: id, Digest: digest, Bytes: size})
			}
		}
		outcomes = append(outcomes, outcome)
	}
	if runErr == nil {
		runErr = state.revalidateAcquired(jobCtx)
	}
	runErr = joinFactoryCleanupError(runErr, execution.close(), "close GitLab disk execution")
	closed = true
	for _, outcome := range outcomes {
		if runErr != nil {
			outcome.Carriers = []gitlabCarrier{}
			outcome.Status = "failed"
			outcome.ExitCode = e.ExitCode(runErr)
		}
		raw, err := canonical.Marshal(outcome)
		if err != nil {
			return err
		}
		if err := commitGitHubDiskFile(jobCtx, gitlabOutcomePath(outcome.Node), func(file *os.File) error { _, err := file.Write(raw); return err }); err != nil {
			return joinFactoryCleanupError(runErr, err, "record GitLab disk outcome")
		}
	}
	return runErr
}

func captureGitLabDiskPlan(ctx context.Context, plan *Plan, job GitLabJobContext) (*Plan, error) {
	expected, snapshot, err := CaptureCompileFiles(ctx, ".", plan.DefinitionPath, plan.EnvironmentPath, plan.GeneratorVersion)
	if err != nil {
		return nil, err
	}
	if err := VerifyGitLabCompileSnapshot(ctx, job.Commit, snapshot); err != nil {
		return nil, err
	}
	return expected, nil
}

func prepareGitLabDisk(ctx context.Context, plan *Plan, op gitlabOperation, state *gitlabAdmission, options GitLabDiskOptions) (_ *gitlabDiskExecution, returnErr error) {
	if runtime.GOOS != "linux" || runtime.GOOS+"/"+runtime.GOARCH != op.Platform {
		return nil, e.New(e.CodeEngineCapability, "GitLab disk host differs from the compiled native Linux platform")
	}
	if _, err := exec.LookPath(plan.Environment.RuntimeBinary()); err != nil {
		return nil, e.New(e.CodeEngineCapability, "GitLab disk runtime is unavailable")
	}
	workspace, _, err := securepath.OpenDirectory(".")
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "hold GitLab disk workspace")
	}
	var admission vmAdmission
	var cleanup func() error
	closeResources := func() (err error) {
		if cleanup != nil {
			err = joinFactoryCleanupError(err, cleanup(), "remove GitLab disk outputs")
		}
		if admission != nil {
			err = joinFactoryCleanupError(err, admission.Close(), "close GitLab VM admission")
		}
		return joinFactoryCleanupError(err, workspace.Close(), "close GitLab disk workspace")
	}
	defer func() {
		if returnErr != nil {
			returnErr = joinFactoryCleanupError(returnErr, closeResources(), "close GitLab disk preparation")
		}
	}()
	root, _, err := gitlabDiskRoot(plan, op.DiskOutput)
	if err != nil {
		return nil, err
	}
	admission, err = AdmitLocalVMBuild(ctx, plan, root.ID, workspace)
	if err != nil {
		return nil, err
	}
	_, artifacts := planIndex(plan)
	inputs := make([]string, 0, len(op.Inputs))
	for _, input := range op.Inputs {
		inputs = append(inputs, input.ID)
	}
	if err := state.restore(ctx, plan, inputs, artifacts); err != nil {
		return nil, err
	}
	cleanup, err = gitlabDiskOutputCleanup(ctx, plan, op)
	if err != nil {
		return nil, err
	}
	return &gitlabDiskExecution{close: closeResources, run: func(ctx context.Context) error {
		return executeAdmittedGitLabDisk(ctx, plan, op, root, admission, workspace, options)
	}}, nil
}

func pullGitLabDiskToolchain(ctx context.Context, plan *Plan, op gitlabOperation, instruction ir.Node, options GitLabDiskOptions) error {
	command := exec.CommandContext(ctx, plan.Environment.RuntimeBinary(), "pull", "--platform", op.Platform, instruction.Toolchain)
	command.Env = pipeline.PackerDockerEnvironment()
	command.Stdout, command.Stderr = options.Stdout, options.Stderr
	if err := ownedcmd.Run(ctx, command); err != nil {
		return classifyContext(ctx, e.Wrap(e.CodeFetchFailed, err, "prepare GitLab disk toolchain"))
	}
	return nil
}

func probeGitLabDiskWorkspace(ctx context.Context, runtime, platform, image string) error {
	return probeGitLabDiskWorkspaceWithRunner(ctx, runtime, platform, image, ownedcmd.Run)
}

func probeGitLabDiskWorkspaceWithRunner(ctx context.Context, runtime, platform, image string, run func(context.Context, *exec.Cmd) error) (returnErr error) {
	probe, err := os.MkdirTemp(".", ".nvkr-gitlab-bind-probe-")
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "prepare GitLab workspace bind probe")
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, os.Remove(probe), "remove GitLab workspace bind probe")
	}()
	absolute, err := filepath.Abs(probe)
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "resolve GitLab workspace bind probe")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "generate GitLab workspace bind probe name")
	}
	container := "nvkr-gitlab-probe-" + hex.EncodeToString(nonce[:])
	var mount bytes.Buffer
	writer := csv.NewWriter(&mount)
	if err := writer.Write([]string{"type=bind", "src=" + absolute, "dst=" + absolute, "readonly"}); err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "encode GitLab workspace bind probe")
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "encode GitLab workspace bind probe")
	}
	// The probe never starts a container or changes workspace/device permissions.
	command := exec.CommandContext(ctx, runtime, "create", "--name", container, "--platform", platform, "--mount", strings.TrimSuffix(mount.String(), "\n"), "--entrypoint", "/bin/true", "--pull=never", image)
	command.Env = pipeline.PackerDockerEnvironment()
	// A daemon may commit create even if the CLI fails or is canceled, so
	// cleanup always owns the unique generated name, never daemon-printed text.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		remove := exec.CommandContext(cleanup, runtime, "rm", "-v", "--force", container)
		remove.Env = pipeline.PackerDockerEnvironment()
		var stderr gitlabProbeStderr
		remove.Stderr = &stderr
		if err := run(cleanup, remove); err != nil {
			// Docker may have already removed the container (or create never
			// reached the daemon). Accept only this exact container's absence.
			if cleanup.Err() == nil && !stderr.truncated && strings.TrimSpace(stderr.buf.String()) == "Error response from daemon: No such container: "+container {
				return
			}
			cleanupErr := e.New(e.CodeEngineCapability, "remove GitLab workspace bind probe container")
			if returnErr == nil {
				returnErr = cleanupErr
			} else {
				returnErr = joinFactoryCleanupError(returnErr, cleanupErr, "clean up GitLab workspace bind probe")
			}
		}
	}()
	var created gitlabProbeStderr
	var stderr gitlabProbeStderr
	command.Stdout = &created
	command.Stderr = &stderr
	createErr := run(ctx, command)
	if ctx.Err() != nil {
		return classifyContext(ctx, createErr)
	}
	if createErr != nil {
		message := "GitLab disk builds path must exist at the same absolute path on the host daemon (read-only workspace bind probe failed)"
		if detail := stderr.detail(); detail != "" {
			return e.New(e.CodeEngineCapability, "%s: %s", message, detail)
		}
		return e.New(e.CodeEngineCapability, "%s", message)
	}
	id := created.detail()
	if id == "" {
		return e.New(e.CodeEngineCapability, "GitLab workspace bind probe create returned no container ID")
	}
	return nil
}

const gitlabProbeStderrLimit = 2 << 10

var gitlabProbeLongToken = regexp.MustCompile(`[A-Za-z0-9_+/=-]{40,}|(?i:glpat|glptt|gldt|glrt|glcbt|ghp|gho|ghu|ghs|ghr|github_pat|xox[a-z]|sk|AKIA)[_-]?[A-Za-z0-9_-]{12,}`)

// Capture a prefix without causing the subprocess to fail when it writes more.
type gitlabProbeStderr struct {
	buf       bytes.Buffer
	truncated bool
}

func (s *gitlabProbeStderr) Write(p []byte) (int, error) {
	n := len(p)
	remaining := gitlabProbeStderrLimit - s.buf.Len()
	if len(p) > remaining {
		p = p[:remaining]
		s.truncated = true
	}
	_, _ = s.buf.Write(p)
	return n, nil
}

func (s *gitlabProbeStderr) detail() string {
	raw := s.buf.String()
	if s.truncated {
		// A partial line could hide a credential marker beyond the bound.
		if end := strings.LastIndexByte(raw, '\n'); end >= 0 {
			raw = raw[:end]
		} else {
			return ""
		}
	}
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, line)
		lower := strings.ToLower(line)
		if strings.ContainsAny(line, "@") || strings.Contains(lower, "authorization") || strings.Contains(lower, "token") || strings.Contains(lower, "password") || strings.Contains(lower, "credential") || strings.Contains(lower, "secret") || strings.Contains(lower, "bearer") {
			line = "[redacted]"
		} else {
			words := strings.Fields(line)
			for i, word := range words {
				// Treat any token with a query or fragment delimiter as potentially
				// URL-like, including URLs printed without a scheme.
				if end := strings.IndexAny(word, "?#"); end >= 0 {
					word = word[:end] + "[redacted]"
				}
				words[i] = gitlabProbeLongToken.ReplaceAllString(word, "[redacted]")
			}
			line = strings.Join(words, " ")
		}
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	detail := strings.Join(lines, " ")
	if len(detail) > gitlabProbeStderrLimit {
		detail = strings.ToValidUTF8(detail[:gitlabProbeStderrLimit], "")
	}
	return detail
}

type gitlabDiskCarriers struct {
	root  *os.Root
	paths []string
}

func newGitLabDiskCarriers() (*gitlabDiskCarriers, error) {
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "hold GitLab disk carrier root")
	}
	return &gitlabDiskCarriers{root: root}, nil
}

func (carriers *gitlabDiskCarriers) pack(ctx context.Context, path, source string) error {
	if err := transportarchive.Pack(ctx, path, ".", []string{source}); err != nil {
		return err
	}
	carriers.paths = append(carriers.paths, path)
	return nil
}

func (carriers *gitlabDiskCarriers) close(runErr error) error {
	if runErr != nil {
		for _, path := range carriers.paths {
			runErr = joinFactoryCleanupError(runErr, carriers.root.Remove(path), "remove incomplete GitLab disk carrier")
		}
	}
	return joinFactoryCleanupError(runErr, carriers.root.Close(), "close GitLab carrier cleanup root")
}

func executeAdmittedGitLabDisk(ctx context.Context, plan *Plan, op gitlabOperation, root Node, admission vmAdmission, workspace *os.File, options GitLabDiskOptions) (returnErr error) {
	diagnosticRoot, err := os.MkdirTemp(".", ".nvkr-gitlab-diagnostics-")
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "create GitLab disk diagnostic attempt")
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, os.Remove(diagnosticRoot), "remove GitLab disk diagnostic attempt")
	}()
	attempt, _, err := securepath.OpenDirectory(diagnosticRoot)
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "hold GitLab disk diagnostic attempt")
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, attempt.Close(), "close GitLab disk diagnostic attempt")
	}()
	diagnostics, err := pipeline.NewPackerDiagnosticSink(ctx, attempt)
	if err != nil {
		return err
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, diagnostics.CloseAndRemove(), "remove GitLab disk diagnostics")
	}()
	session, err := pipeline.NewNodeSession(ctx)
	if err != nil {
		return err
	}
	defer session.Close()
	executor, err := (localVMPackerResolver{}).Admit(ctx, plan, session, vmDriverRunConfig{NodeID: root.ID, Runtime: plan.Environment.RuntimeBinary(), Stdout: options.Stdout, Stderr: options.Stderr, Diagnostics: diagnostics})
	if err != nil {
		return err
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, executor.Close(), "close GitLab Packer executor")
	}()
	digest, err := plan.IdentityDigest()
	if err != nil {
		return err
	}
	owner := &LocalRunResult{SchemaVersion: LocalRunSchemaVersion, Qualification: TierLocalExecution, PlanDigest: digest, Workspace: ".nvkr/factory"}
	defer func() { returnErr = joinFactoryCleanupError(returnErr, owner.Close(), "close GitLab held disk") }()
	_, artifacts := planIndex(plan)
	for _, node := range op.Nodes {
		budget, err := gitlabOperationBudget(plan, node)
		if err != nil {
			return err
		}
		nodeCtx, cancel := context.WithTimeout(ctx, budget)
		switch {
		case node.ID == root.ID:
			err = populateDiskProducerCompletion(nodeCtx, plan, node.ID, owner, func(ctx context.Context, selected Node, _ ir.Node) (*pipeline.PackerArtifact, *pipeline.ArtifactResult, error) {
				return dispatchAdmittedVMProducer(ctx, admission, plan, selected, executor, owner)
			})
		case node.IRNode != "":
			err = executeProducer(nodeCtx, plan, node, plan.Environment.RuntimeBinary(), 1, options.Stdout, options.Stderr, session.ExecNode, owner)
		case node.Kind == NodeVerify:
			err = executeHeldDiskObservation(nodeCtx, plan, node, artifacts, owner)
			if err == nil {
				err = completeGitLabDiskBuild(nodeCtx, plan, op.DiskOutput, owner)
			}
		default:
			err = e.New(e.CodeEngineCapability, "unsupported GitLab grouped disk operation")
		}
		cancel()
		if err != nil {
			return err
		}
		owner.Nodes = append(owner.Nodes, LocalNodeResult{ID: node.ID, Kind: node.Kind, Status: "ok"})
	}
	return nil
}

func completeGitLabDiskBuild(ctx context.Context, plan *Plan, output string, owner *LocalRunResult) error {
	if !GitLabDiskBuildOnly(plan) {
		return e.New(e.CodeEngineCapability, "GitLab raw disk completion requires the build-only route")
	}
	for _, expected := range plan.LifecycleOutputs {
		if expected.Name == output {
			return completeHostedDiskBuild(ctx, plan, expected, owner)
		}
	}
	return e.New(e.CodePipelineDrift, "GitLab disk completion lacks its planned output")
}

// ObserveGitLabDisk rehashes the restored raw bytes and checks their exact Plan
// and producer membership. It issues no live or publication receipt.
func ObserveGitLabDisk(ctx context.Context, plan *Plan, expected LifecycleOutputPlan, artifacts map[string]Artifact) (DiskPayloadObservation, error) {
	if err := ValidateGitLabPlan(ctx, plan); err != nil {
		return DiskPayloadObservation{}, err
	}
	return ObserveHostedDiskBuild(ctx, plan, expected, artifacts)
}

// Capture only absent group output paths and their absent build parents before
// execution. Existing restored inputs are preserved. Packer owns and reaps its
// private runtime volumes and workspace; node carriers live under .nvkr/gitlab.
func gitlabDiskOutputCleanup(ctx context.Context, plan *Plan, op gitlabOperation) (func() error, error) {
	if err := runir.CheckContext(ctx); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "hold GitLab disk cleanup root")
	}
	_, artifacts := planIndex(plan)
	var paths []string
	for _, node := range op.Nodes {
		for _, id := range node.Outputs {
			path := artifacts[id].Path
			if filepath.Clean(path) != path || !strings.HasPrefix(path, ".nvkr/factory/"+op.DiskOutput+"/") || !securepath.WorkspaceRelative(path) {
				_ = root.Close()
				return nil, e.New(e.CodePipelineDrift, "GitLab disk output escapes its build directory")
			}
			if _, err := root.Lstat(path); !os.IsNotExist(err) {
				_ = root.Close()
				return nil, e.New(e.CodeImmutableViolation, "GitLab disk output is not absent before execution")
			}
			owned := path
			for parent := filepath.Dir(path); parent != ".nvkr/factory"; parent = filepath.Dir(parent) {
				info, err := root.Lstat(parent)
				if err == nil && info.IsDir() {
					break
				}
				if !os.IsNotExist(err) {
					_ = root.Close()
					return nil, e.New(e.CodeEngineCapability, "GitLab disk build parent is not a directory")
				}
				owned = parent
			}
			paths = append(paths, owned)
		}
	}
	return func() (cleanupErr error) {
		for _, path := range uniqueSorted(paths) {
			cleanupErr = joinFactoryCleanupError(cleanupErr, root.RemoveAll(path), "remove owned GitLab build path")
		}
		return joinFactoryCleanupError(cleanupErr, root.Close(), "close GitLab disk cleanup root")
	}, nil
}
