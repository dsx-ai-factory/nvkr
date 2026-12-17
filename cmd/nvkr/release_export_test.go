// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
	"github.com/urfave/cli/v2"
)

func TestReleaseExportPreviewOfflineCLI(t *testing.T) {
	base := filepath.Join("..", "..", "pkg", "nvkr", "releaseexport", "testdata")
	for _, tc := range []struct{ name, directory, schema string }{
		{"placeholder JSON", base, "nvke-install.schema.json"},
		{"proposed NVKE YAML", filepath.Join(base, "nvke", "v1alpha1"), "install-manifest.schema.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testReleaseExportPreviewOfflineCLI(t, tc.directory, tc.schema)
		})
	}
}

func testReleaseExportPreviewOfflineCLI(t *testing.T, base, schemaName string) {
	t.Helper()
	spec, err := os.ReadFile(filepath.Join(base, "nvke-install.spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile(filepath.Join(base, schemaName))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(base, "nvke-install.golden.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sum := sha256.Sum256(schema)
	spec = bytes.Replace(spec, []byte("{pin: nvke-install-schema}"), []byte(fmt.Sprintf("{file: %s, sha256: \"sha256:%x\"}", schemaName, sum)), 1)
	digest := "sha256:" + strings.Repeat("1", 64)
	description := releaseview.Description{SchemaVersion: releaseview.DescriptionSchemaVersion, Reference: "fixture", Outputs: []releaseview.Output{{Name: "nvke-seed-bundle", Digest: digest, Reference: "registry.example.com:5000/nvke/seed-bundle@" + digest}}}
	siteDigest := "sha256:" + strings.Repeat("5", 64)
	description.Outputs = append(description.Outputs, releaseview.Output{Name: "nvke-site-bundle", Digest: siteDigest, Reference: "registry.example.com/nvke/site-bundle@" + siteDigest})
	descriptionRaw, err := json.Marshal(description)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"spec.yaml": spec, schemaName: schema, "description.json": descriptionRaw} {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, fileOutput := range []bool{false, true} {
		t.Run(fmt.Sprint(fileOutput), func(t *testing.T) {
			var out, stderr bytes.Buffer
			app := newApp()
			app.Writer, app.ErrWriter = &out, &stderr
			args := []string{"nvkr", "release", "export", "--spec", filepath.Join(dir, "spec.yaml"), "--dry-run", "--description", filepath.Join(dir, "description.json"), "--reference", "fixture"}
			path := filepath.Join(dir, "result.yaml")
			if fileOutput {
				args = append(args, "--out", path)
			}
			if err := app.RunContext(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			got := out.Bytes()
			if fileOutput {
				got, err = os.ReadFile(path)
				if err != nil || out.Len() != 0 {
					t.Fatalf("file=%v stdout=%q", err, out.String())
				}
			}
			if !bytes.Equal(got, want) || !strings.Contains(stderr.String(), "unverified") {
				t.Fatalf("output=%q stderr=%q", got, stderr.String())
			}
		})
	}
}

func TestReleaseExportPreviewCLIAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code e.Code
	}{
		{"legacy new flag", []string{"--reference", "ref", "--out", "x"}, e.CodeUsage},
		{"format", []string{"--spec", "missing", "--dry-run", "--description", "missing", "--format", "json"}, e.CodeUsage},
		{"output", []string{"--spec", "missing", "--dry-run", "--description", "missing", "--output", "x"}, e.CodeUsage},
		{"layout", []string{"--spec", "missing", "--dry-run", "--description", "missing", "--layout", "x"}, e.CodeUsage},
		{"tui", []string{"--spec", "missing", "--dry-run", "--description", "missing", "--ui", "tui"}, e.CodeUsage},
		{"offline trust", []string{"--spec", "missing", "--dry-run", "--description", "missing", "--identity", "x"}, e.CodeUsage},
		{"offline registry", []string{"--spec", "missing", "--dry-run", "--description", "missing", "--no-cache"}, e.CodeUsage},
		{"offline description", []string{"--spec", "missing", "--dry-run"}, e.CodeUsage},
		{"offline empty reference", []string{"--spec", "missing", "--dry-run", "--description", "missing", "--reference", ""}, e.CodeUsage},
		{"live empty reference", []string{"--spec", "missing", "--reference", "", "--lane", "pipeline-attested", "--scope", "authenticity"}, e.CodeUsage},
		{"live description", []string{"--spec", "missing", "--description", "missing"}, e.CodeUsage},
		{"live reference", []string{"--spec", "missing", "--lane", "pipeline-attested", "--scope", "authenticity"}, e.CodeUsage},
		{"live lane", []string{"--spec", "missing", "--reference", "ref", "--scope", "authenticity"}, e.CodeUsage},
		{"live scope", []string{"--spec", "missing", "--reference", "ref", "--lane", "pipeline-attested"}, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			legacy := func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error) { calls++; return nil, nil }
			live := func(context.Context, lifecycle.ExportPreviewOptions) ([]byte, error) { calls++; return nil, nil }
			offline := func(context.Context, string, string, string) ([]byte, error) { calls++; return nil, nil }
			var out, stderr bytes.Buffer
			path := filepath.Join(t.TempDir(), "out")
			if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
			app := &cli.App{Writer: &out, ErrWriter: &stderr, Commands: []*cli.Command{releaseExportCmdWithPreviews(legacy, live, offline)}}
			args := append([]string{"nvkr", "export"}, tc.args...)
			if tc.name != "legacy new flag" {
				args = append(args, "--out", path)
			}
			err := app.RunContext(t.Context(), args)
			if tc.name == "format" && (err == nil || !strings.Contains(err.Error(), "--format cannot be used with --spec; the export file format comes from the spec's output.format")) {
				t.Fatalf("missing spec format guidance: %v", err)
			}
			contents, readErr := os.ReadFile(path)
			if cliErrorCode(err) != tc.code || calls != 0 || out.Len() != 0 || readErr != nil || string(contents) != "existing" {
				t.Fatalf("err=%v calls=%d output=%q file=%q read=%v", err, calls, out.String(), contents, readErr)
			}
		})
	}
}

