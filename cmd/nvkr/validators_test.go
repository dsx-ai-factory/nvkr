// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
	"github.com/urfave/cli/v2"
)

func TestValidatorDiscoveryCommands(t *testing.T) {
	for _, operation := range []string{"list", "describe"} {
		t.Run(operation, func(t *testing.T) {
			var out bytes.Buffer
			app := &cli.App{Writer: &out, Commands: []*cli.Command{cmdValidators()}}
			args := []string{"nvkr", "validators", operation, "--validator-catalog", "../../inputs/testing/validator-catalog"}
			if operation == "describe" {
				args = append(args, "nvke/nvkectl/contract")
			}
			if err := app.RunContext(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			if operation == "describe" {
				var r validation.Registration
				if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.ID != "nvke/nvkectl/contract" {
					t.Fatalf("%s %v", out.Bytes(), err)
				}
			} else {
				var r []validation.Registration
				if err := json.Unmarshal(out.Bytes(), &r); err != nil || len(r) != 2 {
					t.Fatalf("%s %v", out.Bytes(), err)
				}
			}
		})
	}
	var out bytes.Buffer
	app := &cli.App{Writer: &out, Commands: []*cli.Command{cmdValidators()}}
	err := app.RunContext(t.Context(), []string{"nvkr", "validators", "describe", "--validator-catalog", "../../inputs/testing/validator-catalog", "unknown"})
	assertLifecycleCommandCode(t, err, e.CodeUnsupported)
	if out.Len() != 0 {
		t.Fatal("refusal emitted metadata")
	}
}

// The shipped catalog is the default, resolved against the working directory.
func TestValidatorDiscoveryDefaultsToShippedCatalog(t *testing.T) {
	t.Chdir("../..")
	var out bytes.Buffer
	app := &cli.App{Writer: &out, Commands: []*cli.Command{cmdValidators()}}
	if err := app.RunContext(t.Context(), []string{"nvkr", "validators", "list"}); err != nil {
		t.Fatal(err)
	}
	var r []validation.Registration
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || len(r) != 2 {
		t.Fatalf("%s %v", out.Bytes(), err)
	}
	t.Chdir(t.TempDir())
	out.Reset()
	err := app.RunContext(t.Context(), []string{"nvkr", "validators", "list"})
	assertLifecycleCommandCode(t, err, e.CodeUsage)
	if out.Len() != 0 {
		t.Fatal("refusal emitted metadata")
	}
}

func TestValidatorCommandRefusals(t *testing.T) {
	catalog := "../../inputs/testing/validator-catalog"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"list-extra", []string{"list", "--validator-catalog", catalog, "extra"}},
		{"describe-missing-id", []string{"describe", "--validator-catalog", catalog}},
		{"describe-extra-id", []string{"describe", "--validator-catalog", catalog, "a", "b"}},
		{"list-empty-catalog", []string{"list", "--validator-catalog", ""}},
		{"list-missing-catalog", []string{"list", "--validator-catalog", filepath.Join(t.TempDir(), "missing")}},
		{"describe-empty-catalog", []string{"describe", "--validator-catalog", "", "nvke/nvkectl/contract"}},
		{"describe-no-id-no-catalog", []string{"describe"}},
		{"run-nothing", []string{"run"}},
		{"run-no-selection", []string{"run", "--run", ".nvkr/runs/a"}},
		{"run-no-run-or-build", []string{"run", "--validator-catalog", catalog, "nvke/nvkectl/contract"}},
		{"run-empty-run", []string{"run", "--validator-catalog", catalog, "--run", "", "nvke/nvkectl/contract"}},
		{"run-run-and-build", []string{"run", "--run", ".nvkr/runs/a", "--definition", "d.yaml", "nvke/nvkectl/contract"}},
		{"run-run-and-attempts-root", []string{"run", "--run", ".nvkr/runs/a", "--attempts-root", "r", "nvke/nvkectl/contract"}},
		{"run-build-without-environment", []string{"run", "--definition", "d.yaml", "--attempt", "a", "nvke/nvkectl/contract"}},
		{"run-build-without-attempt", []string{"run", "--definition", "d.yaml", "--environment", "e.yaml", "nvke/nvkectl/contract"}},
		{"run-parameter-without-equals", []string{"run", "--run", ".nvkr/runs/a", "--parameters", "dryRun", "nvke/nvkectl/contract"}},
		{"run-out-empty", []string{"run", "--run", ".nvkr/runs/a", "--out", "", "nvke/nvkectl/contract"}},
		{"run-metadata-without-equals", []string{"run", "--run", ".nvkr/runs/a", "--metadata", "target", "nvke/nvkectl/contract"}},
		{"run-metadata-repeated-key", []string{"run", "--run", ".nvkr/runs/a", "--metadata", "k=a", "--metadata", "k=b", "nvke/nvkectl/contract"}},
		{"run-metadata-empty-value", []string{"run", "--run", ".nvkr/runs/a", "--metadata", "k=", "nvke/nvkectl/contract"}},
		{"run-metadata-uppercase-key", []string{"run", "--run", ".nvkr/runs/a", "--metadata", "Target=x", "nvke/nvkectl/contract"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := runValidators
			t.Cleanup(func() { runValidators = original })
			runValidators = func(context.Context, client.ValidationRequest) (*client.ValidationResult, error) {
				t.Fatal("the command layer did not refuse the arguments")
				return nil, nil
			}
			var out bytes.Buffer
			app := &cli.App{Writer: &out, ErrWriter: &out, Commands: []*cli.Command{cmdValidators()}}
			err := app.RunContext(t.Context(), append([]string{"nvkr", "validators"}, tc.args...))
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if out.Len() != 0 {
				t.Fatal("refusal emitted output", out.String())
			}
		})
	}
	// The index-file flag and the profile route are gone; the root app maps unknown flags to usage errors.
	for _, args := range [][]string{
		{"list", "--catalog", "catalog.yaml"},
		{"run", "--profile", "validation.yaml"},
		{"run", "--keep", "--run", ".nvkr/runs/a", "nvke/nvkectl/contract"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			original := runValidators
			t.Cleanup(func() { runValidators = original })
			runValidators = func(context.Context, client.ValidationRequest) (*client.ValidationResult, error) {
				t.Fatalf("removed flag reached the SDK: %v", args)
				return nil, nil
			}
			var out bytes.Buffer
			app := newApp()
			app.Writer, app.ErrWriter = &out, &out
			err := app.RunContext(t.Context(), append([]string{"nvkr", "validators"}, args...))
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if !strings.Contains(err.Error(), "flag provided but not defined") {
				t.Fatalf("%v refused for another reason: %v", args, err)
			}
		})
	}
}

