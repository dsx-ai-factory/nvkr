// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

const githubExportUploadID = "upload-release-export"
const githubExportDownloadID = "download-release-export"

func githubExportJobID(name string) string { return "nvkr-export-" + name }
func githubExportOutputs() map[string]string {
	return map[string]string{"release": "${{ steps.release-reference.outputs.reference }}"}
}

func githubExportArtifactOutputs() map[string]string {
	return map[string]string{"artifact-id": "${{ steps." + githubExportUploadID + ".outputs.artifact-id }}"}
}

// Captures remain compile inputs in build-only and development bundles. Only
// production publication emits the hosted signing jobs (ADR-33 sections 2–4).
func githubHostedReleaseExports(plan *Plan) []ExportPlan {
	if plan == nil || plan.Environment.Publication == nil || plan.Environment.GitHubDevelopment {
		return nil
	}
	return plan.Exports
}

// AdmitReleaseExportGeneration checks the authored route before any export
// capture is fetched or loaded. Captures alone do not enable hosted signing.
func AdmitReleaseExportGeneration(definition authored.Definition, env authored.Environment, engine string) error {
	if len(definition.Exports) == 0 {
		return nil
	}
	if strings.ToLower(strings.TrimSpace(engine)) != EngineGitHub || env.GitLab != nil || env.Tekton != nil || env.LocalPublication != nil {
		return e.New(e.CodeEngineCapability, "release exports require GitHub generation without local publication")
	}
	if env.GitHubDevelopment || env.Publication == nil {
		return nil
	}
	if err := admitHostedExportEnvironment(env); err != nil {
		return err
	}
	if err := admitHostedExportCredential(env.Publication.CredentialRef); err != nil {
		return err
	}
	for _, export := range definition.Exports {
		if strings.Contains(export.Name, ".") {
			return e.New(e.CodeEngineCapability, "export %q cannot form a GitHub job ID", export.Name)
		}
	}
	return nil
}

func admitHostedExportEnvironment(env authored.Environment) error {
	if env.GitHubDevelopment || env.GitLab != nil || env.Tekton != nil || env.LocalPublication != nil || env.Publication == nil || env.Signing == nil || env.Signing.Mode != SigningModeCosign || env.Signing.Issuer != "https://token.actions.githubusercontent.com" {
		return e.New(e.CodeEngineCapability, "release export requires a GitHub keyless production publication Plan")
	}
	return nil
}

func admitHostedExportCredential(credential string) error {
	switch credential {
	case "", "github:GITHUB_TOKEN", ProductionRegistryWriteCredential:
		return nil
	default:
		return e.New(e.CodeEngineCapability, "release export requires anonymous reads, the job-scoped GITHUB_TOKEN or fixed production read/write credentials")
	}
}

func admitReleaseExports(plan *Plan, engine string) error {
	if plan == nil || len(plan.Exports) == 0 {
		return nil
	}
	if err := AdmitReleaseExportGeneration(plan.Definition, plan.Environment, engine); err != nil {
		return err
	}
	for _, export := range githubHostedReleaseExports(plan) {
		if err := AdmitHostedReleaseExport(plan, export.Name); err != nil {
			return err
		}
	}
	return nil
}

// AdmitHostedReleaseExport admits the production keyless route and selected
// captured export. This checks descriptions only; the lifecycle owner must
// authenticate the exact inputs, Release and current invocation before signing.
func AdmitHostedReleaseExport(plan *Plan, selected string) error {
	if plan == nil {
		return e.New(e.CodeEngineCapability, "release export requires a Plan")
	}
	// Definition names permit dots, but the requested literal job ID cannot.
	if strings.Contains(selected, ".") {
		return e.New(e.CodeEngineCapability, "export %q cannot form a GitHub job ID", selected)
	}
	if err := admitHostedExportEnvironment(plan.Environment); err != nil {
		return err
	}
	if plan.Targets["release"].Ref == "" || plan.DefinitionDigest == "" || plan.EnvironmentDigest == "" {
		return e.New(e.CodeEngineCapability, "release export requires a GitHub keyless production publication Plan")
	}
	if err := admitHostedExportCredential(plan.Targets["release"].CredentialRef); err != nil {
		return err
	}
	for _, export := range plan.Exports {
		if export.Name != selected {
			continue
		}
		for _, file := range []ExportFilePlan{export.Spec, export.Schema} {
			if err := checkExportHash(file, e.CodePipelineDrift); err != nil {
				return err
			}
		}
		spec, err := releaseexport.DecodeSpec(export.Spec.Data)
		if err != nil {
			return err
		}
		if err := releaseexport.RequirePinnedSchema(spec); err != nil {
			return err
		}
		for _, output := range spec.OCIOutputs() {
			if !PerOutputPublication(plan) || plan.Targets[outputPublicationRoute(output)].Ref == "" {
				return e.New(e.CodeEngineCapability, "export %q output %q has no per-output publication reference", selected, output)
			}
		}
		return nil
	}
	return e.New(e.CodeEngineCapability, "unknown root export %q", selected)
}

