// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualification"
	"github.com/urfave/cli/v2"
)

func TestQualificationPolicyFlagMigration(t *testing.T) {
	for _, name := range []string{"check-artifacts", "qualify", "qualify-local"} {
		for _, tc := range []struct {
			name                     string
			flags                    []string
			failure, invalid, legacy bool
		}{
			{"canonical", []string{"--qualification-policy=selected.yaml"}, false, false, false},
			{"legacy", []string{"--policy=selected.yaml"}, false, false, true},
			{"canonical failure", []string{"--qualification-policy=selected.yaml"}, true, false, false},
			{"legacy failure", []string{"--policy=selected.yaml"}, true, false, true},
			{"missing", nil, false, true, false},
			{"empty", []string{"--qualification-policy="}, false, true, false},
			{"empty legacy", []string{"--policy="}, false, true, true},
			{"mixed", []string{"--qualification-policy=selected.yaml", "--policy=other.yaml"}, false, true, false},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				calls := 0
				var ownerErr error
				if tc.failure {
					ownerErr = e.New(e.CodeGateUnmet, "synthetic refusal")
				}
				selected := func(policy string) {
					calls++
					if policy != "selected.yaml" {
						t.Fatalf("policy=%q", policy)
					}
				}
				var command *cli.Command
				var report any
				var flags []string
				switch name {
				case "check-artifacts":
					value := &lifecycle.ArtifactCheckDescription{GateVersion: "fixture"}
					report = value
					command = cmdRunCheckArtifactsWithChecker(func(_ context.Context, _ string, policy string, _ lifecycle.QualificationRuntimeOptions) (*lifecycle.ArtifactCheckReceipt, *lifecycle.ArtifactCheckDescription, error) {
						selected(policy)
						return nil, value, ownerErr
					})
					flags = []string{"--run", qualificationTestRunURL}
				case "qualify":
					value := &qualification.Publication{Successful: !tc.failure}
					report = value
					command = cmdRunQualifyWithPublisher(func(_ context.Context, policy string, _ lifecycle.QualificationRuntimeOptions) (*qualification.Publication, error) {
						selected(policy)
						return value, ownerErr
					})
				case "qualify-local":
					value := &lifecycle.LocalQualificationResult{Status: "fixture"}
					report = value
					command = cmdRunQualifyLocalWith(func(_ context.Context, options lifecycle.LocalQualificationOptions) (*lifecycle.LocalQualificationResult, error) {
						selected(options.PolicyPath)
						return value, ownerErr
					})
					for _, flag := range []string{"workspace", "builder-key", "smoke-key", "qualifier-key", "cosign", "repository", "scratch", "evidence-out"} {
						flags = append(flags, "--"+flag, "fixture")
					}
				}
				configureCommandUsage(command)
				var out, diagnostic bytes.Buffer
				app := &cli.App{Commands: []*cli.Command{command}, Writer: &out, ErrWriter: &diagnostic}
				args := append([]string{"nvkr", name}, flags...)
				args = append(args, tc.flags...)
				err := app.RunContext(t.Context(), args)
				if tc.legacy && diagnostic.String() != "nvkr: --policy is deprecated; use --qualification-policy\n" {
					t.Fatalf("stderr=%q", diagnostic.String())
				}
				if tc.invalid {
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != e.CodeUsage || calls != 0 || out.Len() != 0 {
						t.Fatalf("err=%v calls=%d stdout=%q", err, calls, out.String())
					}
					return
				}
				raw, marshalErr := canonical.Marshal(report)
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				if !errors.Is(err, ownerErr) || calls != 1 || !bytes.Equal(out.Bytes(), append(raw, '\n')) {
					t.Fatalf("err=%v calls=%d stdout=%q", err, calls, out.String())
				}
				want := ""
				if tc.legacy {
					want = "nvkr: --policy is deprecated; use --qualification-policy\n"
				}
				if diagnostic.String() != want {
					t.Fatalf("stderr=%q", diagnostic.String())
				}
			})
		}
	}
}

func TestQualificationPolicyHelpDoesNotWarn(t *testing.T) {
	for _, name := range []string{"check-artifacts", "qualify", "qualify-local"} {
		t.Run(name, func(t *testing.T) {
			var out, diagnostic bytes.Buffer
			app := newApp()
			app.Writer = &out
			app.ErrWriter = &diagnostic
			if err := app.RunContext(t.Context(), []string{"nvkr", "run", name, "--help"}); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "--qualification-policy") || !strings.Contains(out.String(), "--policy") || diagnostic.Len() != 0 {
				t.Fatalf("help=%q stderr=%q", out.String(), diagnostic.String())
			}
		})
	}
}
