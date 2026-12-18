// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func bearerBootPlan(t *testing.T) *Plan {
	t.Helper()
	plan, _ := bootPlanFixtureWith(t, func(environment *definition.Environment) {
		environment.Publication.ObjectStores[0].Serving.ReaderMode = "bearer"
		environment.Publication.ObjectStores[0].Serving.CredentialRef = "github:BOOT_READER"
	})
	return plan
}

func TestBootGeneratedWorkflowOrdersPhasesAndSplitsCredentials(t *testing.T) {
	plan := bearerBootPlan(t)
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
		t.Fatal("generated selective bundle failed its own admission", err)
	}
	document := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
	_, jobs, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	prepare, assembly, final := jobs["prepare-boot/boot"], jobs["package/release"], jobs["publish-boot/boot"]
	if prepare == "" || final == "" || prepare == final || prepare == assembly || final == assembly {
		t.Fatal("selective phases do not own separate jobs")
	}
	// ADR-20 order: output-local publications, preparation, aggregate
	// assembly/signing/verification, then final selective publication.
	for _, output := range []string{"imager", plan.Environment.Publication.BootSelection.Disks[0].Output} {
		if !slices.Contains(document.Jobs[prepare].Needs, jobs["verify-publication/"+outputPublicationRoute(output)]) {
			t.Fatalf("preparation does not follow verified output-local publication %s", output)
		}
	}
	if !slices.Contains(document.Jobs[assembly].Needs, prepare) {
		t.Fatal("aggregate assembly does not follow preparation")
	}
	if !slices.Contains(document.Jobs[final].Needs, jobs["verify-publication/release"]) || slices.Contains(document.Jobs[prepare].Needs, jobs["verify-publication/release"]) {
		t.Fatal("final publication is not ordered after the signed aggregate")
	}
	role, reader := "${{ secrets['S3_ROLE'] }}", "${{ secrets.BOOT_READER }}"
	for id, job := range document.Jobs {
		phase := id == prepare || id == final
		gotRole, hasRole := job.Env["NVKR_S3_ROLE_ARN"]
		gotReader, hasReader := job.Env[BootReaderTokenEnv]
		if phase && (gotRole != role || gotReader != reader) || !phase && (hasRole || hasReader) {
			t.Fatalf("job %s has the wrong S3 writer or serving reader scope", id)
		}
		if phase && (job.Permissions["id-token"] != "write" || job.Permissions["packages"] == "write" || job.Environment != githubReleaseEnvironment) {
			t.Fatalf("phase job %s lacks its exact workload scope", id)
		}
		for _, step := range job.Steps {
			if _, present := step.Env[BootReaderTokenEnv]; present {
				t.Fatalf("step in %s rebinds the serving reader", id)
			}
		}
	}
	finalizer := document.Jobs["nvkr-lifecycle-run"]
	if !slices.Contains(finalizer.Needs, prepare) || !slices.Contains(finalizer.Needs, final) || finalizer.Env["NVKR_S3_ROLE_ARN"] != "" || finalizer.Permissions["id-token"] != "" {
		t.Fatal("finalizer does not observe every phase job or holds S3 writer access")
	}
}

// TestBootGeneratedReaderBindingRefusesSubstitution mutates only the phase
// job's reader binding; bundle admission must refuse it as the reader check.
func TestBootGeneratedReaderBindingRefusesSubstitution(t *testing.T) {
	plan := bearerBootPlan(t)
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	bound := "      " + BootReaderTokenEnv + ": " + yamlSingle("${{ secrets.BOOT_READER }}") + "\n"
	workflow := string(bundle.Files[bundle.WorkflowPath])
	if strings.Count(workflow, bound) != 2 {
		t.Fatalf("expected one reader binding per phase job:\n%s", workflow)
	}
	for _, tc := range []struct{ name, replacement string }{
		{name: "missing"},
		{name: "substituted", replacement: "      " + BootReaderTokenEnv + ": " + yamlSingle("${{ secrets.OTHER_READER }}") + "\n"},
		{name: "plain value", replacement: "      " + BootReaderTokenEnv + ": synthetic-reader-token\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := mutateGitHubBundleFile(t, bundle, bundle.WorkflowPath, func(raw []byte) []byte {
				return []byte(strings.Replace(string(raw), bound, tc.replacement, 1))
			})
			err := ValidateGitHubBundle(t.Context(), plan, mutated)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "serving reader") {
				t.Fatalf("refusal is not the reader binding check: %v", err)
			}
		})
	}
}

