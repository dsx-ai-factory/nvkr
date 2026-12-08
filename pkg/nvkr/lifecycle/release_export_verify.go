// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"regexp"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

const (
	maxReleaseExportFileBytes   = 16 << 20
	maxReleaseExportBundleBytes = 8 << 20
)

// ReleaseExportVerificationOptions configures local export verification. Local
// trust is optional; when selected, both the root path and its independent pin
// are mandatory. Without it cosign bootstraps public-good trust online.
type ReleaseExportVerificationOptions struct {
	ConsumerOptions
	Trust sign.ReleaseExportVerificationTrust
}

// ReleaseExportVerification contains the exact authenticated file and its export
// provenance. It grants no Release authority.
type ReleaseExportVerification struct {
	File      []byte
	Predicate sign.ReleaseExportPredicate
}

// VerifyReleaseExport authenticates a local bundle for the exact file and Release
// under the caller's keyless signer policy, without registry discovery.
func VerifyReleaseExport(ctx context.Context, reference, identity, issuer string, file, bundle []byte, options ReleaseExportVerificationOptions) (sign.ReleaseExportPredicate, error) {
	return verifyReleaseExportWith(ctx, nil, reference, identity, issuer, file, bundle, options)
}

func verifyReleaseExportWith(ctx context.Context, runner sign.CommandRunner, reference, identity, issuer string, file, bundle []byte, options ReleaseExportVerificationOptions) (sign.ReleaseExportPredicate, error) {
	signer, ctx, cancel, err := admitReleaseExportVerification(ctx, runner, identity, issuer, options)
	if err != nil {
		return sign.ReleaseExportPredicate{}, err
	}
	defer cancel()
	statement, err := signer.VerifyReleaseExport(ctx, file, bundle, reference, options.Trust)
	if err != nil {
		return sign.ReleaseExportPredicate{}, err
	}
	return statement.Predicate, nil
}

// VerifyReleaseExportFiles admits verification before reading bounded regular
// local files. A failure returns no file bytes or predicate.
func VerifyReleaseExportFiles(ctx context.Context, reference, identity, issuer, filePath, bundlePath string, options ReleaseExportVerificationOptions) (ReleaseExportVerification, error) {
	return verifyReleaseExportFilesWith(ctx, nil, reference, identity, issuer, filePath, bundlePath, options)
}

func verifyReleaseExportFilesWith(ctx context.Context, runner sign.CommandRunner, reference, identity, issuer, filePath, bundlePath string, options ReleaseExportVerificationOptions) (ReleaseExportVerification, error) {
	signer, ctx, cancel, err := admitReleaseExportVerification(ctx, runner, identity, issuer, options)
	if err != nil {
		return ReleaseExportVerification{}, err
	}
	defer cancel()
	file, err := readReleaseExportFile(ctx, filePath, maxReleaseExportFileBytes, e.CodeVerifyFailed)
	if err != nil {
		return ReleaseExportVerification{}, err
	}
	bundle, err := readReleaseExportFile(ctx, bundlePath, maxReleaseExportBundleBytes, e.CodeSignatureInvalid)
	if err != nil {
		return ReleaseExportVerification{}, err
	}
	statement, err := signer.VerifyReleaseExport(ctx, file, bundle, reference, options.Trust)
	if err != nil {
		return ReleaseExportVerification{}, err
	}
	return ReleaseExportVerification{File: file, Predicate: statement.Predicate}, nil
}

func newReleaseExportSigner(runner sign.CommandRunner, cosign, digest, identity, issuer string) (*sign.CosignOCISigner, error) {
	signer, err := sign.NewCosignOCISigner(sign.CosignOCIOptions{Binary: cosign, BinaryDigest: digest, Identity: identity, Issuer: issuer, Runner: runner})
	if err != nil {
		return nil, err
	}
	if _, err := regexp.Compile(identity); err != nil {
		return nil, e.Wrap(e.CodeTrustPolicyMissing, err, "invalid release export certificate identity policy")
	}
	if err := signer.AdmitBoundedVerification(); err != nil {
		return nil, err
	}
	return signer, nil
}

func admitReleaseExportVerification(ctx context.Context, runner sign.CommandRunner, identity, issuer string, options ReleaseExportVerificationOptions) (*sign.CosignOCISigner, context.Context, context.CancelFunc, error) {
	if err := releaseExportContextError(ctx); err != nil {
		return nil, nil, nil, err
	}
	if options.Timeout < 0 {
		return nil, nil, nil, e.New(e.CodeUsage, "release export verification timeout must be positive")
	}
	signer, err := newReleaseExportSigner(runner, options.CosignBinary, options.CosignDigest, identity, issuer)
	if err != nil {
		return nil, nil, nil, err
	}
	timeout := options.Timeout
	if timeout == 0 {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	return signer, ctx, cancel, nil
}

func releaseExportContextError(ctx context.Context) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "release export requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "release export canceled")
	}
	return nil
}

func readReleaseExportFile(ctx context.Context, path string, limit int64, boundCode e.Code) ([]byte, error) {
	held, err := heldfile.OpenContext(ctx, path, heldfile.Options{Label: "release-export", MaxBytes: limit})
	if err != nil {
		if ctxErr := releaseExportContextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		code := e.CodeUsage
		if errors.Is(err, heldfile.ErrTooLarge) {
			code = boundCode
		}
		return nil, e.Wrap(code, err, "reading release export input %q", path)
	}
	defer func() { _ = held.Close() }()
	raw, err := held.ReadAllContext(ctx, limit)
	if err != nil {
		if ctxErr := releaseExportContextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, e.Wrap(e.CodeUsage, err, "reading release export input %q", path)
	}
	return raw, nil
}
