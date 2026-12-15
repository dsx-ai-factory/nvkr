// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import "github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/cyclonedx"

type Component = cyclonedx.Component

type Hash = cyclonedx.Hash

type Property = cyclonedx.Property

type Scanner = cyclonedx.Scanner

type DependencyInventory = cyclonedx.DependencyInventory

func ValidateComponent(field string, component Component) error {
	return cyclonedx.ValidateComponent(field, component)
}

func cloneComponent(component Component) Component {
	copy := component
	copy.Hashes = append([]Hash(nil), component.Hashes...)
	copy.Properties = append([]Property(nil), component.Properties...)
	return copy
}