// assertSelectiveRefusal requires the explicit selective route check, not an
// incidental refusal of the same code from an unrelated capability.
func assertSelectiveRefusal(t *testing.T, err error) {
	t.Helper()
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "selective boot") {
		t.Fatalf("refusal is not the selective route check: %v", err)
	}
}

func TestBootPublicationRefusesUnadmittedRoutes(t *testing.T) {
	plan, _ := bootPlanFixture(t)
	for _, dryRun := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "local dry-run"}[dryRun], func(t *testing.T) {
			assertSelectiveRefusal(t, AdmitLocal(t.Context(), plan, LocalRunOptions{DryRun: dryRun}))
		})
	}
	t.Run("gitlab", func(t *testing.T) {
		assertSelectiveRefusal(t, ValidateGitLabPlan(t.Context(), plan))
	})
	t.Run("tekton", func(t *testing.T) {
		bundle, err := Render(t.Context(), plan, EngineTekton)
		assertSelectiveRefusal(t, err)
		if bundle != nil {
			t.Fatal("Tekton emitted a selective bundle")
		}
	})
	t.Run("execute-node phase", func(t *testing.T) {
		t.Chdir(t.TempDir())
		assertSelectiveRefusal(t, ExecuteNode(t.Context(), plan, "prepare-boot/boot", io.Discard, io.Discard))
		if _, err := os.Stat(".nvkr"); !os.IsNotExist(err) {
			t.Fatal("refused phase left partial output")
		}
	})
	for _, tc := range []struct {
		name string
		edit func(*Plan)
	}{
		{"development", func(p *Plan) { p.Environment.GitHubDevelopment = true }},
		{"aggregate-only", func(p *Plan) { p.Environment.Publication.Mode = "" }},
		{"tekton environment", func(p *Plan) { p.Environment.Tekton = &definition.TektonExecution{} }},
		{"dry-run signing", func(p *Plan) { p.Environment.Signing.Mode = SigningModeDryRun }},
		{"ARC phase runner", func(p *Plan) {
			for i := range p.Graph.Nodes {
				if p.Graph.Nodes[i].ID == "publish-boot/boot" {
					p.Graph.Nodes[i].RunsOn = "arc-amd64-kvm"
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed, _ := bootPlanFixture(t)
			tc.edit(changed)
			assertSelectiveRefusal(t, admitBootPublicationRoute(changed))
		})
	}
}

func TestRunGitHubBootPublicationNodeAdmitsOnlyCompiledPhases(t *testing.T) {
	plan, _ := bootPlanFixture(t)
	for _, tc := range []struct {
		node string
		nil  bool
		code e.Code
	}{
		{node: "prepare-boot/boot", nil: true, code: e.CodeUsage},
		{node: "sign/release", code: e.CodePipelineDrift},
		{node: "prepare-boot/other", code: e.CodePipelineDrift},
	} {
		t.Run(tc.node, func(t *testing.T) {
			execute := func(context.Context, *Plan, Node, GitHubStepOptions) error {
				t.Fatal("unadmitted operation reached the lifecycle publisher")
				return nil
			}
			if tc.nil {
				execute = nil
			}
			assertFactoryErrorCode(t, RunGitHubBootPublicationNode(t.Context(), plan, tc.node, GitHubStepOptions{Stdout: io.Discard, Stderr: io.Discard}, execute), tc.code)
		})
	}
	if !IsBootPublicationNode(plan, "publish-boot/boot") || IsBootPublicationNode(plan, "package/release") {
		t.Fatal("boot dispatch predicate differs from compiled phases")
	}
}

func writeBootCarrier(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// twoDiskBootPlan selects two disks on one platform that share one imager.
func twoDiskBootPlan(t *testing.T) *Plan {
	t.Helper()
	var first, second string
	plan, _ := bootPlanFixtureFor(t, func(input *definition.Definition) {
		disk := input.Clone().Outputs[0]
		first, second = disk.Name, disk.Name+"-second"
		disk.Name = second
		input.Outputs = append(input.Outputs, disk)
	}, func(environment *definition.Environment) {
		if environment.Publication.BootSelection.Disks[0].Output != first {
			t.Fatal("boot fixture no longer selects the first Definition output")
		}
		environment.Publication.BootSelection.Disks = append(environment.Publication.BootSelection.Disks,
			definition.BootDisk{Output: second, Platform: "linux/amd64"})
	})
	return plan
}

func TestBootPublicationSourcesProjectExactCarriers(t *testing.T) {
	plan, _ := bootPlanFixture(t)
	for _, tc := range []struct {
		name    string
		plan    *Plan
		foreign bool
		code    e.Code
	}{
		{name: "planned repositories", plan: plan},
		{name: "two disks share an imager", plan: twoDiskBootPlan(t)},
		{name: "foreign repository", plan: plan, foreign: true, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := tc.plan
			_, artifacts := planIndex(plan)
			t.Chdir(t.TempDir())
			want := map[string]string{}
			selection := plan.Environment.Publication.BootSelection
			var names []string
			for _, disk := range selection.Disks {
				names = append(names, disk.Output)
			}
			for _, imager := range selection.Imagers {
				names = append(names, imager.Output)
			}
			for _, name := range names {
				route := outputPublicationRoute(name)
				ref := plan.Targets[route].Ref + "@sha256:" + strings.Repeat("a", 64)
				if tc.foreign {
					ref = "ghcr.io/foreign/repository@sha256:" + strings.Repeat("a", 64)
				}
				want[name] = ref
				writeBootCarrier(t, artifacts["publication/"+route].Path, []byte(ref+"\n"))
			}
			sources, err := BootPublicationSourcesFor(t.Context(), filepath.Join(".nvkr", "factory"), plan, "prepare-boot/boot")
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(sources.Outputs) != len(want) || sources.Release != "" || sources.Record != artifacts["boot-preparation/boot"].Path {
				t.Fatal("preparation sources differ from the compiled selection")
			}
			for name, ref := range want {
				if sources.Outputs[name] != ref {
					t.Fatalf("selected output %s reference = %q", name, sources.Outputs[name])
				}
			}
		})
	}
	t.Run("final without aggregate", func(t *testing.T) {
		t.Chdir(t.TempDir())
		_, err := BootPublicationSourcesFor(t.Context(), filepath.Join(".nvkr", "factory"), plan, "publish-boot/boot")
		assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	})
}

func TestBootFinalSourcesBindAggregateMetadata(t *testing.T) {
	plan, _ := bootPlanFixture(t)
	_, artifacts := planIndex(plan)
	// A real assembled release root stands in for this Plan's aggregate: the
	// projection checks the publication/metadata root join, not Plan membership.
	reference, original, _ := referenceMetadataFixture(t)
	node := planNode(reference, "package/release")
	if err := executeReferenceRelease(t.Context(), reference, node, original, referenceSignerFactory(&referenceSigner{})); err != nil {
		t.Fatal(err)
	}
	layout, err := filepath.Abs(original[node.Outputs[0]].Path)
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := delivery.InspectMetadata(t.Context(), layout)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Root.Release == nil || inspection.Root.Release.InvocationID == "" {
		t.Fatal("reference release root carries no invocation")
	}
	for _, tc := range []struct {
		name, digest string
		code         e.Code
	}{
		{name: "exact aggregate", digest: inspection.RootDigest},
		{name: "metadata of another aggregate", digest: "sha256:" + strings.Repeat("e", 64), code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.CopyFS(artifacts["metadata/release"].Path, os.DirFS(layout)); err != nil {
				t.Fatal(err)
			}
			release := plan.Targets["release"].Ref + "@" + tc.digest
			writeBootCarrier(t, artifacts["publication/release"].Path, []byte(release+"\n"))
			writeBootCarrier(t, artifacts["boot-preparation/boot"].Path, []byte("{}\n"))
			sources, err := BootPublicationSourcesFor(t.Context(), filepath.Join(".nvkr", "factory"), plan, "publish-boot/boot")
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if sources.Release != release || sources.Invocation != inspection.Root.Release.InvocationID ||
				string(sources.Preparation) != "{}\n" || sources.Outputs != nil || sources.Record != artifacts["object-publication/boot"].Path {
				t.Fatalf("final sources differ from the exact aggregate carriers: %+v", sources)
			}
		})
	}
}

