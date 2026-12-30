// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Command quicke2e exercises the public CLI with the maintained hello input.
// Its qualification is an unsigned diagnostic, never release authority.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/containerruntime"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Same multi-platform pin as the maintained Tekton kind registry.
const registryImage = "docker.io/library/registry:3.0.0@sha256:6c5666b861f3505b116bb9aa9b25175e71210414bd010d92035ff64018f9457e"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, deadline := context.WithTimeout(ctx, 12*time.Minute)
	defer deadline()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, e.Wrap(e.CodeBuildFailed, err, "quick E2E failed"))
		os.Exit(1)
	}
}

func run(ctx context.Context) (resultErr error) {
	boot := len(os.Args) == 2 && os.Args[1] == localBootMode
	profile := boot || len(os.Args) == 2 && os.Args[1] == localPublicationMode
	if len(os.Args) != 1 && !profile {
		return fmt.Errorf("quicke2e accepts no arguments, %q or %q; use CONTAINER_RUNTIME to select the engine", localPublicationMode, localBootMode)
	}
	// The profile signs with the linux/amd64 pinned cosign on Linux only (ADR-18 §8).
	if profile && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
		return fmt.Errorf("the local publication profile requires Linux AMD64, the pinned cosign platform")
	}
	started := time.Now()
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" && runtime.GOARCH != "amd64" {
		return fmt.Errorf("quick E2E requires Linux/macOS AMD64 or ARM64")
	}
	// The shared owner admits the executable. run local also checks that its
	// dialect agrees with the scratch Environment through containerruntime.Select.
	engine := containerruntime.Default(os.Getenv("CONTAINER_RUNTIME"))
	if err := containerruntime.Validate(engine); err != nil {
		return err
	}
	input, err := definition.LoadDefinition(ctx, filepath.Join(root, "demos/hello/definition.yaml"))
	if err != nil {
		return err
	}
	environment, err := definition.LoadEnvironment(ctx, filepath.Join(root, "demos/hello/environment.yaml"))
	if err != nil {
		return err
	}
	if len(input.Outputs) != 1 || input.Outputs[0].Name != "hello" {
		return fmt.Errorf("quick E2E requires the maintained single hello output")
	}
	parent := filepath.Join(root, ".nvkr")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, "e2e-quick-")
	if err != nil {
		return err
	}
	fmt.Printf("Quick E2E workspace: %s\n", work)
	r := &runner{root: root, work: work, engine: engine, nvkr: filepath.Join(root, "bin/nvkr"), env: cleanEnvironment()}
	if boot {
		// Only the test-only nvkrbootmock build contains the mock disk producer.
		r.nvkr = filepath.Join(root, "bin/nvkr-bootmock")
	}
	if err := os.Mkdir(filepath.Join(work, "logs"), 0o755); err != nil {
		return err
	}
	defer func() {
		fmt.Printf("Quick E2E elapsed: %s; retained workspace: %s\n", time.Since(started).Round(time.Second), work)
	}()
	if _, err := r.command(ctx, root, "runtime", engine, "info"); err != nil {
		return err
	}
	// --rm removes only this owned container after stop, including failed runs.
	registry := "nvkr-" + filepath.Base(work)
	registryID := filepath.Join(work, "registry.cid")
	defer func() {
		resultErr = errors.Join(resultErr, r.cleanupContainer(registryID, "stop-registry", true))
	}()
	if _, err := r.command(ctx, work, "start-registry", engine, "run", "--detach", "--rm", "--name", registry,
		"--cidfile", registryID, "--publish", "127.0.0.1::5000", registryImage); err != nil {
		return err
	}
	port, err := r.command(ctx, work, "registry-port", engine, "port", registry, "5000/tcp")
	if err != nil {
		return err
	}
	endpoint := strings.TrimSpace(string(port))
	if !strings.HasPrefix(endpoint, "127.0.0.1:") || strings.ContainsAny(endpoint, "\r\n") {
		return fmt.Errorf("registry did not bind exactly one host loopback endpoint: %q", endpoint)
	}
	if err := waitRegistry(ctx, endpoint); err != nil {
		return err
	}
	platform := "linux/" + runtime.GOARCH
	input.Outputs[0].Platform = platform
	// The hello output keeps its own tiny catalog. The maintained base supplies
	// the existing immutable GitHub action pins needed by generation.
	helloCatalog := input.Catalog
	input.Outputs[0].Catalog = &helloCatalog
	input.Catalog.Base = filepath.Join(root, "inputs/catalogs/nvke")
	environment.UtilityPlatform = platform
	environment.RunsOn = "ubuntu-24.04"
	if runtime.GOARCH == "arm64" {
		environment.RunsOn = "ubuntu-24.04-arm"
	}
	environment.Runtime.Runtime = filepath.Base(engine)
	environment.Publication = &definition.Publication{RepositoryPrefix: endpoint + "/quick", Anonymous: true, PlainHTTP: true}
	environment.Signing = &definition.Signing{Mode: "dry-run", Identity: "^quick-e2e-unsigned$", Issuer: definition.LocalKeyIssuer}
	var signer *localSigner
	var s3 *localS3
	if profile {
		if signer, err = r.newLocalSigner(ctx); err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, signer.close()) }()
		s3ID := filepath.Join(work, "s3.cid")
		defer func() {
			resultErr = errors.Join(resultErr, r.cleanupContainer(s3ID, "stop-s3", true))
		}()
		if s3, err = r.startLocalS3(ctx, s3ID, boot); err != nil {
			return err
		}
		signer.applyLocalPublication(r, &input, &environment, s3, boot)
	}
	if err := writeJSON(filepath.Join(work, "definition.json"), input); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(work, "environment.json"), environment); err != nil {
		return err
	}
	if err := r.source(ctx, platform); err != nil {
		return err
	}
	if boot {
		if err := r.addMockDisk(ctx); err != nil {
			return err
		}
	}
	common := []string{"--definition", "definition.json", "--environment", "environment.json"}
	plan, err := r.cli(ctx, "plan", append([]string{"run", "plan"}, append(common, "--format", "json")...)...)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, "plan.json"), plan, 0o644); err != nil {
		return err
	}
	// Render twice and require identical bytes; this does not execute the jobs
	// or establish their correctness. Every engine refuses the local profile.
	if err := os.Mkdir(filepath.Join(work, "generated"), 0o755); err != nil {
		return err
	}
	generate := append([]string{"run", "generate"}, common...)
	generate = append(generate, "--engine", "github", "--root", filepath.Join(work, "generated"))
	if _, err := r.cli(ctx, "generate", generate...); err != nil && !profile {
		return err
	} else if profile {
		// The negative proof is the profile refusal itself, not any failure.
		log, readErr := os.ReadFile(filepath.Join(work, "logs/generate.log"))
		if err == nil || readErr != nil || !strings.Contains(string(log), "NVKR-E-ENGINE-CAPABILITY") || !strings.Contains(string(log), "Environment.localPublication") {
			return fmt.Errorf("GitHub generation did not refuse the local publication profile: %v", errors.Join(err, readErr))
		}
		// The refusal leaves no partial output.
		if entries, err := os.ReadDir(filepath.Join(work, "generated")); err != nil || len(entries) != 0 {
			return fmt.Errorf("refused GitHub generation left output: %d entries, %v", len(entries), err)
		}
	}
	if !profile {
		if _, err := r.cli(ctx, "generation-check", append(generate, "--check")...); err != nil {
			return err
		}
	}
	local := append([]string{"run", "local"}, common...)
	local = append(local, "--attempt", "quick", "--publish", "--jobs", "1", "--runtime", engine, "--runner-source", root, "--go", "go", "--ui", "plain")
	execute := r
	if profile {
		execute = signer.publishing(r, s3.environment()...)
	}
	if _, err := execute.cli(ctx, "execute", local...); err != nil {
		return err
	}
	ref, err := os.ReadFile(filepath.Join(work, ".nvkr/runs/quick/publications/release.txt"))
	if err != nil {
		return err
	}
	reference := strings.TrimSpace(string(ref))
	if !strings.HasPrefix(reference, endpoint+"/quick/releases@sha256:") {
		return fmt.Errorf("unexpected publication reference %q", reference)
	}
	if profile {
		if err := signer.verifyLocalPublication(ctx, work, reference); err != nil {
			return err
		}
	}
	if _, err := r.cli(ctx, "pull", "publish", "pull", "--ref", reference, "--out", "readback", "--plain-http", "--anonymous"); err != nil {
		return err
	}
	if _, err := r.cli(ctx, "inspect", "publish", "inspect", "--layout", "readback"); err != nil {
		return err
	}
	if _, err := r.cli(ctx, "extract", "publish", "extract", "--layout", "readback", "--bundle", "hello", "--out", "extracted"); err != nil {
		return err
	}
	// The record checks describe the single-output hello Run; boot mode adds the mock disk.
	if !boot {
		if err := qualifyBindings(ctx, work, reference, signer); err != nil {
			return err
		}
	}
	if profile {
		if err := signer.verifyLocalObjectPublication(ctx, work, reference, s3); err != nil {
			return err
		}
	}
	if boot {
		if err := signer.verifyLocalBootSelection(ctx, work, reference, s3); err != nil {
			return err
		}
	}
	// Extraction stages a private 0700 directory. The isolated non-root smoke
	// user needs traversal permission on Linux, including rootless engines.
	if err := os.Chmod(filepath.Join(work, "extracted"), 0o755); err != nil {
		return err
	}
	// Execute only the recovered payload, offline with a read-only filesystem.
	if err := r.smoke(ctx, platform, environment.UtilityContainer); err != nil {
		return err
	}
	if !boot {
		if err := rejectChangedPredicate(ctx, work, reference, signer); err != nil {
			return err
		}
	}
	report := fmt.Sprintf("PASS: unsigned quick artifact qualification\nplatform: %s\nruntime: %s\nreference: %s\nelapsed: %s\ncomplete Run and Plan, exact SBOM/publication/predicate input bindings, registry read-back, isolated greeting: pass\nnegative proof: harness rejected wrong-Plan predicate with matching byte hash; originals restored and rechecked\nNo signatures, real attestations, generated-job needs, carrier transport or saved compiler inputs were verified.\n", platform, engine, reference, time.Since(started).Round(time.Second))
	if profile {
		report = fmt.Sprintf("PASS: local publication profile, ephemeral key (unqualified-local-execution)\nplatform: %s\nruntime: %s\nreference: %s\nelapsed: %s\nreal cosign key signature and provenance attestation verified by the artifact-publication consumer in the local execution lane; full-mirror copy to a throwaway loopback S3 over TLS with a run-time CA and identity, restored and verified from S3 alone in the local lane; registry read-back and isolated greeting: pass\nnegative proof: the pipeline-attested lane refused the local key policy for the registry and S3 copies, a different local key verified neither, an unsigned GET of a full-mirror S3 object was refused (HTTP 403), and GitHub generation refused the profile\nLocal publications are disposable interoperability evidence, never release, qualification or provider acceptance.\n", platform, engine, reference, time.Since(started).Round(time.Second))
	}
	if boot {
		report = fmt.Sprintf("PASS: local publication profile with selective boot, ephemeral key (unqualified-local-execution)\nplatform: %s\nruntime: %s\nreference: %s\nelapsed: %s\nper-output publication of hello (imager) and a TEST-ONLY MOCK disk (a synthetic QCOW2 header from the nvkrbootmock build; no image was built), each signed with a real cosign key; the imager's boot binding is TEST-ONLY, synthesized from the Environment's boot selection (no producer emits one yet); full-mirror and selective boot copies to a throwaway loopback S3 over TLS; selected disk and imager verified from S3 alone in the local lane; isolated greeting: pass\nnegative proof: the pipeline-attested lane and a different local key refused the registry, full-mirror and boot copies, an unsigned GET of a full-mirror S3 object was refused (HTTP 403) while boot assets were read anonymously, and GitHub generation refused the profile\nLocal publications are disposable interoperability evidence, never release, qualification or provider acceptance.\n", platform, engine, reference, time.Since(started).Round(time.Second))
	}
	return writeReport(work, report, signer)
}

// writeReport removes the session's private key before recording a pass, so a
// cleanup failure cannot leave a passing report; the deferred close covers
// earlier exits.
func writeReport(work, report string, signer *localSigner) error {
	if signer != nil {
		if err := signer.close(); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(work, "qualification.txt"), []byte(report), 0o644); err != nil {
		return err
	}
	fmt.Print(report)
	return nil
}

func writeJSON(path string, value any) error {
	raw, err := canonical.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

func waitRegistry(ctx context.Context, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+endpoint+"/v2/", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("registry readiness: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
