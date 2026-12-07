// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// GitLabDiskOptions describes the current job. Native provider admission must
// authenticate it before any producer or carrier access.
type GitLabDiskOptions = GitLabNodeOptions

// RunGitLabDisk retains the original VM admission, material receipts and held
// QCOW2 through exact-byte export, then packs only payload/result carriers.
// Its outcomes describe unsigned, static-unqualified execution.
func RunGitLabDisk(ctx context.Context, plan *Plan, output string, options GitLabDiskOptions) (returnErr error) {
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
	if runtime.GOOS != "linux" || options.Root != "" && options.Root != "." {
		return e.New(e.CodeEngineCapability, "GitLab disks require their native Linux checkout")
	}
	budget, err := gitlabDiskExecutionBudget(plan, op)
	if err != nil {
		return err
	}
	admissionCtx, stopAdmission := context.WithTimeout(ctx, budget+15*time.Minute)
	defer stopAdmission()
	providerOwner, err := admitGitLabJob(admissionCtx, plan, options.Job, op.Job)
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
	bootstrapName := gitlabBootstrapJob(op.Platform)
	bootstrap, ok := state.receipt.Job(bootstrapName)
	if !ok || bootstrap.Status != "success" {
		return e.New(e.CodeProvenanceMissing, "GitLab disk bootstrap is not current and successful")
	}
	state.acquired[bootstrapName] = bootstrap
	if runtime.GOOS+"/"+runtime.GOARCH != op.Platform {
		return e.New(e.CodeEngineCapability, "GitLab disk host differs from the compiled platform")
	}
	if _, err := exec.LookPath(plan.Environment.RuntimeBinary()); err != nil {
		return e.New(e.CodeEngineCapability, "GitLab disk runtime is unavailable")
	}
	expected, snapshot, err := CaptureCompileFiles(preparation, ".", plan.DefinitionPath, plan.EnvironmentPath, plan.GeneratorVersion)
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
	if err := VerifyGitLabCompileSnapshot(preparation, options.Job.Commit, snapshot); err != nil {
		return err
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	_, artifacts := planIndex(plan)
	inputs := make([]string, 0, len(op.Inputs))
	for _, input := range op.Inputs {
		inputs = append(inputs, input.ID)
	}
	workspace, _, err := securepath.OpenDirectory(".")
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "hold GitLab disk workspace")
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, workspace.Close(), "close GitLab disk workspace")
	}()
	root, instruction, err := gitlabDiskRoot(plan, output)
	if err != nil {
		return err
	}
	admission, err := AdmitLocalVMBuild(preparation, plan, root.ID, workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = joinFactoryCleanupError(returnErr, admission.Close(), "close GitLab VM admission") }()
	if err := state.restore(preparation, plan, inputs, artifacts); err != nil {
		return err
	}
	cleanup, err := gitlabDiskOutputCleanup(preparation, plan, op)
	if err != nil {
		return err
	}
	defer func() { returnErr = joinFactoryCleanupError(returnErr, cleanup(), "remove GitLab disk outputs") }()
	command := exec.CommandContext(preparation, plan.Environment.RuntimeBinary(), "pull", "--platform", op.Platform, instruction.Toolchain)
	command.Stdout, command.Stderr = options.Stdout, options.Stderr
	if err := ownedcmd.Run(preparation, command); err != nil {
		return classifyContext(preparation, e.Wrap(e.CodeFetchFailed, err, "prepare GitLab disk toolchain"))
	}
	if time.Until(jobDeadline) < budget+gitlabCompletionAllowance {
		return e.New(e.CodeTimeout, "GitLab disk preparation exhausted its reserve")
	}
	stopPreparation()
	bounded, cancel := context.WithTimeout(jobCtx, budget)
	defer cancel()
	runErr := executeAdmittedGitLabDisk(bounded, plan, op, root, admission, workspace, options)
	if runErr == nil {
		runErr = state.revalidateAcquired(jobCtx)
	}
	carriers, err = newGitLabDiskCarriers()
	if err != nil {
		return joinFactoryCleanupError(runErr, err, "hold GitLab carrier cleanup root")
	}
	// Every node outcome binds the same native job. Intra-group edges do not
	// download carriers or reconstruct live material and disk capabilities.
	for _, node := range op.Nodes {
		outcome := gitlabOutcome{Ref: state.identity.Ref, Source: state.identity.Source, Schema: "nvkr.dev/gitlab-operation/v1", APIURL: state.identity.APIURL, ProjectID: options.Job.ProjectID, PipelineID: options.Job.PipelineID, JobID: options.Job.JobID, Commit: options.Job.Commit, Plan: state.digest, Node: node.ID, Status: "success", Carriers: []gitlabCarrier{}, Inputs: []gitlabInput{}}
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
				held, err := heldfile.OpenContext(jobCtx, path, heldfile.Options{Label: "GitLab disk carrier", MaxBytes: transportarchive.MaxArchiveBytes})
				if err != nil {
					runErr = err
					break
				}
				outcome.Carriers = append(outcome.Carriers, gitlabCarrier{Artifact: id, Digest: held.Digest(), Bytes: held.Size()})
				if err := held.Close(); err != nil {
					runErr = e.Wrap(e.CodeVerifyFailed, err, "close GitLab disk carrier")
					break
				}
			}
		}
		if runErr != nil {
			outcome.Status = "failed"
			outcome.ExitCode = e.ExitCode(runErr)
		}
		raw, err := canonical.Marshal(outcome)
		if err != nil {
			return err
		}
		if err := commitGitHubDiskFile(jobCtx, gitlabOutcomePath(node.ID), func(file *os.File) error { _, err := file.Write(raw); return err }); err != nil {
			return joinFactoryCleanupError(runErr, err, "record GitLab disk outcome")
		}
	}
	if runErr == nil {
		return state.revalidateAcquired(jobCtx)
	}
	return runErr
}

type gitlabDiskCarriers struct {
	root  *os.Root
	paths []string
}

func newGitLabDiskCarriers() (*gitlabDiskCarriers, error) {
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil, err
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
	diagnostics, err := pipeline.NewPackerDiagnosticSink(ctx, workspace)
	if err != nil {
		return err
	}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, diagnostics.Close(), "close GitLab disk diagnostics")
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
	if err := executionContext(ctx); err != nil {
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