func githubExportPermissions(plan *Plan) map[string]string {
	permissions := map[string]string{"contents": "read", "id-token": "write"}
	if plan.Targets["release"].CredentialRef == "github:GITHUB_TOKEN" {
		permissions["packages"] = "read"
	}
	return permissions
}

func githubExportUploadPaths(export ExportPlan) (string, error) {
	spec, err := export.decodedSpec()
	if err != nil {
		return "", err
	}
	file := "nvkr-export/" + export.Name + "/" + export.Name + spec.FileExtension()
	return file + "\n" + file + ".sigstore.json", nil
}

func githubExportCommand(plan *Plan, operation, name string) string {
	return "./nvkr-exec factory github " + operation + " --definition " + shellQuote(plan.DefinitionPath) + " --environment " + shellQuote(plan.EnvironmentPath) + " --plan " + shellQuote(githubLayoutFor(plan).planPath) + " --export " + shellQuote(name)
}

func githubExportBaseJob(plan *Plan, export ExportPlan, actions githubActionRefs) (githubJob, error) {
	if err := AdmitHostedReleaseExport(plan, export.Name); err != nil {
		return githubJob{}, err
	}
	release, err := githubRunnerReleaseForGenerator()
	if err != nil {
		return githubJob{}, err
	}
	linker, err := generatorLinkerFlags(plan.GeneratorVersion)
	if err != nil {
		return githubJob{}, err
	}
	key, value := githubSetupGoWith(release)
	runner := ""
	for _, node := range plan.Graph.Nodes {
		if node.ID == "tool/"+plan.Definition.CosignTool {
			execution, err := plan.GitHubExecutionFor(node)
			if err != nil {
				return githubJob{}, err
			}
			runner = githubBootstrapRunner(execution.RunsOn)
		}
	}
	if runner == "" {
		return githubJob{}, e.New(e.CodeEngineCapability, "export requires a pinned cosign acquisition route")
	}
	job := githubJob{Name: "Export Release: " + export.Name, RunsOn: runner, TimeoutMinutes: githubFinalizerTimeoutMinutes(plan),
		Environment: githubReleaseEnvironment, Needs: []string{githubFinalizerJobID},
		If:          "${{ needs.nvkr-lifecycle-run.result == 'success' && " + githubDispatchCondition(plan) + " }}",
		Permissions: githubExportPermissions(plan),
		Steps: []githubStep{
			{Name: "Check out workflow source", Uses: actions.Checkout, With: map[string]string{"persist-credentials": "false"}},
			{Name: "Provision the pinned Go bootstrap", Uses: actions.SetupGo, With: map[string]string{key: value, "cache": "false"}},
			{Name: "Build export helper", Env: map[string]string{"GOTOOLCHAIN": "local"}, Run: githubCIBootstrapBuildCommand(linker, release) + "\ncp .nvkr/ci-bootstrap/nvkr-exec ./nvkr-exec"},
		},
	}
	if plan.Environment.GitHubRuntimePlan {
		job.Steps = append(job.Steps,
			githubStep{Name: "Download NVKR runtime inputs", Uses: actions.Download, With: map[string]string{"name": githubRuntimeInputsArtifact, "path": githubRuntimeInputDirectory}},
			githubStep{Name: "Install NVKR runtime inputs", Run: "./nvkr-exec factory github install-stage-runtime-inputs --plan " + shellQuote(githubLayoutFor(plan).planPath)},
		)
	}
	if check, err := githubPlatformCheck(plan, runner); err != nil {
		return githubJob{}, err
	} else if check != "" {
		job.Steps = append([]githubStep{{Name: githubPlatformCheckName, Run: check}}, job.Steps...)
	}
	return job, nil
}