func TestHostedBootInventoriesRequireExactPinnedLocators(t *testing.T) {
	plan, _ := bootPlanFixture(t)
	_, artifacts := planIndex(plan)
	root := plan.Targets["release"].Ref + "@sha256:" + strings.Repeat("b", 64)
	sum := strings.Repeat("c", 64)
	valid := BootInventoryLocator{Destination: "boot", Key: "boot-publications/" + strings.Repeat("b", 64) + "/" + sum + ".json",
		SHA256: "sha256:" + sum, MediaType: "application/json", Size: 512, VersionID: "v1"}
	for _, tc := range []struct {
		name string
		edit func(*BootInventoryLocator)
		omit bool
		code e.Code
	}{
		{name: "pinned"},
		{name: "missing record", omit: true, code: e.CodeProvenanceMissing},
		{name: "foreign root", edit: func(o *BootInventoryLocator) {
			o.Key = strings.Replace(o.Key, strings.Repeat("b", 64), strings.Repeat("d", 64), 1)
		}, code: e.CodeVerifyFailed},
		{name: "unpinned", edit: func(o *BootInventoryLocator) { o.VersionID = "" }, code: e.CodeVerifyFailed},
		{name: "relabeled destination", edit: func(o *BootInventoryLocator) { o.Destination = "mirror" }, code: e.CodeVerifyFailed},
		{name: "oversized", edit: func(o *BootInventoryLocator) { o.Size = delivery.MaxBootInventoryBytes + 1 }, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeBootCarrier(t, artifacts["publication/release"].Path, []byte(root+"\n"))
			locator := valid
			if tc.edit != nil {
				tc.edit(&locator)
			}
			if !tc.omit {
				raw, err := canonical.Marshal(locator)
				if err != nil {
					t.Fatal(err)
				}
				writeBootCarrier(t, artifacts["object-publication/boot"].Path, raw)
			}
			got, err := HostedBootInventories(t.Context(), filepath.Join(".nvkr", "factory"), plan)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			want := BootInventoryLocator{Destination: "boot", Key: valid.Key, SHA256: valid.SHA256, MediaType: valid.MediaType, Size: valid.Size, VersionID: valid.VersionID}
			if err != nil || len(got) != 1 || got[0] != want {
				t.Fatal("completed Run does not expose the exact destination inventory locator", err)
			}
		})
	}
	_, plain := bootPlanFixture(t)
	if got, err := HostedBootInventories(t.Context(), ".nvkr/factory", plain); err != nil || got != nil {
		t.Fatal("non-selective Plan gained boot inventories", err)
	}
}