func TestReleaseExportPreviewCLIWiring(t *testing.T) {
	for _, scope := range []string{lifecycle.ScopeAuthenticity, lifecycle.ScopeArtifactPublication} {
		t.Run(scope, func(t *testing.T) {
			var out, stderr bytes.Buffer
			calls := 0
			identity, issuer := "^distinct-builder$", "https://issuer.example.test"
			reference, cosign := "registry.example.test/release@sha256:"+strings.Repeat("a", 64), "/tools/custom-cosign"
			cosignDigest := "sha256:" + strings.Repeat("b", 64)
			minimum := lifecycle.DiskEvidenceGuestInventory
			live := func(_ context.Context, options lifecycle.ExportPreviewOptions) ([]byte, error) {
				calls++
				if options.SpecPath != "spec" || options.Reference != reference ||
					options.Policy != (lifecycle.VerificationPolicy{Lane: lifecycle.LanePipeline, Scope: scope, IdentityRegexp: identity, Issuer: issuer, MinimumDiskEvidence: minimum}) ||
					options.Consumer.CosignBinary != cosign || options.Consumer.CosignDigest != cosignDigest || !options.Consumer.DisableMetadataCache {
					t.Fatalf("options: %+v", options)
				}
				return []byte("preview\n"), nil
			}
			app := &cli.App{Writer: &out, ErrWriter: &stderr, Commands: []*cli.Command{releaseExportCmdWithPreviews(nil, live, nil)}}
			err := app.RunContext(t.Context(), []string{"nvkr", "export", "--spec", "spec", "--reference", reference, "--lane", lifecycle.LanePipeline, "--scope", scope, "--identity", identity, "--issuer", issuer, "--cosign", cosign, "--cosign-digest", cosignDigest, "--minimum-disk-evidence", string(minimum), "--no-cache"})
			if err != nil || calls != 1 || out.String() != "preview\n" || (scope == lifecycle.ScopeAuthenticity) != strings.Contains(stderr.String(), "Payload integrity") {
				t.Fatalf("err=%v calls=%d out=%q stderr=%q", err, calls, out.String(), stderr.String())
			}
		})
	}
}

