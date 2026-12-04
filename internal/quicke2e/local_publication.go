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
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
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
// Plan admits no runner label, and the run itself must not look hosted.
func (s *localSigner) applyLocalPublication(r *runner, input *definition.Definition, environment *definition.Environment) {
	input.CosignTool = "cosign-module-tags"
	environment.RunsOn = ""
	environment.Signing = &definition.Signing{Mode: "cosign", Identity: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$", Issuer: definition.LocalKeyIssuer}
	environment.LocalPublication = &definition.LocalPublication{Signer: definition.LocalSignerEphemeralKey, PublicKey: s.publicKey}
	env := make([]string, 0, len(r.env)+1)
	for _, item := range r.env {
		if key, _, _ := strings.Cut(item, "="); key != "GITHUB_ACTIONS" && key != factory.LocalSigningKeyVariable {
			env = append(env, item)
		}
	}
	r.env = append(env, factory.LocalSigningKeyVariable+"="+s.privateKey)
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
