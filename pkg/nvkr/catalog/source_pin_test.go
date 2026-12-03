// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestSourceComponentsLoadsFetchConsumerBindings(t *testing.T) {
	cat, err := LoadContext(t.Context(), Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	names, err := cat.SourceComponents("nvke-os")
	if err != nil || !slices.Contains(names, "nvke-agent") || slices.Contains(names, "ubuntu-installer-iso-amd64") {
		t.Fatalf("source-built consumer projection = %v, %v", names, err)
	}
	// Candidate declarations own membership: rebinding a producer to one of the
	// two admitted source names intentionally changes its exception membership.
	for _, source := range []string{"nvke-os", "nvke-cni-calico-source"} {
		t.Run(source, func(t *testing.T) {
			registry := `apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
sources:
  nvke-os: {repo: https://github.com/dsx-ai-factory/nvke.git, constraint: 0.x, toolchainImage: IMAGE}
  nvke-cni-calico-source: {repo: https://github.com/dsx-ai-factory/nvke.git, constraint: 0.x, toolchainImage: IMAGE}
components:
  nvke-cni-calico-diagnostic: {source: SOURCE, fromSource: true, platforms: [linux/amd64], outputType: tarball, buildCommand: [make], artifactPath: calico.tar}
`
			registry = strings.NewReplacer("IMAGE", goodImage, "SOURCE", source).Replace(registry)
			lock := "apiVersion: nvkr.dev/lock/v1\nkind: PinLock\npins:\n"
			for _, name := range []string{"nvke-os", "nvke-cni-calico-source"} {
				lock += "  " + name + ": {commit: " + goodCommit + ", treeHash: " + goodTree + ", tag: v0.23.0, sourceDateEpoch: 1733939955}\n"
			}
			loaded, err := LoadContext(t.Context(), bytesProvider{RegistryFile: []byte(registry), LockFile: []byte(lock)})
			if err != nil {
				t.Fatal(err)
			}
			names, err := loaded.SourceComponents("nvke-os")
			if err != nil || slices.Contains(names, "nvke-cni-calico-diagnostic") != (source == "nvke-os") {
				t.Fatalf("candidate-declared membership = %v, %v", names, err)
			}
		})
	}
}

func TestCatalogSourcePin(t *testing.T) {
	tool := ToolPin{Format: "raw", URL: "https://example.com/tool", Platform: "linux/amd64", ExecutablePath: "tool"}
	tests := []struct {
		name string
		cat  *Catalog
		want e.Code
	}{
		{name: "nil catalog", want: e.CodeInvalidCatalog},
		{
			name: "unknown source",
			cat:  &Catalog{Sources: map[string]Source{}, sourcePins: map[string]Pin{}},
			want: e.CodeInvalidCatalog,
		},
		{
			name: "missing validated pin",
			cat:  &Catalog{Sources: map[string]Source{"source": {}}, sourcePins: map[string]Pin{}},
			want: e.CodeUnpinnedSource,
		},
		{
			name: "validated pin",
			cat: &Catalog{
				Sources: map[string]Source{"source": {}},
				sourcePins: map[string]Pin{
					"source": {Commit: goodCommit, TreeHash: goodTree, Tool: &tool},
				},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pin, err := test.cat.SourcePin("source")
			if codeOf(err) != test.want {
				t.Fatalf("SourcePin() error = %v, want code %s", err, test.want)
			}
			if test.want != "" {
				return
			}
			if pin.Commit != goodCommit || pin.TreeHash != goodTree || pin.Tool == nil {
				t.Fatalf("SourcePin() = %#v", pin)
			}
			pin.Tool.ExecutablePath = "mutated"
			if test.cat.sourcePins["source"].Tool.ExecutablePath != "tool" {
				t.Fatal("returned pin aliases the validated catalog snapshot")
			}
			cloned, err := cloneCatalog(test.cat)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cloned.SourcePin("source"); err != nil {
				t.Fatalf("cloned catalog lost its validated source pin: %v", err)
			}
		})
	}
}

func TestSourceComponentsPreservesDeclaredBindings(t *testing.T) {
	// Equal revisions do not make components of another source eligible.
	cat := &Catalog{
		Sources: map[string]Source{"allowed": {}, "other": {}},
		sourcePins: map[string]Pin{
			"allowed": {Commit: goodCommit, TreeHash: goodTree},
			"other":   {Commit: goodCommit, TreeHash: goodTree},
		},
		sourceNames: map[string]string{"z": "allowed", "a": "allowed", "third": "other"},
	}
	for _, test := range []struct {
		name   string
		cat    *Catalog
		source string
		want   []string
		code   e.Code
	}{
		{name: "sorted declarations", cat: cat, source: "allowed", want: []string{"a", "z"}},
		{name: "other source", cat: cat, source: "other", want: []string{"third"}},
		{name: "unknown source", cat: cat, source: "missing", code: e.CodeInvalidCatalog},
		{name: "nil catalog", source: "allowed", code: e.CodeInvalidCatalog},
		{name: "deserialized description", cat: &Catalog{Sources: cat.Sources, sourcePins: cat.sourcePins}, source: "allowed", code: e.CodeInvalidCatalog},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.cat.SourceComponents(test.source)
			if codeOf(err) != test.code || !slices.Equal(got, test.want) {
				t.Fatalf("components=%v err=%v, want %v/%s", got, err, test.want, test.code)
			}
			if err != nil {
				return
			}
			got[0] = "mutated"
			cloned, err := cloneCatalog(test.cat)
			if err != nil {
				t.Fatal(err)
			}
			names, err := cloned.SourceComponents(test.source)
			if err != nil || !slices.Equal(names, test.want) {
				t.Fatalf("cloned bindings=%v err=%v", names, err)
			}
		})
	}
}
