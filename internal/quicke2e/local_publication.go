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
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"sigs.k8s.io/yaml"
)

// localPublicationMode selects the ADR-18 §8 local publication profile: the
// hello output is signed with a fresh ephemeral key and verified in the local
// execution lane. It is interoperability evidence only, never release authority.
const localPublicationMode = "local-publication"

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
	directory := filepath.Join(r.work, "cosign")
	if err := os.Mkdir(directory, 0o700); err != nil {
		return nil, err
	}
	cosign := filepath.Join(directory, "cosign")
	if err := download(ctx, tool.URL, tool.ArchiveDigest, cosign); err != nil {
		return nil, err
	}
	private, public, err := generateKeyPair(ctx, r.work, cosign, "signer", "local")
	if err != nil {
		return nil, err
	}
	return &localSigner{cosign: cosign, cosignDigest: tool.ArchiveDigest, privateKey: private, publicKey: public}, nil
}

// generateKeyPair makes an unencrypted key pair in its own new 0700 directory
// under work, with only the environment cosign needs. On failure no private key remains.
func generateKeyPair(ctx context.Context, work, cosign, name, prefix string) (string, string, error) {
	directory := filepath.Join(work, name)
	if err := os.Mkdir(directory, 0o700); err != nil {
		return "", "", err
	}
	private := filepath.Join(directory, prefix+".key")
	keys := &runner{work: work, env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + directory, "TMPDIR=" + directory, "COSIGN_PASSWORD="}}
	if _, err := keys.command(ctx, directory, "generate-"+name+"-key", cosign, "generate-key-pair", "--output-key-prefix", prefix); err != nil {
		return "", "", errors.Join(err, removeKey(private))
	}
	raw, err := os.ReadFile(filepath.Join(directory, prefix+".pub"))
	if err != nil {
		return "", "", errors.Join(err, removeKey(private))
	}
	return private, string(raw), nil
}

// removeKey removes a generated private key; the quick E2E workspace is retained.
func removeKey(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// close removes this session's private key on every harness exit.
func (s *localSigner) close() error {
	return removeKey(s.privateKey)
}

// downloadLimit bounds the pinned cosign download; tests lower it.
var downloadLimit int64 = 256 << 20

// download streams the pinned asset to a private partial file while hashing it,
// and installs it only when it is within the size limit and matches its digest.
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
	limit := downloadLimit
	partial := path + ".partial"
	file, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	// Read one byte past the limit so an oversized response is refused, not truncated.
	written, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, limit+1))
	err = errors.Join(err, file.Close())
	switch {
	case err != nil:
	case written > limit:
		err = fmt.Errorf("downloaded cosign exceeds %d bytes", limit)
	case "sha256:"+hex.EncodeToString(hash.Sum(nil)) != digest:
		err = fmt.Errorf("downloaded cosign does not match its pinned digest")
	default:
		if err = os.Chmod(partial, 0o700); err == nil {
			if err = os.Rename(partial, path); err == nil {
				return nil
			}
		}
	}
	return errors.Join(err, os.Remove(partial))
}

// applyLocalPublication selects the profile in the scratch inputs. A profile
// Plan admits no runner label, and the run itself must not look hosted. The
// throwaway S3 service becomes the Run's one full-mirror destination. No
// command inherits a signing key or S3 identity; only the publishing Run does.
func (s *localSigner) applyLocalPublication(r *runner, input *definition.Definition, environment *definition.Environment, s3 *localS3) {
	input.CosignTool = "cosign-module-tags"
	environment.APIVersion = definition.EnvironmentObjectStoresAPIVersion
	environment.RunsOn = ""
	environment.Signing = &definition.Signing{Mode: "cosign", Identity: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$", Issuer: definition.LocalKeyIssuer}
	environment.LocalPublication = &definition.LocalPublication{Signer: definition.LocalSignerEphemeralKey, PublicKey: s.publicKey}
	environment.Publication.ObjectStores = []definition.ObjectStoreDestination{s3.destination()}
	env := make([]string, 0, len(r.env))
	for _, item := range r.env {
		if key, _, _ := strings.Cut(item, "="); key != "GITHUB_ACTIONS" && key != factory.LocalSigningKeyVariable && !strings.HasPrefix(key, "NVKR_LOCAL_S3_") {
			env = append(env, item)
		}
	}
	r.env = env
}

// publishing returns a copy of the runner whose commands also name the session
// key and any extra run-time inputs; the shared runner environment never holds them.
func (s *localSigner) publishing(r *runner, extra ...string) *runner {
	publish := *r
	publish.env = append(append(slices.Clip(r.env), factory.LocalSigningKeyVariable+"="+s.privateKey), extra...)
	return &publish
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
	if err := checkLocalDescription(description, reference); err != nil {
		return err
	}
	pipeline := policy
	pipeline.Lane = lifecycle.LanePipeline
	if verified, err := consumer.Verify(ctx, reference, pipeline); !hasCode(err, e.CodeTrustPolicyMissing) {
		if verified != nil {
			_ = verified.Close()
		}
		return fmt.Errorf("pipeline-attested policy did not refuse the local key: %v", err)
	}
	other, err := otherPublicKey(ctx, s.cosign, work)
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

// checkLocalDescription requires the verified view itself to be the local-lane
// artifact publication of this reference and to contain the hello output.
func checkLocalDescription(description lifecycle.Release, reference string) error {
	var failed []string
	if description.Lane != lifecycle.LaneLocalExecution {
		failed = append(failed, fmt.Sprintf("lane %s, want %s", description.Lane, lifecycle.LaneLocalExecution))
	}
	if description.Scope != lifecycle.ScopeArtifactPublication {
		failed = append(failed, fmt.Sprintf("scope %s, want %s", description.Scope, lifecycle.ScopeArtifactPublication))
	}
	if description.Subject != reference {
		failed = append(failed, fmt.Sprintf("subject %s, want %s", description.Subject, reference))
	}
	if !slices.ContainsFunc(description.Artifacts, func(artifact lifecycle.Artifact) bool { return artifact.Name == "hello" }) {
		failed = append(failed, fmt.Sprintf("no hello output among %d artifacts", len(description.Artifacts)))
	}
	if len(failed) > 0 {
		return fmt.Errorf("local verification described the wrong release: %s", strings.Join(failed, "; "))
	}
	return nil
}

// otherPublicKey generates a second, unrelated key whose public half must not
// verify the publication. Its private half is removed at once.
func otherPublicKey(ctx context.Context, cosign, work string) (string, error) {
	private, public, err := generateKeyPair(ctx, work, cosign, "other-signer", "other")
	if err != nil {
		return "", err
	}
	return public, removeKey(private)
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

// keyDigest is the fingerprint the signer records for this session's key: the
// file digest of the normalized public key, as sign computes it.
func (s *localSigner) keyDigest() (string, error) {
	normalized, err := sign.NormalizeLocalPublicKey([]byte(s.publicKey))
	if err != nil {
		return "", err
	}
	return pipeline.FileDigest(normalized), nil
}
