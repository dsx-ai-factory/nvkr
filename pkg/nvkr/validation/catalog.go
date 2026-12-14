// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"regexp"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
)

// envelope carries a versioned document's apiVersion and kind.
type envelope struct {
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`
	Kind       string `json:"kind" yaml:"kind"`
}

var segment = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

func validID(id string) bool {
	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if !segment.MatchString(p) {
			return false
		}
	}
	return true
}
func usage(message string) error { return e.New(e.CodeUsage, "%s", message) }
func validText(s string) bool    { return safetext.Valid(s, 4096, false) }
func unique(values []string) bool {
	seen := map[string]bool{}
	for _, s := range values {
		if !validText(s) || seen[s] {
			return false
		}
		seen[s] = true
	}
	return true
}
