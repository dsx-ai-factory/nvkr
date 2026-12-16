// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// GitHubActionRefs contains the catalog references admitted by the adapter.
type GitHubActionRefs struct{ Checkout, Upload, Download, SetupGo string }

// ResolveGitHubActions admits the action interfaces used by the GitHub renderer.
// Only supported repositories and major versions live in code; releases and
// commits belong to the catalog and are bound into each generated Run.
func ResolveGitHubActions(pins map[string]catalog.ActionPin) (GitHubActionRefs, error) {
	var refs GitHubActionRefs
	for _, requirement := range []struct {
		name, major string
		ref         *string
	}{
		{"checkout", "7", &refs.Checkout}, {"download-artifact", "8", &refs.Download},
		{"setup-go", "7", &refs.SetupGo}, {"upload-artifact", "7", &refs.Upload},
	} {
		ref, err := resolveGitHubAction(pins, requirement.name, "actions/"+requirement.name, requirement.major)
		if err != nil {
			return GitHubActionRefs{}, err
		}
		*requirement.ref = ref
	}
	return refs, nil
}

// ResolveGitHubAuthAction admits the cloud authentication action that only the
// generated qualification publish job uses (ADR-31 §7). Like the actions above,
// only its repository and major version live in code.
func ResolveGitHubAuthAction(pins map[string]catalog.ActionPin) (string, error) {
	return resolveGitHubAction(pins, "google-auth", "google-github-actions/auth", "3")
}

func resolveGitHubAction(pins map[string]catalog.ActionPin, name, repository, major string) (string, error) {
	pin, ok := pins[name]
	if !ok {
		return "", e.New(e.CodeUnpinnedSource, "catalog is missing GitHub action %q", name)
	}
	if err := pin.Validate(); err != nil {
		return "", err
	}
	if pin.Repo != repository || !strings.HasPrefix(pin.Version, "v"+major+".") {
		return "", e.New(e.CodeEngineCapability, "GitHub adapter requires %s major %s; got %s %s", repository, major, pin.Repo, pin.Version)
	}
	return pin.Uses(), nil
}
