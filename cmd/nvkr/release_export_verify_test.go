// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/urfave/cli/v2"
)

func releaseExportVerifyTestApp(t *testing.T, verify releaseExportVerifyOperation, out, stderr io.Writer) *cli.App {
	t.Helper()
	return releaseExportVerifyTestAppWithCommand(t, releaseExportVerifyCmdWithOperation(verify), out, stderr)
}

func releaseExportVerifyTestAppWithCommand(t *testing.T, verify *cli.Command, out, stderr io.Writer) *cli.App {
	t.Helper()
	app := newApp()
	app.Writer, app.ErrWriter = out, stderr
	for _, command := range app.Commands {
		if command.Name != "release" {
			continue
		}
		for _, export := range command.Subcommands {
			if export.Name == "export" {
				if len(export.Subcommands) != 1 || export.Subcommands[0].Name != "verify" {
					t.Fatal("release export verify is not registered")
				}
				export.Subcommands[0] = verify
				configureCommandUsage(export.Subcommands[0])
				return app
			}
		}
	}
	t.Fatal("release export is not registered")
	return nil
}

func releaseExportVerifyTestFlags() []string {
	return []string{"--reference", "registry.example.test/release@sha256:" + strings.Repeat("a", 64), "--identity", "^builder$", "--issuer", "https://issuer.example.test", "--file", "export.yaml", "--bundle", "export.sigstore.json"}
}

func TestReleaseExportVerifyMissingRequiredFlags(t *testing.T) {
	for index, name := range []string{"reference", "identity", "issuer", "file", "bundle"} {
		for _, mode := range []string{"missing", "empty", "blank"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				flags := releaseExportVerifyTestFlags()
				switch mode {
				case "missing":
					flags = append(flags[:index*2], flags[index*2+2:]...)
				case "empty":
					flags[index*2+1] = ""
				case "blank":
					flags[index*2+1] = " \t "
				}
				var out, stderr bytes.Buffer
				app := releaseExportVerifyTestApp(t, func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
					t.Fatal("missing flag started verification")
					return lifecycle.ReleaseExportVerification{}, nil
				}, &out, &stderr)
				err := app.RunContext(t.Context(), append([]string{"nvkr", "release", "export", "verify"}, flags...))
				if cliErrorCode(err) != e.CodeUsage || !strings.Contains(err.Error(), "required flags missing: --"+name) || out.Len() != 0 || stderr.Len() != 0 {
					t.Fatalf("err=%v stdout=%q stderr=%q", err, out.String(), stderr.String())
				}
			})
		}
	}
}

func TestReleaseExportVerifyAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		parent []string
		leaf   []string
		want   string
	}{
		{"parent reference", []string{"--reference", "parent"}, nil, "--reference"},
		{"parent timeout", []string{"--timeout", "1h"}, nil, "--timeout"},
		{"parent spec", []string{"--spec", "spec.yaml"}, nil, "--spec"},
		{"parent identity", []string{"--identity", "parent"}, nil, "--identity"},
		{"parent format", []string{"--format", "json"}, nil, "--format"},
		{"parent boolean false", []string{"--no-cache=false"}, nil, "--no-cache"},
		{"parent presentation", []string{"--ui", "plain"}, nil, "--ui"},
		{"zero timeout", nil, []string{"--timeout", "0"}, "--timeout"},
		{"negative timeout", nil, []string{"--timeout", "-1s"}, "--timeout"},
		{"extra positional", nil, []string{"extra"}, "flags only"},
		{"tui", nil, []string{"--ui", "tui"}, "--ui must be plain or auto"},
		{"unknown ui", nil, []string{"--ui", "unknown"}, "--ui must be plain or auto"},
		{"blank output", nil, []string{"--out", " \t"}, "--out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			app := releaseExportVerifyTestApp(t, func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				t.Fatal("invalid usage started verification")
				return lifecycle.ReleaseExportVerification{}, nil
			}, &out, &stderr)
			args := append([]string{"nvkr", "release", "export"}, tc.parent...)
			args = append(args, "verify")
			args = append(args, releaseExportVerifyTestFlags()...)
			err := app.RunContext(t.Context(), append(args, tc.leaf...))
			if cliErrorCode(err) != e.CodeUsage || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 || stderr.Len() != 0 {
				t.Fatalf("err=%v stdout=%q stderr=%q", err, out.String(), stderr.String())
			}
		})
	}
}