func TestValidatorsRunRoutesRequestAndOutput(t *testing.T) {
	failed := e.New(e.CodeBuildFailed, "suite command failed")
	for _, tc := range []struct {
		name    string
		args    []string
		check   func(*testing.T, client.ValidationRequest)
		result  bool
		err     error
		code    e.Code
		printed bool
	}{
		{"existing-run", []string{"--run", ".nvkr/runs/a", "nvke/nvkectl/contract", "nvke/nvkectl/cli"}, func(t *testing.T, r client.ValidationRequest) {
			if r.Run != ".nvkr/runs/a" || r.Build != nil || r.Catalog != shippedValidatorCatalog || r.TestEnvironment != "local" ||
				r.WorkspaceRoot != ".nvkr/validations" || len(r.Selections) != 2 || r.Selections[0] != "nvke/nvkectl/contract" {
				t.Fatalf("request %+v", r)
			}
		}, true, nil, "", true},
		{"build-first", []string{"--validator-catalog", "c", "--test-env", "local", "--workspace-root", "w", "--definition", "d.yaml",
			"--environment", "e.yaml", "--attempt", "a", "--attempts-root", "r", "nvke/nvkectl"}, func(t *testing.T, r client.ValidationRequest) {
			if r.Run != "" || r.Build == nil || r.Build.Definition != "d.yaml" || r.Build.Environment != "e.yaml" || r.Build.Attempt != "a" ||
				r.Build.AttemptsRoot != "r" || r.Build.GeneratorVersion == "" || r.Catalog != "c" || r.WorkspaceRoot != "w" {
				t.Fatalf("request %+v build %+v", r, r.Build)
			}
		}, true, nil, "", true},
		// Each value splits at its first '=', keeps commas and may be empty.
		{"parameters", []string{"--run", ".nvkr/runs/a", "--parameters", "versions=controller=v1,cli=v2", "--parameters", "gpu=",
			"--parameters", "dryRun=true", "nvke/nvkectl/contract"}, func(t *testing.T, r client.ValidationRequest) {
			want := []client.ValidationParameter{{Name: "versions", Value: "controller=v1,cli=v2"}, {Name: "gpu", Value: ""}, {Name: "dryRun", Value: "true"}}
			if !reflect.DeepEqual(r.Parameters, want) {
				t.Fatalf("parameters %+v", r.Parameters)
			}
		}, true, nil, "", true},
		// Each entry splits at its first '=' and keeps commas, so a value may hold both.
		{"metadata", []string{"--run", ".nvkr/runs/a", "--metadata", "target=e2e/forge-gb200", "--metadata", "note=a=b,c",
			"nvke/nvkectl/contract"}, func(t *testing.T, r client.ValidationRequest) {
			if want := map[string]string{"target": "e2e/forge-gb200", "note": "a=b,c"}; !reflect.DeepEqual(r.Metadata, want) {
				t.Fatalf("metadata %+v", r.Metadata)
			}
		}, true, nil, "", true},
		{"out", []string{"--run", ".nvkr/runs/a", "--out", ".nvkr/validation-out/a", "nvke/nvkectl/contract"}, func(t *testing.T, r client.ValidationRequest) {
			if r.Out != ".nvkr/validation-out/a" {
				t.Fatalf("out %q", r.Out)
			}
		}, true, nil, "", true},
		{"no-out", []string{"--run", ".nvkr/runs/a", "nvke/nvkectl/contract"}, func(t *testing.T, r client.ValidationRequest) {
			if r.Out != "" {
				t.Fatalf("out %q", r.Out)
			}
		}, true, nil, "", true},
		{"no-metadata", []string{"--run", ".nvkr/runs/a", "nvke/nvkectl/contract"}, func(t *testing.T, r client.ValidationRequest) {
			if r.Metadata != nil {
				t.Fatalf("metadata %+v", r.Metadata)
			}
		}, true, nil, "", true},
		{"no-parameters", []string{"--run", ".nvkr/runs/a", "nvke/nvkectl/contract"}, func(t *testing.T, r client.ValidationRequest) {
			if len(r.Parameters) != 0 {
				t.Fatalf("parameters %+v", r.Parameters)
			}
		}, true, nil, "", true},
		// A suite that did not pass still prints its record; its error stays primary.
		{"failed-suite", []string{"--run", ".nvkr/runs/a", "nvke/nvkectl/contract"}, nil, true, failed, e.CodeBuildFailed, true},
		// A refusal or failed build prints nothing.
		{"refused", []string{"--run", ".nvkr/runs/a", "nvke/nvkectl/contract"}, nil, false, e.New(e.CodeVerifyFailed, "refused"), e.CodeVerifyFailed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := runValidators
			t.Cleanup(func() { runValidators = original })
			var stdout, stderr bytes.Buffer
			runValidators = func(_ context.Context, request client.ValidationRequest) (*client.ValidationResult, error) {
				if tc.check != nil {
					tc.check(t, request)
				}
				// Suite and build output share stderr; stdout carries only the record.
				if request.Stdout != &stderr || request.Stderr != &stderr || (request.Build != nil && (request.Build.Stdout != &stderr || request.Build.Stderr != &stderr)) {
					t.Fatal("suite or build output not routed to stderr")
				}
				_, _ = io.WriteString(request.Stdout, "raw suite output\n")
				if !tc.result {
					return nil, tc.err
				}
				return &client.ValidationResult{SchemaVersion: validation.ResultSchemaVersion, ID: "id", Status: validation.ResultPassed}, tc.err
			}
			app := &cli.App{Writer: &stdout, ErrWriter: &stderr, Commands: []*cli.Command{cmdValidators()}}
			err := app.RunContext(t.Context(), append([]string{"nvkr", "validators", "run"}, tc.args...))
			if tc.code == "" && err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				assertLifecycleCommandCode(t, err, tc.code)
			}
			if stderr.String() != "raw suite output\n" {
				t.Fatalf("stderr %q", stderr.String())
			}
			if !tc.printed {
				if stdout.Len() != 0 {
					t.Fatal("refusal printed a record", stdout.String())
				}
				return
			}
			var record map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &record); err != nil || record["schemaVersion"] != validation.ResultSchemaVersion || !bytes.HasSuffix(stdout.Bytes(), []byte("}\n")) {
				t.Fatalf("stdout is not exactly one record: %q %v", stdout.String(), err)
			}
		})
	}
}

type failedValidatorWriter struct{}

func (failedValidatorWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestValidatorDiscoveryWriteFailure(t *testing.T) {
	app := &cli.App{Writer: failedValidatorWriter{}, Commands: []*cli.Command{cmdValidators()}}
	err := app.RunContext(t.Context(), []string{"nvkr", "validators", "list", "--validator-catalog", "../../inputs/testing/validator-catalog"})
	assertLifecycleCommandCode(t, err, e.CodeInternal)
}

func TestValidatorsRegisteredHiddenInRootApp(t *testing.T) {
	var out bytes.Buffer
	app := newApp()
	app.Writer = &out
	if err := app.RunContext(t.Context(), []string{"nvkr", "validators", "list", "--validator-catalog", "../../inputs/testing/validator-catalog"}); err != nil {
		t.Fatal(err)
	}
	var d []validation.Registration
	if err := json.Unmarshal(out.Bytes(), &d); err != nil || len(d) != 2 {
		t.Fatalf("%s %v", out.Bytes(), err)
	}
	for _, c := range newApp().Commands {
		if c.Name == "validators" {
			if !c.Hidden {
				t.Fatal("validators must stay hidden while in development")
			}
			return
		}
	}
	t.Fatal("validators is not registered in the root app")
}
