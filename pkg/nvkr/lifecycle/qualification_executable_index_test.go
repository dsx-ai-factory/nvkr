// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationorigin"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/trust"
)

func executableQualificationFixture(t *testing.T, platforms []string) (QualificationRequest, *Consumer, *qualificationVerifier, delivery.PublicationOutput) {
	t.Helper()
	base := newExactInputPlan(t)
	definition, environment := base.Definition, base.Environment
	definition.Outputs = definition.Outputs[:1]
	definition.Outputs[0].Platform = ""
	definition.Outputs[0].Platforms = platforms
	definition.Outputs[0].Components = []string{"kubeadm", "kubectl"}
	definition.CosignTool = "cosign"
	origin := qualificationSourceFixture()
	environment.Signing = &Signing{Mode: factory.SigningModeCosign, Identity: "^" + regexp.QuoteMeta(origin.value.BuilderID) + "$", Issuer: "https://token.actions.githubusercontent.com"}
	environment.Publication.Mode = "per-output-v1"
	snapshot := base.CatalogSnapshot
	snapshot.Tools = map[string]catalog.ToolPin{"cosign": {Format: factory.ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ArchiveDigest: nativeSmokeTestDigest("1"), ExecutablePath: "cosign", ExecutableDigest: nativeSmokeTestDigest("2")}}
	stack, err := catalog.ApplyStack(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := factory.Compile(t.Context(), definition, environment, stack, "executable-qualification-test")
	if err != nil {
		t.Fatal(err)
	}
	required := plan.LifecycleOutputs[0]
	source := plan.Builds[0].ResolvedComponents[0]
	input := delivery.ExecutableIndexRequest{RequiredPlatforms: platforms, Identity: delivery.ExecutableIndexIdentity{Purpose: "cli", SourcePolicy: delivery.ExecutableSourceIncluded, Sources: []delivery.ExecutableSourceIdentity{{Repository: source.Repo, Tag: source.Tag, Commit: source.Commit, SourceDateEpoch: source.SourceDate}}}}
	for _, platform := range platforms {
		child := delivery.ExecutableIndexChildInput{Platform: platform, Executables: []string{"kubeadm", "kubectl"}}
		for _, member := range []string{"kubeadm", "kubectl", "notice"} {
			path := filepath.Join(t.TempDir(), member)
			if err := os.WriteFile(path, []byte(platform+"/"+member), 0o600); err != nil {
				t.Fatal(err)
			}
			// Executable permission alone cannot make a companion a selected tool.
			child.Files = append(child.Files, delivery.BinaryFileInput{Name: member, Path: path, InstallPath: "/usr/local/bin/" + member, Mode: 0o755})
		}
		input.Children = append(input.Children, child)
	}
	index, err := delivery.BuildExecutableIndex(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	description, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	binding := &delivery.ExecutableIndexBinding{Description: description}
	for i, child := range description.Children {
		build := delivery.ExecutableIndexBuildBinding{Platform: child.Platform, BuildDigest: required.ExecutableIndex.Children[i].BuildDigest}
		for _, entry := range child.Record.Entries {
			if entry.Name != "notice" {
				build.BuildSubjects = append(build.BuildSubjects, delivery.BuildSubject{Component: entry.Name, Digest: entry.SHA256})
			}
		}
		binding.Builds = append(binding.Builds, build)
	}
	layout := filepath.Join(t.TempDir(), "index")
	if err := index.WriteLayout(t.Context(), layout); err != nil {
		t.Fatal(err)
	}
	artifact := Artifact{Name: "cli", Kind: OutputExecutable, Digest: description.Digest, BuildDigest: required.BuildDigest, Components: required.Components, ExecutableIndex: binding}
	content, err := delivery.ContentDigest([]Artifact{artifact})
	if err != nil {
		t.Fatal(err)
	}
	planDigest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	// The output was signed by an earlier attempt, so its predicate differs from the root's (ADR-28).
	reused := strings.Replace(origin.value.InvocationID, "/attempts/2", "/attempts/1", 1)
	objects := []delivery.ObjectInput{{Name: "cli", Kind: "executable-index", ArtifactType: delivery.MediaOCIIndex, Path: layout, Layout: true, SemanticDigest: artifact.Digest, BlobDigest: artifact.Digest, Output: &delivery.OutputBinding{Repository: "cli", Format: OutputExecutable, BuildDigest: artifact.BuildDigest, Components: artifact.Components, ExecutableIndex: binding, Publication: &delivery.PublicationOrigin{Ref: plan.Targets["output-cli"].Ref + "@" + nativeSmokeTestDigest("b"), PreparedInvocationID: reused, SignedInvocationID: reused}}}}
	for _, child := range binding.Builds {
		for _, subject := range child.BuildSubjects {
			bom, err := sbom.NewSubject(child.BuildDigest, subject.Component, subject.Digest)
			if err != nil {
				t.Fatal(err)
			}
			bom, err = sbom.ForSubject(bom, subject.Digest, "build-output", "")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := bom.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			digest, err := bom.Digest()
			if err != nil {
				t.Fatal(err)
			}
			objects = append(objects, delivery.ObjectInput{Name: "sbom-" + strings.TrimPrefix(digest, "sha256:"), Kind: "sbom", ArtifactType: "application/vnd.cyclonedx+json", LayerMediaType: "application/vnd.cyclonedx+json", SemanticDigest: digest, Bytes: raw, Evidence: &delivery.EvidenceBinding{Outputs: []string{"cli"}, Platform: child.Platform, Component: subject.Component, Stage: "build-output", SubjectKind: "file", SubjectDigest: subject.Digest}})
		}
	}
	prepared := filepath.Join(t.TempDir(), "publication")
	_, err = delivery.BuildPublicationRoot(t.Context(), prepared, delivery.PublicationRequest{Release: &delivery.ReleaseMetadata{DefinitionDigest: plan.DefinitionDigest, EnvironmentDigest: plan.EnvironmentDigest, PlanDigest: planDigest, ContentSubject: content, InvocationID: origin.value.InvocationID}, Objects: objects})
	if err != nil {
		t.Fatal(err)
	}
	signed, result := attestFixtureLayout(t, prepared)
	reference := "registry.example.test/product@" + result.RootDigest
	publication, err := delivery.OpenPublication(t.Context(), signed, result.RootDigest)
	if err != nil {
		t.Fatal(err)
	}
	view, err := publication.Description(reference)
	if err != nil {
		t.Fatal(err)
	}
	if err := publication.Close(); err != nil {
		t.Fatal(err)
	}
	run, err := provenance.NewGitHubRunContext(func(key string) string {
		return map[string]string{"GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": origin.value.Repository, "GITHUB_WORKFLOW_REF": origin.value.Repository + "/" + origin.value.Workflow + "@" + origin.value.Ref, "GITHUB_RUN_ID": origin.value.RunID, "GITHUB_RUN_ATTEMPT": origin.value.Attempt}[key]
	}, time.Unix(100, 0), time.Unix(101, 0))
	if err != nil {
		t.Fatal(err)
	}
	predicate, err := factory.ProductionPredicate(plan, run)
	if err != nil {
		t.Fatal(err)
	}
	var original provenance.Predicate
	if err := canonical.UnmarshalExact(predicate, &original); err != nil {
		t.Fatal(err)
	}
	original.RunDetails.Metadata["invocationId"] = reused
	outputPredicate, err := canonical.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	children, err := delivery.ExecutableIndexChildReferences(view.Outputs[0].Reference, view.Outputs[0].ExecutableIndex)
	if err != nil {
		t.Fatal(err)
	}
	request := QualificationRequest{Reference: reference, Definition: definition, Environment: environment, Plan: plan, Predicates: []QualificationPredicate{{Reference: reference, Predicate: predicate}, {Reference: view.Outputs[0].Reference, Predicate: outputPredicate}}}
	verifier := &qualificationVerifier{origin: origin.value, source: origin, predicate: predicate, fail: map[string]error{}, subjectPredicates: map[string][]byte{view.Outputs[0].Reference: outputPredicate}}
	for _, child := range children {
		verifier.subjectPredicates[child] = outputPredicate
	}
	consumer := &Consumer{verifier: verifier, materialize: func(ctx context.Context, ref string) (*delivery.Publication, error) {
		if ref != reference {
			t.Fatal("wrong publication selected")
		}
		held, err := delivery.OpenPublication(ctx, signed, result.RootDigest)
		if err == nil {
			t.Cleanup(func() { _ = held.Close() })
		}
		return held, err
	}}
	return request, consumer, verifier, view.Outputs[0]
}

func TestExecutableIndexQualificationAuthenticatesEveryChild(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fail     int
		evidence bool
	}{
		{name: "complete", fail: -1}, {name: "index", fail: 0}, {name: "amd64", fail: 1}, {name: "arm64", fail: 2}, {name: "SBOM", fail: -1, evidence: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, consumer, verifier, output := executableQualificationFixture(t, []string{"linux/amd64", "linux/arm64"})
			refs, err := delivery.ExecutableIndexChildReferences(output.Reference, output.ExecutableIndex)
			if err != nil {
				t.Fatal(err)
			}
			subjects := append([]string{output.Reference}, refs...)
			if tc.fail >= 0 {
				verifier.fail[subjects[tc.fail]] = e.New(e.CodeSignatureInvalid, "missing exact signature")
			}
			if tc.evidence {
				verifier.evidenceErr = e.New(e.CodeSignatureInvalid, "invalid SBOM")
			}
			receipt, report, err := consumer.checkQualification(t.Context(), request, verifier.source)
			if tc.fail >= 0 || tc.evidence {
				assertCode(t, err, e.CodeSignatureInvalid)
				if receipt != nil || report == nil || report.Outputs[0].Overall != "fail" {
					t.Fatal("partial artifact authority")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer receipt.Close()
			if len(report.Outputs) != 1 || report.Outputs[0].ExecutableIndex == nil || verifier.evidence != 4 {
				t.Fatal("lost native artifact membership")
			}
			for _, ref := range subjects {
				if !slices.Contains(verifier.verified, ref) {
					t.Fatalf("unverified subject %s", ref)
				}
			}
			outputPredicate := verifier.subjectPredicates[output.Reference]
			if bytes.Equal(outputPredicate, request.Predicates[0].Predicate) {
				t.Fatal("output predicate must differ from the root predicate")
			}
			for i, ref := range verifier.verified {
				if slices.Contains(refs, ref) && !bytes.Equal(verifier.policies[i].ExpectedPredicate, outputPredicate) {
					t.Fatalf("child %s was not verified against its output predicate", ref)
				}
			}
			for _, platform := range output.ExecutableIndex.Description.RequiredPlatforms {
				for _, member := range []string{"kubeadm", "kubectl"} {
					var destination bytes.Buffer
					got, err := receipt.WriteExecutableMember(t.Context(), "cli", member, platform, 4096, &destination)
					if err != nil || destination.String() != platform+"/"+member || got.Platform != platform {
						t.Fatalf("native member %q: %+v, %v", destination.String(), got, err)
					}
				}
			}
			var destination bytes.Buffer
			_, err = receipt.WriteExecutableMember(t.Context(), "cli", "notice", "linux/amd64", 4096, &destination)
			assertCode(t, err, e.CodeVerifyFailed)
			if destination.Len() != 0 {
				t.Fatal("companion streamed as tool")
			}
		})
	}
}

func TestExecutableIndexQualificationSingletonAndLocalAdmission(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			request, consumer, verifier, _ := executableQualificationFixture(t, []string{platform})
			receipt, report, err := consumer.checkQualification(t.Context(), request, verifier.source)
			if err != nil {
				t.Fatal(err)
			}
			defer receipt.Close()
			if len(report.Outputs[0].ExecutableIndex.Builds) != 1 || verifier.evidence != 2 {
				t.Fatal("singleton lost aggregate evidence")
			}
			var destination bytes.Buffer
			if _, err := receipt.WriteExecutableMember(t.Context(), "cli", "kubectl", platform, 4096, &destination); err != nil {
				t.Fatal(err)
			}
			if destination.String() != platform+"/kubectl" {
				t.Fatal("wrong native bytes")
			}
			assertCode(t, localPolicyFixture(t).RequirePlan(receipt.lifetime.plan), e.CodeEngineCapability)
			absent := "linux/arm64"
			if platform == absent {
				absent = "linux/amd64"
			}
			_, err = nativeExecutableCheck(report.Outputs[0], absent)
			assertCode(t, err, e.CodeVerifyFailed)
			destination.Reset()
			_, err = receipt.WriteExecutableMember(t.Context(), "cli", "kubectl", absent, 4096, &destination)
			assertCode(t, err, e.CodeVerifyFailed)
			if destination.Len() != 0 {
				t.Fatal("absent platform wrote bytes")
			}
			if err := receipt.Close(); err != nil {
				t.Fatal(err)
			}
			destination.Reset()
			_, err = receipt.WriteExecutableMember(t.Context(), "cli", "kubectl", platform, 4096, &destination)
			assertCode(t, err, e.CodeGateUnmet)
			if destination.Len() != 0 {
				t.Fatal("closed receipt wrote bytes")
			}
		})
	}
}

