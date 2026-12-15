// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
)

// ExecutableIndexChildInput names all files for one platform, distinguishing
// selected executables from companions without inferring roles from permissions.
// Files must be sorted by unique Name and carry an explicit nonzero mode;
// unlike BuildBinaryBundle, this API does not sort or default modes.
// Executables must be a sorted, unique subset of Files with an execute bit.
type ExecutableIndexChildInput struct {
	Platform    string
	Files       []BinaryFileInput
	Executables []string
}

type ExecutableIndexRequest struct {
	Identity          ExecutableIndexIdentity
	RequiredPlatforms []string
	Epoch             int64
	Children          []ExecutableIndexChildInput
}

// ExecutableIndexChildRecord combines verified file bytes with caller-described
// executable selection; it grants no authority. Record retains the Binary Bundle
// semantic schema outside the image config. Executables is checked for membership
// and executable modes, but multi-executable roles are not bound by OCI bytes.
// Consumers must authenticate that selection in signed output metadata.
type ExecutableIndexChildRecord struct {
	Platform       string       `json:"platform"`
	ManifestDigest string       `json:"manifestDigest"`
	Size           int64        `json:"size"`
	Record         BinaryBundle `json:"record"`
	Executables    []string     `json:"executables"`
}

type ExecutableIndexDescription struct {
	Digest            string                       `json:"digest"`
	Size              int64                        `json:"size"`
	Identity          ExecutableIndexIdentity      `json:"identity"`
	RequiredPlatforms []string                     `json:"requiredPlatforms"`
	Children          []ExecutableIndexChildRecord `json:"children"`
}

// ExecutableIndex owns a checked, immutable OCI closure. It grants byte
// integrity only; release membership, signatures and policy are separate checks.
// Shallow copies share revocation. Close joins writes and releases held files.
type ExecutableIndex struct {
	storage     *ImageIndex
	description ExecutableIndexDescription
}

// BuildExecutableIndex admits the entire request before opening any input,
// captures regular files, and packages minimal images without a runnable command.
// No destination is created until WriteLayout is called.
func BuildExecutableIndex(ctx context.Context, request ExecutableIndexRequest) (*ExecutableIndex, error) {
	if err := admitExecutableIndexRequest(ctx, request); err != nil {
		return nil, err
	}
	closure := &imageIndexClosure{blobs: make(map[string]*heldfile.File)}
	complete := false
	defer func() {
		if !complete {
			closure.close()
		}
	}()
	description := ExecutableIndexDescription{Identity: request.Identity, RequiredPlatforms: request.RequiredPlatforms}
	annotations, _ := request.Identity.annotations()
	index := runnableIndex{SchemaVersion: 2, MediaType: MediaOCIIndex, Annotations: annotations}
	for _, input := range request.Children {
		child, descriptor, err := buildExecutableChild(ctx, closure, request.Identity, request.Epoch, input)
		if err != nil {
			return nil, err
		}
		description.Children = append(description.Children, child)
		index.Manifests = append(index.Manifests, descriptor)
	}
	var err error
	closure.index, err = holdExecutableJSON(ctx, index)
	if err != nil {
		return nil, err
	}
	description.Digest, description.Size = closure.index.Digest(), closure.index.Size()
	if err := verifyExecutableIndex(ctx, closure, description); err != nil {
		return nil, err
	}
	complete = true
	return newExecutableIndex(closure, description), nil
}

// OpenExecutableIndex captures and verifies the exact index and all blobs against
// a complete expected description. That description must be independently bound
// to authenticated metadata by a consumer; this call authenticates no signer.
func OpenExecutableIndex(ctx context.Context, root string, expected ExecutableIndexDescription) (*ExecutableIndex, error) {
	if err := deliveryContext(ctx); err != nil {
		return nil, err
	}
	if err := expected.validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(root) == "" {
		return nil, e.New(e.CodeUsage, "executable index requires a layout path")
	}
	closure, err := captureImageClosure(ctx, root)
	if err != nil {
		return nil, err
	}
	if err := verifyExecutableIndex(ctx, closure, expected); err != nil {
		closure.close()
		return nil, err
	}
	return newExecutableIndex(closure, expected), nil
}

func newExecutableIndex(closure *imageIndexClosure, description ExecutableIndexDescription) *ExecutableIndex {
	// Reuse only the existing held closure lifetime and durable writer. Runnable
	// image admission is deliberately not used for these command-free children.
	return &ExecutableIndex{storage: newImageIndex(closure, executableTransportDescription(description).Children), description: description.clone()}
}

func (index *ExecutableIndex) Description() (ExecutableIndexDescription, error) {
	if index == nil || index.storage == nil {
		return ExecutableIndexDescription{}, e.New(e.CodeVerifyFailed, "executable index was not issued by delivery")
	}
	if _, err := index.storage.Description(); err != nil {
		return ExecutableIndexDescription{}, err
	}
	return index.description.clone(), nil
}