func TestReleaseExportVerifySuccess(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fileOut bool
		timeout time.Duration
		flags   []string
	}{
		{"stdout defaults without parent reference", false, time.Hour, nil},
		{"atomic file with overrides", true, 23 * time.Second, []string{"--timeout", "23s", "--cosign", "/tools/cosign", "--cosign-digest", "sha256:" + strings.Repeat("b", 64), "--ui", "plain"}},
		{"auto stays plain", false, time.Hour, []string{"--ui", "auto"}},
		{"offline trust selection", false, time.Hour, []string{"--trusted-root", "root.json", "--trusted-root-digest", "sha256:" + strings.Repeat("c", 64)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("verified: bytes\n\x00")
			var out, stderr bytes.Buffer
			path := filepath.Join(t.TempDir(), "out.yaml")
			if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
			held, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = held.Close() }()
			calls := 0
			app := releaseExportVerifyTestApp(t, func(ctx context.Context, reference, identity, issuer, file, bundle string, options lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				calls++
				flags := releaseExportVerifyTestFlags()
				if reference != flags[1] || identity != flags[3] || issuer != flags[5] || file != flags[7] || bundle != flags[9] {
					t.Fatalf("wrong verification inputs: %q %q %q %q %q", reference, identity, issuer, file, bundle)
				}
				wantOptions := lifecycle.ReleaseExportVerificationOptions{ConsumerOptions: lifecycle.ConsumerOptions{Timeout: tc.timeout}}
				if tc.fileOut {
					wantOptions.CosignBinary, wantOptions.CosignDigest = tc.flags[3], tc.flags[5]
				}
				if tc.name == "offline trust selection" {
					wantOptions.Trust = sign.ReleaseExportVerificationTrust{TrustedRootPath: tc.flags[1], TrustedRootDigest: tc.flags[3]}
				}
				if !reflect.DeepEqual(options, wantOptions) {
					t.Fatalf("options=%+v want=%+v", options, wantOptions)
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > tc.timeout {
					t.Fatal("verification context is not bounded by timeout")
				}
				if out.Len() != 0 || stderr.Len() != 0 {
					t.Fatal("output preceded verification")
				}
				return lifecycle.ReleaseExportVerification{File: raw, Predicate: sign.ReleaseExportPredicate{Run: "https://github.com/example/repo/actions/runs/123", Attempt: "2"}}, nil
			}, &out, &stderr)
			args := append([]string{"nvkr", "release", "export", "verify"}, releaseExportVerifyTestFlags()...)
			args = append(args, tc.flags...)
			if tc.fileOut {
				args = append(args, "--out", path)
			}
			if err := app.RunContext(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			got := out.Bytes()
			if tc.fileOut {
				var err error
				got, err = os.ReadFile(path)
				if err != nil || out.Len() != 0 {
					t.Fatalf("file error=%v stdout=%q", err, out.String())
				}
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm() != 0644 {
					t.Fatalf("wrong output mode: %v %v", info, err)
				}
				entries, err := os.ReadDir(filepath.Dir(path))
				if err != nil || len(entries) != 1 {
					t.Fatalf("atomic output left temporary files: %v %v", entries, err)
				}
				previous, err := io.ReadAll(held)
				if err != nil || string(previous) != "existing" {
					t.Fatalf("output overwrote the old inode instead of replacing it: %q %v", previous, err)
				}
			}
			if calls != 1 || !bytes.Equal(got, raw) || stderr.String() != "Run: https://github.com/example/repo/actions/runs/123\nAttempt: 2\n" {
				t.Fatalf("calls=%d output=%q stderr=%q", calls, got, stderr.String())
			}
		})
	}
}

