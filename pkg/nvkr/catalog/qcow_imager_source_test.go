// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func TestQCOWImagerCandidatePreparation(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "inputs", "experiments", "qcow-imager", "catalog")
	provider, err := BindContext(t.Context(), Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	sources, err := ReadSourcesContext(t.Context(), Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if sources["qcow-imager"].Repo != "https://github.com/NVIDIA/infra-controller.git" {
		t.Fatal("candidate substituted the selected upstream source")
	}
	lock, err := LoadLockContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"complete", "missing mkosi pin", "missing ipxe pin", "missing doca-platform pin", "missing nv-rms pin", "missing external-attacher pin", "changed parent patch", "changed child patch"} {
		t.Run(scenario, func(t *testing.T) {
			candidate := clonePinLock(lock)
			files := bytesProvider{}
			for _, source := range sources {
				for _, patch := range source.Patches {
					raw, err := provider.ReadFile(patch.Name)
					if err != nil {
						t.Fatal(err)
					}
					files[patch.Name] = raw
				}
			}
			switch scenario {
			case "missing mkosi pin":
				delete(candidate.Pins, "qcow-imager-mkosi")
			case "missing ipxe pin":
				delete(candidate.Pins, "qcow-imager-ipxe")
			case "missing doca-platform pin":
				delete(candidate.Pins, "qcow-imager-doca-platform")
			case "missing nv-rms pin":
				delete(candidate.Pins, "qcow-imager-nv-rms")
			case "missing external-attacher pin":
				delete(candidate.Pins, "qcow-imager-external-attacher")
			case "changed parent patch":
				name := sources["qcow-imager"].Patches[0].Name
				files[name] = append(files[name], '\n')
			case "changed child patch":
				name := sources["qcow-imager-mkosi"].Patches[0].Name
				files[name] = append(files[name], '\n')
			}
			prepared, err := resolveSourcePreparation(files, sources, candidate, "qcow-imager", nil)
			if scenario != "complete" {
				if codeOf(err) != e.CodeUnpinnedSource {
					t.Fatalf("preparation error = %v, want unpinned source", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(prepared.Patches) != 1 || len(prepared.Submodules) != 4 {
				t.Fatalf("incomplete source preparation: %+v", prepared)
			}
			for _, child := range prepared.Submodules {
				name := sources["qcow-imager"].Submodules[child.Path]
				pin := candidate.Pins[name]
				if child.Commit != pin.Commit || child.TreeHash != pin.TreeHash || child.Repo != sources[name].Repo {
					t.Fatalf("child %s lost its independent source pin", child.Path)
				}
				if child.Path == "pxe/mkosi" && (child.Preparation == nil || len(child.Preparation.Patches) != 1) {
					t.Fatal("mkosi patch was not bound to the child preparation")
				}
			}
		})
	}
	cat, err := LoadContext(t.Context(), Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	amd64, arm64 := cat.Components["qcow-imager-amd64"], cat.Components["qcow-imager-arm64"]
	if len(cat.Components) != 2 || !amd64.FromSource || amd64.BuildKitProfile != execution.RootlessNestedBuildProfile ||
		amd64.Commit != lock.Pins["qcow-imager"].Commit || amd64.Prebuilt != nil || len(amd64.Materials) != 0 || amd64.ToolchainFromRun {
		t.Fatalf("amd64 producer must build the pinned source under the nested profile: %+v", amd64)
	}
	if arm64.ExclusionReason == "" || arm64.FromSource || arm64.Prebuilt != nil || arm64.ToolchainImage != "" {
		t.Fatal("arm64 producer enabled execution before its package inventory was admitted")
	}
	inventory, err := provider.ReadFile("imager/amd64.lock")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(inventory, []byte("\nopenssh-server ")) {
		t.Fatal("amd64 inventory lists the SSH server that the image must not carry")
	}
}