func githubExportJob(plan *Plan, export ExportPlan, actions githubActionRefs) (githubJob, error) {
	job, err := githubExportBaseJob(plan, export, actions)
	if err != nil {
		return githubJob{}, err
	}
	uploadPaths, err := githubExportUploadPaths(export)
	if err != nil {
		return githubJob{}, err
	}
	reader, err := githubRegistryEnvironment(plan, NodeVerifyPublication, "release")
	if err != nil {
		return githubJob{}, err
	}
	if reader == nil {
		reader = map[string]string{}
	}
	reader["REFERENCE"] = "${{ needs.nvkr-lifecycle-run.outputs.release }}"
	job.Steps = append(job.Steps,
		githubStep{Name: "Acquire pinned cosign", Run: githubRunnerCommand(plan, "run-node", "node", "tool/"+plan.Definition.CosignTool)},
		githubStep{Name: "Verify Release and sign export", Env: reader, Run: githubExportCommand(plan, "release-export", export.Name) + " --reference \"$REFERENCE\" --out " + shellQuote("nvkr-export/"+export.Name)},
		githubStep{Name: "Upload signed export", ID: githubExportUploadID, Uses: actions.Upload, With: map[string]string{"name": "nvkr-export-" + export.Name + "-${{ github.run_attempt }}", "path": uploadPaths, "if-no-files-found": "error", "retention-days": "7"}},
	)
	if githubExportSeparatePush(plan, export) {
		job.Outputs = githubExportArtifactOutputs()
	}
	if export.Push && !githubExportSeparatePush(plan, export) {
		step, err := githubExportPushStep(plan, export)
		if err != nil {
			return githubJob{}, err
		}
		job.Steps = append(job.Steps, step)
	}
	return job, nil
}

func githubExportPushStep(plan *Plan, export ExportPlan) (githubStep, error) {
	writer, err := githubRegistryEnvironment(plan, NodePublish, "release")
	if err != nil {
		return githubStep{}, err
	}
	if token := githubPublicationRepositoryToken(plan, Node{Kind: NodePublish, Target: "release"}); token != "" {
		if writer == nil {
			writer = map[string]string{}
		}
		writer[githubRepositoryTokenEnv] = token
	}
	catalogSource := githubCatalogSourceEnvironment(plan)
	if writer == nil && len(catalogSource) != 0 {
		writer = map[string]string{}
	}
	for key, value := range catalogSource {
		writer[key] = value
	}
	command := githubExportCommand(plan, "release-export-push", export.Name) + " --dir " + shellQuote("nvkr-export/"+export.Name)
	return githubStep{Name: "Push signed export", Env: writer, Run: githubCatalogSourceCommand(writer, command)}, nil
}

// GITHUB_TOKEN has job-wide permissions; signing must never share the push scope.
func githubExportSeparatePush(plan *Plan, export ExportPlan) bool {
	return export.Push && plan.Targets["release"].CredentialRef == "github:GITHUB_TOKEN"
}

func githubExportPushJobID(name string) string { return "nvkr-export-push-" + name }

func githubExportJobIDs(plan *Plan, export ExportPlan) []string {
	ids := []string{githubExportJobID(export.Name)}
	if githubExportSeparatePush(plan, export) {
		ids = append(ids, githubExportPushJobID(export.Name))
	}
	return ids
}

func githubExportPushPermissions() map[string]string {
	return map[string]string{"contents": "read", "packages": "write"}
}

func githubExportDownloadStep(export ExportPlan, actions githubActionRefs) githubStep {
	return githubStep{Name: "Download signed export", ID: githubExportDownloadID, Uses: actions.Download,
		With: map[string]string{"artifact-ids": "${{ needs." + githubExportJobID(export.Name) + ".outputs.artifact-id }}", "path": "nvkr-export/" + export.Name}}
}

func githubExportPushJob(plan *Plan, export ExportPlan, actions githubActionRefs) (githubJob, error) {
	if !githubExportSeparatePush(plan, export) {
		return githubJob{}, e.New(e.CodeEngineCapability, "export has no separate platform-token push job")
	}
	job, err := githubExportBaseJob(plan, export, actions)
	if err != nil {
		return githubJob{}, err
	}
	job.Name = "Push Release export: " + export.Name
	job.Needs = []string{githubExportJobID(export.Name)}
	job.If = "${{ needs." + githubExportJobID(export.Name) + ".result == 'success' && " + githubDispatchCondition(plan) + " }}"
	job.Permissions = githubExportPushPermissions()
	step, err := githubExportPushStep(plan, export)
	if err != nil {
		return githubJob{}, err
	}
	job.Steps = append(job.Steps, githubExportDownloadStep(export, actions), step)
	return job, nil
}

