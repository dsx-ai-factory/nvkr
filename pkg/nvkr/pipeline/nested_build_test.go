// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func nestedBuildNode(image string) ir.Node {
	node := sampleGraph().Nodes[0]
	node.Component, node.Platform = "qcow-imager-amd64", "linux/amd64"
	node.ID = "build-" + node.Component
	node.BuilderType, node.OutputType = ir.BuilderBuildKit, "host-package"
	node.Network, node.Toolchain = ir.NetworkDefault, image
	node.SourceReadOnly, node.WriteDir = true, "out"
	node.BuildKitProfile, node.BuildKitProfileGrant = execution.RootlessNestedBuildProfile, execution.RootlessNestedBuildProfile
	return node
}

func TestNestedBuildAdmission(t *testing.T) {
	for _, scenario := range []string{"allowed", "allowed arm64", "undeclared", "unmatched grant", "not allowed", "unknown policy",
		"unknown request", "unknown on both sides", "repeated policy", "podman", "OCI output", "other builder",
		"other component", "wrong architecture", "probe failure", "private credentials", "daemon override"} {
		t.Run(scenario, func(t *testing.T) {
			runtime, image, dir := imageAdmissionRuntimeFixture(t)
			node := nestedBuildNode(image)
			profiles := []string{execution.RootlessNestedBuildProfile}
			access := ImageAnonymous
			want := e.CodeEngineCapability
			switch scenario {
			case "allowed":
				want = ""
			case "allowed arm64":
				want = ""
				node.Component, node.ID, node.Platform = "qcow-imager-arm64", "build-qcow-imager-arm64", "linux/arm64"
				for i := range node.Env {
					switch node.Env[i].Name {
					case "GOARCH":
						node.Env[i].Value = "arm64"
					case "GOAMD64":
						node.Env[i] = ir.EnvVar{Name: "GOARM64", Value: "v8.0"}
					}
				}
				sort.Slice(node.Env, func(i, j int) bool { return node.Env[i].Name < node.Env[j].Name })
				for _, name := range []string{"daemon", "image"} {
					path := filepath.Join(dir, name)
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					writeNestedFixture(t, path, strings.ReplaceAll(string(raw), "amd64", "arm64"), 0o600)
				}
			case "undeclared":
				node.BuildKitProfile = ""
			case "unmatched grant":
				node.BuildKitProfileGrant = ""
			case "not allowed":
				profiles = nil
			case "unknown policy":
				profiles = []string{"other"}
			case "unknown request":
				node.BuildKitProfile, node.BuildKitProfileGrant = "other", "other"
			case "unknown on both sides":
				node.BuildKitProfile, node.BuildKitProfileGrant = "other", "other"
				profiles = []string{"other"}
			case "repeated policy":
				profiles = append(profiles, profiles[0])
			case "podman":
				raw, err := os.ReadFile(runtime)
				if err != nil {
					t.Fatal(err)
				}
				runtime = filepath.Join(dir, "podman")
				writeNestedFixture(t, runtime, string(raw), 0o755)
			case "OCI output":
				node.OutputType = "oci-image"
			case "other builder":
				node.BuilderType, node.Network = ir.BuilderOCIHermetic, ir.NetworkNone
			case "other component":
				node.Component = "other"
			case "wrong architecture":
				writeNestedFixture(t, filepath.Join(dir, "daemon"), `{"ID":"daemon-a","OSType":"linux","Architecture":"arm64"}`, 0o600)
				want = e.CodeEngineCapability
			case "probe failure":
				raw, err := os.ReadFile(runtime)
				if err != nil {
					t.Fatal(err)
				}
				// Preserve image authentication; refuse only the namespace command.
				script := strings.Replace(string(raw), "exit 0;;", "exit 1;;", 1)
				script = strings.Replace(script, "*) exit 94;;", "rm|ps) exit 0;;\n*) exit 94;;", 1)
				writeNestedFixture(t, runtime, script, 0o755)
			case "private credentials":
				access = ImageScopedReader
			case "daemon override":
				node.Env = append(node.Env, ir.EnvVar{Name: "BUILDKITD_FLAGS", Value: "--allow-insecure-entitlement security.insecure"})
				sort.Slice(node.Env, func(i, j int) bool { return node.Env[i].Name < node.Env[j].Name })
				want = e.CodeInvalidCatalog
			}
			receipt, err := AdmitNestedBuild(t.Context(), node, runtime, profiles, access)
			if want != "" {
				if receipt != nil || code(err) != want {
					t.Fatalf("receipt=%v err=%v; want %s", receipt, err, want)
				}
				if scenario == "daemon override" && !strings.Contains(err.Error(), `environment variable "BUILDKITD_FLAGS" is not allow-listed`) {
					t.Fatalf("daemon override refused for the wrong reason: %v", err)
				}
				raw, _ := os.ReadFile(filepath.Join(dir, "calls"))
				calls := string(raw)
				if strings.Contains(calls, "pull ") {
					t.Fatalf("refusal pulled inputs: %s", calls)
				}
				if scenario != "wrong architecture" && scenario != "probe failure" && calls != "" {
					t.Fatalf("policy refusal touched runtime: %s", calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := receipt.require(node, runtime); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			calls := string(raw)
			for _, required := range []string{"--pull=never", "--network=none", "--user 1000:1000", "sh -ec exec rootlesskit unshare -Urnm sh -ec 'mount -t tmpfs tmpfs /tmp; umount /tmp'"} {
				if !strings.Contains(calls, required) {
					t.Fatalf("probe omits %q: %s", required, calls)
				}
			}
			args := strings.Join(receipt.runtimeArgs(), " ")
			if !strings.Contains(args, "--allow-insecure-entitlement security.insecure") {
				t.Fatal("admitted inner entitlement absent")
			}
			for _, forbidden := range []string{"--privileged", "--device", "docker.sock", "--sysctl", "--mount", "security.insecure"} {
				if strings.Contains(calls, forbidden) {
					t.Fatalf("namespace probe gained %q", forbidden)
				}
			}
			for _, change := range []string{"command", "grant", "image", "runtime"} {
				changed, changedRuntime := node, runtime
				switch change {
				case "command":
					changed.Command = []string{"false"}
				case "grant":
					changed.BuildKitProfileGrant = ""
				case "image":
					changed.Toolchain = image + "other"
				case "runtime":
					changedRuntime += "other"
				}
				if code(receipt.require(changed, changedRuntime)) != e.CodeEngineCapability {
					t.Fatalf("receipt accepted changed %s", change)
				}
			}
		})
	}
}

func writeNestedFixture(t *testing.T, path, value string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
}

func TestNestedNamespaceProbeCancellation(t *testing.T) {
	for _, scenario := range []string{"canceled", "deadline", "probe deadline", "reauthentication deadline", "live failure", "canceled during cleanup"} {
		t.Run(scenario, func(t *testing.T) {
			ownDeadline := scenario == "probe deadline" || scenario == "reauthentication deadline"
			if ownDeadline {
				// Each case owns its runtime files, context and joined cleanup.
				t.Parallel()
			}
			runtime, subject, dir := imageAdmissionRuntimeFixture(t)
			script, err := os.ReadFile(runtime)
			if err != nil {
				t.Fatal(err)
			}
			probeMarker := filepath.Join(dir, "probe-started")
			reauthMarker := filepath.Join(dir, "reauthentication-started")
			cleanupMarker := filepath.Join(dir, "cleanup-started")
			cleanupRelease := filepath.Join(dir, "cleanup-release")
			command := "exec sleep 30"
			if scenario == "live failure" {
				command = "exit 1"
			}
			cleanup := "exit 0"
			if scenario == "canceled during cleanup" {
				command = "exit 17"
				cleanup = fmt.Sprintf("printf ready > %q; while [ ! -e %q ]; do sleep 0.01; done; exit 0", cleanupMarker, cleanupRelease)
			}
			// Keep image authentication intact and signal only after the probe
			// command starts, so cancellation cannot pass at an earlier boundary.
			probe := fmt.Sprintf("run) printf ready > %q; %s;;\nrm) %s;;\nps) exit 0;;\ncreate)", probeMarker, command, cleanup)
			probeScript := strings.Replace(string(script), "run|create)", probe, 1)
			writeNestedFixture(t, runtime, probeScript, 0o755)
			image, err := PrepareContainerImage(t.Context(), runtime, subject, "linux/amd64", ImageAnonymous)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "reauthentication deadline" {
				// Preparation succeeded; block only the later image reauthentication.
				block := fmt.Sprintf("image) printf ready > %q; exec sleep 30;", reauthMarker)
				writeNestedFixture(t, runtime, strings.Replace(probeScript, "image)", block, 1), 0o755)
			}
			// Only the caller deadline case waits out this budget. The probe's
			// own deadline must expire while its caller is still live.
			budget := 10 * time.Second
			if scenario == "deadline" {
				budget = 2 * time.Second
			}
			if ownDeadline {
				budget = 30 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			done := make(chan struct{})
			var probeErr error
			go func() {
				defer close(done)
				if ownDeadline {
					// Leave ample startup margin while keeping the parent live.
					probeErr = probeNestedNamespacesWithTimeout(ctx, runtime, image, 10*time.Second)
					return
				}
				probeErr = probeNestedNamespaces(ctx, runtime, image)
			}()
			t.Cleanup(func() {
				// Release independently bounded cleanup even after an assertion fails.
				if err := os.WriteFile(cleanupRelease, nil, 0o600); err != nil {
					t.Error(err)
				}
				cancel()
				<-done
			})
			marker := probeMarker
			if scenario == "canceled during cleanup" {
				marker = cleanupMarker
			}
			if scenario == "reauthentication deadline" {
				marker = reauthMarker
			}
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
		waitForProbe:
			for {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				select {
				case <-done:
					if _, err := os.Stat(marker); err != nil {
						t.Fatalf("probe completed before reaching %s: %v", filepath.Base(marker), probeErr)
					}
					break waitForProbe
				case <-ctx.Done():
					t.Fatalf("probe did not reach %s before the test deadline", filepath.Base(marker))
				case <-ticker.C:
				}
			}
			if scenario == "canceled" {
				cancel()
			}
			if scenario == "canceled during cleanup" {
				if _, err := os.Stat(probeMarker); err != nil {
					t.Fatalf("cleanup started without the namespace command: %v", err)
				}
				cancel()
				writeNestedFixture(t, cleanupRelease, "", 0o600)
			}
			<-done
			if scenario == "live failure" {
				if ctx.Err() != nil || code(probeErr) != e.CodeEngineCapability {
					t.Fatalf("live probe refusal = %v, context = %v", probeErr, ctx.Err())
				}
				return
			}
			if scenario == "canceled during cleanup" {
				var exit *exec.ExitError
				if !errors.Is(ctx.Err(), context.Canceled) || code(probeErr) != e.CodeEngineCapability ||
					errors.Is(probeErr, context.Canceled) || !errors.As(probeErr, &exit) || exit.ExitCode() != 17 {
					t.Fatalf("cleanup cancellation replaced the probe failure: %v; context = %v", probeErr, ctx.Err())
				}
				return
			}
			if scenario == "reauthentication deadline" {
				if _, err := os.Stat(probeMarker); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("reauthentication deadline reached the namespace command: %v", err)
				}
			}
			cause := ctx.Err()
			if ownDeadline {
				if cause != nil {
					t.Fatalf("caller expired before the probe's independent deadline: %v", cause)
				}
				cause = ErrCommandTimedOut
			}
			if code(probeErr) != e.CodeTimeout || e.ExitCode(probeErr) != 31 || !errors.Is(probeErr, cause) {
				t.Fatalf("probe lost timeout classification or cause: %v; context = %v", probeErr, ctx.Err())
			}
			if scenario == "deadline" && errors.Is(probeErr, ErrCommandTimedOut) {
				t.Fatalf("caller deadline misclassified as probe timeout: %v", probeErr)
			}
			if !strings.Contains(probeErr.Error(), "nested-build namespace probe canceled") {
				t.Fatalf("timeout diagnostic lost the probe name: %v", probeErr)
			}
		})
	}
}

func TestNestedBuildCannotLaunchWithoutReceipt(t *testing.T) {
	node := nestedBuildNode("example.invalid/buildkit@sha256:" + strings.Repeat("a", 64))
	for _, receipt := range []*NestedBuildAdmission{nil, {}} {
		_, err := (Local{}).ExecNode(node, RunOptions{Ctx: t.Context(), Runtime: "docker", Launch: true, DryRun: true, NestedBuild: receipt})
		if code(err) != e.CodeEngineCapability {
			t.Fatalf("unissued receipt admitted: %v", err)
		}
	}
	node.BuildKitProfile, node.BuildKitProfileGrant, node.OutputType = "", "", "oci-image"
	_, err := (Local{}).ExecNode(node, RunOptions{Ctx: t.Context(), Runtime: "docker", Launch: true, DryRun: true, NestedBuild: &NestedBuildAdmission{}})
	if code(err) != e.CodeEngineCapability {
		t.Fatalf("undeclared receipt admitted: %v", err)
	}
}

func TestProducedRuntimeFetchRejectsNestedBuildReceiptBeforeImageAcquisition(t *testing.T) {
	node := testFetchNode("fetch-source", "https://example.invalid/source.git", strings.Repeat("a", 40), strings.Repeat("b", 40), "source", "", "")
	node.ProducedToolchain = &ir.ProducedToolchain{BuildDigest: "sha256:" + strings.Repeat("c", 64), Component: "runtime"}
	node.ToolchainPlatform, node.VendorCmd = "linux/amd64", []string{"must-not-run"}
	var err error
	node.VendorSpecDigest, err = ir.FetchVendorSpecIdentity(node)
	if err != nil {
		t.Fatal(err)
	}
	if err := node.Validate(); err != nil {
		t.Fatal(err)
	}
	// No image capability is supplied: the unrelated receipt must be refused
	// before image acquisition, not hidden by its missing-capability error.
	result, err := (Local{}).ExecNode(node, RunOptions{
		Ctx: t.Context(), Runtime: "docker", Launch: true, NestedBuild: &NestedBuildAdmission{},
	})
	if result != nil || code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "undeclared nested-build admission") {
		t.Fatalf("undeclared receipt refusal = %+v, %v", result, err)
	}
}

func TestNestedBuildTransportReauthenticatesService(t *testing.T) {
	runtime, image, dir := imageAdmissionRuntimeFixture(t)
	node := nestedBuildNode(image)
	receipt, err := AdmitNestedBuild(t.Context(), node, runtime, []string{execution.RootlessNestedBuildProfile}, ImageAnonymous)
	if err != nil {
		t.Fatal(err)
	}
	transport := buildKitCommandRuntime{opts: RunOptions{Runtime: runtime, NestedBuild: receipt}}
	if err := transport.Run(t.Context(), nil, io.Discard, io.Discard, "create", image, "true"); err != nil {
		t.Fatal(err)
	}
	writeNestedFixture(t, filepath.Join(dir, "daemon"), `{"ID":"changed-daemon","OSType":"linux","Architecture":"amd64"}`, 0o600)
	if code(transport.Run(t.Context(), nil, io.Discard, io.Discard, "create", image, "true")) != e.CodePreflightFailed {
		t.Fatal("transport accepted a changed runtime")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), "create --pull=never") != 1 {
		t.Fatalf("preparation bypassed admission: %s", raw)
	}
}