func TestReleaseExportVerifyFailurePreservesCodeAndOutput(t *testing.T) {
	for _, code := range []e.Code{e.CodeUntrustedSigner, e.CodeVerifyFailed, e.CodeSignatureInvalid, e.CodeEngineCapability} {
		for _, destination := range []string{"stdout", "existing file", "new file"} {
			t.Run(string(code)+"/"+destination, func(t *testing.T) {
				var out, stderr bytes.Buffer
				path := filepath.Join(t.TempDir(), "out.yaml")
				if destination == "existing file" {
					if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				failure := e.New(code, "verification rejected")
				app := releaseExportVerifyTestApp(t, func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
					return lifecycle.ReleaseExportVerification{File: []byte("must not escape")}, failure
				}, &out, &stderr)
				args := append([]string{"nvkr", "release", "export", "verify"}, releaseExportVerifyTestFlags()...)
				if destination != "stdout" {
					args = append(args, "--out", path)
				}
				err := app.RunContext(t.Context(), args)
				if err != failure || cliErrorCode(err) != code || out.Len() != 0 || stderr.Len() != 0 {
					t.Fatalf("err=%v stdout=%q stderr=%q", err, out.String(), stderr.String())
				}
				raw, readErr := os.ReadFile(path)
				if destination == "existing file" {
					if readErr != nil || string(raw) != "existing" {
						t.Fatalf("output clobbered: %q %v", raw, readErr)
					}
				} else if !os.IsNotExist(readErr) {
					t.Fatalf("failure created output: %q %v", raw, readErr)
				}
			})
		}
	}
}

func TestReleaseExportVerifyOutputFailureOmitsProvenance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writer io.Writer
		flags  []string
		code   e.Code
	}{
		{"stdout failure", failingRunWriter{err: io.ErrClosedPipe}, nil, e.CodeUnavailable},
		{"stdout short write", failingRunWriter{short: true}, nil, e.CodeUnavailable},
		{"atomic output failure", io.Discard, []string{"--out", filepath.Join(t.TempDir(), "absent", "out.yaml")}, e.CodeInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			app := releaseExportVerifyTestApp(t, func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				return lifecycle.ReleaseExportVerification{File: []byte("verified\n"), Predicate: sign.ReleaseExportPredicate{Run: "run", Attempt: "2"}}, nil
			}, tc.writer, &stderr)
			args := append([]string{"nvkr", "release", "export", "verify"}, releaseExportVerifyTestFlags()...)
			err := app.RunContext(t.Context(), append(args, tc.flags...))
			if cliErrorCode(err) != tc.code || stderr.Len() != 0 {
				t.Fatalf("err=%v stderr=%q", err, stderr.String())
			}
		})
	}
}