func TestReleaseExportPreviewCLIUnavailableScopes(t *testing.T) {
	for _, tc := range []struct{ lane, scope string }{
		{lifecycle.LanePipeline, lifecycle.ScopeRelease},
		{lifecycle.LaneQualified, lifecycle.ScopeRelease},
	} {
		t.Run(tc.lane, func(t *testing.T) {
			var out, stderr bytes.Buffer
			path := filepath.Join(t.TempDir(), "output")
			if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
			app := newApp()
			app.Writer, app.ErrWriter = &out, &stderr
			err := app.RunContext(t.Context(), []string{"nvkr", "release", "export", "--spec", "/must-not-open", "--reference", "unopened", "--lane", tc.lane, "--scope", tc.scope, "--identity", "^builder$", "--issuer", "issuer", "--out", path})
			raw, readErr := os.ReadFile(path)
			if cliErrorCode(err) != e.CodeEngineCapability || out.Len() != 0 || readErr != nil || string(raw) != "existing" {
				t.Fatalf("err=%v stdout=%q file=%q read=%v", err, out.String(), raw, readErr)
			}
		})
	}
}

func TestReleaseExportLegacyMissingReference(t *testing.T) {
	app := newApp()
	var out, stderr bytes.Buffer
	app.Writer, app.ErrWriter = &out, &stderr
	err := app.RunContext(t.Context(), []string{"nvkr", "release", "export"})
	if cliErrorCode(err) != e.CodeUsage || !strings.Contains(err.Error(), "required flags missing: --reference") || out.Len() != 0 {
		t.Fatalf("err=%v stdout=%q", err, out.String())
	}
	if e.ExitCode(err) != 2 {
		t.Fatalf("exit=%d", e.ExitCode(err))
	}
}

func TestReleaseExportPreviewNoticeFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"offline", []string{"--spec", "spec", "--dry-run", "--description", "description"}},
		{"live authenticity", []string{"--spec", "spec", "--reference", "ref", "--lane", lifecycle.LanePipeline, "--scope", lifecycle.ScopeAuthenticity}},
	} {
		for _, fileOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/file=%t", tc.name, fileOutput), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "output")
				if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
					t.Fatal(err)
				}
				calls := 0
				live := func(context.Context, lifecycle.ExportPreviewOptions) ([]byte, error) {
					calls++
					return []byte("preview"), nil
				}
				offline := func(context.Context, string, string, string) ([]byte, error) { calls++; return []byte("preview"), nil }
				var out bytes.Buffer
				app := &cli.App{Writer: &out, ErrWriter: failingRunWriter{err: io.ErrClosedPipe}, Commands: []*cli.Command{releaseExportCmdWithPreviews(nil, live, offline)}}
				args := append([]string{"nvkr", "export"}, tc.args...)
				if fileOutput {
					args = append(args, "--out", path)
				}
				err := app.RunContext(t.Context(), args)
				contents, readErr := os.ReadFile(path)
				if cliErrorCode(err) != e.CodeUnavailable || !errors.Is(err, io.ErrClosedPipe) || !strings.Contains(err.Error(), "writing release export notice") || calls != 1 || out.Len() != 0 || readErr != nil || string(contents) != "existing" {
					t.Fatalf("err=%v calls=%d stdout=%q file=%q read=%v", err, calls, out.String(), contents, readErr)
				}
			})
		}
	}
}

func TestReleaseExportCLIAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code e.Code
	}{
		{"consumer format", []string{"--format", "nvke-release"}, e.CodeUsage},
		{"timeout", []string{"--timeout", "0s"}, e.CodeUsage},
		{"negative timeout", []string{"--timeout", "-1s"}, e.CodeUsage},
		{"platform selection", []string{"--platform", "linux/amd64"}, e.CodeUsage},
		{"plan", []string{"--plan", "/must-not-open"}, e.CodeUsage},
		{"mapping", []string{"--mapping", "/must-not-open"}, e.CodeUsage},
		{"unpublished workspace", []string{"--workspace", "/must-not-open"}, e.CodeUsage},
		{"output selection", []string{"--output", "controller"}, e.CodeUsage},
		{"local registry options", []string{"--anonymous"}, e.CodeUsage},
		{"positional argument", []string{"unexpected"}, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			app := newApp()
			app.Writer = &out
			args := []string{"nvkr", "release", "export", "--reference", "registry.example.test/releases@sha256:" + strings.Repeat("a", 64), "--layout", "/must-not-open"}
			err := app.RunContext(t.Context(), append(args, tc.args...))
			if cliErrorCode(err) != tc.code || out.Len() != 0 {
				t.Fatalf("invalid export options reached inspection or returned a description: %v, %q", err, out.String())
			}
		})
	}
}

