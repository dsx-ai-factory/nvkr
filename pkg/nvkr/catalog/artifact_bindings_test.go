// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const bindingsHeader = "apiVersion: aicr.run/v1beta1\nkind: ArtifactBindings\n"

func TestArtifactBindingsNames(t *testing.T) {
	for _, test := range []struct {
		name, body string
		formats    map[string]string
		offending  string
	}{
		{name: "chart and architecture neutral image", body: "charts: {chart: {component: helm}}\nimages: {index: {targets: []}}\n", formats: map[string]string{"chart": "helm-oci", "index": "oci"}},
		{name: "unselected binding supplied", body: "charts: {unselected: {component: unused}}", formats: map[string]string{"unselected": "helm-oci"}},
		{name: "unselected binding missing", body: "charts: {unselected: {component: unused}}", offending: "unselected"},
		{name: "explicit ignore", body: "ignoredArtifacts: {extra: {reason: outside recipe}}", formats: map[string]string{"extra": "oci"}},
		{name: "unused ignore", body: "ignoredArtifacts: {extra: {reason: outside recipe}}"},
		{name: "wrong kind", body: "charts: {image: {component: helm}}", formats: map[string]string{"image": "oci"}, offending: "image"},
		{name: "unbound entry", body: "charts: {}", formats: map[string]string{"missing": "helm-oci"}, offending: "missing"},
		{name: "ignore does not admit other output types", body: "ignoredArtifacts: {binary: {reason: unused}}", formats: map[string]string{"binary": "executable"}, offending: "binary"},
		// Selection is intentionally absent from this interface. A selected Helm
		// component with no chart binding leaves no name to check; only the pinned
		// AICR resolver can establish selected-component coverage.
		{name: "selected Helm component without binding passes name check", body: "charts: {}\nimages: {}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bindings, err := decodeArtifactBindings([]byte(bindingsHeader+test.body), "bindings.yaml")
			if err != nil {
				t.Fatal(err)
			}
			err = bindings.validateInventoryNames(test.formats)
			if test.offending == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if pinErrorCode(err) != e.CodeInvalidCatalog || !strings.Contains(err.Error(), test.offending) {
				t.Fatalf("expected invalid-catalog naming %q, got %v", test.offending, err)
			}
		})
	}
}

func TestArtifactBindingsMalformed(t *testing.T) {
	for _, test := range []struct{ name, document, offending string }{
		{"unknown version", "apiVersion: other/v1\nkind: ArtifactBindings", "apiVersion"},
		{"unknown kind", "apiVersion: aicr.run/v1beta1\nkind: Inventory", "kind"},
		{"missing header", "charts: {}", "apiVersion"},
		{"unknown field", bindingsHeader + "other: {}", "other"},
		{"duplicate section", bindingsHeader + "charts: {}\ncharts: {}", "charts"},
		{"duplicate name", bindingsHeader + "charts: {repeat: {}, repeat: {}}", "repeat"},
		{"duplicate target field", bindingsHeader + "charts: {chart: {component: x, component: y}}", "component"},
		{"overlapping kinds", bindingsHeader + "charts: {both: {}}\nimages: {both: {}}", "both"},
		{"overlapping ignore", bindingsHeader + "charts: {both: {}}\nignoredArtifacts: {both: {}}", "both"},
		{"empty name", bindingsHeader + "charts: {'': {}}", "charts"},
		{"whitespace name", bindingsHeader + "charts: {' chart': {}}", "chart"},
		{"numeric name", bindingsHeader + "charts: {123: {}}", "charts"},
		{"section sequence", bindingsHeader + "charts: []", "charts"},
		{"null section", bindingsHeader + "charts: null", "charts"},
		{"null binding", bindingsHeader + "charts: {chart: null}", "chart"},
		{"scalar binding", bindingsHeader + "charts: {chart: target}", "chart"},
		{"key anchor", bindingsHeader + "charts: {&k chart: {}}", "chart"},
		{"anchor", bindingsHeader + "charts: {chart: &c {}}", "chart"},
		{"merge", bindingsHeader + "charts: {<<: {chart: {}}}", "charts"},
		{"second document", bindingsHeader + "---\n{}", "document"},
		{"non mapping", "[]", "document"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := decodeArtifactBindings([]byte(test.document), "bindings.yaml")
			if pinErrorCode(err) != e.CodeInvalidCatalog || !strings.Contains(err.Error(), test.offending) {
				t.Fatalf("expected invalid-catalog naming %q, got %v", test.offending, err)
			}
		})
	}
}