func TestExecutableIndexAcquiredPinsAreNative(t *testing.T) {
	plan := &factory.Plan{}
	output := delivery.PublicationOutput{Output: delivery.Output{Name: "cli", ExecutableIndex: &delivery.ExecutableIndexBinding{}}}
	for i, platform := range []string{"linux/amd64", "linux/arm64"} {
		digest := nativeSmokeTestDigest([]string{"1", "2"}[i])
		buildDigest := nativeSmokeTestDigest([]string{"3", "4"}[i])
		plan.Builds = append(plan.Builds, factory.BuildPlan{Name: "cli/" + platform, Platform: platform, BuildDigest: buildDigest,
			Graph: &ir.Graph{Nodes: []ir.Node{{Kind: ir.KindPull, Component: "tool", Digest: digest}}}})
		output.ExecutableIndex.Builds = append(output.ExecutableIndex.Builds, delivery.ExecutableIndexBuildBinding{Platform: platform, BuildDigest: buildDigest,
			BuildSubjects: []delivery.BuildSubject{{Component: "tool", Digest: digest}}})
	}
	if err := checkAcquiredQualificationSubjects(plan, output); err != nil {
		t.Fatal(err)
	}
	for _, child := range []int{0, 1} {
		t.Run(plan.Builds[child].Platform, func(t *testing.T) {
			for _, mutation := range []string{"payload", "build", "build and payload", "missing build", "duplicate build"} {
				t.Run(mutation, func(t *testing.T) {
					changed := output
					changed.ExecutableIndex = output.ExecutableIndex.Clone()
					changedPlan := *plan
					changedPlan.Builds = slices.Clone(plan.Builds)
					switch mutation {
					case "payload":
						changed.ExecutableIndex.Builds[child].BuildSubjects[0].Digest = nativeSmokeTestDigest("9")
					case "build":
						changed.ExecutableIndex.Builds[child].BuildDigest = nativeSmokeTestDigest("9")
					case "build and payload":
						changed.ExecutableIndex.Builds[child].BuildDigest = nativeSmokeTestDigest("9")
						changed.ExecutableIndex.Builds[child].BuildSubjects[0].Digest = nativeSmokeTestDigest("9")
					case "missing build":
						changedPlan.Builds = slices.Delete(changedPlan.Builds, child, child+1)
					case "duplicate build":
						changedPlan.Builds = append(changedPlan.Builds, plan.Builds[child])
					}
					assertCode(t, checkAcquiredQualificationSubjects(&changedPlan, changed), e.CodeVerifyFailed)
				})
			}
		})
	}
}

