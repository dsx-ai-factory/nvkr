// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/cosignrun"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

func signReleaseExport(ctx context.Context, cosign, cosignDigest, identity, issuer string, statement sign.ReleaseExportStatement, file []byte, workspace string) ([]byte, error) {
	return signReleaseExportWith(ctx, nil, cosign, cosignDigest, identity, issuer, statement, file, workspace)
}

func signReleaseExportWith(ctx context.Context, runner sign.CommandRunner, cosign, cosignDigest, identity, issuer string, statement sign.ReleaseExportStatement, file []byte, workspace string) ([]byte, error) {
	if err := releaseExportContextError(ctx); err != nil {
		return nil, err
	}
	cosign = strings.TrimSpace(cosign)
	if cosign == "" {
		cosign = sign.DefaultBinary
	}
	signer, err := newReleaseExportSigner(runner, cosign, cosignDigest, identity, issuer)
	if err != nil {
		return nil, err
	}
	if err := statement.Validate(); err != nil {
		return nil, err
	}
	if len(file) > maxReleaseExportFileBytes || sign.ReleaseExportSubjectSHA256(file) != statement.Subject[0].Digest.SHA256 {
		return nil, e.New(e.CodeVerifyFailed, "release export subject does not bind a bounded exact file")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	exact, _, err := statement.Canonical()
	if err != nil {
		return nil, err
	}
	private, err := os.MkdirTemp(workspace, "nvkr-release-export-sign-*")
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "creating private release export workspace")
	}
	defer func() { _ = os.RemoveAll(private) }()
	input := filepath.Join(private, "statement.json")
	if err := writeReleaseExportStatement(ctx, input, exact); err != nil {
		return nil, err
	}
	output, err := cosignrun.CreateBundle(ctx, cosignrun.BundleOptions{
		Run: func(ctx context.Context, args, environment []string, stdout, stderr io.Writer) error {
			if envRunner, ok := runner.(sign.EnvCommandRunner); ok {
				return envRunner.RunEnv(ctx, cosign, args, environment, stdout, stderr)
			}
			if runner != nil {
				switch runner.(type) {
				case sign.ExecRunner, *sign.ExecRunner:
				default:
					return runner.Run(ctx, cosign, args, stdout, stderr)
				}
			}
			return cosignrun.RunPinned(ctx, cosign, cosignDigest, args, environment, stdout, stderr)
		},
		Environment:       cosignrun.RegistryScrubbedEnvironment(os.Environ(), ""),
		PreserveToolCodes: true,
		Arguments: func(attempt int) ([]string, string, error) {
			out := filepath.Join(private, fmt.Sprintf("bundle-%d.json", attempt))
			return []string{"attest-blob", "--yes", "--new-bundle-format", "--bundle", out, "--statement", input, "--hash", statement.Subject[0].Digest.SHA256, "artifact"}, out, nil
		},
		Unchanged: func() error {
			got, err := readReleaseExportFile(ctx, input, int64(len(exact)), e.CodeSignatureInvalid)
			if err != nil {
				return e.Wrap(e.CodeSignatureInvalid, err, "rechecking private release export statement")
			}
			if !bytes.Equal(got, exact) {
				return e.New(e.CodeSignatureInvalid, "private release export statement changed while cosign was running")
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	bundle, err := readReleaseExportFile(ctx, output, maxReleaseExportBundleBytes, e.CodeSignatureInvalid)
	if err != nil {
		if ctxErr := releaseExportContextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "reading release export attestation")
	}
	// Decode only the transport envelope here. The signer owns complete bundle,
	// statement, signer and subject authentication after the exact-byte check.
	var envelope struct {
		DSSE struct {
			Payload string `json:"payload"`
		} `json:"dsseEnvelope"`
	}
	if err := canonical.ValidateJSONDocument(bundle); err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "invalid release export bundle")
	}
	if err := json.Unmarshal(bundle, &envelope); err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "decoding release export bundle")
	}
	payload, err := base64.StdEncoding.DecodeString(envelope.DSSE.Payload)
	if err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "decoding release export bundle payload")
	}
	if !bytes.Equal(payload, exact) {
		return nil, e.New(e.CodeVerifyFailed, "attestation substituted release export statement")
	}
	if _, err := signer.VerifyReleaseExport(ctx, file, bundle, statement.Predicate.Release); err != nil {
		return nil, err
	}
	if err := releaseExportContextError(ctx); err != nil {
		return nil, err
	}
	return bundle, nil
}

func writeReleaseExportStatement(ctx context.Context, path string, raw []byte) error {
	if err := releaseExportContextError(ctx); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "creating private release export statement")
	}
	_, writeErr := f.Write(raw)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return e.Wrap(e.CodeInternal, writeErr, "sealing private release export statement")
	}
	return releaseExportContextError(ctx)
}
