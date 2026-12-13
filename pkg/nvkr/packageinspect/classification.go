// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"slices"
	"strings"
)

type packageKey struct{ name, version, format, architecture string }

const (
	// Property names emitted and consumed by the NVKR inspection report.
	ContentClassProperty        = "nvkr:packageContentClass"
	PackageFormatProperty       = "nvkr:packageFormat"
	PackageArchitectureProperty = "nvkr:packageArchitecture"
	ContainedInProperty         = "nvkr:containedIn"
	ClassFilesystem             = "filesystem"
	ClassContainer              = "container"
	ClassDebianArchive          = "debian-archive"
)

// This class describes the actual observation operation, not installed origin.
// Native scanner fields are projected separately; they cannot author this key.
func withContentClass(components []Component, class string) []Component {
	result := make([]Component, len(components))
	for index, component := range components {
		result[index] = cloneComponent(component)
		result[index].Properties = append(result[index].Properties, Property{Name: ContentClassProperty, Value: class})
		slices.SortFunc(result[index].Properties, func(a, b Property) int { return strings.Compare(a.Name, b.Name) })
	}
	return result
}