func TestReleaseExportVerifyAtomicOutputFailureProvenance(t *testing.T) {
	for _, tc := range []struct {
		name         string
		stage        string
		closedStderr bool
	}{
		{name: "directory open", stage: "open"},
		{name: "directory sync", stage: "sync"},
		{name: "directory close", stage: "close"},
		{name: "directory sync and closed provenance", stage: "sync", closedStderr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.yaml")
			if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("injected directory " + tc.stage + " failure")
			verify := func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				return lifecycle.ReleaseExportVerification{File: []byte("verified\n"), Predicate: sign.ReleaseExportPredicate{Run: "run", Attempt: "2"}}, nil
			}
			writeOutput := func(ctx context.Context, path string, data []byte, perm os.FileMode) error {
				return writeAtomicWithDirectory(ctx, path, data, perm, func(dir string) (atomicOutputDirectory, error) {
					if tc.stage == "open" {
						return nil, failure
					}
					file, err := os.Open(dir)
					if err != nil {
						return nil, err
					}
					directory := &failingAtomicOutputDirectory{File: file}
					if tc.stage == "sync" {
						directory.syncErr = failure
					} else {
						directory.closeErr = failure
					}
					return directory, nil
				})
			}
			var out, stderr bytes.Buffer
			var noteWriter io.Writer = &stderr
			if tc.closedStderr {
				noteWriter = failingRunWriter{err: io.ErrClosedPipe}
			}
			app := releaseExportVerifyTestAppWithCommand(t, releaseExportVerifyCmdWithOutput(verify, writeOutput), &out, noteWriter)
			args := append([]string{"nvkr", "release", "export", "verify"}, releaseExportVerifyTestFlags()...)
			err := app.RunContext(t.Context(), append(args, "--out", path))
			committed := tc.stage != "open"
			if cliErrorCode(err) != e.CodeInternal || !errors.Is(err, failure) || errors.Is(err, errAtomicOutputCommitted) != committed || out.Len() != 0 {
				t.Fatalf("err=%v stdout=%q", err, out.String())
			}
			wantFile, wantNote := "original", ""
			if committed {
				wantFile = "verified\n"
				if !tc.closedStderr {
					wantNote = "Run: run\nAttempt: 2\n"
				}
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil || string(raw) != wantFile || stderr.String() != wantNote {
				t.Fatalf("file=%q error=%v stderr=%q; want file=%q stderr=%q", raw, readErr, stderr.String(), wantFile, wantNote)
			}
		})
	}
}

func TestReleaseExportVerifyHelp(t *testing.T) {
	var out bytes.Buffer
	app := newApp()
	app.Writer = &out
	if err := app.RunContext(t.Context(), []string{"nvkr", "release", "export", "verify", "--help"}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"grants no Release authority", "First run nvkr release verify for the same reference under the operator's own trust and policy", "digest-pinned oci:// references", "output writes may block beyond the deadline"} {
		if !strings.Contains(out.String(), text) {
			t.Errorf("help missing %q: %s", text, out.String())
		}
	}
}

func TestReleaseExportVerifyRequiredDeclarations(t *testing.T) {
	command := releaseExportVerifyCmd()
	for _, name := range []string{"reference", "identity", "issuer", "file"} {
		found := false
		for _, flag := range command.Flags {
			if f, ok := flag.(*cli.StringFlag); ok && f.Name == name {
				found = f.Required && !strings.Contains(f.Usage, "required")
			}
		}
		if !found {
			t.Errorf("--%s must declare Required with ordinary help text", name)
		}
	}
	for _, flag := range command.Flags {
		if f, ok := flag.(*cli.StringFlag); ok && f.Name == "bundle" && f.Required {
			t.Error("--bundle must allow OCI discovery")
		}
	}
}

func TestReleaseExportVerifyIncompleteRootPolicy(t *testing.T) {
	for _, flags := range [][]string{
		{"--trusted-root", "root.json"},
		{"--trusted-root-digest", "sha256:" + strings.Repeat("a", 64)},
		{"--trusted-root", "", "--trusted-root-digest", ""},
	} {
		t.Run(strings.Join(flags, "/"), func(t *testing.T) {
			var out, stderr bytes.Buffer
			app := releaseExportVerifyTestApp(t, func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				t.Fatal("incomplete root policy started verification")
				return lifecycle.ReleaseExportVerification{}, nil
			}, &out, &stderr)
			args := append([]string{"nvkr", "release", "export", "verify"}, releaseExportVerifyTestFlags()...)
			err := app.RunContext(t.Context(), append(args, flags...))
			if cliErrorCode(err) != e.CodeUnpinnedInput || out.Len() != 0 || stderr.Len() != 0 {
				t.Fatalf("err=%v stdout=%q stderr=%q", err, out.String(), stderr.String())
			}
		})
	}
}