func (index *ExecutableIndex) WriteLayout(ctx context.Context, out string) error {
	if err := deliveryContext(ctx); err != nil {
		return err
	}
	if index == nil || index.storage == nil {
		return e.New(e.CodeVerifyFailed, "executable index was not issued by delivery")
	}
	return index.storage.WriteLayout(ctx, out)
}

func (index *ExecutableIndex) Close() error {
	if index == nil || index.storage == nil {
		return nil
	}
	return index.storage.Close()
}

func (description ExecutableIndexDescription) clone() ExecutableIndexDescription {
	description.Identity.Sources = slices.Clone(description.Identity.Sources)
	description.RequiredPlatforms = slices.Clone(description.RequiredPlatforms)
	description.Children = slices.Clone(description.Children)
	for i := range description.Children {
		child := &description.Children[i]
		child.Record.Entries = slices.Clone(child.Record.Entries)
		child.Executables = slices.Clone(child.Executables)
	}
	return description
}

func admitExecutableIndexRequest(ctx context.Context, request ExecutableIndexRequest) error {
	if err := deliveryContext(ctx); err != nil {
		return err
	}
	if _, err := request.Identity.annotations(); err != nil {
		return err
	}
	if err := target.ValidatePlatforms(request.RequiredPlatforms); err != nil {
		return err
	}
	if request.Epoch < 0 || request.Epoch > 253402300799 || len(request.Children) != len(request.RequiredPlatforms) {
		return e.New(e.CodeInvalidCatalog, "executable index requires a bounded epoch and exact platform membership")
	}
	for i, child := range request.Children {
		if child.Platform != request.RequiredPlatforms[i] || len(child.Files) == 0 || len(child.Files) > maxDeliveryObjects {
			return e.New(e.CodeInvalidCatalog, "executable index child requires its exact platform and bounded file set")
		}
		entries := make([]BinaryEntry, len(child.Files))
		for j, input := range child.Files {
			if strings.TrimSpace(input.Path) == "" {
				return e.New(e.CodeInvalidCatalog, "executable index file path is empty")
			}
			// Admit the whole named set and modes before any source path is opened.
			entries[j] = BinaryEntry{Name: input.Name, InstallPath: input.InstallPath, Mode: input.Mode, SHA256: "sha256:" + strings.Repeat("0", 64)}
		}
		record := BinaryBundle{SchemaVersion: BinaryBundleSchemaVersion, OS: "linux", Arch: target.Arch(child.Platform), Purpose: request.Identity.Purpose, Entries: entries}
		if err := validateExecutableRecord(record, child.Executables, child.Platform, request.Identity.Purpose); err != nil {
			return err
		}
	}
	return nil
}

func (description ExecutableIndexDescription) validate() error {
	if _, err := description.Identity.annotations(); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "invalid executable index identity")
	}
	if err := target.ValidatePlatforms(description.RequiredPlatforms); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "invalid executable index platforms")
	}
	if !isDigest(description.Digest) || description.Size <= 0 || description.Size > 8<<20 || len(description.Children) != len(description.RequiredPlatforms) {
		return e.New(e.CodeVerifyFailed, "executable index description has invalid identity or membership")
	}
	for i, child := range description.Children {
		if child.Platform != description.RequiredPlatforms[i] || !isDigest(child.ManifestDigest) || child.Size <= 0 || child.Size > 8<<20 {
			return e.New(e.CodeVerifyFailed, "executable index child has invalid platform or manifest descriptor")
		}
		if err := validateExecutableRecord(child.Record, child.Executables, child.Platform, description.Identity.Purpose); err != nil {
			return err
		}
	}
	return nil
}

func validateExecutableRecord(record BinaryBundle, executables []string, platform, purpose string) error {
	if err := record.Validate(); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "invalid executable file record")
	}
	if record.SchemaVersion != BinaryBundleSchemaVersion || record.Boot != nil || record.ReleaseSetDigest != "" || record.InventoryDigest != "" ||
		record.OS+"/"+record.Arch != platform || record.Purpose != purpose || len(record.Entries) > maxDeliveryObjects ||
		len(executables) == 0 || len(executables) > len(record.Entries) {
		return e.New(e.CodeVerifyFailed, "executable file record differs from output platform, purpose or membership")
	}
	files := make(map[string]BinaryEntry, len(record.Entries))
	var total int64
	for _, entry := range record.Entries {
		if entry.Name == "." || entry.Name == ".." || strings.HasPrefix(entry.Name, ".wh.") || !utf8.ValidString(entry.Name) || !utf8.ValidString(entry.InstallPath) ||
			entry.Size > maxDeliveryFileBytes-total {
			return e.New(e.CodeVerifyFailed, "executable file record exceeds bounds or has an unsafe name")
		}
		total += entry.Size
		files[entry.Name] = entry
	}
	previous := ""
	for _, name := range executables {
		entry, ok := files[name]
		if !ok || name <= previous || entry.Mode&0o111 == 0 {
			return e.New(e.CodeVerifyFailed, "selected executables must be sorted, unique executable files in the record")
		}
		previous = name
	}
	return nil
}