func TestReleaseExportCLIReferenceOnlyAdmission(t *testing.T) {
	for _, reference := range []string{"", "registry.example.test/releases:latest", "registry.example.test/releases@sha256:bad"} {
		t.Run(reference, func(t *testing.T) {
			var out bytes.Buffer
			app := newApp()
			app.Writer = &out
			err := app.RunContext(t.Context(), []string{"nvkr", "release", "export", "--reference", reference})
			if cliErrorCode(err) != e.CodeUnverifiedRef || out.Len() != 0 {
				t.Fatalf("reference-only export should reach immutable-reference admission without other required flags: %v, %q", err, out.String())
			}
		})
	}
}

func TestReleaseExportCLIMatchesCompleteBrowseJSON(t *testing.T) {
	fixture := releaseBrowsePayloadFixture(t, "arm64")
	inspection, err := delivery.Inspect(t.Context(), fixture.layout)
	if err != nil {
		t.Fatal(err)
	}
	reference := "registry.example.test/product/releases@" + inspection.RootDigest
	var exported []byte
	for _, command := range []string{"export", "browse"} {
		var out bytes.Buffer
		app := newApp()
		app.Writer = &out
		args := []string{"nvkr", "release", command, "--reference", reference, "--layout", fixture.layout}
		if command == "browse" {
			args = append(args, "--format", "json")
		}
		if err := app.RunContext(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		var document struct {
			SchemaVersion string `json:"schemaVersion"`
			TotalOutputs  int    `json:"totalOutputs"`
			Outputs       []struct {
				Name string `json:"name"`
			} `json:"outputs"`
		}
		if err := json.Unmarshal(out.Bytes(), &document); err != nil {
			t.Fatal(err)
		}
		if document.SchemaVersion != "nvkr.dev/release-description/v1" || document.TotalOutputs != 2 || len(document.Outputs) != 2 ||
			document.Outputs[0].Name != "node-image" || document.Outputs[1].Name != "tools" {
			t.Fatalf("%s omitted non-NVKE outputs or versioned schema: %s", command, out.String())
		}
		if command == "export" {
			exported = bytes.Clone(out.Bytes())
		} else if !bytes.Equal(exported, out.Bytes()) {
			t.Fatal("export and unfiltered JSON browsing disagree on the release description")
		}
	}
}

func TestReleaseExportPresentationPreservesSingleOperationAndWireBytes(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	description := releaseview.Description{SchemaVersion: releaseview.DescriptionSchemaVersion,
		Reference: "private-transport-sentinel", RootDigest: digest, TotalOutputs: 2,
		Metadata: releaseview.Metadata{InvocationID: "private-invocation-sentinel"},
		Outputs: []releaseview.Output{
			{Name: "aggregate", Kind: "container-image", Digest: digest, Reference: "private-artifact-reference-sentinel", ImageIndex: &releaseview.ImageIndex{
				RequiredPlatforms: []string{"linux/amd64", "linux/arm64"}, Children: []releaseview.ImageIndexChild{{Platform: "linux/amd64", ManifestDigest: digest}, {Platform: "linux/arm64", ManifestDigest: digest}}}},
			{Name: "tools", Kind: "executable", Digest: digest, OS: "linux", Arch: "arm64"},
		},
		Evidence: []releaseview.Evidence{{Name: "inventory", Reference: "private-evidence-reference-sentinel", Binding: releaseview.EvidenceBinding{Outputs: []string{"aggregate"}, Platform: "linux/arm64"}}},
	}
	raw, err := json.MarshalIndent(description, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	for _, mode := range []string{"default", "plain", "auto JSON", "tui"} {
		t.Run(mode, func(t *testing.T) {
			calls, shows := 0, 0
			operation := func(_ context.Context, reference string, options lifecycle.InspectionOptions) ([]byte, error) {
				calls++
				if reference != "registry.example.test/releases@"+digest || options.Timeout != 23*time.Second || options.LayoutPath != "private-layout-sentinel" {
					t.Fatalf("export inputs changed: %s %+v", reference, options)
				}
				return raw, nil
			}
			services := runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(_ context.Context, options runpresenter.Options, source runSnapshotSource, work func(context.Context) error) runpresenter.Result {
				shows++
				if calls != 1 || options.Live || work != nil {
					t.Fatal("export browser owns or repeats work")
				}
				snapshot := source.Snapshot()
				assertReleasePresentationSafe(t, snapshot)
				if snapshot.Status != "complete" || !strings.Contains(snapshot.Note, "payloads, signatures and policy were not verified") || len(snapshot.Items) != 3 {
					t.Fatalf("export membership or scope changed: %+v", snapshot)
				}
				for _, item := range snapshot.Items {
					if item.ID == "output/aggregate" {
						platforms, children := []string{}, []string{}
						for _, field := range item.Fields {
							if field.Label == "Required platform" {
								platforms = append(platforms, field.Value)
							}
							if field.Label == "Child platform" {
								children = append(children, field.Value)
							}
						}
						if !slices.Equal(platforms, []string{"linux/amd64", "linux/arm64"}) || !slices.Equal(children, platforms) || !slices.Equal(item.Dependencies, []string{"evidence/inventory"}) {
							t.Fatalf("aggregate platform membership or drill-down changed: %+v", item)
						}
					}
					if item.ID == "evidence/inventory" && !slices.Equal(item.Dependencies, []string{"output/aggregate"}) {
						t.Fatal("evidence linked an unbound sibling")
					}
				}
				return runpresenter.Result{}
			}}
			var out bytes.Buffer
			app := &cli.App{Writer: &out, Commands: []*cli.Command{{Name: "release", Subcommands: []*cli.Command{releaseExportCmdWithOperation(operation)}}}, Metadata: map[string]interface{}{commandPresentationServicesKey: services}}
			args := []string{"nvkr", "release", "export", "--reference", "registry.example.test/releases@" + digest, "--layout", "private-layout-sentinel", "--timeout", "23s"}
			switch mode {
			case "plain":
				args = append(args, "--ui=plain")
			case "auto JSON":
				args = append(args, "--ui=auto", "--format=json")
			case "tui":
				args = append(args, "--ui=tui")
			}
			if err := app.RunContext(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || mode == "tui" && (shows != 1 || out.Len() != 0) || mode != "tui" && (shows != 0 || !bytes.Equal(out.Bytes(), raw)) {
				t.Fatalf("export operation count or exact output contract changed: calls=%d shows=%d stdout=%q", calls, shows, out.String())
			}
		})
	}
}

func TestReleaseExportPresentationKeepsOwningFailure(t *testing.T) {
	for _, mode := range []string{"tui", "plain"} {
		t.Run(mode, func(t *testing.T) {
			ownerErr := e.New(e.CodeTimeout, "private-owner-error-sentinel")
			shows := 0
			operation := func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error) { return nil, ownerErr }
			services := runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(ctx context.Context, _ runpresenter.Options, source runSnapshotSource, work func(context.Context) error) runpresenter.Result {
				shows++
				var workErr error
				if work != nil {
					workErr = work(ctx)
				}
				snapshot := source.Snapshot()
				assertReleasePresentationSafe(t, snapshot)
				if snapshot.FailureCode != string(e.CodeTimeout) || len(snapshot.Items) != 0 {
					t.Fatal("failed export invented membership or changed code")
				}
				return runpresenter.Result{WorkErr: workErr}
			}}
			var out bytes.Buffer
			app := &cli.App{Writer: &out, Commands: []*cli.Command{{Name: "release", Subcommands: []*cli.Command{releaseExportCmdWithOperation(operation)}}}, Metadata: map[string]interface{}{commandPresentationServicesKey: services}}
			err := app.RunContext(t.Context(), []string{"nvkr", "release", "export", "--reference", "unopened", "--ui=" + mode})
			if !errors.Is(err, ownerErr) || cliErrorCode(err) != e.CodeTimeout || out.Len() != 0 || mode == "tui" && shows != 1 || mode == "plain" && shows != 0 {
				t.Fatalf("owner error changed: %v shows=%d stdout=%q", err, shows, out.String())
			}
		})
	}
}

