// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestSDKLifecyclePreparationIsOpaqueAndDryRunHasNoOutput(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	sdk := client.New()
	ctx := context.Background()
	prepared, err := sdk.PrepareLifecycleRun(ctx, "docs/examples/nvke-module-tags/definition.yaml", "docs/examples/nvke-module-tags/environment-local.yaml", "test", "sdk-attempt", client.PreparationOptions{})
	if err != nil {
		t.Fatal(err)
	}
	original := prepared.Description()
	definition, err := sdk.LoadDefinition(ctx, "docs/examples/nvke-module-tags/definition.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if original.Status != "pending" || original.Lane != "static-unqualified" || len(original.Expected) != len(definition.Outputs) || len(original.Observed) != 0 {
		t.Fatalf("prepared Run = %+v", original)
	}
	for i, output := range definition.Outputs {
		if original.Expected[i].Name != output.Name || original.Expected[i].Kind != output.Format {
			t.Fatalf("prepared Run omits or substitutes declared output %q", output.Name)
		}
	}
	modified := prepared.Description()
	modified.Expected[0].Components[0] = "substitute"
	modified.Expected[0].Name = "substitute"
	if got := prepared.Description(); got.Expected[0].Name != original.Expected[0].Name || got.Expected[0].Components[0] != original.Expected[0].Components[0] {
		t.Fatal("description mutation changed frozen requirements")
	}
	attempts := filepath.Join(".nvkr", "sdk-test-"+filepath.Base(filepath.Dir(t.TempDir())))
	run, err := sdk.ExecuteLifecycleRun(ctx, prepared, client.LocalRunOptions{AttemptsRoot: attempts, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "pending" || run.PlanDigest != original.PlanDigest || len(run.Observed) != 0 {
		t.Fatalf("dry-run changed Run state: %+v", run)
	}
	if _, err := os.Stat(attempts); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run created storage: %v", err)
	}
	raw, err := marshalOpaque(prepared)
	if err != nil {
		t.Fatal(err)
	}
	var restored client.PreparedRun
	if err := unmarshalOpaque(raw, &restored); err != nil {
		t.Fatal(err)
	}
	_, err = sdk.ExecuteLifecycleRun(ctx, &restored, client.LocalRunOptions{AttemptsRoot: attempts, DryRun: true})
	requireLifecycleCode(t, err, nvkrerr.CodeUsage)
	if _, err := os.Stat(attempts); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("serialized preparation created storage: %v", err)
	}
}

func marshalOpaque(value any) ([]byte, error) { return json.Marshal(value) }

func unmarshalOpaque(raw []byte, value any) error { return json.Unmarshal(raw, value) }

func TestSDKRejectsUnsupportedGenerationBeforeInputsAndUnconfiguredConsumer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "generated")
	_, err := client.New().GenerateLifecycleRun(context.Background(), "absent-definition.yaml", "absent-environment.yaml", "test", "argo", root, false)
	requireLifecycleCode(t, err, nvkrerr.CodeEngineCapability)
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsupported engine created output: %v", err)
	}
	_, err = client.New().VerifyRelease(context.Background(), "registry.example.test/product@sha256:0000000000000000000000000000000000000000000000000000000000000000",
		client.VerificationPolicy{Lane: "pipeline-attested", Scope: "artifact-publication", IdentityRegexp: "^builder$", Issuer: "issuer"})
	requireLifecycleCode(t, err, nvkrerr.CodeEngineCapability)
}

func TestSDKExposesTypedDiskEvidencePolicy(t *testing.T) {
	runtimeValue := string(client.DiskEvidenceGuestInventory)
	policy := client.VerificationPolicy{Lane: "pipeline-attested", Scope: "artifact-publication",
		IdentityRegexp: "^builder$", Issuer: "issuer", MinimumDiskEvidence: client.DiskEvidenceRequirement(runtimeValue)}
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	if client.DiskEvidenceGuestInventory != "guest-inventory-v1" || client.DiskEvidenceBuildProvenance != "build-provenance-v1" {
		t.Fatalf("disk evidence policy constants = %q, %q", client.DiskEvidenceGuestInventory, client.DiskEvidenceBuildProvenance)
	}
}

func requireLifecycleCode(t *testing.T, err error, expected nvkrerr.Code) {
	t.Helper()
	var coded *nvkrerr.Error
	if !errors.As(err, &coded) || coded.Code != expected {
		t.Fatalf("error = %v; want %s", err, expected)
	}
}

func TestSDKLocalRuntimeInheritsEnvironmentAndRejectsConflicts(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	raw, err := os.ReadFile("docs/examples/nvke-module-tags/environment-local.yaml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, path := range []string{"docs/examples/nvke-module-tags", "inputs/catalogs/nvke", "inputs/catalogs/shared"} {
		if err := os.CopyFS(filepath.Join(root, path), os.DirFS(filepath.Join(repo, path))); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	environment := "environment.yaml"
	if !strings.Contains(string(raw), "runtime: docker") {
		t.Fatal("fixture must explicitly select Docker")
	}
	if err := os.WriteFile(environment, []byte(strings.ReplaceAll(string(raw), "runtime: docker", "runtime: podman")), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, runtime string
		conflict      bool
	}{
		{name: "inherit"}, {name: "match", runtime: "podman"}, {name: "conflict", runtime: "docker", conflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sdk := client.New()
			if tc.runtime != "" {
				sdk = client.New(client.WithRuntime(tc.runtime))
			}
			prepared, err := sdk.PrepareLifecycleRun(t.Context(), "docs/examples/nvke-module-tags/definition.yaml", environment, "test", "runtime-selection", client.PreparationOptions{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = sdk.ExecuteLifecycleRun(t.Context(), prepared, client.LocalRunOptions{DryRun: true})
			if tc.conflict {
				requireLifecycleCode(t, err, nvkrerr.CodeEngineCapability)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
