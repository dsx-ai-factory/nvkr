// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

type stagedPinnedToolFiles struct {
	*stagedBuildMaterialInputs
	directories map[string]os.FileMode
}

// stagePinnedToolFiles copies captured Plan bytes and receipt-authenticated nested
// materials into one private tree. Legacy material mounts remain available at their
// manifest paths; directory consumers receive the same authenticated held bytes.
func stagePinnedToolFiles(ctx context.Context, node ir.Node, materials *BuildMaterials, parent string) (staged *stagedPinnedToolFiles, returnErr error) {
	bindings := make([]string, 0, len(node.Materials))
	for _, binding := range node.Materials {
		bindings = append(bindings, binding.Binding)
	}
	if err := material.ValidateFileDestinations(node.Files, bindings); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "staging authored files")
	}
	if len(node.Files) == 0 {
		return nil, nil
	}
	var nested []BuildMaterialInput
	if len(node.Materials) != 0 {
		manifest, _, err := materials.validateFor(ctx, node)
		if err != nil {
			return nil, err
		}
		inputs := map[string]BuildMaterialInput{}
		for _, input := range materials.inputs {
			inputs[input.Path] = input
		}
		for _, entry := range manifest.Materials {
			destination, err := material.FileDestination(entry.Binding, node.Files)
			if err != nil {
				return nil, err
			}
			if relative, ok := strings.CutPrefix(destination, "files/"); ok {
				input := inputs[entry.Path]
				input.Path = relative
				nested = append(nested, input)
			}
		}
	}
	root, err := os.MkdirTemp(parent, ".nvkr-files-")
	if err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "creating authored input root")
	}
	defer func() {
		if returnErr != nil {
			returnErr = errors.Join(returnErr, removePrivateTree(root))
		}
	}()
	snapshots := []privateFileSnapshot{}
	directories := map[string]os.FileMode{".": 0555}
	addParents := func(name string) {
		for p := filepath.Dir(name); p != "."; p = filepath.Dir(p) {
			if _, ok := directories[p]; !ok {
				directories[p] = 0555
			}
		}
	}
	for _, tree := range node.Files {
		for _, entry := range tree.Entries {
			if err := ctx.Err(); err != nil {
				return nil, e.Wrap(e.CodeTimeout, err, "staging authored inputs")
			}
			addParents(entry.Path)
			if entry.Directory {
				directories[entry.Path] = os.FileMode(material.NormalizedFileMode(entry.Mode, entry.Directory))
				parent, _, err := securepath.CreateParentBeneath(root, entry.Path+"/.nvkr-directory")
				if err != nil {
					return nil, e.Wrap(e.CodeBuildFailed, err, "staging authored directory")
				}
				if err := parent.Close(); err != nil {
					return nil, e.Wrap(e.CodeBuildFailed, err, "closing authored directory")
				}
				continue
			}
			mode := os.FileMode(material.NormalizedFileMode(entry.Mode, entry.Directory))
			held, err := heldfile.FromBytesContext(ctx, entry.Data, heldfile.Options{
				Label: "authored file " + entry.Path, MaxBytes: material.MaxAuthoredFileBytes, ExpectedDigest: entry.Digest,
			})
			if err != nil {
				return nil, mapCancellation(ctx, e.Wrap(e.CodeVerifyFailed, err, "authenticating captured file"), "authored staging")
			}
			writeErr := materializeHeldInputMode(ctx, root, entry.Path, held, mode)
			if err := errors.Join(writeErr, held.Close()); err != nil {
				return nil, mapCancellation(ctx, e.Wrap(e.CodeBuildFailed, err, "staging captured file"), "authored staging")
			}

			snapshots = append(snapshots, privateFileSnapshot{Path: entry.Path, SHA256: entry.Digest, Mode: mode})
		}
	}
	for _, input := range nested {
		addParents(input.Path)
	}
	copied, err := stageBuildMaterials(ctx, root, nested)
	if err != nil {
		return nil, err
	}
	snapshots = append(snapshots, copied...)
	if err := sealPrivateInputDirectories(root); err != nil {
		return nil, e.Wrap(e.CodeBuildFailed, err, "sealing authored inputs")
	}
	for name, mode := range directories {
		if err := os.Chmod(filepath.Join(root, name), mode); err != nil {
			return nil, e.Wrap(e.CodeBuildFailed, err, "sealing authored directory mode")
		}
	}
	staged = &stagedPinnedToolFiles{stagedBuildMaterialInputs: &stagedBuildMaterialInputs{root: root, files: snapshots}, directories: directories}
	return staged, nil
}

func verifyPinnedToolFiles(ctx context.Context, staged *stagedPinnedToolFiles) error {
	if staged == nil {
		return nil
	}
	if err := verifyPrivateFileSnapshot(ctx, staged.root, staged.files, "authored input"); err != nil {
		if ctx.Err() != nil {
			return e.Wrap(e.CodeTimeout, ctx.Err(), "verifying authored inputs")
		}
		return e.Wrap(e.CodeVerifyFailed, err, "staged authored inputs differ from manifest")
	}
	seen := 0
	err := filepath.WalkDir(staged.root, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(staged.root, name)
		if err != nil {
			return err
		}
		mode, ok := staged.directories[relative]
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !ok || info.Mode().Perm() != mode || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return e.New(e.CodeVerifyFailed, "authored directory membership or mode changed")
		}
		seen++
		return nil
	})
	if ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, ctx.Err(), "verifying authored directory membership")
	}
	if err != nil || seen != len(staged.directories) {
		return e.New(e.CodeVerifyFailed, "authored directory membership changed: %v", err)
	}
	return nil
}