func TestReleaseExportPresentationAdmissionBeforeOperation(t *testing.T) {
	for _, test := range []struct {
		name     string
		flags    []string
		eligible bool
	}{
		{"unknown UI", []string{"--ui=unknown"}, true},
		{"redirected TUI", []string{"--ui=tui"}, false},
		{"explicit JSON", []string{"--ui=tui", "--format=json"}, true},
		{"invalid format", []string{"--ui=tui", "--format=yaml"}, true},
		{"invalid timeout", []string{"--ui=tui", "--timeout=0s"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			operation := func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error) {
				t.Fatal("rejected presentation started export")
				return nil, nil
			}
			services := runPresentationServices{eligible: func(io.Writer) bool { return test.eligible }, show: func(context.Context, runpresenter.Options, runSnapshotSource, func(context.Context) error) runpresenter.Result {
				t.Fatal("rejected presentation opened a browser")
				return runpresenter.Result{}
			}}
			var out bytes.Buffer
			app := &cli.App{Writer: &out, Commands: []*cli.Command{{Name: "release", Subcommands: []*cli.Command{releaseExportCmdWithOperation(operation)}}}, Metadata: map[string]interface{}{commandPresentationServicesKey: services}}
			args := append([]string{"nvkr", "release", "export", "--reference", "unopened"}, test.flags...)
			if err := app.RunContext(t.Context(), args); cliErrorCode(err) != e.CodeUsage || out.Len() != 0 {
				t.Fatalf("rejected presentation changed code/output: %v %q", err, out.String())
			}
		})
	}
}

