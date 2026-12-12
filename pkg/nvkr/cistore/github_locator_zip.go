// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cistore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func (g *githubLocatorClient) downloadLocator(ctx context.Context, request Request, artifact githubLocatorArtifact, allowEarlier bool) ([]byte, error) {
	// Signed storage answers 5xx under load; retry the same bounded budget and
	// Retry-After handling as the API, without its API rate-limit rules. Each
	// attempt takes a fresh redirect: GitHub expires the signed URL after a
	// minute, and a Retry-After delay may be longer.
	var response githubLocatorResponse
	for attempt := 0; ; attempt++ {
		download, err := g.zipDownloadRequest(ctx, request, artifact)
		if err != nil {
			return nil, err
		}
		response, err = g.get(ctx, download, MaxGitHubLocatorZIPBytes)
		if err != nil {
			return nil, err
		}
		if !githubLocatorTransientStatus(response.status) || attempt+1 == githubLocatorAPIAttempts {
			break
		}
		delay, err := githubLocatorServerDelay(response.header, (2*time.Second)<<attempt, attempt, time.Now())
		if err != nil {
			return nil, err
		}
		if err := g.wait(ctx, delay); err != nil {
			return nil, safeIOError(ctx, e.CodeTimeout, "CI locator ZIP retry wait canceled")
		}
	}
	if response.status != http.StatusOK {
		return nil, githubLocatorStatusError(ctx, response.status)
	}
	hash := sha256.Sum256(response.body)
	if strconv.Itoa(len(response.body)) != string(artifact.Size) || "sha256:"+hex.EncodeToString(hash[:]) != artifact.Digest {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP differs from its provider digest or size")
	}
	request.Name = artifact.Name
	return unpackGitHubLocator(ctx, response.body, request, allowEarlier)
}

// zipDownloadRequest asks the API for the artifact's signed storage URL and
// builds a credential-free request for it.
func (g *githubLocatorClient) zipDownloadRequest(ctx context.Context, request Request, artifact githubLocatorArtifact) (*http.Request, error) {
	location, err := g.apiGET(ctx, "/repos/"+request.Repository+"/actions/artifacts/"+string(artifact.ID)+"/zip")
	if err != nil {
		return nil, err
	}
	if location.status != http.StatusFound {
		return nil, githubLocatorStatusError(ctx, location.status)
	}
	if len(location.header.Values("Location")) != 1 {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP requires one provider download location")
	}
	address, err := githubLocatorDownloadURL(location.header.Get("Location"))
	if err != nil {
		return nil, err
	}
	// Construct a new credential-free request. Neither the API Authorization
	// header nor a cookie jar can follow the signed storage URL; redirects stop.
	download, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, e.New(e.CodeInternal, "creating CI locator ZIP request failed")
	}
	return download, nil
}

// archive/zip reads the directory before returning its member list. Charge
// repeated footer and directory reads separately from the locator payload.
type locatorZIPReader struct {
	ctx       context.Context
	reader    *bytes.Reader
	remaining int64
}

func (r *locatorZIPReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		return 0, e.New(e.CodeVerifyFailed, "CI locator ZIP directory exceeds its read bound")
	}
	r.remaining -= int64(len(p))
	return r.reader.ReadAt(p, off)
}

func unpackGitHubLocator(ctx context.Context, raw []byte, request Request, allowEarlier bool) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, safeIOError(ctx, e.CodeTimeout, "CI locator ZIP decoding canceled")
	}
	if len(raw) == 0 || len(raw) > MaxGitHubLocatorZIPBytes {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP exceeds its byte bound")
	}
	bounded := &locatorZIPReader{ctx: ctx, reader: bytes.NewReader(raw), remaining: 1 << 20}
	archive, err := zip.NewReader(bounded, int64(len(raw)))
	if ctx.Err() != nil {
		return nil, safeIOError(ctx, e.CodeTimeout, "CI locator ZIP decoding canceled")
	}
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding CI locator ZIP directory")
	}
	if len(archive.File) != 1 {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP must contain exactly one regular locator")
	}
	member := archive.File[0]
	if member.Name != request.Name+locatorSuffix || !member.Mode().IsRegular() || member.UncompressedSize64 == 0 || member.UncompressedSize64 > MaxMetadataRecordBytes {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP member has invalid name, type or size")
	}
	bounded.remaining = MaxGitHubLocatorZIPBytes
	file, err := member.Open()
	if err != nil {
		return nil, e.New(e.CodeVerifyFailed, "opening CI locator ZIP member failed")
	}
	locator, readErr := io.ReadAll(io.LimitReader(file, MaxMetadataRecordBytes+1))
	closeErr := file.Close()
	if ctx.Err() != nil {
		return nil, safeIOError(ctx, e.CodeTimeout, "CI locator ZIP decoding canceled")
	}
	if readErr != nil || closeErr != nil || len(locator) > MaxMetadataRecordBytes || uint64(len(locator)) != member.UncompressedSize64 {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP member integrity failed")
	}
	description, err := DecodeLocator(locator)
	if err != nil {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP member is not a canonical locator")
	}
	if _, err := githubSourceRequest(request, description, allowEarlier); err != nil {
		return nil, e.New(e.CodeVerifyFailed, "CI locator ZIP member differs from the exact source request")
	}
	return locator, nil
}