func TestImageIndexReleasePlatformsArePreserved(t *testing.T) {
	platforms := []string{"linux/amd64", "linux/arm64"}
	output := delivery.PublicationOutput{Output: delivery.Output{Name: "image", Kind: OutputOCI,
		Digest: nativeSmokeTestDigest("1"), ImageIndex: &delivery.ImageIndexBinding{},
		Reference: "registry.example.test/image@" + nativeSmokeTestDigest("1")}}
	for _, platform := range platforms {
		output.ImageIndex.Children = append(output.ImageIndex.Children, delivery.ImageIndexChildBinding{Platform: platform})
	}
	listed, err := rootOutputs([]delivery.PublicationOutput{output}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if listed[0].Platform != "" || !slices.Equal(listed[0].Platforms, platforms) {
		t.Fatalf("lost image index platforms: %+v", listed[0])
	}
}

func TestExecutableIndexReleasePlatformsArePreserved(t *testing.T) {
	_, _, _, output := executableQualificationFixture(t, []string{"linux/amd64", "linux/arm64"})
	listed, err := rootOutputs([]delivery.PublicationOutput{output}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if listed[0].Platform != "" || !slices.Equal(listed[0].Platforms, output.ExecutableIndex.Description.RequiredPlatforms) {
		t.Fatal("lost index platforms")
	}
	listed[0].Platforms[0] = "changed"
	if output.ExecutableIndex.Description.RequiredPlatforms[0] != "linux/amd64" {
		t.Fatal("platform description aliases retained membership")
	}
}

func TestExecutableIndexNativeSmokeRequiresEveryPlatformMember(t *testing.T) {
	request, consumer, verifier, _ := executableQualificationFixture(t, []string{"linux/amd64", "linux/arm64"})
	checks, _, err := consumer.checkQualification(t.Context(), request, verifier.source)
	if err != nil {
		t.Fatal(err)
	}
	defer checks.Close()
	policy := nativeSmokeTestPolicy()
	policy.Cosign.Digest = ""
	policy.Cosign.PlatformDigests = map[string]string{"linux/amd64": nativeSmokeTestDigest("1"), "linux/arm64": nativeSmokeTestDigest("2")}
	policy.Smoke.Tools = map[string]string{"kubeadm": "helm-version", "kubectl": "helm-version"}
	policy.Smoke.Images["linux/arm64"] = "registry.example.test/smoke@" + nativeSmokeTestDigest("2")
	source := verifier.source.value
	current := source
	current.RunID, current.Workflow = "50", policy.QualificationWorkflow
	current.BuilderID = "https://github.com/" + source.Repository + "/" + current.Workflow + "@" + source.Ref
	current.InvocationID = "https://github.com/" + source.Repository + "/actions/runs/50/attempts/" + current.Attempt
	invocation := &nativeSmokeTestInvocation{source: source, description: current}
	expected, err := qualificationSmokeMembers(checks, policy)
	if err != nil {
		t.Fatal(err)
	}
	if len(expected) != 4 {
		t.Fatalf("expected four platform/member obligations, got %+v", expected)
	}
	var workers []NativeToolSmokeReport
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		var selected []ToolSmokeMember
		for _, member := range expected {
			if member.Platform == platform {
				selected = append(selected, member)
			}
		}
		owner := &nativeSmokeTestRuntime{expected: selected}
		receipt, report, err := runNativeToolSmoke(t.Context(), checks, invocation, policy, NativeToolSmokeOptions{}, platform, func(_ context.Context, selection pipeline.ToolSmokeSelection) (nativeSmokeRuntime, error) {
			if selection.Platform != platform || selection.Image != policy.Smoke.Images[platform] {
				t.Fatal("wrong native runtime selected")
			}
			return owner, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := receipt.Close(); err != nil {
			t.Fatal(err)
		}
		if owner.count != 2 || !owner.closed || report.ArtifactChecks.Outputs[0].ExecutableIndex == nil {
			t.Fatal("native worker lost child membership or ownership")
		}
		workers = append(workers, *report)
	}
	raw, err := canonical.Marshal(workers)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func([]NativeToolSmokeReport) []NativeToolSmokeReport
		code e.Code
	}{
		{name: "complete"},
		{name: "missing platform", edit: func(w []NativeToolSmokeReport) []NativeToolSmokeReport { return w[:1] }, code: e.CodeReleaseIncomplete},
		{name: "missing member", edit: func(w []NativeToolSmokeReport) []NativeToolSmokeReport { w[1].Members = w[1].Members[:1]; return w }, code: e.CodeReleaseIncomplete},
		{name: "other child subject", edit: func(w []NativeToolSmokeReport) []NativeToolSmokeReport {
			w[1].Members[0].Subject = w[0].Members[0].Subject
			return w
		}, code: e.CodeVerifyFailed},
		{name: "other child bytes", edit: func(w []NativeToolSmokeReport) []NativeToolSmokeReport {
			w[1].Members[0].PayloadDigest = w[0].Members[0].PayloadDigest
			return w
		}, code: e.CodeVerifyFailed},
		{name: "other native build", edit: func(w []NativeToolSmokeReport) []NativeToolSmokeReport {
			w[1].Members[0].BuildDigest = w[0].Members[0].BuildDigest
			return w
		}, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var changed []NativeToolSmokeReport
			if err := canonical.UnmarshalExact(raw, &changed); err != nil {
				t.Fatal(err)
			}
			if tc.edit != nil {
				changed = tc.edit(changed)
			}
			var artifacts []qualificationorigin.NativeSmokeArtifact
			for _, worker := range changed {
				artifacts = append(artifacts, smokeArtifact(t, worker))
			}
			receipt, err := authenticateHostedToolSmoke(t.Context(), checks, invocation, policy, hostedSmokeVerifier(func(_ context.Context, req trust.DocumentVerificationRequest) (trust.VerificationEvidence, error) {
				return validSmokeVerification(t, req), nil
			}), func(context.Context, []string) ([]qualificationorigin.NativeSmokeArtifact, error) {
				return artifacts, nil
			})
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if receipt != nil {
					t.Fatal("partial smoke authority")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer receipt.Close()
			description, err := receipt.Description()
			if err != nil {
				t.Fatal(err)
			}
			if err := description.Validate(); err != nil {
				t.Fatal(err)
			}
			if len(description.Workers) != 2 {
				t.Fatal("lost native smoke coverage")
			}
			description.Workers[0].Members[0].PayloadDigest = nativeSmokeTestDigest("9")
			// The worker's exact index file record rejects this before aggregate coverage.
			assertCode(t, description.Validate(), e.CodeVerifyFailed)
		})
	}
}
