// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// DiskGuestInventory is producer-reported inventory captured inside the guest
// before shutdown. It is not independent inspection of the final disk bytes.
const DiskGuestInventory = "guest-inventory-v1"

const DiskGuestInventoryMethod = "guest-syft/v1"

// ForDiskGuestInventory normalizes the last guest scan onto the final QCOW2
// subject. Factory must supply bytes retained by that exact Packer invocation;
// this descriptive projection cannot authenticate a caller-provided report.
func ForDiskGuestInventory(source *BOM, subject string, raw []byte, scanner string) (*BOM, error) {
	if len(raw) == 0 || len(raw) > MaxDocumentBytes || !canonical.IsDigest(scanner) {
		return nil, e.New(e.CodeProvenanceMissing, "guest inventory requires bounded report bytes and a pinned scanner")
	}
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding guest inventory")
	}
	var report struct {
		BOMFormat   string `json:"bomFormat"`
		SpecVersion string `json:"specVersion"`
		Components  []struct {
			Type       string            `json:"type"`
			Name       string            `json:"name"`
			Version    string            `json:"version"`
			PURL       string            `json:"purl"`
			Components []json.RawMessage `json:"components"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &report); err != nil || report.BOMFormat != "CycloneDX" || report.SpecVersion != "1.5" {
		return nil, e.New(e.CodeVerifyFailed, "guest scanner did not return CycloneDX 1.5")
	}
	components := make([]Component, 0, len(report.Components))
	for _, component := range report.Components {
		if len(component.Components) != 0 {
			return nil, e.New(e.CodeVerifyFailed, "guest inventory requires flat components; nested components are unsupported")
		}
		// Syft file entries are evidence locations, not package dependencies.
		// Runtime paths, timestamps and random scanner IDs never enter identity.
		if component.Type == "file" {
			continue
		}
		components = append(components, Component{Type: component.Type, Name: component.Name, Version: component.Version, PURL: component.PURL})
	}
	bom, err := ForSubject(source, subject, "build-output", "")
	if err != nil {
		return nil, err
	}
	bom.Metadata.Component.Type = "operating-system"
	bom, err = WithDependencies(bom, components, DiskGuestInventoryMethod, scanner)
	if err != nil {
		return nil, err
	}
	bom.Metadata.Props = append(bom.Metadata.Props,
		Property{Name: "nvkr:diskEvidence", Value: DiskGuestInventory},
		Property{Name: "nvkr:diskInspection", Value: "producer-guest"},
		Property{Name: "nvkr:diskInventoryScope", Value: "before-shutdown"})
	sort.Slice(bom.Metadata.Props, func(i, j int) bool { return bom.Metadata.Props[i].Name < bom.Metadata.Props[j].Name })
	if err := ValidateDiskGuestInventory(bom); err != nil {
		return nil, err
	}
	return bom, nil
}

// ValidateDiskGuestInventory checks signed descriptive vocabulary. The release
// verifier independently authenticates the final payload and output membership.
func ValidateDiskGuestInventory(bom *BOM) error {
	if err := bom.Validate(); err != nil {
		return err
	}
	packages := 0
	for _, component := range bom.Components {
		if component.Type != "operating-system" && component.Type != "file" {
			packages++
		}
	}
	if packages == 0 || bom.Metadata.Component.Type != "operating-system" {
		return e.New(e.CodeProvenanceMissing, "guest inventory requires a nonempty OS dependency inventory")
	}
	props := map[string]string{}
	for _, p := range bom.Metadata.Props {
		props[p.Name] = p.Value
		if strings.HasPrefix(p.Name, "nvkr:diskInspect") && p.Name != "nvkr:diskInspection" || p.Name == "nvkr:diskCodecDigest" || p.Name == "nvkr:inspectionInputDigest" {
			return e.New(e.CodeVerifyFailed, "guest inventory cannot claim independent inspection or reconciliation")
		}
	}
	if props["nvkr:diskEvidence"] != DiskGuestInventory || props["nvkr:diskInspection"] != "producer-guest" ||
		props["nvkr:diskInventoryScope"] != "before-shutdown" || props["nvkr:evidenceStage"] != "build-output" ||
		props["nvkr:dependencyInspection"] != DiskGuestInventoryMethod || !canonical.IsDigest(props["nvkr:dependencyScannerDigest"]) {
		return e.New(e.CodeProvenanceMissing, "guest inventory omits its producer scope or scanner binding")
	}
	return nil
}
