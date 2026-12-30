// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
)

// Metadata limits (ADR-35 section 1). Metadata is a generic map of facts about
// the run that the schema does not model. It carries no authority, and nothing
// in it is a secret: values are recorded and printed verbatim.
const (
	MaxMetadataEntries    = 16
	MaxMetadataKeyBytes   = 64
	MaxMetadataValueBytes = 256
)

var metadataKey = regexp.MustCompile(`^[a-z0-9._/-]{1,64}$`)

// metadataProblem says what is wrong with a metadata map, or returns "" when it
// is valid. It checks keys in order and names neither a key nor a value, so a
// refusal never repeats what a caller supplied.
func metadataProblem(metadata map[string]string) string {
	if len(metadata) > MaxMetadataEntries {
		return "has more than 16 entries"
	}
	for _, key := range slices.Sorted(maps.Keys(metadata)) {
		if !metadataKey.MatchString(key) {
			return "has a key that is not 1 to 64 characters of lowercase letters, digits, '.', '_', '-' and '/'"
		}
		if problem := metadataValueProblem(metadata[key]); problem != "" {
			return "has a value " + problem
		}
	}
	return ""
}

// ValidMetadataValue reports whether value can be carried as one metadata value,
// such as a validation target id a result names under the key target.
func ValidMetadataValue(value string) bool { return metadataValueProblem(value) == "" }

// metadataValueProblem says what is wrong with one metadata value, or returns "".
// It names nothing from the value.
func metadataValueProblem(value string) string {
	switch {
	case value == "":
		return "that is empty"
	case len(value) > MaxMetadataValueBytes:
		return "of more than 256 bytes"
	case !utf8.ValidString(value):
		return "that is not valid UTF-8"
	case !safetext.Valid(value, MaxMetadataValueBytes, false):
		return "with a control or format character or a non-ASCII separator"
	}
	return ""
}

// ParseMetadata reads repeated key=value entries, each split at its first '=', so
// a value may hold '='. It refuses an entry without '=', a repeated key and any
// map that metadataProblem refuses, and returns nil for no entries.
func ParseMetadata(entries []string) (map[string]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	metadata := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			return nil, usage("--metadata requires key=value")
		}
		if _, repeated := metadata[key]; repeated {
			return nil, usage("--metadata repeats a key")
		}
		metadata[key] = value
	}
	if problem := metadataProblem(metadata); problem != "" {
		return nil, usage("--metadata " + problem)
	}
	return metadata, nil
}
