// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package client_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestSDKValidationReadinessBeforeAdapterWork(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name    string
		sdk     *client.Client
		ctx     context.Context
		code    e.Code
		message string
	}{
		{"nil client", nil, t.Context(), e.CodeUsage, "diagnostic validation requires a client"},
		{"invalid configuration", client.New(nil), t.Context(), e.CodeUsage, "invalid client configuration: client option is nil"},
		{"nil context", client.New(), nil, e.CodeTimeout, "diagnostic validation requires a non-nil context"},
		{"canceled", client.New(), canceled, e.CodeTimeout, "diagnostic validation canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, invoke := range map[string]func(context.Context, string, string, client.ValidationOptions) ([]client.TestOutput, error){"test": tc.sdk.Test, "validate": tc.sdk.Validate} {
				t.Run(name, func(t *testing.T) {
					result, err := invoke(tc.ctx, "", "/not-opened/config", client.ValidationOptions{WorkspaceRoot: "/not-created/workspace"})
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != tc.code || coded.Msg != tc.message || len(result) != 0 {
						t.Fatalf("admission changed: %+v %v", result, err)
					}
					if tc.name == "canceled" && !errors.Is(err, context.Canceled) {
						t.Fatal("cancellation cause lost")
					}
				})
			}
		})
	}
}

func TestSDKValidationReadyClientReachesProfileAdmission(t *testing.T) {
	directory := t.TempDir()
	profile := filepath.Join(directory, "profile.json")
	if err := os.WriteFile(profile, []byte(`{"source":{"kind":"local","workspace":"unused-run"},"checks":[{"name":"configured","suite":"kube-conformance","harness":"hydrophone","config":"not-opened.json"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	sdk := client.New()
	for name, invoke := range map[string]func(context.Context, string, string, client.ValidationOptions) ([]client.TestOutput, error){"test": sdk.Test, "validate": sdk.Validate} {
		t.Run(name, func(t *testing.T) {
			result, err := invoke(t.Context(), "missing", profile, client.ValidationOptions{WorkspaceRoot: filepath.Join(directory, "reports")})
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeUnsupported || coded.Msg != `validation check "missing" is not configured` || len(result) != 0 {
				t.Fatalf("profile admission changed: %+v %v", result, err)
			}
		})
	}
}

func TestSDKValidatorMethodsRefuseMissingConfiguration(t *testing.T) {
	sdk := client.New()
	for _, tc := range []struct {
		name   string
		invoke func(*testing.T, string) error
	}{
		{"list", func(t *testing.T, path string) error {
			result, err := sdk.ListValidators(t.Context(), path)
			if len(result) != 0 {
				t.Fatal(result)
			}
			return err
		}},
		{"describe", func(t *testing.T, path string) error {
			result, err := sdk.DescribeValidator(t.Context(), path, "nvke/nvkectl/contract")
			if result.ID != "" {
				t.Fatal(result)
			}
			return err
		}},
		{"run", func(t *testing.T, path string) error {
			result, err := sdk.RunValidators(t.Context(), client.ValidationRequest{Catalog: path, Selections: []string{"nvke/nvkectl/contract"},
				TestEnvironment: "local", Run: "/not-opened/run", WorkspaceRoot: "/not-created/workspace"})
			if result != nil {
				t.Fatal("returned a result on refusal")
			}
			return err
		}},
		{"prepare", func(t *testing.T, path string) error {
			result, err := sdk.PrepareValidatorProfile(t.Context(), path, client.ValidatorRuntime{})
			if result != nil {
				t.Fatal("returned an invocation on refusal")
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.invoke(t, filepath.Join(t.TempDir(), "missing.yaml"))
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeUsage {
				t.Fatalf("uncoded or unexpected refusal: %v", err)
			}
		})
	}
}
