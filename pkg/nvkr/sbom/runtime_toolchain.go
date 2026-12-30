// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/cyclonedx"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
)

// RuntimeToolchain describes an in-Run producer and its observed image bytes.
// Callers authenticate the observations and bind Producer to the consumer graph;
// this description grants no authority to execute or publish an image.
type RuntimeToolchain struct {
	Consumer       string
	Producer       ir.ProducedToolchain
	ManifestDigest string
	ConfigDigest   string
}

func runtimeToolchainProperties(res *buildgraph.Resolved, runtimes []RuntimeToolchain) (map[string][]Property, error) {
	props := make(map[string][]Property, len(runtimes))
	for _, runtime := range runtimes {
		if !cyclonedx.CanonicalText(runtime.Producer.Component) || !canonical.IsDigest(runtime.Producer.BuildDigest) ||
			!canonical.IsDigest(runtime.ManifestDigest) || !canonical.IsDigest(runtime.ConfigDigest) {
			return nil, e.New(e.CodeVerifyFailed, "SBOM runtime toolchain lacks exact producer and image identities")
		}
		if _, duplicate := props[runtime.Consumer]; duplicate {
			return nil, e.New(e.CodeVerifyFailed, "SBOM runtime toolchain repeats a consumer")
		}
		matched := false
		for _, component := range res.Components {
			if component.Name == runtime.Consumer && component.FromSource && component.ToolchainFromRun && selectedToolchain(component, target.ExecutableArch(res.Platform)) == "" {
				matched = true
			}
		}
		if !matched {
			return nil, e.New(e.CodeVerifyFailed, "SBOM runtime toolchain requires a selected source consumer without a prebuilt toolchain")
		}
		props[runtime.Consumer] = []Property{
			{Name: "nvkr:toolchainBuildDigest", Value: runtime.Producer.BuildDigest},
			{Name: "nvkr:toolchainComponent", Value: runtime.Producer.Component},
			{Name: "nvkr:toolchainConfigDigest", Value: runtime.ConfigDigest},
			{Name: "nvkr:toolchainManifestDigest", Value: runtime.ManifestDigest},
		}
	}
	for _, component := range res.Components {
		if component.FromSource && component.ToolchainFromRun && props[component.Name] == nil {
			return nil, e.New(e.CodeProvenanceMissing, "SBOM source consumer lacks its in-Run runtime observation")
		}
	}
	return props, nil
}