func TestReleaseExportVerifyRootWorkDeadline(t *testing.T) {
	for _, source := range []string{"flag", "environment"} {
		t.Run(source, func(t *testing.T) {
			deadline := time.Now().Add(time.Minute)
			t.Setenv("NVKR_WORK_DEADLINE", "")
			var out, stderr bytes.Buffer
			calls := 0
			app := releaseExportVerifyTestApp(t, func(ctx context.Context, _, _, _, _, _ string, _ lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				calls++
				if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
					t.Fatalf("deadline=%v, want application deadline %v", got, deadline)
				}
				return lifecycle.ReleaseExportVerification{File: []byte("verified\n")}, nil
			}, &out, &stderr)
			args := []string{"nvkr"}
			value := deadline.Format(time.RFC3339Nano)
			if source == "flag" {
				args = append(args, "--work-deadline", value)
			} else {
				t.Setenv("NVKR_WORK_DEADLINE", value)
			}
			args = append(args, "release", "export", "verify")
			if err := app.RunContext(t.Context(), append(args, releaseExportVerifyTestFlags()...)); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || out.String() != "verified\n" {
				t.Fatalf("calls=%d output=%q", calls, out.String())
			}
		})
	}
}

func TestReleaseExportHelpPositionalRemainsUsageError(t *testing.T) {
	var out, stderr bytes.Buffer
	app := newApp()
	app.Writer, app.ErrWriter = &out, &stderr
	err := app.RunContext(t.Context(), []string{"nvkr", "release", "export", "help"})
	if cliErrorCode(err) != e.CodeUsage || out.Len() != 0 {
		t.Fatalf("err=%v stdout=%q stderr=%q", err, out.String(), stderr.String())
	}
}

// Exercise real fd 1/2: an injected failing writer does not trigger Go's
// process-level SIGPIPE behavior.
func TestReleaseExportVerifyClosedPipeStatus(t *testing.T) {
	if scenario := os.Getenv("NVKR_TEST_EXPORT_CLOSED_PIPE"); scenario != "" {
		app := releaseExportVerifyTestApp(t, func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
			if scenario == "verification failure" {
				return lifecycle.ReleaseExportVerification{}, e.New(e.CodeUntrustedSigner, "untrusted test signer")
			}
			return lifecycle.ReleaseExportVerification{File: []byte("verified\n"), Predicate: sign.ReleaseExportPredicate{Run: "https://example.test/run/1", Attempt: "2"}}, nil
		}, os.Stdout, os.Stderr)
		args := append([]string{"nvkr", "release", "export", "verify"}, releaseExportVerifyTestFlags()...)
		if scenario == "committed file" {
			args = append(args, "--out", os.Getenv("NVKR_TEST_EXPORT_OUTPUT"))
		}
		os.Exit(e.ExitCode(app.RunContext(t.Context(), args)))
	}
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"stdout", e.CodeUnavailable},
		{"stderr", e.CodeUnavailable},
		{"committed file", ""},
		{"verification failure", e.CodeUntrustedSigner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := reader.Close(); err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			path := filepath.Join(t.TempDir(), "verified.yaml")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReleaseExportVerifyClosedPipeStatus$")
			command.Env = append(os.Environ(), "NVKR_TEST_EXPORT_CLOSED_PIPE="+tc.name, "NVKR_TEST_EXPORT_OUTPUT="+path)
			var output bytes.Buffer
			if tc.name == "stdout" || tc.name == "verification failure" {
				command.Stdout, command.Stderr = writer, &output
			} else {
				command.Stdout, command.Stderr = &output, writer
			}
			err = command.Run()
			want := e.ExitCode(e.New(tc.code, ""))
			if tc.code == "" {
				want = 0
			}
			if command.ProcessState == nil || command.ProcessState.ExitCode() != want {
				t.Fatalf("closed pipe replaced coded result: %v state=%v want=%d output=%q", err, command.ProcessState, want, output.String())
			}
			if tc.name == "committed file" {
				raw, err := os.ReadFile(path)
				if err != nil || string(raw) != "verified\n" || output.Len() != 0 {
					t.Fatalf("committed export=%q err=%v stdout=%q", raw, err, output.String())
				}
			} else if tc.name != "stderr" && output.Len() != 0 {
				t.Fatalf("failed output emitted provenance: %q", output.String())
			}
		})
	}
}

