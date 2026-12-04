// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"sigs.k8s.io/yaml"
)

// localPublicationMode selects the ADR-18 §8 local publication profile: the
// hello output is signed with a fresh ephemeral key and verified in the local
// execution lane. It is interoperability evidence only, never release authority.
const localPublicationMode = "local-publication"

// localBootMode adds per-output publication and, with the test-only mock disk
// producer, selective boot publication to the local publication profile.
const localBootMode = "local-boot"

// localSigner is one harness session's ephemeral key and the pinned cosign that
// made it. The private half stays in the 0700 workspace and never enters inputs.
type localSigner struct {
	cosign, cosignDigest, privateKey, publicKey string
	// otherKey is an unrelated public key that must never verify.
	otherKey string
}

// newLocalSigner downloads the catalog's pinned cosign, checks its digest and
// generates an unencrypted key pair, which the profile's signer reads with an
// empty COSIGN_PASSWORD.
func (r *runner) newLocalSigner(ctx context.Context) (*localSigner, error) {
	var lock struct {
		Pins map[string]struct {
			Tool struct {
				URL           string `json:"url"`
				ArchiveDigest string `json:"archiveDigest"`
				Platform      string `json:"platform"`
			} `json:"tool"`
		} `json:"pins"`
	}
	raw, err := os.ReadFile(filepath.Join(r.root, "inputs/catalogs/nvke/pins.lock.yaml"))
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(raw, &lock); err != nil {
		return nil, err
	}
	tool := lock.Pins["cosign-module-tags"].Tool
	if tool.Platform != "linux/amd64" || !strings.HasPrefix(tool.URL, "https://github.com/sigstore/cosign/releases/download/") {
		return nil, fmt.Errorf("pinned cosign is not the expected linux/amd64 release asset")
	}
	directory := filepath.Join(r.work, "signer")
	if err := os.Mkdir(directory, 0o700); err != nil {
		return nil, err
	}
	cosign := filepath.Join(directory, "cosign")
	if err := download(ctx, tool.URL, tool.ArchiveDigest, cosign); err != nil {
		return nil, err
	}
	env := append(append([]string(nil), r.env...), "COSIGN_PASSWORD=")
	keys := &runner{root: r.root, work: r.work, engine: r.engine, nvkr: r.nvkr, env: env}
	if _, err := keys.command(ctx, directory, "generate-key", cosign, "generate-key-pair", "--output-key-prefix", "local"); err != nil {
		return nil, err
	}
	public, err := os.ReadFile(filepath.Join(directory, "local.pub"))
	if err != nil {
		return nil, err
	}
	return &localSigner{cosign: cosign, cosignDigest: tool.ArchiveDigest, privateKey: filepath.Join(directory, "local.key"), publicKey: string(public)}, nil
}

func download(ctx context.Context, url, digest, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading pinned cosign: status %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 256<<20))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if "sha256:"+hex.EncodeToString(sum[:]) != digest {
		return fmt.Errorf("downloaded cosign does not match its pinned digest")
	}
	return os.WriteFile(path, raw, 0o700)
}

