// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualification"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testresults"
	"github.com/urfave/cli/v2"
)

func TestDefinitionOutputFormatAliasesPreserveBytes(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			var want []byte
			for _, flag := range []string{"--output-format", "--format"} {
				var notices bytes.Buffer
				app := newApp()
				app.ErrWriter = &notices
				args := initOperatorArgs(t, "--component", "helm-operator", flag, "executable")
				for i := range args {
					if args[i] == "linux/arm64" {
						args[i] = platform
					}
				}
				out, err := runCLIWithCapturedStdout(t, app, args...)
				if err != nil {
					t.Fatal(err)
				}
				if want == nil {
					want = out
				} else if !bytes.Equal(want, out) {
					t.Fatal("alias changed Definition bytes")
				}
				expected := ""
				if flag == "--format" {
					expected = "nvkr: --format is deprecated; use --output-format\n"
				}
				if notices.String() != expected {
					t.Fatalf("notice: %q", notices.String())
				}
			}
		})
	}
}

func TestArtifactPinPlatformCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		want  []string
		bad   bool
	}{
		{"amd64", []string{"--platform", "linux/amd64"}, []string{"amd64"}, false},
		{"arm64", []string{"--platform", "linux/arm64"}, []string{"arm64"}, false},
		{"both", []string{"--platform", "linux/amd64", "--platform", "linux/arm64"}, []string{"amd64", "arm64"}, false},
		{"legacy", []string{"--arch", "amd64", "--arch", "arm64"}, []string{"amd64", "arm64"}, false},
		{"mixed", []string{"--arch", "amd64", "--platform", "linux/amd64"}, nil, true},
		{"bare architecture", []string{"--platform", "amd64"}, nil, true},
		{"empty", []string{"--platform="}, nil, true},
		{"unsupported OS", []string{"--platform", "darwin/arm64"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := cmdCatalog()
			var got []string
			for _, leaf := range command.Subcommands {
				if leaf.Name == "pin-artifacts" {
					leaf.Action = func(c *cli.Context) error { var err error; got, err = artifactPinArchitectures(c); return err }
				}
			}
			var out, notices bytes.Buffer
			app := &cli.App{Commands: []*cli.Command{command}, Writer: &out, ErrWriter: &notices}
			args := append([]string{"nvkr", "catalog", "pin-artifacts", "--catalog", "must-not-be-read"}, tc.flags...)
			err := app.RunContext(t.Context(), args)
			if tc.bad {
				assertLifecycleCommandCode(t, err, e.CodeUsage)
			} else if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, %v", got, err)
			}
			if out.Len() != 0 {
				t.Fatal("selector emitted stdout")
			}
			if tc.name == "legacy" && strings.Count(notices.String(), "--arch is deprecated") != 1 {
				t.Fatalf("notice: %q", notices.String())
			}
		})
	}
}

