// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/registryread"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// PrebuiltTarget is a prebuilt component's acquisition, resolved against its version
// pin for `catalog pin-artifacts`: URL/Image are version-rendered (a binary URL still
// carries the {{.Arch}} token; an image ref does not), and Tag records the version the
// resolved digests will correspond to.
type PrebuiltTarget struct {
	PinnedBy  string
	Chart     *HelmChart
	Platforms []string
	Name      string
	Tag       string
	URL       string
	Image     string
}

func prebuiltTargetsFrom(reg *registryDoc, lock *PinLock) ([]PrebuiltTarget, error) {
	names := make([]string, 0, len(reg.Components))
	for n := range reg.Components {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []PrebuiltTarget
	for _, name := range names {
		raw := reg.Components[name]
		if raw.Prebuilt == nil || raw.Prebuilt.ReleaseExecutable {
			continue
		}
		_, pin, err := memberVersionPin(name, raw, reg.Sources, lock)
		if err != nil {
			return nil, err
		}
		owner := raw.PinnedBy
		if owner == "" {
			owner = reg.Sources[raw.Source].PinnedBy
		}
		selected, err := prebuiltTargetFor(name, raw, pin)
		if err != nil {
			return nil, err
		}
		selected.PinnedBy = owner
		out = append(out, selected)
	}
	return out, nil
}

func prebuiltTargetFor(name string, raw rawComponent, pin Pin) (PrebuiltTarget, error) {
	url, err := renderRef("prebuilt.url", raw.Prebuilt.URL, pin)
	if err != nil {
		return PrebuiltTarget{}, e.Wrap(e.CodeInvalidCatalog, err, "prebuilt component %q", name)
	}
	image, err := renderRef("prebuilt.image", raw.Prebuilt.Image, pin)
	if err != nil {
		return PrebuiltTarget{}, e.Wrap(e.CodeInvalidCatalog, err, "prebuilt component %q", name)
	}
	if image != "" {
		if err := validateAcquiredImageReference(name, image); err != nil {
			return PrebuiltTarget{}, err
		}
	}
	return PrebuiltTarget{
		Name:      name,
		PinnedBy:  raw.PinnedBy,
		Tag:       pin.Tag,
		Platforms: append([]string(nil), raw.Platforms...),
		URL:       url,
		Image:     image,
		Chart:     raw.Prebuilt.Chart,
	}, nil
}

func resolvePrebuiltTarget(ctx context.Context, selected PrebuiltTarget, runtime string) (ArtifactPin, error) {
	pin := ArtifactPin{Tag: selected.Tag, Digests: map[string]string{}}
	arches := make([]string, 0, len(selected.Platforms))
	for _, platform := range selected.Platforms {
		arches = append(arches, target.Arch(platform))
	}
	if selected.Chart != nil {
		chart := *selected.Chart
		pin.Chart = &chart
		version := NormalizeVersion(selected.Tag)
		if selected.PinnedBy != "" {
			version = selected.Tag
		}
		url, digest, err := resolveHelmChart(ctx, *selected.Chart, version)
		if err != nil {
			return pin, err
		}
		pin.URL = url
		for _, arch := range arches {
			pin.Digests[arch] = digest
		}
		return pin, nil
	}
	if selected.Image != "" {
		if err := validateAcquiredImageReference(selected.Name, selected.Image); err != nil {
			return pin, err
		}
		if err := validatePinRuntime(runtime); err != nil {
			return pin, err
		}
		var selection pinImageSelection
		digests, err := resolveImageBindingWith(ctx, selected.Image, arches, readPinImage, &selection)
		if err == nil {
			pin.Digests, pin.ImageParentDigest = digests, selection.parent.String()
		}
		return pin, err
	}
	for _, arch := range arches {
		digest, err := resolveBinaryDigest(ctx, strings.ReplaceAll(selected.URL, "{{.Arch}}", arch))
		if err != nil {
			return pin, err
		}
		pin.Digests[arch] = digest
	}
	return pin, nil
}

// hex64 matches a bare 64-hex sha256 body (e.g. a dl.k8s.io .sha256 sidecar).
var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func artifactPinEqual(a, b ArtifactPin) bool {
	if !reflect.DeepEqual(a.Chart, b.Chart) {
		return false
	}
	if a.ImageParentDigest != b.ImageParentDigest || a.DerivedFrom != b.DerivedFrom || a.URL != b.URL || a.Tag != b.Tag || len(a.Digests) != len(b.Digests) {
		return false
	}
	for k, v := range b.Digests {
		if a.Digests[k] != v {
			return false
		}
	}
	return true
}

// resolveBinaryDigest resolves an artifact URL to its pinned sha256, preferring the
// published <url>.sha256 sidecar (authoritative, tiny) and falling back to downloading
// and hashing the artifact itself.
func resolveBinaryDigest(ctx context.Context, url string) (string, error) {
	if body, err := httpGetBody(ctx, url+".sha256", 64<<10); err == nil {
		if fields := strings.Fields(strings.TrimSpace(string(body))); len(fields) > 0 && hex64.MatchString(fields[0]) {
			return "sha256:" + fields[0], nil
		}
	} else if ctx.Err() != nil {
		return "", e.Wrap(e.CodeTimeout, ctx.Err(), "resolving binary digest canceled")
	}
	return httpSHA256(ctx, url, 2<<30)
}

// httpGetBody fetches a URL and returns its body, erroring on a non-200 status.
func httpGetBody(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	resp, err := catalogHTTPResponse(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxBytes {
		return nil, e.New(e.CodeFetchFailed, "GET %s exceeds %d bytes", url, maxBytes)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "GET %s canceled", url)
		}
		return nil, e.Wrap(registryread.AcquisitionCode(ctx, err), err, "reading GET %s", url)
	}
	if int64(len(body)) > maxBytes {
		return nil, e.New(e.CodeFetchFailed, "GET %s exceeds %d bytes", url, maxBytes)
	}
	return body, nil
}

func httpSHA256(ctx context.Context, url string, maxBytes int64) (string, error) {
	resp, err := catalogHTTPResponse(ctx, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxBytes {
		return "", e.New(e.CodeFetchFailed, "GET %s exceeds %d bytes", url, maxBytes)
	}
	hash := sha256.New()
	written, err := io.Copy(hash, io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return "", e.Wrap(e.CodeTimeout, ctx.Err(), "GET %s canceled", url)
		}
		return "", e.Wrap(registryread.AcquisitionCode(ctx, err), err, "hashing GET %s", url)
	}
	if written > maxBytes {
		return "", e.New(e.CodeFetchFailed, "GET %s exceeds %d bytes", url, maxBytes)
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func catalogHTTPResponse(ctx context.Context, url string) (*http.Response, error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "catalog HTTP resolution requires a context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "catalog HTTP resolution canceled")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, e.Wrap(e.CodeFetchFailed, err, "constructing GET %s", url)
	}
	response, err := newPinHTTPClient().Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "GET %s canceled", url)
		}
		return nil, e.Wrap(registryread.AcquisitionCode(ctx, err), err, "GET %s", url)
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, e.New(registryread.AcquisitionCode(ctx, &transport.Error{StatusCode: response.StatusCode}), "GET %s returned HTTP %d", url, response.StatusCode)
	}
	return response, nil
}

func newPinHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	transport.TLSHandshakeTimeout = 15 * time.Second
	transport.IdleConnTimeout = 30 * time.Second
	transport.ExpectContinueTimeout = time.Second
	return &http.Client{Transport: transport, Timeout: 5 * time.Minute}
}
