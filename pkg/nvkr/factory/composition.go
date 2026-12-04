// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// CompositePlanSchemaVersion is the Plan major that carries a composition
// record. Plain-Definition Plans keep PlanSchemaVersion and their bytes.
const CompositePlanSchemaVersion = "nvkr.dev/run-plan/v6"

// CompositionRecord is the definition-owned record carried by composite Plans.
type CompositionRecord = authored.CompositionRecord

func newCompositionRecord(composition authored.Composition) (*CompositionRecord, error) {
	return authored.NewCompositionRecord(composition)
}

// compileComposition compiles an admitted composite's effective Definition
// through the ordinary compiler, then binds the composition record.
func compileComposition(ctx context.Context, composition authored.Composition, environmentPath string, environment authored.Environment,
	generatorVersion string, loadStack func(context.Context, authored.Catalog) (*catalog.Stack, error),
) (*Plan, error) {
	if err := admitCompositeEnvironment(environment); err != nil {
		return nil, err
	}
	record, err := newCompositionRecord(composition)
	if err != nil {
		return nil, err
	}
	plan, err := compileDocumentsFor(ctx, composition.Path(), composition.Effective(), environmentPath, environment, generatorVersion, loadStack, record)
	if err != nil {
		return nil, err
	}
	if plan.DefinitionDigest != composition.Digest() {
		return nil, e.New(e.CodeUnverifiedRef, "composite Plan does not bind the admitted composite digest")
	}
	return plan, nil
}

// admitDefinitionForm keeps named development bundles composite-only. The
// single fixed development layout admits either form (ADR-26 §9).
func admitDefinitionForm(environment authored.Environment, record *CompositionRecord) error {
	if record != nil {
		return admitCompositeEnvironment(environment)
	}
	if environment.GitHubDevelopment && environment.GitHubBundle != "" {
		return e.New(e.CodeEngineCapability, "githubDevelopment does not support a named githubBundle for a plain Definition")
	}
	return nil
}

// admitCompositeEnvironment refuses execution modes ADR-26 does not admit for
// composites before any catalog work. Only the captured multi-source runtime
// route preserves composition and exact-input qualification replay.
func admitCompositeEnvironment(environment authored.Environment) error {
	if environment.GitHubRuntimePlan && len(environment.GitHubRuntimeSources) == 0 {
		return e.New(e.CodeEngineCapability, "composite runtime Plans require githubRuntimeSources")
	}
	return nil
}

// checkCrossMemberProducers enforces ADR-26 §3 on every composite Plan
// validation: outputs of different members that select one (component,
// platform) must resolve the identical effective producer unless the composite
// declares both members as variants of that component. Variants inside one
// member keep ADR-11 semantics.
func checkCrossMemberProducers(plan Plan, record *CompositionRecord) error {
	type producer struct {
		member string
		bytes  []byte
	}
	seen := map[string][]producer{}
	// Record validation binds every attribution to a member or an explicit
	// composite-owned declaration. An empty member is an owner, not an omission.
	owners := make(map[string]string, len(record.Outputs))
	for _, attribution := range record.Outputs {
		owners[attribution.Output] = attribution.Member
	}
	for _, build := range plan.Builds {
		output, _, _ := strings.Cut(build.Name, "/")
		if tool, internal := plan.internalToolForTarget(build.Name); internal {
			// Internal runtime Builds belong to their exact consuming output,
			// and participate in the same cross-member producer comparison.
			// Input admission also runs before the executable graph is restored.
			// Derive membership from the admitted Definition, never Graph.Nodes.
			output = ""
			for _, consumer := range plan.Definition.Outputs {
				for _, selected := range consumer.RuntimeTools {
					if selected != tool.Name {
						continue
					}
					if output != "" && output != consumer.Name {
						return e.New(e.CodeEngineCapability, "composite runtime %q crosses output owners", tool.Name)
					}
					output = consumer.Name
				}
			}
		}
		member, ok := owners[output]
		if !ok {
			return e.New(e.CodeUnverifiedRef, "native build %q has no attributed output", build.Name)
		}
		for _, component := range build.ResolvedComponents {
			resolved, err := canonical.Marshal(component)
			if err != nil {
				return e.Wrap(e.CodeInternal, err, "encoding producer %q", component.Name)
			}
			key := component.Name + "\x00" + build.Platform
			for _, previous := range seen[key] {
				if previous.member != member && !bytes.Equal(previous.bytes, resolved) && !record.DeclaresVariant(component.Name, previous.member, member) {
					return e.New(e.CodeInvalidCatalog, "members %q and %q select divergent producers for component %q on %s without a declared variant",
						previous.member, member, component.Name, build.Platform)
				}
			}
			seen[key] = append(seen[key], producer{member: member, bytes: resolved})
		}
	}
	return nil
}