func TestHostedBootInventoriesBindEachDestination(t *testing.T) {
	plan, _ := bootPlanFixtureWith(t, func(environment *definition.Environment) {
		mirror := environment.Publication.ObjectStores[0]
		s3 := *mirror.S3
		s3.Bucket = "synthetic-mirror"
		mirror.Name, mirror.S3 = "mirror", &s3
		environment.Publication.ObjectStores = append(environment.Publication.ObjectStores, mirror)
	})
	_, artifacts := planIndex(plan)
	root := plan.Targets["release"].Ref + "@sha256:" + strings.Repeat("b", 64)
	locator := func(destination, sum string) BootInventoryLocator {
		return BootInventoryLocator{Destination: destination, Key: "boot-publications/" + strings.Repeat("b", 64) + "/" + sum + ".json",
			SHA256: "sha256:" + sum, MediaType: "application/json", Size: 512, VersionID: "v-" + destination}
	}
	boot, mirror := locator("boot", strings.Repeat("c", 64)), locator("mirror", strings.Repeat("d", 64))
	for _, tc := range []struct {
		name             string
		atBoot, atMirror BootInventoryLocator
		ok               bool
	}{
		{name: "own records", atBoot: boot, atMirror: mirror, ok: true},
		{name: "swapped records", atBoot: mirror, atMirror: boot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeBootCarrier(t, artifacts["publication/release"].Path, []byte(root+"\n"))
			for path, record := range map[string]BootInventoryLocator{"object-publication/boot": tc.atBoot, "object-publication/mirror": tc.atMirror} {
				raw, err := canonical.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				writeBootCarrier(t, artifacts[path].Path, raw)
			}
			got, err := HostedBootInventories(t.Context(), filepath.Join(".nvkr", "factory"), plan)
			if !tc.ok {
				assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
				return
			}
			if err != nil || !slices.Equal(got, []BootInventoryLocator{boot, mirror}) {
				t.Fatalf("locators = %+v, %v; want each destination's own record in Plan order", got, err)
			}
		})
	}
}