func TestReleaseExportVerifyOCIInputs(t *testing.T) {
	for _, mode := range []string{"discovery", "explicit bundle", "failure"} {
		t.Run(mode, func(t *testing.T) {
			flags := releaseExportVerifyTestFlags()
			flags = flags[:len(flags)-2]
			fileRef := "oci://registry.example.test/exports/install@sha256:" + strings.Repeat("b", 64)
			bundleRef := "oci://registry.example.test/exports/install@sha256:" + strings.Repeat("c", 64)
			flags[7] = fileRef
			if mode == "explicit bundle" {
				flags = append(flags, "--bundle", bundleRef)
			}
			flags = append(flags, "--anonymous", "--plain-http")
			var out, stderr bytes.Buffer
			calls := 0
			app := releaseExportVerifyTestApp(t, func(_ context.Context, _, _, _, file, bundle string, options lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				calls++
				if file != fileRef || (mode == "explicit bundle" && bundle != bundleRef) || (mode != "explicit bundle" && bundle != "") || !options.Registry.Anonymous || !options.Registry.PlainHTTP {
					t.Fatalf("wrong OCI dispatch: %s %s %+v", file, bundle, options.Registry)
				}
				if mode == "failure" {
					return lifecycle.ReleaseExportVerification{}, e.New(e.CodeVerifyFailed, "synthetic refusal")
				}
				return lifecycle.ReleaseExportVerification{File: []byte("exact file\n"), Predicate: sign.ReleaseExportPredicate{Run: "run", Attempt: "2"}, BundleReference: bundleRef}, nil
			}, &out, &stderr)
			err := app.RunContext(t.Context(), append([]string{"nvkr", "release", "export", "verify"}, flags...))
			if mode == "failure" {
				if cliErrorCode(err) != e.CodeVerifyFailed || out.Len() != 0 || stderr.Len() != 0 {
					t.Fatalf("err=%v out=%s stderr=%s", err, &out, &stderr)
				}
			} else if err != nil || out.String() != "exact file\n" || !strings.Contains(stderr.String(), "Bundle: "+bundleRef) || !strings.Contains(stderr.String(), "Attempt: 2") {
				t.Fatalf("err=%v out=%s stderr=%s", err, &out, &stderr)
			}
			if calls != 1 {
				t.Fatalf("operation calls=%d", calls)
			}
		})
	}
}

func TestReleaseExportVerifyExplicitEmptyOCIBundle(t *testing.T) {
	for _, value := range []string{"", " \t"} {
		t.Run(fmt.Sprint(value), func(t *testing.T) {
			flags := releaseExportVerifyTestFlags()
			flags[7] = "oci://registry.example.test/export@sha256:" + strings.Repeat("a", 64)
			flags[9] = value
			var out, stderr bytes.Buffer
			app := releaseExportVerifyTestApp(t, func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error) {
				t.Fatal("explicit empty bundle started discovery")
				return lifecycle.ReleaseExportVerification{}, nil
			}, &out, &stderr)
			err := app.RunContext(t.Context(), append([]string{"nvkr", "release", "export", "verify"}, flags...))
			if cliErrorCode(err) != e.CodeUsage || out.Len() != 0 || stderr.Len() != 0 {
				t.Fatalf("err=%v output=%q %q", err, out.String(), stderr.String())
			}
		})
	}
}
