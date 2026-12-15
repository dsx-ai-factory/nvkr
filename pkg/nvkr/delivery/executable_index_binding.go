// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// ExecutableIndexBinding describes the complete native build vector and file
// records. It grants no authority until the containing output metadata and every
// child's bytes and evidence have been authenticated by the consumer.
type ExecutableIndexBinding struct {
	Description ExecutableIndexDescription    `json:"description"`
	Builds      []ExecutableIndexBuildBinding `json:"builds"`
}

// BuildSubjects contains selected producers only. Companions remain pinned files
// in the semantic record; they cannot satisfy a selected producer's evidence slot.
type ExecutableIndexBuildBinding struct {
	Platform      string         `json:"platform"`
	BuildDigest   string         `json:"buildDigest"`
	BuildSubjects []BuildSubject `json:"buildSubjects"`
}

func (binding *ExecutableIndexBinding) Clone() *ExecutableIndexBinding {
	if binding == nil {
		return nil
	}
	clone := &ExecutableIndexBinding{Description: binding.Description.clone(), Builds: slices.Clone(binding.Builds)}
	for i := range clone.Builds {
		clone.Builds[i].BuildSubjects = slices.Clone(binding.Builds[i].BuildSubjects)
	}
	return clone
}

// Validate checks the exact descriptive membership, including executable roles.
// Equal Build Digests do not authenticate another output or platform use.
func (binding *ExecutableIndexBinding) Validate() error {
	if binding == nil {
		return e.New(e.CodeVerifyFailed, "executable index binding is absent")
	}
	if err := binding.Description.validate(); err != nil {
		return err
	}
	if len(binding.Builds) != len(binding.Description.Children) {
		return e.New(e.CodeVerifyFailed, "executable index omits native build membership")
	}
	// Source tuples are part of signed metadata. Require one canonical ordering
	// rather than letting equivalent producer orderings change that identity.
	previousSource := ""
	for _, source := range binding.Description.Identity.Sources {
		raw, err := canonical.Marshal(source)
		if err != nil {
			return e.Wrap(e.CodeVerifyFailed, err, "encoding executable source identity")
		}
		if string(raw) <= previousSource {
			return e.New(e.CodeVerifyFailed, "executable source identities must be sorted and unique")
		}
		previousSource = string(raw)
	}
	var components []string
	manifests := map[string]bool{}
	for i, build := range binding.Builds {
		child := binding.Description.Children[i]
		if build.Platform != child.Platform || !isDigest(build.BuildDigest) || len(build.BuildSubjects) == 0 || manifests[child.ManifestDigest] {
			return e.New(e.CodeVerifyFailed, "executable child has an incomplete native build binding")
		}
		manifests[child.ManifestDigest] = true
		files := map[string]BinaryEntry{}
		for _, entry := range child.Record.Entries {
			files[entry.Name] = entry
		}
		var selected, executables []string
		previous := ""
		for _, subject := range build.BuildSubjects {
			entry, found := files[subject.Component]
			if !outputNamePattern.MatchString(subject.Component) || subject.Component <= previous || !found || !isDigest(subject.Digest) || entry.SHA256 != subject.Digest {
				return e.New(e.CodeVerifyFailed, "executable build subject differs from its exact delivered file")
			}
			selected = append(selected, subject.Component)
			if entry.Mode&0o111 != 0 {
				executables = append(executables, subject.Component)
			}
			previous = subject.Component
		}
		if !slices.Equal(executables, child.Executables) {
			return e.New(e.CodeVerifyFailed, "selected executable roles differ from the exact executable build subjects")
		}
		if i == 0 {
			components = selected
		} else if !slices.Equal(components, selected) {
			return e.New(e.CodeVerifyFailed, "executable children select different components")
		}
	}
	return nil
}

func (binding *ExecutableIndexBinding) validateOutput(name, digest, buildDigest string, components []string) error {
	if err := binding.Validate(); err != nil {
		return err
	}
	if binding.Description.Identity.Purpose != name || binding.Description.Digest != digest {
		return e.New(e.CodeVerifyFailed, "executable index differs from its named output")
	}
	children := make([]ir.ExecutableIndexBuildChild, len(binding.Builds))
	for i, build := range binding.Builds {
		selected := make([]string, len(build.BuildSubjects))
		for j, subject := range build.BuildSubjects {
			selected[j] = subject.Component
		}
		if !slices.Equal(selected, components) {
			return e.New(e.CodeVerifyFailed, "executable index differs from output components")
		}
		children[i] = ir.ExecutableIndexBuildChild{Platform: build.Platform, BuildDigest: build.BuildDigest, Components: selected}
	}
	actual, err := ir.ExecutableIndexBuildDigest(binding.Description.RequiredPlatforms, children)
	if err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "invalid executable build vector")
	}
	if actual != buildDigest {
		return e.New(e.CodeVerifyFailed, "executable aggregate Build Digest differs from its native builds")
	}
	return nil
}

func validateExecutableIndexObject(object PublishedObject) error {
	output := object.Output
	if output == nil || output.ExecutableIndex == nil || output.ImageIndex != nil || output.Format != "executable" || object.Kind != "executable-index" ||
		object.ArtifactType != MediaOCIIndex || object.OS != "" || object.Arch != "" || output.TransportPath != "" ||
		len(output.BuildSubjects) != 0 || output.Derived != nil || output.Bundle != nil || output.Disk != nil || len(output.InventoryProducers) != 0 ||
		object.SemanticDigest != object.DescriptorDigest || object.BlobDigest != object.DescriptorDigest {
		return e.New(e.CodeVerifyFailed, "executable index requires exact aggregate output metadata")
	}
	if err := output.ExecutableIndex.validateOutput(object.Name, object.DescriptorDigest, output.BuildDigest, output.Components); err != nil {
		return err
	}
	if object.Size != output.ExecutableIndex.Description.Size {
		return e.New(e.CodeVerifyFailed, "executable index size differs from output metadata")
	}
	return nil
}