func TestBootFinalizationRequiresEveryPhaseJob(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("hosted carrier restoration is Linux-only")
	}
	for _, phase := range []string{"prepare-boot/boot", "publish-boot/boot"} {
		for _, status := range []string{"success", "failure", "skipped", "missing"} {
			t.Run(phase+"/"+status, func(t *testing.T) {
				plan, _ := bootPlanFixture(t)
				_, nodeJobs, err := githubStages(plan)
				if err != nil {
					t.Fatal(err)
				}
				jobs, err := githubFinalizerJobs(plan, nodeJobs)
				if err != nil {
					t.Fatal(err)
				}
				results := map[string]any{}
				for _, job := range jobs {
					results[job] = map[string]string{"result": "success"}
				}
				if status == "missing" {
					delete(results, nodeJobs[phase])
				} else {
					results[nodeJobs[phase]] = map[string]string{"result": status}
				}
				t.Chdir(t.TempDir())
				err = recoverGitHubArtifacts(t.Context(), plan, carrierTestJSON(t, results), GitHubStepOptions{Stdout: io.Discard, Stderr: io.Discard}, func(context.Context, Artifact) (string, error) { return "restored:success", nil }, writeGitHubRestoreOutcome)
				if status == "missing" {
					assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				err = ValidateHostedRestores(t.Context(), ".nvkr/factory", plan)
				if status == "success" {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					// A failure after OCI publication completed still fails the Run.
					assertFactoryErrorCode(t, err, e.CodeProvenanceMissing)
				}
			})
		}
	}
}

func TestBootPhaseJobsReadRegistryWithoutWriteCredential(t *testing.T) {
	plan, _ := bootPlanFixtureWith(t, func(environment *definition.Environment) {
		environment.Publication.Anonymous = false
		environment.Publication.CredentialRef = ProductionRegistryWriteCredential
	})
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	document := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
	_, jobs, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	read, write := "${{ secrets.NVKR_REGISTRY_READ }}", "${{ secrets.NVKR_REGISTRY_WRITE }}"
	for _, phase := range []string{"prepare-boot/boot", "publish-boot/boot"} {
		job := document.Jobs[jobs[phase]]
		if job.Env["NVKR_CREDENTIAL"] != read || job.Env["NVKR_REGISTRY_USER"] != "${{ vars.NVKR_REGISTRY_READ_USER }}" || job.Permissions["packages"] != "" {
			t.Fatalf("phase %s lacks its exact registry reader scope", phase)
		}
		for _, step := range job.Steps {
			for _, value := range step.Env {
				if value == write {
					t.Fatalf("phase %s step holds the registry writer", phase)
				}
			}
		}
	}
	signing := document.Jobs[jobs["sign/release"]]
	writer := false
	for _, step := range signing.Steps {
		writer = writer || step.Env["NVKR_CREDENTIAL"] == write
	}
	if !writer || signing.Env["NVKR_S3_ROLE_ARN"] != "" || signing.Env[BootReaderTokenEnv] != "" {
		t.Fatal("signing job lacks registry writer access or holds selective phase credentials")
	}
}
