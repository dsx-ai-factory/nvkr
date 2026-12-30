// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestCatalogToolsAndDerivedPublication(t *testing.T) {
	t.Chdir(nvkefixture.Root(t))
	definitionPath := "docs/examples/nvke-module-tags/definition.yaml"
	environmentPath := "docs/examples/nvke-module-tags/environment-local.yaml"
	definition, err := LoadDefinition(t.Context(), definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	environment, err := LoadEnvironment(t.Context(), environmentPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*Environment)
	}{
		{"valid", func(*Environment) {}},
		{"arm64 scanner", func(v *Environment) { v.UtilityPlatform = "linux/arm64" }},
		{"arm64 signer", func(v *Environment) {
			v.UtilityPlatform = "linux/arm64"
			v.Signing = &Signing{Mode: "cosign", Identity: "builder", Issuer: "issuer"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, v := definition, environment
			tc.change(&v)
			plan, err := Compile(t.Context(), definitionPath, d, environmentPath, v, "test")
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Targets) != 1 || len(plan.Routes) != 1 {
				t.Fatal("publication must have exactly one repository route")
			}
			if plan.Targets["release"].Ref != "127.0.0.1:5000/nvke/releases" || plan.Routes[0].Input != "package/release" {
				t.Fatal("wrong shared publication target")
			}
			roots := 0
			for _, node := range plan.Graph.Nodes {
				if node.Kind == "package" && node.PackageKind == "oci-root" {
					roots++
				}
			}
			if roots != 1 {
				t.Fatalf("got %d publication roots, want one", roots)
			}

			found := false
			foundSigner := false
			wantSigner := v.Signing != nil && v.Signing.Mode == "cosign"
			for _, node := range plan.Graph.Nodes {
				if node.ID == "tool/"+d.CosignTool {
					if !wantSigner {
						t.Fatal("dry-run acquired unused signer")
					}
					foundSigner = true
					pin, err := plan.CatalogSnapshot.SelectTool(d.CosignTool, v.UtilityPlatform)
					if err != nil || pin.Platform != v.UtilityPlatform || node.ExecutableDigest != pin.ExecutableDigest {
						t.Fatalf("signer does not bind %s pin: %+v, %v", v.UtilityPlatform, node, err)
					}
				}
				if node.ID == "tool/"+d.SBOMTool {
					found = true
					pin, err := plan.CatalogSnapshot.SelectTool(d.SBOMTool, v.UtilityPlatform)
					if err != nil || node.ExecutableDigest != pin.ExecutableDigest {
						t.Fatalf("scanner does not bind %s pin: %+v, %v", v.UtilityPlatform, node, err)
					}
				}
			}
			if !found {
				t.Fatal("catalog scanner was not acquired")
			}
			if wantSigner && !foundSigner {
				t.Fatal("catalog signer was not acquired")
			}
		})
	}

	type inputs struct {
		definition  Definition
		environment Environment
	}
	baseline := func() inputs {
		d, v := definition, environment
		// Exclude the scanner so only the signer can report a missing pin.
		d.SBOMTool = ""
		// Unlike cosign-module-tags, cosign is pinned only for linux/amd64.
		d.CosignTool = "cosign"
		v.Signing = &Signing{Mode: "cosign", Identity: "builder", Issuer: "issuer"}
		return inputs{d, v}
	}
	compile := func(in inputs) error {
		_, err := Compile(t.Context(), definitionPath, in.definition, environmentPath, in.environment, "test")
		return err
	}
	if err := testutil.CheckGuards(baseline, compile, []testutil.GuardCase[inputs]{
		{Name: "unknown scanner", Change: func(in *inputs) { in.definition.SBOMTool = "missing-scanner" },
			Code: e.CodeUnpinnedSource, Detail: `selected catalog tool "missing-scanner" has no pin`},
		{Name: "signer missing platform", Change: func(in *inputs) { in.environment.UtilityPlatform = "linux/arm64" },
			Code: e.CodeEngineCapability, Detail: "tool has no pinned executable for linux/arm64"},
		{Name: "missing signer selection", Change: func(in *inputs) { in.definition.CosignTool = "" },
			Code: e.CodeTrustPolicyMissing, Detail: "requires Definition.cosignTool"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEnvironmentRejectsRemovedAuthoringFields(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/examples/nvke-module-tags/environment-local.yaml")
	if err != nil {
		t.Fatal(err)
	}
	load := func(document string) error {
		p := filepath.Join(t.TempDir(), "environment.yaml")
		if err := os.WriteFile(p, []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadEnvironment(t.Context(), p)
		return err
	}
	var cases []testutil.GuardCase[string]
	for _, field := range []string{"tools: {}", "destinations: {}", "publish: {}", "sbomTool: syft"} {
		name, _, _ := strings.Cut(field, ":")
		cases = append(cases, testutil.GuardCase[string]{
			Name: name, Change: func(doc *string) { *doc += "\n" + field + "\n" },
			Code: e.CodeInvalidCatalog, Detail: "parsing environment", CauseDetail: `unknown field "` + name + `"`,
		})
	}
	if err := testutil.CheckGuards(func() string { return string(raw) }, load, cases); err != nil {
		t.Fatal(err)
	}
}
