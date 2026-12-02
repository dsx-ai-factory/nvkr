// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"errors"
	"maps"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
	"github.com/google/go-containerregistry/pkg/name"
)

// ReadFiles returns exact regular files from the revision's authenticated tree
// through one bounded shallow fetch. It grants no producer or release authority.
func (r *SourceRevision) ReadFiles(ctx context.Context, paths []string) (files map[string][]byte, err error) {
	if r == nil || !r.issued || len(paths) == 0 {
		return nil, e.New(e.CodeEngineCapability, "runtime source reads require an owner-issued revision and file names")
	}
	tree, err := openPinnedTree(ctx, Source{Repo: r.repository}, r.pin)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, tree.Close()) }()
	files = make(map[string][]byte, len(paths))
	for _, path := range paths {
		if files[path], err = tree.ReadFile(ctx, path); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// AcquireSourceImage rebinds an acquired OCI image component to the exact index
// or manifest digest a source revision selects. The repository stays the
// reviewed one; each declared platform's child is resolved and authenticated
// beneath that digest, so no child digest is trusted on first use.
func AcquireSourceImage(ctx context.Context, component string, acquired Component, reference string) (Component, error) {
	return acquireSourceImageWith(ctx, component, acquired, reference, readPinImage)
}

func acquireSourceImageWith(ctx context.Context, component string, acquired Component, reference string, read pinImageReader) (Component, error) {
	if acquired.FromSource || acquired.OutputType != "oci-image" || acquired.Prebuilt == nil || acquired.Prebuilt.Image == "" || len(acquired.Platforms) == 0 {
		return Component{}, e.New(e.CodeInvalidCatalog, "source-selected image %q requires an acquired OCI image component", component)
	}
	reviewed, err := name.NewDigest(strings.TrimPrefix(acquired.Prebuilt.Image, "oci://"))
	if err != nil {
		return Component{}, e.Wrap(e.CodeInvalidCatalog, err, "source-selected image %q reviewed reference", component)
	}
	selected, err := name.NewDigest(reference)
	if err != nil {
		return Component{}, e.Wrap(e.CodeUnverifiedRef, err, "source selects image %q for %q without an exact digest", reference, component)
	}
	if selected.Context().Name() != reviewed.Context().Name() {
		return Component{}, e.New(e.CodeUnverifiedRef, "source selects image %q for %q outside its reviewed repository %q", reference, component, reviewed.Context().Name())
	}
	image := strings.TrimSuffix(acquired.Prebuilt.Image, reviewed.DigestStr()) + selected.DigestStr()
	arches := make([]string, 0, len(acquired.Platforms))
	for _, platform := range acquired.Platforms {
		arches = append(arches, target.Arch(platform))
	}
	var selection pinImageSelection
	digests, err := resolveImageBindingWith(ctx, image, arches, read, &selection)
	if err != nil {
		return Component{}, err
	}
	if err := validateImageBinding(component, image, selection.parent.String(), digests); err != nil {
		return Component{}, err
	}
	prebuilt := *acquired.Prebuilt
	prebuilt.Image, prebuilt.ImageParentDigest, prebuilt.Digests = image, selection.parent.String(), maps.Clone(digests)
	acquired.Prebuilt = &prebuilt
	return acquired, nil
}