func TestArtifactBindingsBoundedReader(t *testing.T) {
	validPrefix := bindingsHeader + "charts: {}\n#"
	atLimit := validPrefix + strings.Repeat("x", int(MaxCatalogFileBytes)-len(validPrefix))
	for _, test := range []struct {
		name, path string
		raw        []byte
		code       e.Code
	}{
		{name: "captured provider", path: "recipes/artifacts/bindings.yaml", raw: []byte(bindingsHeader + "charts: {}")},
		{name: "exact limit", path: "bindings.yaml", raw: []byte(atLimit)},
		{name: "oversized", path: "bindings.yaml", raw: []byte(atLimit + "x"), code: e.CodeInvalidCatalog},
		{name: "escaping path", path: "../bindings.yaml", raw: []byte(bindingsHeader), code: e.CodeInvalidCatalog},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := &countedContextProvider{file: test.raw}
			provider, err := BindContext(t.Context(), source)
			if err != nil {
				t.Fatal(err)
			}
			_, err = readArtifactBindings(provider, test.path)
			if pinErrorCode(err) != test.code {
				t.Fatalf("got %v, want %s", err, test.code)
			}
			if source.legacyCalls != 0 {
				t.Fatal("reader used context-free I/O")
			}
			if test.name == "escaping path" && source.contextCalls != 0 {
				t.Fatal("unsafe path reached input provider")
			}
		})
	}
}

func TestInventoryBindingsCapturedContent(t *testing.T) {
	for _, test := range []struct {
		name      string
		component Component
		formats   map[string]string
		offending string
	}{
		{name: "optional bindings"},
		{name: "captured bytes", component: Component{BuilderType: "release-inventory", Bindings: "recipes/bindings.yaml", BindingsContent: bindingsHeader + "charts: {chart: {component: helm}}"}, formats: map[string]string{"chart": "helm-oci"}},
		{name: "missing captured bytes", component: Component{BuilderType: "release-inventory", Bindings: "recipes/bindings.yaml"}, offending: "bindings.yaml"},
		{name: "content without path", component: Component{BindingsContent: bindingsHeader}, offending: "bindingsContent"},
		{name: "wrong builder", component: Component{BuilderType: BuilderPinnedTool, Bindings: "bindings.yaml", BindingsContent: bindingsHeader}, offending: "release-inventory"},
		{name: "unsafe path", component: Component{BuilderType: "release-inventory", Bindings: "../bindings.yaml", BindingsContent: bindingsHeader}, offending: "../bindings.yaml"},
		{name: "changed names", component: Component{BuilderType: "release-inventory", Bindings: "bindings.yaml", BindingsContent: bindingsHeader + "charts: {changed: {}}"}, formats: map[string]string{"chart": "helm-oci"}, offending: "changed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.component.ValidateInventoryBindings(test.formats)
			if test.offending == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if pinErrorCode(err) != e.CodeInvalidCatalog || !strings.Contains(err.Error(), test.offending) {
				t.Fatalf("expected invalid-catalog naming %q, got %v", test.offending, err)
			}
		})
	}
}