func TestQualificationPresentationBeforeWorkAndPreservesStatus(t *testing.T) {
	for _, name := range []string{"check-artifacts", "qualify", "qualify-local", "validate"} {
		for _, mode := range []string{"success-plain", "success-ci-auto", "plain", "tui", "auto", "ci-auto", "invalid", "success-tui", "success-auto"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				t.Setenv("CI", "")
				success := strings.HasPrefix(mode, "success-")
				mode = strings.TrimPrefix(mode, "success-")
				ci := mode == "ci-auto"
				if ci {
					t.Setenv("CI", "true")
					mode = "auto"
				}
				calls, shown := 0, 0
				var ownerErr error = e.New(e.CodeUnavailable, "synthetic owner refusal")
				if success {
					ownerErr = nil
				}
				newCommand := func() (*cli.Command, []string) {
					var command *cli.Command
					var flags []string
					switch name {
					case "check-artifacts":
						command = cmdRunCheckArtifactsWithChecker(func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) (*lifecycle.ArtifactCheckReceipt, *lifecycle.ArtifactCheckDescription, error) {
							calls++
							if success {
								return &lifecycle.ArtifactCheckReceipt{}, &lifecycle.ArtifactCheckDescription{GateVersion: "synthetic-diagnostics"}, nil
							}
							return nil, nil, ownerErr
						})
						flags = []string{"--run", "https://example.test/run", "--policy", "private-policy"}
					case "qualify":
						command = cmdRunQualifyWithPublisher(func(context.Context, string, lifecycle.QualificationRuntimeOptions) (*qualification.Publication, error) {
							calls++
							if success {
								return &qualification.Publication{}, nil
							}
							return nil, ownerErr
						})
						flags = []string{"--policy", "private-policy"}
					case "qualify-local":
						command = cmdRunQualifyLocalWith(func(context.Context, lifecycle.LocalQualificationOptions) (*lifecycle.LocalQualificationResult, error) {
							calls++
							if success {
								return &lifecycle.LocalQualificationResult{Attempt: "private-result"}, nil
							}
							return nil, ownerErr
						})
						for _, name := range []string{"run", "policy", "builder-key", "smoke-key", "qualifier-key", "cosign", "repository", "scratch", "evidence-out"} {
							flags = append(flags, "--"+name, "private-input")
						}
					case "validate":
						command = cmdValidateWithRunner(func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) ([]testresults.Output, error) {
							calls++
							if success {
								return []testresults.Output{validationOutput()}, nil
							}
							return nil, ownerErr
						})
						flags = []string{"--config", "private-config"}
					}
					return command, flags
				}
				command, flags := newCommand()
				var out bytes.Buffer
				app := &cli.App{Commands: []*cli.Command{command}, Writer: &out, ErrWriter: io.Discard, Metadata: map[string]interface{}{
					commandPresentationServicesKey: runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(_ context.Context, options runpresenter.Options, source runSnapshotSource, work func(context.Context) error) runpresenter.Result {
						shown++
						snapshot := source.Snapshot()
						status, code := "failed", string(e.CodeUnavailable)
						if success {
							status, code = "complete", ""
						}
						if work != nil || !options.NoColor || snapshot.Status != status || snapshot.FailureCode != code || len(snapshot.Fields) != 0 {
							t.Fatalf("invalid result view: %+v", snapshot)
						}
						return runpresenter.Result{}
					}},
				}}
				args := []string{"nvkr", name, "--no-color"}
				if mode != "plain" {
					args = append(args, "--ui", mode)
				}
				args = append(args, flags...)
				err := app.RunContext(t.Context(), args)
				if mode == "invalid" {
					assertLifecycleCommandCode(t, err, e.CodeUsage)
					if calls != 0 || shown != 0 {
						t.Fatal("invalid presentation reached work")
					}
				} else {
					if success {
						if err != nil {
							t.Fatal(err)
						}
					} else {
						assertLifecycleCommandCode(t, err, e.CodeUnavailable)
					}
					expectedShown := 0
					if mode != "plain" && !ci {
						expectedShown = 1
					}
					if calls != 1 || shown != expectedShown {
						t.Fatalf("calls=%d shown=%d", calls, shown)
					}
				}
				if success && (mode == "plain" || ci) {
					if out.Len() == 0 {
						t.Fatal("successful plain result is empty")
					}
					if ci {
						plainCommand, plainFlags := newCommand()
						var plainOut bytes.Buffer
						plainApp := &cli.App{Commands: []*cli.Command{plainCommand}, Writer: &plainOut, ErrWriter: io.Discard}
						if err := plainApp.RunContext(t.Context(), append([]string{"nvkr", name}, plainFlags...)); err != nil {
							t.Fatal(err)
						}
						if calls != 2 || !bytes.Equal(out.Bytes(), plainOut.Bytes()) {
							t.Fatalf("CI auto changed plain result: %q != %q; calls=%d", out.String(), plainOut.String(), calls)
						}
					}
				} else if out.Len() != 0 {
					t.Fatalf("unexpected output: %q", out.String())
				}
			})
		}
	}
}

func TestIdentityRegexpAliasesReachVerificationPolicy(t *testing.T) {
	for _, flag := range []string{"--identity-regexp", "--identity"} {
		t.Run(flag, func(t *testing.T) {
			calls := 0
			authenticate := func(_ context.Context, _ string, policy lifecycle.VerificationPolicy, _ lifecycle.ConsumerOptions) (lifecycle.AuthenticityDescription, error) {
				calls++
				if policy.IdentityRegexp != "^builder$" {
					t.Fatalf("identity lost: %q", policy.IdentityRegexp)
				}
				return lifecycle.AuthenticityDescription{}, e.New(e.CodeUnavailable, "synthetic refusal")
			}
			var out, notices bytes.Buffer
			app := &cli.App{Commands: []*cli.Command{cmdReleaseWithOperations(rejectFullVerification(t), authenticate)}, Writer: &out, ErrWriter: &notices}
			err := app.RunContext(t.Context(), []string{"nvkr", "release", "verify", "--reference", "registry.example.test/releases@sha256:" + strings.Repeat("a", 64), "--lane", "pipeline-attested", "--scope", "authenticity", flag, "^builder$", "--issuer", "https://issuer.example.test"})
			assertLifecycleCommandCode(t, err, e.CodeUnavailable)
			if calls != 1 || out.Len() != 0 {
				t.Fatalf("calls=%d stdout=%q", calls, out.String())
			}
			expected := ""
			if flag == "--identity" {
				expected = "nvkr: --identity is deprecated; use --identity-regexp\n"
			}
			if notices.String() != expected {
				t.Fatalf("notice: %q", notices.String())
			}
		})
	}
}