// applyLocalPublication selects the profile in the scratch inputs. A profile
// Plan admits no runner label, and the run itself must not look hosted. The
// throwaway S3 service becomes the Run's one full-mirror destination.
func (s *localSigner) applyLocalPublication(r *runner, input *definition.Definition, environment *definition.Environment, s3 *localS3, boot bool) {
	input.CosignTool = "cosign-module-tags"
	environment.APIVersion = definition.EnvironmentObjectStoresAPIVersion
	environment.RunsOn = ""
	environment.Signing = &definition.Signing{Mode: "cosign", Identity: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$", Issuer: definition.LocalKeyIssuer}
	environment.LocalPublication = &definition.LocalPublication{Signer: definition.LocalSignerEphemeralKey, PublicKey: s.publicKey}
	environment.Publication.ObjectStores = []definition.ObjectStoreDestination{s3.destination()}
	if boot {
		// Selective boot consumes output-local publications. The disk output is
		// the test-only mock disk; hello is its imager.
		environment.APIVersion = definition.EnvironmentBootAPIVersion
		environment.Publication.Mode = "per-output-v1"
		mirror := s3.destination()
		mirror.Mode = definition.ObjectStoreFullMirrorMode
		environment.Publication.ObjectStores = []definition.ObjectStoreDestination{s3.bootDestination(), mirror}
		environment.Publication.BootSelection = &definition.BootSelection{SchemaVersion: definition.BootSelectionSchemaVersion,
			Disks:   []definition.BootDisk{{Output: mockDiskOutput, Platform: "linux/amd64"}},
			Imagers: []definition.BootImager{{Output: "hello", Member: "hello", Platform: "linux/amd64", Profile: "mock-v1"}}}
		environment.DiskEvidence = "build-provenance-v1"
		// Planning places the VM producer; the mock producer never starts a VM.
		environment.ExecutionClasses = []execution.Class{{Name: "local-amd64-kvm", RunsOn: "local-amd64-kvm", HostPlatform: execution.HostPlatformLinuxAMD64,
			Resources:    execution.ResourceCapacity{CPUMillis: 2000, MemoryMiB: 2048, EphemeralStorageMiB: 2048},
			Capabilities: []execution.CapabilityName{execution.CapabilityKVM}, MaxTimeoutSeconds: 3600}}
		catalog := *input.Outputs[0].Catalog
		input.Outputs = append(input.Outputs, definition.DefinitionOutput{Name: mockDiskOutput, Platform: "linux/amd64",
			Format: definition.OutputDiskImage, Components: []string{mockDiskOutput}, Catalog: &catalog})
	}
	env := make([]string, 0, len(r.env)+6)
	for _, item := range r.env {
		if key, _, _ := strings.Cut(item, "="); key != "GITHUB_ACTIONS" && key != factory.LocalSigningKeyVariable && !strings.HasPrefix(key, "NVKR_LOCAL_S3_") {
			env = append(env, item)
		}
	}
	r.env = append(append(env, factory.LocalSigningKeyVariable+"="+s.privateKey), s3.environment()...)
}

// verifyLocalPublication authenticates the published root under the local
// execution lane, then shows that the pipeline lane and another key refuse it.
func (s *localSigner) verifyLocalPublication(ctx context.Context, work, reference string) error {
	consumer, err := lifecycle.NewConsumer(lifecycle.ConsumerOptions{CosignBinary: s.cosign, CosignDigest: s.cosignDigest,
		Registry: delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}, WorkspaceRoot: filepath.Join(work, "verified")})
	if err != nil {
		return err
	}
	policy := lifecycle.VerificationPolicy{Lane: lifecycle.LaneLocalExecution, Scope: lifecycle.ScopeArtifactPublication, PublicKey: s.publicKey,
		KeyIdentity: definition.LocalKeyIdentity, IdentityRegexp: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$", Issuer: definition.LocalKeyIssuer}
	verified, err := consumer.Verify(ctx, reference, policy)
	if err != nil {
		return fmt.Errorf("local lane verification: %w", err)
	}
	description, err := verified.Description()
	closeErr := verified.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if description.Lane != lifecycle.LaneLocalExecution || description.Subject != reference || len(description.Artifacts) == 0 {
		return fmt.Errorf("local lane verification described %s %s with %d artifacts", description.Lane, description.Subject, len(description.Artifacts))
	}
	pipeline := policy
	pipeline.Lane = lifecycle.LanePipeline
	if _, err := consumer.Verify(ctx, reference, pipeline); !hasCode(err, e.CodeTrustPolicyMissing) {
		return fmt.Errorf("pipeline-attested policy did not refuse the local key: %v", err)
	}
	other, err := (&runner{}).otherPublicKey(ctx, s.cosign, work)
	if err != nil {
		return err
	}
	wrong := policy
	wrong.PublicKey = other
	s.otherKey = other
	if verified, err := consumer.Verify(ctx, reference, wrong); !hasCode(err, e.CodeSignatureInvalid) {
		if verified != nil {
			_ = verified.Close()
		}
		return fmt.Errorf("a different local key was not refused by signature verification: %v", err)
	}
	return nil
}

// otherPublicKey generates a second, unrelated key whose public half must not
// verify the publication.
func (*runner) otherPublicKey(ctx context.Context, cosign, work string) (string, error) {
	directory := filepath.Join(work, "other-signer")
	if err := os.Mkdir(directory, 0o700); err != nil {
		return "", err
	}
	keys := &runner{work: work, env: append(cleanEnvironment(), "COSIGN_PASSWORD=")}
	if _, err := keys.command(ctx, directory, "generate-other-key", cosign, "generate-key-pair", "--output-key-prefix", "other"); err != nil {
		return "", err
	}
	public, err := os.ReadFile(filepath.Join(directory, "other.pub"))
	return string(public), err
}

func hasCode(err error, code e.Code) bool {
	var coded *e.Error
	return errors.As(err, &coded) && coded.Code == code
}

// verifyLocalObjectPublication restores the Run's full-mirror copy from the
// throwaway S3 service alone and authenticates it under the local lane; the
// pipeline lane and another key must refuse the same copy.
func (s *localSigner) verifyLocalObjectPublication(ctx context.Context, work, reference string, s3 *localS3) error {
	var record string
	if err := filepath.WalkDir(filepath.Join(work, ".nvkr/runs/quick"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, "/object-publications/local.json") {
			record = path
		}
		return err
	}); err != nil {
		return err
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		return fmt.Errorf("reading the object publication record: %w", err)
	}
	var locator delivery.StoredObject
	if err := canonical.UnmarshalExact(raw, &locator); err != nil {
		return err
	}
	plan, err := factory.LoadPlanContext(ctx, filepath.Join(work, "plan.json"))
	if err != nil {
		return err
	}
	expectation, err := lifecycle.PrepareExactInputs(plan.Definition, plan.Environment, plan)
	if err != nil {
		return err
	}
	inspection, err := delivery.Inspect(ctx, filepath.Join(work, "readback"))
	if err != nil {
		return err
	}
	if inspection.Root.Release == nil || inspection.Root.Release.InvocationID == "" {
		return fmt.Errorf("the local profile release names no Run invocation")
	}
	store, err := s3.store(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	if err := os.Mkdir(filepath.Join(work, "verified-s3"), 0o700); err != nil {
		return err
	}
	consumer, err := lifecycle.NewConsumer(lifecycle.ConsumerOptions{CosignBinary: s.cosign, CosignDigest: s.cosignDigest,
		WorkspaceRoot: filepath.Join(work, "verified-s3")})
	if err != nil {
		return err
	}
	limits := definition.ObjectStoreDestination{}.EffectiveTransfer()
	options := lifecycle.ObjectPublicationVerification{Reference: reference, Invocation: inspection.Root.Release.InvocationID, Expectation: expectation,
		Limits: delivery.MirrorLimits{MaxObjectBytes: int64(limits.MaxObjectBytes), MaxTotalBytes: int64(limits.MaxTotalBytes), MaxObjects: int(limits.MaxObjects)},
		Policy: lifecycle.VerificationPolicy{Lane: lifecycle.LaneLocalExecution, Scope: lifecycle.ScopeArtifactPublication, PublicKey: s.publicKey,
			KeyIdentity: definition.LocalKeyIdentity, IdentityRegexp: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$", Issuer: definition.LocalKeyIssuer,
			MinimumDiskEvidence: lifecycle.DiskEvidenceBuildProvenance}}
	verified, _, err := consumer.VerifyObjectPublication(ctx, store, locator, options)
	if err != nil {
		return fmt.Errorf("S3-only local lane verification: %w", err)
	}
	description, err := verified.Description()
	closeErr := verified.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if description.Lane != lifecycle.LaneLocalExecution || description.Subject != reference {
		return fmt.Errorf("S3-only verification described %s %s", description.Lane, description.Subject)
	}
	pipeline := options
	pipeline.Policy.Lane = lifecycle.LanePipeline
	if _, _, err := consumer.VerifyObjectPublication(ctx, store, locator, pipeline); !hasCode(err, e.CodeTrustPolicyMissing) {
		return fmt.Errorf("pipeline-attested policy did not refuse the local S3 copy: %v", err)
	}
	wrong := options
	wrong.Policy.PublicKey = s.otherKey
	if verified, _, err := consumer.VerifyObjectPublication(ctx, store, locator, wrong); !hasCode(err, e.CodeSignatureInvalid) {
		if verified != nil {
			_ = verified.Close()
		}
		return fmt.Errorf("a different local key was not refused by signature verification of the S3 copy: %v", err)
	}
	fmt.Printf("S3 copy verified from %s alone: key %s\n", s3.endpoint, locator.Key)
	return nil
}

// verifyLocalBootSelection consumes the Run's selective boot inventory from
// the throwaway S3 service alone under the local lane, then shows that the
// pipeline lane and another key refuse it. The disk is the test-only mock.
func (s *localSigner) verifyLocalBootSelection(ctx context.Context, work, reference string, s3 *localS3) error {
	var run lifecycle.Run
	if err := readJSON(filepath.Join(work, ".nvkr/runs/quick/lifecycle.json"), &run); err != nil {
		return err
	}
	plan, err := factory.LoadPlanContext(ctx, filepath.Join(work, "plan.json"))
	if err != nil {
		return err
	}
	digest, err := plan.Digest()
	if err != nil {
		return err
	}
	// Only a complete local-lane Run of this exact Plan supplies the locator.
	if run.Status != "complete" || run.Lane != lifecycle.LaneLocalExecution || run.PlanDigest != digest {
		return fmt.Errorf("the boot inventory comes from a %s %s Run of Plan %s, not a complete local Run of %s", run.Status, run.Lane, run.PlanDigest, digest)
	}
	if len(run.BootInventories) != 1 || run.BootInventories[0].Destination != "boot" {
		return fmt.Errorf("the local boot Run recorded %d selective boot inventories", len(run.BootInventories))
	}
	locator := run.BootInventories[0].StoredObject()
	expectation, err := lifecycle.PrepareBootInputs(plan)
	if err != nil {
		return err
	}
	inspection, err := delivery.Inspect(ctx, filepath.Join(work, "readback"))
	if err != nil {
		return err
	}
	if inspection.Root.Release == nil || inspection.Root.Release.InvocationID == "" {
		return fmt.Errorf("the local boot release names no Run invocation")
	}
	if err := os.Mkdir(filepath.Join(work, "verified-boot"), 0o700); err != nil {
		return err
	}
	consumer, err := lifecycle.NewConsumer(lifecycle.ConsumerOptions{CosignBinary: s.cosign, CosignDigest: s.cosignDigest,
		WorkspaceRoot: filepath.Join(work, "verified-boot")})
	if err != nil {
		return err
	}
	options := lifecycle.BootVerification{Reference: reference, Invocation: inspection.Root.Release.InvocationID, Destination: "boot",
		Expectation: expectation, Policy: lifecycle.VerificationPolicy{Lane: lifecycle.LaneLocalExecution, Scope: lifecycle.ScopeSelectedBootArtifacts,
			PublicKey: s.publicKey, KeyIdentity: definition.LocalKeyIdentity, IdentityRegexp: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$",
			Issuer: definition.LocalKeyIssuer, MinimumDiskEvidence: lifecycle.DiskEvidenceBuildProvenance}}
	verified, err := consumer.VerifyBootSelection(ctx, locator, options, s3.bootStoreOptions(), delivery.BootReaderCredential{})
	if err != nil {
		return fmt.Errorf("S3-only selective boot verification: %w", err)
	}
	description, err := verified.Description()
	if err != nil {
		return err
	}
	if len(description.Assets) != 2 {
		return fmt.Errorf("selective boot verification returned %d assets, want the mock disk and its imager", len(description.Assets))
	}
	for _, asset := range description.Assets {
		fmt.Printf("Selected boot asset verified from S3 alone: %s %s %s %s\n", asset.Binding.Output, asset.Binding.Kind, asset.Object.SHA256, asset.URL)
	}
	pipeline := options
	pipeline.Policy.Lane = lifecycle.LanePipeline
	if _, err := consumer.VerifyBootSelection(ctx, locator, pipeline, s3.bootStoreOptions(), delivery.BootReaderCredential{}); !hasCode(err, e.CodeTrustPolicyMissing) {
		return fmt.Errorf("pipeline-attested policy did not refuse the local boot selection: %v", err)
	}
	wrong := options
	wrong.Policy.PublicKey = s.otherKey
	if _, err := consumer.VerifyBootSelection(ctx, locator, wrong, s3.bootStoreOptions(), delivery.BootReaderCredential{}); !hasCode(err, e.CodeSignatureInvalid) {
		return fmt.Errorf("a different local key was not refused by signature verification of the boot selection: %v", err)
	}
	fmt.Printf("Selective boot inventory verified from %s alone: key %s\n", s3.endpoint, locator.Key)
	return nil
}

// mockDiskOutput is the test-only disk output of the local-boot mode. Its
// vm-image component never runs Packer: the nvkrbootmock binary substitutes a
// synthetic QCOW2 header, so only a scratch catalog ever names it.
const mockDiskOutput = "mock-disk"

const mockDiskSource = `  mock-disk:
    repo: https://demo.example.invalid/hello
    constraint: 1.x
    toolchainImagesByArch:
      amd64: alpine@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6
`

const mockDiskComponent = `  mock-disk:
    source: mock-disk
    fromSource: true
    platforms: [linux/amd64]
    builderType: vm-image
    outputType: disk-image
    disk:
      format: qcow2
      encryption: none
    artifactPath: out/mock.qcow2
    buildRequirements:
      allowedHostPlatforms: [linux/amd64]
      capabilities:
        - name: kvm
          policy: required
      resources:
        cpuMillis: 1000
        memoryMiB: 1024
        ephemeralStorageMiB: 1024
      timeoutSeconds: 600
    packer:
      projectPath: packer
      packerVersion: 1.16.2
      buildName: mock.qemu.node
      architectureVariable: architecture
      acceleratorVariable: accelerator
      materialManifestVariable: material_manifest
      outputDirectoryVariable: output_directory
      acquisitionArchive: out/apt-acquisitions.tar
`

// addMockDisk adds the mock disk source and component to the scratch catalog
// and pins the source like hello.
func (r *runner) addMockDisk(ctx context.Context) error {
	path := filepath.Join(r.work, "catalog/registry.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(raw)
	if strings.Count(text, "\ncomponents:\n") != 1 {
		return fmt.Errorf("scratch catalog does not have exactly one components section")
	}
	text = strings.Replace(text, "\ncomponents:\n", "\n"+mockDiskSource+"components:\n", 1) + mockDiskComponent
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return err
	}
	_, err = r.cli(ctx, "pin-mock-disk", "catalog", "pin", "--catalog", "catalog", "--tag", "v1.0.0", mockDiskOutput)
	return err
}

// keyDigest is the fingerprint the signer records for this session's key: the
// SHA-256 of the normalized public key, as sign computes it.
func (s *localSigner) keyDigest() (string, error) {
	normalized, err := sign.NormalizeLocalPublicKey([]byte(s.publicKey))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(normalized)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