func TestInventoryBindingsCatalogCapture(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			registry := `apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
sources: {}
components:
  inventory:
    builderType: release-inventory
    schema: aicr-inventory-v1
    platforms: [` + platform + `]
    outputType: file
    artifactPath: inventory.yaml
    bindings: recipes/artifacts/bindings.yaml
    materials: {chart: chart-output, image: image-index}
`
			raw := bindingsHeader + "charts: {chart: {component: helm}}\nimages: {image: {targets: []}}\n"
			provider := bytesProvider{
				RegistryFile:                      []byte(registry),
				LockFile:                          []byte("apiVersion: nvkr.dev/lock/v1\nkind: PinLock\npins: {}\n"),
				"recipes/artifacts/bindings.yaml": []byte(raw),
			}
			loaded, err := LoadContext(t.Context(), provider)
			if err != nil {
				t.Fatal(err)
			}
			component := loaded.Components["inventory"]
			if component.BindingsContent != raw {
				t.Fatal("catalog lost exact binding bytes")
			}
			formats := map[string]string{"chart": "helm-oci", "image": "oci"}
			if err := component.ValidateInventoryBindings(formats); err != nil {
				t.Fatal(err)
			}
			stack, err := ApplyStack(loaded)
			if err != nil {
				t.Fatal(err)
			}
			// Stack copies and catalog identities retain captured input rather than
			// reopening a path or retaining only the extracted names.
			before, err := loaded.SnapshotDigest()
			if err != nil {
				t.Fatal(err)
			}
			provider["recipes/artifacts/bindings.yaml"] = []byte(raw + "# changed bytes\n")
			changed, err := LoadContext(t.Context(), provider)
			if err != nil {
				t.Fatal(err)
			}
			after, err := changed.SnapshotDigest()
			if err != nil {
				t.Fatal(err)
			}
			if before == after {
				t.Fatal("binding bytes did not change catalog identity")
			}
			if stack.Digest != before || stack.Catalog.Components["inventory"].BindingsContent != raw {
				t.Fatal("stack did not retain original catalog identity")
			}
			provider["recipes/artifacts/bindings.yaml"] = []byte(bindingsHeader + "charts: {chart: null}")
			if _, err := LoadContext(t.Context(), provider); pinErrorCode(err) != e.CodeInvalidCatalog {
				t.Fatalf("malformed captured binding admitted: %v", err)
			}
			delete(provider, "recipes/artifacts/bindings.yaml")
			if _, err := LoadContext(t.Context(), provider); pinErrorCode(err) != e.CodeInvalidCatalog {
				t.Fatalf("missing captured binding admitted: %v", err)
			}
		})
	}
}

func TestInventoryBindingsOverlayPreservesCapture(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial bool
		mutate  func(*Component)
		invalid bool
	}{
		{"unchanged", true, func(*Component) {}, false},
		{"changed content", true, func(c *Component) { c.BindingsContent = bindingsHeader + "charts: {other: {}}" }, true},
		{"changed path", true, func(c *Component) { c.Bindings = "other.yaml" }, true},
		{"removed", true, func(c *Component) { c.Bindings, c.BindingsContent = "", "" }, true},
		{"inline addition", false, func(c *Component) {
			c.Bindings, c.BindingsContent = "bindings.yaml", bindingsHeader+"charts: {chart: {}}"
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Component{BuilderType: BuilderReleaseInventory, Schema: "aicr-inventory-v1", Platforms: []string{"linux/amd64"}, OutputType: "file", ArtifactPath: "inventory.yaml", Materials: map[string]string{"chart": "chart-output"}}
			if tc.initial {
				c.Bindings, c.BindingsContent = "bindings.yaml", bindingsHeader+"charts: {chart: {}}"
			}
			base := &Catalog{Components: map[string]Component{"inventory": c}}
			digest, err := base.SnapshotDigest()
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(&c)
			overlay := Overlay{APIVersion: OverlayAPIVersion, Kind: OverlayKind, Name: "binding-replacement", RequiresCatalogDigest: digest, Components: map[string]ComponentReplacement{"inventory": {Component: &c}}}
			stack, err := ApplyStack(base, overlay)
			if tc.invalid {
				if pinErrorCode(err) != e.CodeInvalidCatalog || stack != nil {
					t.Fatalf("replacement admitted: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInventoryBindingsRejectOtherRegistryBuilders(t *testing.T) {
	for _, tc := range []struct{ field, message string }{
		{"bindings: bindings.yaml", "requires builderType release-inventory"},
		{"bindingsContent: inline", "unknown field \"bindingsContent\""},
	} {
		t.Run(tc.field, func(t *testing.T) {
			registry := strings.Replace(pinnedToolRegistry, "    builderType: pinned-tool", "    "+tc.field+"\n    builderType: pinned-tool", 1)
			_, err := LoadContext(t.Context(), bytesProvider{RegistryFile: []byte(registry), LockFile: []byte(pinnedToolLock)})
			if pinErrorCode(err) != e.CodeInvalidCatalog || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("got %v", err)
			}
		})
	}
}