func TestReleaseExportPlainWritePreservesExistingContract(t *testing.T) {
	for _, short := range []bool{false, true} {
		t.Run(map[bool]string{false: "write error", true: "short write"}[short], func(t *testing.T) {
			operation := func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error) {
				return []byte("description\n"), nil
			}
			app := &cli.App{Writer: failingRunWriter{err: io.ErrClosedPipe, short: short}, Commands: []*cli.Command{{Name: "release", Subcommands: []*cli.Command{releaseExportCmdWithOperation(operation)}}}}
			err := app.RunContext(t.Context(), []string{"nvkr", "release", "export", "--reference", "unopened", "--ui=plain"})
			if short {
				if err != nil {
					t.Fatal("plain export changed its existing short-write behavior", err)
				}
			} else if cliErrorCode(err) != e.CodeUnavailable || !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("plain write lost original code or cause: %v", err)
			}
		})
	}
}

func TestReleaseExportTUIRejectsDescriptionSchemaDrift(t *testing.T) {
	for _, raw := range []string{
		`{"schemaVersion":"nvkr.dev/release-description/v1","private-unknown-field":"secret"}`,
		`{"schemaVersion":"first","schemaVersion":"second"}`,
		`{} {}`,
		`{"outputs":"private-type-error"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			calls, shows := 0, 0
			operation := func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error) {
				calls++
				return []byte(raw), nil
			}
			services := runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(ctx context.Context, _ runpresenter.Options, source runSnapshotSource, work func(context.Context) error) runpresenter.Result {
				shows++
				var workErr error
				if work != nil {
					workErr = work(ctx)
				}
				if source.Snapshot().FailureCode != string(e.CodeInternal) || len(source.Snapshot().Items) != 0 {
					t.Error("invalid description invented result membership")
				}
				return runpresenter.Result{WorkErr: workErr}
			}}
			var out bytes.Buffer
			app := &cli.App{Writer: &out, Commands: []*cli.Command{{Name: "release", Subcommands: []*cli.Command{releaseExportCmdWithOperation(operation)}}}, Metadata: map[string]interface{}{commandPresentationServicesKey: services}}
			err := app.RunContext(t.Context(), []string{"nvkr", "release", "export", "--reference", "unopened", "--ui=tui"})
			if cliErrorCode(err) != e.CodeInternal || calls != 1 || shows != 1 || out.Len() != 0 || strings.Contains(err.Error(), "private-") {
				t.Fatalf("schema drift was ignored, leaked, or repeated the owner: %v", err)
			}
		})
	}
}

func TestReleaseExportAICRInventory(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	description := releaseview.Description{Outputs: []releaseview.Output{{Name: "image", Kind: "oci", Reference: "registry.example.test/image@" + digest, Digest: digest, OS: "linux", Arch: "amd64"}}}
	raw, err := json.Marshal(description)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := releaseview.ArtifactInventory(description)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	command := releaseExportCmdWithOperation(func(_ context.Context, reference string, _ lifecycle.InspectionOptions) ([]byte, error) {
		calls++
		if reference != "registry.example.test/releases@"+digest {
			t.Fatal(reference)
		}
		return raw, nil
	})
	var out bytes.Buffer
	app := &cli.App{Commands: []*cli.Command{command}, Writer: &out}
	if err := app.RunContext(t.Context(), []string{"nvkr", "export", "--reference", "registry.example.test/releases@" + digest, "--format", "aicr-inventory"}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !bytes.Equal(out.Bytes(), expected) {
		t.Fatalf("calls=%d output=%s", calls, out.String())
	}
}

func TestReleaseExportAICRSelection(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	description := releaseview.Description{Outputs: []releaseview.Output{
		{Name: "image", Kind: "oci", Reference: "registry.example.test/image@" + digest, Digest: digest, OS: "linux", Arch: "amd64"},
		{Name: "other", Kind: "oci", Reference: "registry.example.test/other@" + digest, Digest: digest, OS: "linux", Arch: "arm64"},
	}}
	raw, err := json.Marshal(description)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		args, want []string
		code       e.Code
	}{
		{"single", []string{"--output", "other"}, []string{"other"}, ""},
		{"repeated flag", []string{"--output", "other", "--output", "image"}, []string{"image", "other"}, ""},
		{"comma separated", []string{"--output", "other,image"}, []string{"image", "other"}, ""},
		{"duplicate flag", []string{"--output", "image", "--output", "image"}, []string{"image"}, ""},
		{"unknown", []string{"--output", "missing"}, nil, e.CodeUsage},
		{"empty", []string{"--output", ""}, nil, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			calls := 0
			command := releaseExportCmdWithOperation(func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error) { calls++; return raw, nil })
			app := &cli.App{Commands: []*cli.Command{command}, Writer: &out}
			args := []string{"nvkr", "export", "--reference", "registry.example.test/releases@" + digest, "--format", "aicr-inventory"}
			err := app.RunContext(t.Context(), append(args, tc.args...))
			if tc.code != "" {
				if cliErrorCode(err) != tc.code || out.Len() != 0 {
					t.Fatalf("output=%s err=%v", out.String(), err)
				}
				if tc.name == "unknown" && !strings.Contains(err.Error(), "missing") {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var inventory struct{ Artifacts []struct{ Name string } }
			if err := json.Unmarshal(out.Bytes(), &inventory); err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, item := range inventory.Artifacts {
				names = append(names, item.Name)
			}
			if calls != 1 || !slices.Equal(names, tc.want) {
				t.Fatalf("calls=%d names=%v", calls, names)
			}
		})
	}
}

func TestReleaseExportRejectsJSONSelectionBeforeInspection(t *testing.T) {
	for _, format := range []string{"", "json"} {
		t.Run("format="+format, func(t *testing.T) {
			var out bytes.Buffer
			calls := 0
			command := releaseExportCmdWithOperation(func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error) { calls++; return nil, nil })
			app := &cli.App{Commands: []*cli.Command{command}, Writer: &out}
			args := []string{"nvkr", "export", "--reference", "unopened", "--output", "image"}
			if format != "" {
				args = append(args, "--format", format)
			}
			err := app.RunContext(t.Context(), args)
			if cliErrorCode(err) != e.CodeUsage || out.Len() != 0 || calls != 0 {
				t.Fatalf("calls=%d output=%s err=%v", calls, out.String(), err)
			}
		})
	}
}
