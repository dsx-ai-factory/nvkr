// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package architecture

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	factoryDir = "pkg/nvkr/factory"
	runIRDir   = "pkg/nvkr/internal/runir"
)

// Repository guard: neither the shared graph nor an adapter may import
// factory's composition code or another adapter's implementation.
func TestFactoryAdapterImports(t *testing.T) {
	violations, err := factoryImportViolations(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range violations {
		t.Error(violation)
	}
}

func allowedFactoryImport(adapter, imported string) bool {
	if imported != modulePath && !strings.HasPrefix(imported, modulePath+"/") {
		return true
	}
	if imported == modulePath+"/pkg/nvkr/errors" {
		return true
	}
	if adapter == "" { // runir
		return false
	}
	switch imported {
	case modulePath + "/" + runIRDir, modulePath + "/pkg/nvkr/canonical",
		modulePath + "/internal/securepath", modulePath + "/internal/transportarchive":
		return true
	case modulePath + "/pkg/nvkr/tekton":
		return adapter == "tekton"
	case modulePath + "/pkg/nvkr/gitlab":
		return adapter == "gitlab"
	}
	return false
}

// Walk source files directly so constraints, generated code and test-only
// packages cannot hide an import. Discover new adapter trees without a registry.
func factoryImportViolations(files fs.FS) ([]string, error) {
	var violations []string
	found := map[string]bool{}
	for _, root := range []string{runIRDir, factoryDir} {
		err := fs.WalkDir(files, root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			if entry.Name() == "go.mod" {
				return fmt.Errorf("nested module in execution tree: %s", name)
			}
			dir := path.Dir(name)
			if dir == factoryDir || !strings.HasSuffix(name, ".go") {
				return nil
			}
			adapter := ""
			if root == factoryDir {
				adapter, _, _ = strings.Cut(strings.TrimPrefix(dir, factoryDir+"/"), "/")
			}
			raw, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, name, raw, parser.ImportsOnly)
			if err != nil {
				return err
			}
			test := strings.HasSuffix(name, "_test.go")
			if !test {
				found[dir] = true
			}
			for _, spec := range file.Imports {
				imported, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return fmt.Errorf("%s: %w", fset.PositionFor(spec.Pos(), false), err)
				}
				if test && strings.HasSuffix(file.Name.Name, "_test") && imported == modulePath+"/"+dir {
					continue // Black-box tests may exercise their own package.
				}
				if !allowedFactoryImport(adapter, imported) {
					pos := fset.PositionFor(spec.Pos(), false)
					violations = append(violations, fmt.Sprintf("%s:%d: %s must not import %q", name, pos.Line, dir, imported))
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// Add each adapter root here when its first production file lands.
	for _, dir := range []string{runIRDir} {
		if !found[dir] {
			return nil, fmt.Errorf("no production Go files checked in %s", dir)
		}
	}
	slices.Sort(violations)
	return violations, nil
}

func TestFactoryImportRules(t *testing.T) {
	const (
		tekton = factoryDir + "/tekton"
		gitlab = factoryDir + "/gitlab"
	)
	for _, tc := range []struct {
		name, file, imports string
		forbidden           string
	}{
		{"shared", tekton + "/emit.go", `("fmt"; "$/pkg/nvkr/internal/runir"; "$/pkg/nvkr/errors"; "$/pkg/nvkr/canonical"; "$/internal/securepath"; "$/internal/transportarchive")`, ""},
		{"own provider", tekton + "/nested/open.go", `native "$/pkg/nvkr/tekton"`, ""},
		{"gitlab provider", gitlab + "/open.go", `"$/pkg/nvkr/gitlab"`, ""},
		{"external test", tekton + "/api_test.go", `"$/pkg/nvkr/factory/tekton"`, ""},
		{"other module", tekton + "/emit.go", `"$-other/pkg"`, ""},
		{"parent", tekton + "/open.go", `_ "$/pkg/nvkr/factory"`, factoryDir},
		{"sibling", tekton + "/nested/open_windows.go", `other "$/pkg/nvkr/factory/gitlab"`, gitlab},
		{"escaped sibling", gitlab + "/x.go", `. "$/pkg/nvkr/factory/\x74ekton/sub"`, tekton + "/sub"},
		{"test only", gitlab + "/x_test.go", `"$/pkg/nvkr/factory/tekton"`, tekton},
		{"foreign provider", gitlab + "/open.go", `"$/pkg/nvkr/tekton"`, "pkg/nvkr/tekton"},
		{"new adapter", factoryDir + "/other/x.go", `"$/pkg/nvkr/gitlab"`, "pkg/nvkr/gitlab"},
		{"near match", tekton + "/x.go", `"$/pkg/nvkr/errors2"`, "pkg/nvkr/errors2"},
		{"provider internals", gitlab + "/x.go", `"$/pkg/nvkr/gitlab/sub"`, "pkg/nvkr/gitlab/sub"},
		{"graph", runIRDir + "/x.go", `"$/pkg/nvkr/canonical"`, "pkg/nvkr/canonical"},
		{"graph child", runIRDir + "/sub/x.go", `"$/pkg/nvkr/factory"`, factoryDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkg := path.Base(path.Dir(tc.file))
			if strings.HasSuffix(tc.file, "_test.go") {
				pkg += "_test"
			}
			source := "//go:build ignored\n\npackage " + pkg + "\nimport " + strings.ReplaceAll(tc.imports, "$", modulePath)
			got, err := factoryImportViolations(fstest.MapFS{
				runIRDir + "/graph.go":     {Data: []byte("package runir")},
				factoryDir + "/compose.go": {Data: []byte("package factory")},
				tc.file:                    {Data: []byte(source)},
			})
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			if tc.forbidden != "" {
				want = []string{fmt.Sprintf("%s:4: %s must not import %q", tc.file, path.Dir(tc.file), modulePath+"/"+tc.forbidden)}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("violations = %v, want %v", got, want)
			}
		})
	}
}

func TestFactoryImportDiscoveryFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name, file, source string
		withGraph          bool
	}{
		{"missing graph", factoryDir + "/x.go", "package factory", false},
		{"only tests", runIRDir + "/x_test.go", "package runir", false},
		{"malformed import", runIRDir + "/x.go", "package runir\nimport (", true},
		{"nested module", runIRDir + "/sub/go.mod", "module other", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{factoryDir + "/compose.go": {Data: []byte("package factory")}, tc.file: {Data: []byte(tc.source)}}
			if tc.withGraph {
				// The package-presence check must not mask a broken discovery guard.
				files[runIRDir+"/graph.go"] = &fstest.MapFile{Data: []byte("package runir")}
			}
			if _, err := factoryImportViolations(files); err == nil {
				t.Fatal("expected discovery error")
			}
		})
	}
}
