// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"encoding/hex"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	executableTypeAnnotation = "com.nvidia.artifact.type"
	executablePathAnnotation = "com.nvidia.binary.path"
	ociIdentityPrefix        = "org.opencontainers.image."
)

// ExecutableSourceAnnotationPolicy describes packaging, not registry permission.
// Publication must select it from its independently admitted credential profile.
type ExecutableSourceAnnotationPolicy string

const (
	ExecutableSourceIncluded ExecutableSourceAnnotationPolicy = "include-source"
	ExecutableSourceOmitted  ExecutableSourceAnnotationPolicy = "omit-source"
)

// ExecutableSourceIdentity contains pinned source descriptions. It is not proof
// of acquisition or provenance. A caller must supply the pinned source of every
// selected producer that has one, and set ExecutableIndexIdentity.UnpinnedProducers
// for any that does not.
type ExecutableSourceIdentity struct {
	Repository      string `json:"repository"`
	Tag             string `json:"tag,omitempty"`
	Commit          string `json:"commit"`
	SourceDateEpoch int64  `json:"sourceDateEpoch"`
}

// ExecutableIndexIdentity fixes descriptive annotations before packaging.
// Omit-source is used by the independent-credential GHCR profile; all other
// applicable annotations remain identical.
type ExecutableIndexIdentity struct {
	Purpose      string                           `json:"purpose"`
	Sources      []ExecutableSourceIdentity       `json:"sources"`
	SourcePolicy ExecutableSourceAnnotationPolicy `json:"sourcePolicy"`
	// UnpinnedProducers records a selected producer without a pinned source, such
	// as a pinned-tool file companion. Its sources are then never shared, and at
	// least one selected producer must still have a pinned source.
	UnpinnedProducers bool `json:"unpinnedProducers,omitempty"`
}

func (identity ExecutableIndexIdentity) annotations() (map[string]string, error) {
	if !canonicalToken(identity.Purpose) || !utf8.ValidString(identity.Purpose) || len(identity.Purpose) > 1024 ||
		len(identity.Sources) == 0 || len(identity.Sources) > maxDeliveryObjects ||
		(identity.SourcePolicy != ExecutableSourceIncluded && identity.SourcePolicy != ExecutableSourceOmitted) {
		return nil, e.New(e.CodeInvalidCatalog, "executable index requires a purpose, pinned sources and explicit source-annotation policy")
	}
	common := identity.Sources[0]
	shared := !identity.UnpinnedProducers
	for _, source := range identity.Sources {
		u, err := url.Parse(source.Repository)
		_, commitErr := hex.DecodeString(source.Commit)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			!canonicalToken(source.Repository) || !utf8.ValidString(source.Repository) || !utf8.ValidString(source.Tag) ||
			len(source.Repository) > 4096 || len(source.Tag) > 1024 ||
			(source.Tag != "" && !canonicalToken(source.Tag)) || len(source.Commit) != 40 || commitErr != nil ||
			source.Commit != strings.ToLower(source.Commit) || source.SourceDateEpoch < 0 || source.SourceDateEpoch > 253402300799 {
			return nil, e.New(e.CodeInvalidCatalog, "executable index source must have an HTTPS repository, full commit and bounded pinned epoch")
		}
		shared = shared && source == common
	}
	annotations := map[string]string{ociIdentityPrefix + "title": identity.Purpose, executableTypeAnnotation: "binary"}
	if shared {
		annotations[ociIdentityPrefix+"revision"] = common.Commit
		annotations[ociIdentityPrefix+"created"] = time.Unix(common.SourceDateEpoch, 0).UTC().Format(time.RFC3339)
		if common.Tag != "" {
			annotations[ociIdentityPrefix+"version"] = common.Tag
		}
		if identity.SourcePolicy == ExecutableSourceIncluded {
			annotations[ociIdentityPrefix+"source"] = common.Repository
		}
	}
	return annotations, nil
}
