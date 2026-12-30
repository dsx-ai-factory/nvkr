// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ImagerInventoryMethod describes mkosi's target dpkg database before cleanup,
// not a scan of the compressed UKI or an inventory of build inputs.
const ImagerInventoryMethod = "mkosi-manifest/v1"

// MaxImagerInventoryBytes bounds the whole report, checksum line included, for
// its collector and every consumer of a producer result.
const MaxImagerInventoryBytes = 128 << 10

type mkosiManifest struct {
	Version int `json:"manifest_version"`
	Config  struct {
		Name         string `json:"name"`
		Version      string `json:"version"`
		Distribution string `json:"distribution"`
		Release      string `json:"release"`
		Architecture string `json:"architecture"`
		OutputFormat string `json:"output_format"`
	} `json:"config"`
	Packages []struct {
		Type         string `json:"type"`
		Name         string `json:"name"`
		Version      string `json:"version"`
		Architecture string `json:"architecture"`
	} `json:"packages"`
	Extension *struct{} `json:"extension"`
}

var (
	imagerPackageName    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)
	imagerPackageVersion = regexp.MustCompile(`^[0-9][A-Za-z0-9.+~:-]*$`)
)

// WithImagerInventory projects the same-build report onto the observed EFI.
// The producer prefixes mkosi's JSON with sha256sum's line for the exported file.
func WithImagerInventory(source *BOM, platform, report string) (*BOM, error) {
	if err := source.Validate(); err != nil {
		return nil, err
	}
	if report == "" {
		return nil, e.New(e.CodeProvenanceMissing, "missing in-build imager inventory")
	}
	if len(report) > MaxImagerInventoryBytes {
		return nil, e.New(e.CodeVerifyFailed, "mkosi inventory exceeds %d bytes", MaxImagerInventoryBytes)
	}
	root := source.Metadata.Component
	checksum, document, ok := strings.Cut(report, "\n")
	if !ok || len(root.Hashes) != 1 || checksum != root.Hashes[0].Content+"  qcow-imager.efi" {
		return nil, e.New(e.CodeVerifyFailed, "mkosi inventory does not describe the observed EFI")
	}
	var manifest mkosiManifest
	raw := []byte(document)
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return nil, err
	}
	if err := canonical.RejectFieldAliases(raw, &manifest); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding mkosi package manifest")
	}
	arch := strings.TrimPrefix(platform, "linux/")
	machine := map[string]string{"linux/amd64": "x86-64", "linux/arm64": "arm64"}[platform]
	config := manifest.Config
	switch {
	case machine == "" || root.Name != "qcow-imager-"+arch:
		return nil, e.New(e.CodeVerifyFailed, "mkosi subject must be the native qcow-imager component for %q", platform)
	case manifest.Version != 1:
		return nil, e.New(e.CodeVerifyFailed, "mkosi manifest_version must be 1")
	case manifest.Extension == nil:
		return nil, e.New(e.CodeVerifyFailed, "mkosi extension must be an empty object")
	case config.Name == "":
		return nil, e.New(e.CodeVerifyFailed, "mkosi config.name is required")
	case config.Architecture != machine:
		return nil, e.New(e.CodeVerifyFailed, "mkosi config.architecture must be %s", machine)
	case config.OutputFormat != "uki":
		return nil, e.New(e.CodeVerifyFailed, "mkosi config.output_format must be uki")
	case config.Distribution != "ubuntu":
		return nil, e.New(e.CodeVerifyFailed, "mkosi config.distribution must be ubuntu")
	case config.Release != "resolute":
		return nil, e.New(e.CodeVerifyFailed, "mkosi config.release must be resolute")
	}
	var components []Component
	seen := make(map[string]bool)
	for i, pkg := range manifest.Packages {
		switch {
		case pkg.Type != "deb":
			return nil, e.New(e.CodeVerifyFailed, "mkosi packages[%d].type must be deb", i)
		case !imagerPackageName.MatchString(pkg.Name):
			return nil, e.New(e.CodeVerifyFailed, "invalid mkosi packages[%d].name", i)
		case !imagerPackageVersion.MatchString(pkg.Version):
			return nil, e.New(e.CodeVerifyFailed, "invalid mkosi packages[%d].version", i)
		case pkg.Architecture != arch && pkg.Architecture != "all":
			return nil, e.New(e.CodeVerifyFailed, "mkosi packages[%d].architecture must be %s or all", i, arch)
		case seen[pkg.Name]:
			return nil, e.New(e.CodeVerifyFailed, "duplicate mkosi packages[%d].name", i)
		}
		seen[pkg.Name] = true
		components = append(components, Component{
			Type: "library", Name: pkg.Name, Version: pkg.Version,
			PURL: imagerPURL(pkg.Name, pkg.Version, pkg.Architecture),
		})
	}
	return withDependencies(source, components, ImagerInventoryMethod, "", nil)
}

func imagerPURL(name, version, arch string) string {
	return "pkg:deb/ubuntu/" + url.QueryEscape(name) + "@" + url.QueryEscape(version) + "?arch=" + arch + "&distro=resolute"
}

func validateImagerInventory(bom *BOM, artifact string) error {
	arch := strings.TrimPrefix(artifact, "qcow-imager-")
	root := bom.Metadata.Component
	if (artifact != "qcow-imager-amd64" && artifact != "qcow-imager-arm64") || root.Type != "file" ||
		!slices.Contains(root.Properties, Property{Name: "nvkr:outputType", Value: "host-package"}) ||
		!slices.Contains(root.Properties, Property{Name: "nvkr:fromSource", Value: "true"}) {
		return e.New(e.CodeVerifyFailed, "mkosi inventory requires a source-built EFI subject")
	}
	seen := make(map[string]bool)
	for _, c := range bom.Components {
		if c.Type != "library" || !imagerPackageName.MatchString(c.Name) || !imagerPackageVersion.MatchString(c.Version) ||
			seen[c.Name] || len(c.Hashes)+len(c.Properties) != 0 ||
			(c.PURL != imagerPURL(c.Name, c.Version, arch) && c.PURL != imagerPURL(c.Name, c.Version, "all")) {
			return e.New(e.CodeVerifyFailed, "invalid mkosi package identity")
		}
		seen[c.Name] = true
	}
	return nil
}
