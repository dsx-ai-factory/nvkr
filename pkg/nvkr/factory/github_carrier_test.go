// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	yamlv3 "go.yaml.in/yaml/v3"
)

func selectPlatformCarrier(t *testing.T, plan *Plan) {
	t.Helper()
	plan.Environment.GitHubCarrier = definition.GitHubCarrierPlatformToken
	var err error
	plan.EnvironmentDigest, err = plan.Environment.Digest()
	if err != nil {
		t.Fatal(err)
	}
}

func TestGitHubCarrierGeneratedContract(t *testing.T) {
	for _, publication := range []bool{false, true} {
		t.Run(map[bool]string{false: "build only", true: "job token publication"}[publication], func(t *testing.T) {
			original := nativeGitHubTestPlan(t, map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"})
			environment := original.Environment.Clone()
			environment.Publication = nil
			if publication {
				environment.Publication = &definition.Publication{RepositoryPrefix: "ghcr.io/example/source/releases", CredentialRef: "github:GITHUB_TOKEN"}
			}
			stack, err := catalog.ApplyStack(original.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), original.Definition, environment, stack, original.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = original.DefinitionPath, original.EnvironmentPath
			before, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			selectPlatformCarrier(t, plan)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if bundle.PlanDigest == before.PlanDigest {
				t.Fatal("carrier did not change Plan identity")
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
			for name, raw := range bundle.Files {
				if bytes.Contains(raw, []byte("NVKR_CI_STORAGE_")) {
					t.Fatalf("%s retains storage credentials", name)
				}
			}
			documents, err := githubCIActionDocuments(plan, bundle.Files[bundle.WorkflowPath], bundle.Files)
			if err != nil {
				t.Fatal(err)
			}
			root := documents[bundle.WorkflowPath].Content[0]
			if githubYAMLField(root, "env") != nil {
				t.Fatal("workflow has carrier account bindings")
			}
			jobs := githubYAMLField(root, "jobs")
			bootstrap := 0
			for i := 0; i < len(jobs.Content); i += 2 {
				id, job := jobs.Content[i].Value, jobs.Content[i+1]
				transfer, err := githubCIJobTransfers(plan, job, documents, map[string]bool{})
				if err != nil {
					t.Fatal(err)
				}
				want := ""
				if transfer.upload {
					want = "write"
				} else if transfer.download {
					want = "read"
				}
				if got := githubYAMLValue(githubYAMLField(job, "permissions"), "packages"); got != want {
					t.Fatalf("%s packages = %s, want %s", id, got, want)
				}
				if strings.HasPrefix(id, "build-runner-") {
					bootstrap++
					if !transfer.upload {
						t.Fatal("runner bootstrap omits carrier upload")
					}
				}
				if err := githubCIWalkSteps(job, func(step *yamlv3.Node) error {
					with := githubYAMLField(step, "with")
					for _, key := range []string{githubCIReadInput, githubCIStorageInput} {
						if githubYAMLField(with, key) != nil && githubYAMLValue(with, key) != "${{ github.token }}" {
							t.Errorf("%s does not pass explicit job token", id)
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if bootstrap != 2 {
				t.Fatal("fixture omitted a native platform runner bootstrap")
			}
			for _, mode := range []string{"upload", "download", "bootstrap-download"} {
				document := documents[githubCITransferPath(plan, mode)+"/action.yml"]
				steps := githubYAMLField(githubYAMLField(document.Content[0], "runs"), "steps")
				bindings := 0
				for _, step := range steps.Content {
					env := githubYAMLField(step, "env")
					if githubYAMLField(env, "NVKR_CI_CARRIER_TOKEN") == nil {
						continue
					}
					bindings++
					wantInput := githubCIReadInput
					if mode == "upload" {
						wantInput = githubCIStorageInput
					}
					if githubYAMLValue(env, "NVKR_CI_CARRIER_TOKEN") != "${{ inputs."+wantInput+" }}" {
						t.Fatalf("%s binds the wrong credential input", mode)
					}
					if githubYAMLValue(env, "NVKR_CI_CARRIER_USER") != "${{ github.actor }}" || githubYAMLValue(env, "NVKR_CI_CARRIER_PROFILE") != definition.GitHubCarrierPlatformToken {
						t.Fatal("incorrect carrier account/profile")
					}
					if mode == "bootstrap-download" && githubYAMLValue(step, "run") == githubPullRunnerCommand(plan) {
						continue
					}
					if !strings.Contains(githubYAMLValue(step, "run"), " factory github ci-") {
						t.Fatal("token escaped transfer command")
					}
				}
				if bindings != 1 {
					t.Fatalf("%s has %d credential bindings", mode, bindings)
				}
			}
			again, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if !maps.EqualFunc(bundle.Files, again.Files, bytes.Equal) {
				t.Fatal("carrier regeneration drifted")
			}
			plan.Environment.GitHubCarrier = ""
			plan.EnvironmentDigest, err = plan.Environment.Digest()
			if err != nil {
				t.Fatal(err)
			}
			legacy, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if !maps.EqualFunc(before.Files, legacy.Files, bytes.Equal) {
				t.Fatal("omitted carrier changed default bundle bytes")
			}
		})
	}
}

func TestGitHubCarrierRejectsOtherEnginesBeforeOutput(t *testing.T) {
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	selectPlatformCarrier(t, plan)
	for _, engine := range []string{EngineGitLab, EngineTekton} {
		t.Run(engine, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "absent")
			_, err := Generate(t.Context(), plan, engine, output, false)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "githubCarrier requires GitHub execution") {
				t.Fatalf("wrong admission boundary: %v", err)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("refused generation touched output: %v", err)
			}
		})
	}
	err := admitLocalPlanBase(t.Context(), plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "githubCarrier requires GitHub execution") {
		t.Fatalf("wrong local admission boundary: %v", err)
	}
}

func TestGitHubCarrierRejectsCredentialAndPermissionTampering(t *testing.T) {
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	selectPlatformCarrier(t, plan)
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, _ := githubTestBootstrap(t, bundle)
	for _, tc := range []struct {
		name, member string
		edit         func(*yamlv3.Node)
	}{
		{"missing write permission", bundle.WorkflowPath, func(root *yamlv3.Node) {
			githubTestYAMLField(t, root, "jobs", bootstrap, "permissions", "packages").Value = "read"
		}},
		{"different credential", bundle.WorkflowPath, func(root *yamlv3.Node) {
			step := githubTestYAMLStep(t, githubTestYAMLField(t, root, "jobs", bootstrap, "steps"), "name", "Prepare NVKR runner (ubuntu-24.04)")
			githubTestYAMLField(t, step, "with", githubCIStorageInput).Value = "${{ secrets.UNRELATED }}"
		}},
		{"missing credential", bundle.WorkflowPath, func(root *yamlv3.Node) {
			step := githubTestYAMLStep(t, githubTestYAMLField(t, root, "jobs", bootstrap, "steps"), "name", "Prepare NVKR runner (ubuntu-24.04)")
			githubYAMLRemove(githubYAMLField(step, "with"), githubCIStorageInput)
		}},
		{"different carrier profile", githubCITransferPath(plan, "upload") + "/action.yml", func(root *yamlv3.Node) {
			step := githubTestYAMLStep(t, githubTestYAMLField(t, root, "runs", "steps"), "id", "store")
			githubTestYAMLField(t, step, "env", "NVKR_CI_CARRIER_PROFILE").Value = ""
		}},
		{"workflow credential binding", bundle.WorkflowPath, func(root *yamlv3.Node) {
			githubYAMLSet(root, "env", githubYAMLMap("NVKR_CI_CARRIER_TOKEN", githubYAMLString("${{ github.token }}")))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := mutateGitHubBundleYAML(t, bundle, tc.member, tc.edit)
			assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), plan, changed), e.CodeEngineCapability)
		})
	}
}

func TestGitHubCarrierLeastPrivilege(t *testing.T) {
	plan := &Plan{Environment: definition.Environment{GitHubCarrier: definition.GitHubCarrierPlatformToken}}
	for _, tc := range []struct {
		name       string
		transfer   githubCITransfer
		base, want map[string]string
	}{
		{"no transfer", githubCITransfer{}, nil, nil},
		{"upload", githubCITransfer{upload: true}, nil, map[string]string{"contents": "read", "packages": "write"}},
		{"runner only", githubCITransfer{download: true}, nil, map[string]string{"contents": "read", "packages": "read"}},
		{"download only", githubCITransfer{download: true, locators: true}, nil, map[string]string{"contents": "read", "actions": "read", "packages": "read"}},
		{"both", githubCITransfer{upload: true, download: true, locators: true}, nil, map[string]string{"contents": "read", "actions": "read", "packages": "write"}},
		{"release writer", githubCITransfer{download: true, locators: true}, map[string]string{"contents": "read", "packages": "write"}, map[string]string{"contents": "read", "actions": "read", "packages": "write"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := maps.Clone(tc.base)
			if got := githubCITransferPermissions(plan, tc.base, tc.transfer); !maps.Equal(got, tc.want) {
				t.Fatalf("permissions = %v, want %v", got, tc.want)
			}
			if !maps.Equal(before, tc.base) {
				t.Fatal("carrier changed base permission policy")
			}
		})
	}
}

func TestGitHubCarrierRuntimeProfileMismatch(t *testing.T) {
	for _, selected := range []bool{false, true} {
		for _, operation := range []string{"upload", "restore"} {
			name := operation + "/dedicated"
			if selected {
				name = operation + "/platform-token"
			}
			t.Run(name, func(t *testing.T) {
				plan := buildOnlyPlan(t, "ubuntu-24.04")
				if selected {
					selectPlatformCarrier(t, plan)
				}
				options := cistore.Options{PlatformTokenCarrier: !selected}
				request := cistore.Request{Repository: "Example/Source", RunID: "123", Attempt: "1", Name: "carrier"}
				var err error
				if operation == "upload" {
					_, err = UploadGitHubCarrier(t.Context(), plan, cistore.GitHubUpload{
						Request: request, Options: options, Root: filepath.Join(t.TempDir(), "absent"), Paths: "payload",
					})
				} else {
					err = RestoreGitHubPrivateInputs(t.Context(), plan, "missing-stage", request, "", options, GitHubStepOptions{})
				}
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if !strings.Contains(err.Error(), "credential profile does not match") {
					t.Fatalf("wrong admission boundary: %v", err)
				}
			})
		}
	}
}

func TestGitHubCarrierAdmissionBoundaries(t *testing.T) {
	plan := &Plan{Environment: definition.Environment{GitHubCarrier: definition.GitHubCarrierPlatformToken}}
	for _, engine := range []string{EngineGitLab, EngineTekton} {
		t.Run(engine, func(t *testing.T) {
			assertFactoryErrorCode(t, admitGenerationEnvironment(plan, engine), e.CodeEngineCapability)
		})
	}
	for _, binding := range []bool{false, true} {
		root := githubYAMLMap()
		if binding {
			githubYAMLSet(root, "env", githubYAMLMap("NVKR_CI_CARRIER_TOKEN", githubYAMLString("${{ github.token }}")))
		}
		documents := map[string]*yamlv3.Node{"workflow": {Kind: yamlv3.DocumentNode, Content: []*yamlv3.Node{root}}}
		err := admitGitHubCIUserEnvironment(plan, documents, "workflow")
		if binding {
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestGitHubCarrierSequenceArgumentLength(t *testing.T) {
	for _, profile := range []string{"", definition.GitHubCarrierPlatformToken} {
		for _, input := range []string{githubCIReadInput, githubCIStorageInput} {
			for _, token := range []string{githubCICredential(input, true), "${{ github.token }}"} {
				t.Run(profile+"/"+input+"/"+token, func(t *testing.T) {
					plan := &Plan{Environment: definition.Environment{GitHubCarrier: profile}}
					node := githubYAMLMap("parameters", githubYAMLString("{}"), input, githubYAMLString(token))
					want := 4
					if (profile == "" && token == githubCICredential(input, true)) || (profile != "" && token == "${{ github.token }}") {
						want = 2
					}
					if got := githubCISequenceArgumentLength(plan, node); got != want {
						t.Fatalf("argument length = %d, want %d", got, want)
					}
				})
			}
		}
	}
}
