// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"regexp"
	"slices"
	"sort"

	"github.com/dsx-ai-factory/nvkr/internal/versionpolicy"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Output describes one observed deliverable. Reference is a transport locator;
// ContentDigest excludes it and descriptive platform/chart metadata from the
// immutable release-content identity. Image indexes describe platforms through
// their exact child membership instead of a single OS/Arch pair.
type Output struct {
	Derived         *derivedoutput.Binding  `json:"derived,omitempty"`
	Name            string                  `json:"name"`
	Kind            string                  `json:"kind"`
	Digest          string                  `json:"digest"`
	Reference       string                  `json:"reference,omitempty"`
	OS              string                  `json:"os,omitempty"`
	Arch            string                  `json:"arch,omitempty"`
	ChartVersion    string                  `json:"chartVersion,omitempty"`
	BuildDigest     string                  `json:"buildDigest"`
	Components      []string                `json:"components,omitempty"`
	Disk            *DiskOutput             `json:"disk,omitempty"`
	ImageIndex      *ImageIndexBinding      `json:"imageIndex,omitempty"`
	ExecutableIndex *ExecutableIndexBinding `json:"executableIndex,omitempty"`
}

// DiskOutput is the descriptive copy of a binding established by factory's held
// Run observer between exact delivered QCOW2 bytes, their producer and the
// compiled Plan. Validate does not authenticate caller-composed values.
// Encryption is the producer's none/luks2 declaration; it does not describe QCOW
// container encryption, which observation rejects. ADR-20 deliberately omits
// these execution fields from release-content identity. No field claims a
// decoded RAW reproduction identity, compatibility, inspection, SBOM, or
// publication authority.
type DiskOutput struct {
	// EvidenceMode is the explicit signed producer-evidence contract. A raw
	// build-only observation may omit it and makes no SBOM or publication claim.
	EvidenceMode string `json:"evidenceMode,omitempty"`
	// PayloadDigest always identifies raw QCOW2 bytes. Output.Digest separately
	// identifies the observed deliverable: raw locally, its manifest when wrapped.
	PayloadDigest string `json:"payloadDigest"`
	Producer      string `json:"producer"`
	Component     string `json:"component"`
	Format        string `json:"format"`
	Encryption    string `json:"encryption"`
	Size          int64  `json:"size"`
	PlanDigest    string `json:"planDigest"`
	Outcome       string `json:"outcome"`
}

// Published LUKS2 supports producer provenance and guest inventory. The transport
// declaration never establishes inspection, key hygiene or confidentiality.
// Raw diagnostic outputs may omit evidence; release boundaries may not.
func (disk *DiskOutput) validatePublicationEncryption() error {
	if disk == nil || !supportedDiskEncryption(disk.Encryption) ||
		(disk.EvidenceMode != "build-provenance-v1" && disk.EvidenceMode != "guest-inventory-v1") {
		return e.New(e.CodeVerifyFailed, "published disks require plain or LUKS2 encryption and explicit producer evidence")
	}
	return nil
}

var outputNamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?$`)

func (output Output) Validate() error {
	if output.Derived != nil {
		if err := output.Derived.ValidateOutput(output.Name, output.Kind, output.BuildDigest, output.Components); err != nil {
			return err
		}
	}
	if !outputNamePattern.MatchString(output.Name) || output.Kind == "" || !canonical.IsDigest(output.Digest) ||
		(output.BuildDigest != "" && !canonical.IsDigest(output.BuildDigest)) {
		return e.New(e.CodeVerifyFailed, "artifact %q must identify exact immutable bytes", output.Name)
	}
	if (output.OS == "") != (output.Arch == "") ||
		(output.OS != "" && (!canonicalToken(output.OS) || !canonicalToken(output.Arch))) {
		return e.New(e.CodeVerifyFailed, "artifact %q requires a complete canonical platform", output.Name)
	}
	if output.ChartVersion != "" && (output.Kind != outputFormatHelm || !versionpolicy.Helm(output.ChartVersion)) {
		return e.New(e.CodeVerifyFailed, "artifact %q carries an invalid Helm chart version", output.Name)
	}
	previous := ""
	for _, component := range output.Components {
		if !outputNamePattern.MatchString(component) || component <= previous {
			return e.New(e.CodeVerifyFailed, "artifact %q components must be canonical, sorted and unique", output.Name)
		}
		previous = component
	}
	if output.ExecutableIndex != nil {
		if output.Kind != "executable" || output.ImageIndex != nil || output.Derived != nil || output.Disk != nil || output.OS != "" || output.Arch != "" {
			return e.New(e.CodeVerifyFailed, "executable index requires an executable output without a single platform")
		}
		if err := output.ExecutableIndex.validateOutput(output.Name, output.Digest, output.BuildDigest, output.Components); err != nil {
			return err
		}
	}
	if output.ImageIndex != nil {
		if output.Kind != "oci" || len(output.Components) != 1 || output.OS != "" || output.Arch != "" {
			return e.New(e.CodeVerifyFailed, "image index metadata requires one OCI output component and no single platform")
		}
		if err := output.ImageIndex.validateBuildDigest(output.BuildDigest); err != nil {
			return err
		}
		if output.ImageIndex.Children[0].Component != output.Components[0] {
			return e.New(e.CodeVerifyFailed, "image index child component differs from its output")
		}
	}
	if output.Kind != "disk-image" {
		if output.Disk != nil {
			return e.New(e.CodeVerifyFailed, "artifact %q carries disk metadata for non-disk kind %q", output.Name, output.Kind)
		}
		return nil
	}
	// ADR-14 also records raw build-only delivery bytes before publication.
	// An omitted evidence mode is valid only for that exact payload identity;
	// wrapped outputs still require one of the explicit producer evidence modes.
	rawObservation := output.Disk != nil && output.Disk.EvidenceMode == "" && output.Digest == output.Disk.PayloadDigest
	if output.Disk == nil || !canonical.IsDigest(output.BuildDigest) ||
		!outputNamePattern.MatchString(output.Disk.Producer) ||
		!outputNamePattern.MatchString(output.Disk.Component) ||
		output.Disk.Format != "qcow2" ||
		(output.Disk.Encryption != "none" && output.Disk.Encryption != "luks2") ||
		output.Disk.Size <= 0 || !canonical.IsDigest(output.Disk.PlanDigest) ||
		!canonical.IsDigest(output.Disk.PayloadDigest) ||
		(!rawObservation && output.Disk.EvidenceMode != "build-provenance-v1" && output.Disk.EvidenceMode != "guest-inventory-v1") ||
		output.Disk.Outcome != "succeeded" || !slices.Contains(output.Components, output.Disk.Component) {
		return e.New(e.CodeVerifyFailed, "disk artifact %q lacks an exact successful QCOW2 producer binding", output.Name)
	}
	return nil
}

// ContentDigest is the sole owner of release-content canonical bytes. It sorts
// a defensive copy and excludes repository references, so transport relocation
// cannot change content identity. Frozen output requirements are checked against
// independent observations by the Run owner before it calls this function.
func ContentDigest(outputs []Output) (string, error) {
	if len(outputs) == 0 {
		return "", e.New(e.CodeReleaseIncomplete, "release content contains no outputs")
	}
	sorted := cloneOutputs(outputs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	previous := ""
	content := releaseContentProjection{Artifacts: make([]releaseContentOutput, 0, len(sorted))}
	for i := range sorted {
		output := &sorted[i]
		if err := output.Validate(); err != nil {
			return "", err
		}
		if output.Name == previous || !canonical.IsDigest(output.BuildDigest) {
			return "", e.New(e.CodeVerifyFailed, "release content requires unique named build outputs")
		}
		content.Artifacts = append(content.Artifacts, projectReleaseContentOutput(*output))
		previous = output.Name
	}
	return canonical.Digest(canonical.KindReleaseContent, content)
}

// releaseContentProjection is frozen by ADR-20. Runtime and transport fields,
// including disk observation metadata, remain validated but do not redefine
// the delivered release-content identity.
type releaseContentProjection struct {
	Artifacts []releaseContentOutput `json:"artifacts"`
}

type releaseContentOutput struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Digest      string   `json:"digest"`
	BuildDigest string   `json:"buildDigest"`
	Components  []string `json:"components,omitempty"`
}

func projectReleaseContentOutput(output Output) releaseContentOutput {
	return releaseContentOutput{
		Name: output.Name, Kind: output.Kind, Digest: output.Digest,
		BuildDigest: output.BuildDigest, Components: append([]string(nil), output.Components...),
	}
}

func cloneOutputs(source []Output) []Output {
	result := append([]Output(nil), source...)
	for i := range result {
		result[i].Derived = source[i].Derived.Clone()
		result[i].Components = append([]string(nil), source[i].Components...)
		result[i].Disk = cloneDiskOutput(source[i].Disk)
		result[i].ImageIndex = source[i].ImageIndex.Clone()
		result[i].ExecutableIndex = source[i].ExecutableIndex.Clone()
	}
	return result
}

func cloneDiskOutput(source *DiskOutput) *DiskOutput {
	if source == nil {
		return nil
	}
	clone := *source
	return &clone
}
