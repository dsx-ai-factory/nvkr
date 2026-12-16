// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/prealloc"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
)

// maxDescriptionBytes bounds a release description read by DecodeDescription.
const maxDescriptionBytes = 16 << 20

type outputFacts struct {
	ociURL string
	digest string
}

// Facts holds the two facts a template may read for each output of a Release.
// It is built from a description and carries no authority of its own.
type Facts struct {
	outputs map[string]outputFacts
	known   map[string]bool
}

// FactsFromDescription reads each output's manifest digest and published
// location. It refuses duplicate names, a non-canonical digest and a bad
// present reference, and never synthesizes a location for an output that has
// none. It does not read the description's output selection.
func FactsFromDescription(description releaseview.Description) (Facts, error) {
	facts := Facts{
		outputs: make(map[string]outputFacts, len(description.Outputs)),
		known:   make(map[string]bool, prealloc.Hint(len(description.Outputs), len(description.Outputs))),
	}
	for _, output := range description.Outputs {
		if !outputNamePattern.MatchString(output.Name) {
			return Facts{}, e.New(e.CodeInvalidCatalog, "release description has invalid output name %q", output.Name)
		}
		if _, dup := facts.outputs[output.Name]; dup {
			return Facts{}, e.New(e.CodeInvalidCatalog, "release description repeats output %q", output.Name)
		}
		if !canonical.IsDigest(output.Digest) {
			return Facts{}, e.New(e.CodeInvalidCatalog, "release description output %q has a non-canonical digest", output.Name)
		}
		held := outputFacts{digest: output.Digest}
		if output.Reference != "" {
			// ValidatePublicationReference accepts an "oci://" prefix as a
			// repository path, so a URL scheme is refused here.
			if strings.Contains(output.Reference, "://") {
				return Facts{}, e.New(e.CodeInvalidCatalog, "release description output %q reference must not carry a URL scheme", output.Name)
			}
			if err := delivery.ValidatePublicationReference(output.Reference); err != nil {
				return Facts{}, e.Wrap(e.CodeInvalidCatalog, err, "release description output %q has an invalid reference", output.Name)
			}
			repository, digest, _ := strings.Cut(output.Reference, "@")
			if digest != output.Digest {
				return Facts{}, e.New(e.CodeInvalidCatalog, "release description output %q reference digest differs from its digest", output.Name)
			}
			held.ociURL = locationPrefix + repository
			facts.known[held.ociURL] = true
		}
		facts.outputs[output.Name] = held
		facts.known[held.digest] = true
	}
	return facts, nil
}

// DecodeDescription strictly decodes the JSON presentation of a release
// description. The result is a description, not a receipt.
func DecodeDescription(raw []byte) (releaseview.Description, error) {
	var description releaseview.Description
	if len(raw) == 0 || len(raw) > maxDescriptionBytes {
		return description, e.New(e.CodeInvalidCatalog, "release description must contain 1 to %d bytes", maxDescriptionBytes)
	}
	if err := canonical.ValidateFoldedJSONDocument(raw); err != nil {
		return releaseview.Description{}, e.Wrap(e.CodeInvalidCatalog, err, "release description is not a valid JSON document")
	}
	if err := canonical.RejectFieldAliases(raw, &description); err != nil {
		return releaseview.Description{}, e.Wrap(e.CodeInvalidCatalog, err, "release description has a case-folded member name")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&description); err != nil {
		return releaseview.Description{}, e.Wrap(e.CodeInvalidCatalog, err, "decoding release description")
	}
	if decoder.More() {
		return releaseview.Description{}, e.New(e.CodeInvalidCatalog, "release description has trailing data")
	}
	if description.SchemaVersion != releaseview.DescriptionSchemaVersion {
		return releaseview.Description{}, e.New(e.CodeInvalidCatalog, "release description schemaVersion must be %q", releaseview.DescriptionSchemaVersion)
	}
	return description, nil
}