func githubExportJobs(plan *Plan, export ExportPlan, actions githubActionRefs) (map[string]githubJob, error) {
	job, err := githubExportJob(plan, export, actions)
	if err != nil {
		return nil, err
	}
	jobs := map[string]githubJob{githubExportJobID(export.Name): job}
	if githubExportSeparatePush(plan, export) {
		push, err := githubExportPushJob(plan, export, actions)
		if err != nil {
			return nil, err
		}
		jobs[githubExportPushJobID(export.Name)] = push
	}
	return jobs, nil
}

func appendGitHubExports(plan *Plan, workflow []byte, actions githubActionRefs) ([]byte, error) {
	if len(githubHostedReleaseExports(plan)) == 0 {
		return workflow, nil
	}
	var out bytes.Buffer
	out.Write(workflow)
	for _, export := range githubHostedReleaseExports(plan) {
		jobs, err := githubExportJobs(plan, export, actions)
		if err != nil {
			return nil, err
		}
		raw, err := yaml.Marshal(jobs)
		if err != nil {
			return nil, e.Wrap(e.CodeInternal, err, "encode export job")
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
			fmt.Fprintln(&out, "  "+line)
		}
	}
	return out.Bytes(), nil
}

func githubExportReferenceStep(plan *Plan) githubStep {
	return githubStep{Name: "Expose published Release for exports", ID: "release-reference", Run: githubRunnerCommand(plan, "release-export-reference", "", "")}
}

// WriteGitHubReleaseExportReference forwards an untrusted, pinned subject to the
// dependent jobs, which independently authenticate it against the exact Plan.
func WriteGitHubReleaseExportReference(ctx context.Context, plan *Plan, output string) error {
	if plan == nil {
		return e.New(e.CodeUsage, "Release reference output requires a Plan")
	}
	if err := admitReleaseExports(plan, EngineGitHub); err != nil {
		return err
	}
	if len(githubHostedReleaseExports(plan)) == 0 {
		return e.New(e.CodeEngineCapability, "Plan has no release exports")
	}
	for _, artifact := range plan.Graph.Artifacts {
		if artifact.ID == "publication/release" {
			subject, err := readPublicationSubject(ctx, artifact.Path)
			if err != nil {
				return err
			}
			f, err := os.OpenFile(output, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				return e.Wrap(e.CodeUnavailable, err, "open GitHub output")
			}
			_, writeErr := fmt.Fprintf(f, "reference=%s\n", subject.Ref)
			closeErr := f.Close()
			if writeErr == nil {
				writeErr = closeErr
			}
			if writeErr != nil {
				return e.Wrap(e.CodeUnavailable, writeErr, "write GitHub Release reference")
			}
			return nil
		}
	}
	return e.New(e.CodePipelineDrift, "Plan has no Release publication subject")
}

func isGitHubExportJob(plan *Plan, id string) bool {
	for _, export := range githubHostedReleaseExports(plan) {
		if id == githubExportJobID(export.Name) || (githubExportSeparatePush(plan, export) && id == githubExportPushJobID(export.Name)) {
			return true
		}
	}
	return false
}

// Exempt only the exact signed-export upload and signer-selected push download.
// Semantic validation authenticates their full interfaces against the Plan.
func githubExportTransferExemptions(plan *Plan, document *yamlv3.Node) map[*yamlv3.Node]bool {
	result := map[*yamlv3.Node]bool{}
	jobs := githubYAMLField(document.Content[0], "jobs")
	for _, export := range githubHostedReleaseExports(plan) {
		uploadPaths, err := githubExportUploadPaths(export)
		if err != nil {
			continue
		}
		if githubExportSeparatePush(plan, export) {
			push := githubYAMLField(jobs, githubExportPushJobID(export.Name))
			if steps := githubYAMLField(push, "steps"); steps != nil {
				for _, step := range steps.Content {
					with := githubYAMLField(step, "with")
					if githubYAMLValue(step, "id") == githubExportDownloadID &&
						githubYAMLValue(with, "artifact-ids") == "${{ needs."+githubExportJobID(export.Name)+".outputs.artifact-id }}" &&
						githubYAMLValue(with, "path") == "nvkr-export/"+export.Name {
						result[step] = true
					}
				}
			}
		}
		job := githubYAMLField(jobs, githubExportJobID(export.Name))
		if job == nil {
			continue
		}
		steps := githubYAMLField(job, "steps")
		if steps == nil {
			continue
		}
		for _, step := range steps.Content {
			if githubYAMLValue(step, "id") == githubExportUploadID && githubYAMLValue(githubYAMLField(step, "with"), "path") == uploadPaths {
				result[step] = true
			}
		}
	}
	return result
}