func TestLocalRunAliasesReachOwner(t *testing.T) {
	for _, flag := range []string{"--run", "--workspace"} {
		t.Run(flag, func(t *testing.T) {
			calls := 0
			command := cmdRunQualifyLocalWith(func(_ context.Context, options lifecycle.LocalQualificationOptions) (*lifecycle.LocalQualificationResult, error) {
				calls++
				if options.Workspace != "retained-run" {
					t.Fatalf("Run lost: %q", options.Workspace)
				}
				return nil, e.New(e.CodeUnavailable, "synthetic refusal")
			})
			var out, notices bytes.Buffer
			app := &cli.App{Commands: []*cli.Command{command}, Writer: &out, ErrWriter: &notices}
			args := []string{"nvkr", "qualify-local", flag, "retained-run"}
			for _, name := range []string{"qualification-policy", "builder-key", "smoke-key", "qualifier-key", "cosign", "repository", "scratch", "evidence-out"} {
				args = append(args, "--"+name, "synthetic-input")
			}
			err := app.RunContext(t.Context(), args)
			assertLifecycleCommandCode(t, err, e.CodeUnavailable)
			if calls != 1 || out.Len() != 0 {
				t.Fatalf("calls=%d stdout=%q", calls, out.String())
			}
			expected := ""
			if flag == "--workspace" {
				expected = "nvkr: --workspace is deprecated; use --run\n"
			}
			if notices.String() != expected {
				t.Fatalf("notice: %q", notices.String())
			}
		})
	}
}

func TestReleaseOutputFormatAliasesValidateBeforeAcquisition(t *testing.T) {
	for _, flag := range []string{"--output-format", "--kind"} {
		t.Run(flag, func(t *testing.T) {
			var out, notices bytes.Buffer
			app := &cli.App{Commands: []*cli.Command{cmdRelease()}, Writer: &out, ErrWriter: &notices}
			err := app.RunContext(t.Context(), []string{"nvkr", "release", "browse", "--reference", "must-not-be-read", flag, "oci-image"})
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if out.Len() != 0 {
				t.Fatalf("stdout=%q", out.String())
			}
			expected := ""
			if flag == "--kind" {
				expected = "nvkr: --kind is deprecated; use --output-format\n"
			}
			if notices.String() != expected {
				t.Fatalf("notice: %q", notices.String())
			}
		})
	}
}

func TestDefinitionOutputFormatNondefaultReachesOwner(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, spelling := range []string{"--output-format", "--format"} {
			t.Run(platform+"/"+spelling, func(t *testing.T) {
				args := initOperatorArgs(t, "--component", "helm-operator", spelling, "oci")
				for i := range args {
					if args[i] == "linux/arm64" {
						args[i] = platform
					}
				}
				app := newApp()
				app.ErrWriter = io.Discard
				output, err := runCLIWithCapturedStdout(t, app, args...)
				// This executable producer is valid under the default but cannot be packaged as OCI.
				assertLifecycleCommandCode(t, err, e.CodeInvalidCatalog)
				if len(output) != 0 {
					t.Fatalf("refused packaging printed %q", output)
				}
			})
		}
	}
}

func TestLocalRunAliasesRequiredAdmission(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		valid bool
	}{
		{"missing", nil, false},
		{"empty run", []string{"--run="}, false},
		{"empty workspace", []string{"--workspace="}, false},
		{"run", []string{"--run", "retained-run"}, true},
		{"workspace", []string{"--workspace", "retained-run"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			command := cmdRunQualifyLocalWith(func(_ context.Context, options lifecycle.LocalQualificationOptions) (*lifecycle.LocalQualificationResult, error) {
				calls++
				if options.Workspace != "retained-run" {
					t.Fatalf("Run lost: %q", options.Workspace)
				}
				return nil, e.New(e.CodeUnavailable, "synthetic refusal")
			})
			declared := false
			for _, flag := range command.Flags {
				if flag.Names()[0] == "run" {
					required, ok := requiredFlagDeclaration(flag)
					declared = ok && required.IsRequired()
				}
			}
			if !declared {
				t.Fatal("run flag is not declared required")
			}
			configureRequiredFlags(command)
			var out bytes.Buffer
			app := &cli.App{Commands: []*cli.Command{command}, Writer: &out, ErrWriter: io.Discard}
			args := append([]string{"nvkr", "qualify-local"}, tc.flags...)
			for _, name := range []string{"qualification-policy", "builder-key", "smoke-key", "qualifier-key", "cosign", "repository", "scratch", "evidence-out"} {
				args = append(args, "--"+name, "synthetic-input")
			}
			err := app.RunContext(t.Context(), args)
			wantCode, wantCalls := e.CodeUsage, 0
			if tc.valid {
				wantCode, wantCalls = e.CodeUnavailable, 1
			}
			assertLifecycleCommandCode(t, err, wantCode)
			if calls != wantCalls || out.Len() != 0 {
				t.Fatalf("calls=%d stdout=%q", calls, out.String())
			}
		})
	}
}
