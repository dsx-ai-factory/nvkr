// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package architecture

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const releaseExportSignerFile = "pkg/nvkr/lifecycle/release_export_sign.go"

// These guards deliberately inspect source across build constraints without
// importing or executing sign, lifecycle, or the cosign subprocess seam.
func TestReleaseExportSigningBoundary(t *testing.T) {
	for _, test := range []struct {
		name  string
		check func(*token.FileSet, []*ast.File) []string
		dir   string // empty means all module imports, including test files
	}{
		{"cosignrun importers", releaseExportImportViolations, ""},
		{"statement bundle references", releaseExportStatementBundleViolations, "module references"},
		{"sign exports", releaseExportSignViolations, "pkg/nvkr/sign"},
		{"lifecycle reachability", releaseExportLifecycleViolations, "pkg/nvkr/lifecycle"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fset := token.NewFileSet()
			files, err := releaseExportSources(filepath.Join("..", ".."), test.dir, fset)
			if err != nil {
				t.Fatal(err)
			}
			for _, violation := range test.check(fset, files) {
				t.Error(violation)
			}
		})
	}
}

// releaseExportSources gives every parsed file a module-relative filename. The
// import walk includes tests; the reference and package scans exclude them.
func releaseExportSources(root, dir string, fset *token.FileSet) ([]*ast.File, error) {
	var files []*ast.File
	parse := func(name string, mode parser.Mode) error {
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		source, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, filepath.ToSlash(rel), source, mode|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files = append(files, file)
		return nil
	}
	if dir == "module references" {
		for _, tree := range []string{"cmd", "client", "pkg", "internal"} {
			err := filepath.WalkDir(filepath.Join(root, tree), func(name string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !entry.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
					return parse(name, 0)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		return files, nil
	}
	if dir != "" {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") && !strings.HasSuffix(entry.Name(), "_test.go") {
				if err := parse(filepath.Join(root, dir, entry.Name()), 0); err != nil {
					return nil, err
				}
			}
		}
		return files, nil
	}
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "vendor", "testdata", "worktrees":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(entry.Name(), ".go") {
			return parse(name, parser.ImportsOnly)
		}
		return nil
	})
	return files, err
}

// Conservatively reject every reference by name, including method values and
// expressions, outside the primitive declaration and the lifecycle entry-point file.
func releaseExportStatementBundleViolations(fset *token.FileSet, files []*ast.File) []string {
	var violations []string
	for _, file := range files {
		name := fset.PositionFor(file.Pos(), false).Filename
		if strings.HasSuffix(name, "_test.go") || name == releaseExportSignerFile {
			continue
		}
		var primitiveDeclaration *ast.Ident
		if name == "pkg/nvkr/sign/release_export.go" {
			for _, declaration := range file.Decls {
				if f, ok := declaration.(*ast.FuncDecl); ok && f.Name.Name == "CreateStatementBundle" {
					primitiveDeclaration = f.Name
				}
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if ident, ok := node.(*ast.Ident); ok && ident.Name == "CreateStatementBundle" && ident != primitiveDeclaration {
				violations = append(violations, fmt.Sprintf("%s: CreateStatementBundle reference outside signing boundary", fset.PositionFor(ident.Pos(), false)))
			}
			return true
		})
	}
	slices.Sort(violations)
	return violations
}

func releaseExportImportViolations(fset *token.FileSet, files []*ast.File) []string {
	var violations []string
	for _, file := range files {
		name := fset.PositionFor(file.Pos(), false).Filename
		allowed := strings.HasPrefix(name, "pkg/nvkr/sign/") ||
			strings.HasPrefix(name, "pkg/nvkr/internal/cosignrun/")
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				violations = append(violations, fmt.Sprintf("%s: invalid import: %v", fset.PositionFor(spec.Pos(), false), err))
				continue
			}
			if importPath == modulePath+"/pkg/nvkr/internal/cosignrun" && !allowed {
				violations = append(violations, fmt.Sprintf("%s: cosignrun import outside the signing boundary", fset.PositionFor(spec.Path.Pos(), false)))
			}
		}
	}
	slices.Sort(violations)
	return violations
}

func releaseExportSignViolations(fset *token.FileSet, files []*ast.File) []string {
	// Inventory names containing ReleaseExport, distinguishing functions from
	// methods. Statement.Validate and Statement.Canonical do not match that name.
	allowed := map[string]string{
		"ReleaseExportPredicateType":     "const",
		"ReleaseExportStatement":         "type",
		"ReleaseExportSubject":           "type",
		"ReleaseExportSHA256":            "type",
		"ReleaseExportPredicate":         "type",
		"ReleaseExportVerificationTrust": "type",
		"ReleaseExportSubjectSHA256":     "func",
		"DecodeReleaseExportPayload":     "func",
		"VerifyReleaseExport":            "method",
	}
	seen := map[string]bool{}
	var violations []string
	check := func(name *ast.Ident, kind string) {
		if !name.IsExported() || !strings.Contains(strings.ToLower(name.Name), "releaseexport") {
			return
		}
		pos := fset.PositionFor(name.Pos(), false)
		lower := strings.ToLower(name.Name)
		if strings.Contains(lower, "sign") || strings.Contains(lower, "attest") {
			violations = append(violations, fmt.Sprintf("%s: sign exports release-export signing name %s", pos, name.Name))
		}
		if allowed[name.Name] != kind {
			violations = append(violations, fmt.Sprintf("%s: unreviewed release-export API: %s %s", pos, kind, name.Name))
		} else if seen[name.Name] {
			violations = append(violations, fmt.Sprintf("%s: duplicate release-export API: %s", pos, name.Name))
		}
		seen[name.Name] = true
	}
	checkSigningParams := func(name *ast.Ident, params *ast.FieldList) {
		lower := strings.ToLower(name.Name)
		if !name.IsExported() || (!strings.HasPrefix(lower, "sign") && !strings.HasPrefix(lower, "attest")) {
			return
		}
		for _, param := range params.List {
			if releaseExportStatementParam(param.Type) {
				violations = append(violations, fmt.Sprintf("%s: signing method %s takes ReleaseExportStatement", fset.PositionFor(param.Pos(), false), name.Name))
			}
		}
	}
	for _, file := range files {
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				kind := "func"
				if decl.Recv != nil {
					kind = "method"
				}
				check(decl.Name, kind)
				checkSigningParams(decl.Name, decl.Type.Params)
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						check(spec.Name, "type")
						if iface, ok := spec.Type.(*ast.InterfaceType); ok {
							for _, field := range iface.Methods.List {
								if method, ok := field.Type.(*ast.FuncType); ok {
									for _, name := range field.Names {
										check(name, "method")
										checkSigningParams(name, method.Params)
									}
								}
							}
						}
					case *ast.ValueSpec:
						for _, name := range spec.Names {
							check(name, decl.Tok.String())
						}
					}
				}
			}
		}
	}
	for name := range allowed {
		if !seen[name] {
			// No offending declaration exists when an API member is missing.
			violations = append(violations, fmt.Sprintf("pkg/nvkr/sign:1: missing release-export API: %s %s", allowed[name], name))
		}
	}
	slices.Sort(violations)
	return violations
}

func releaseExportStatementParam(expr ast.Expr) bool {
	switch expr := expr.(type) {
	case *ast.Ident:
		return expr.Name == "ReleaseExportStatement"
	case *ast.StarExpr:
		return releaseExportStatementParam(expr.X)
	case *ast.ParenExpr:
		return releaseExportStatementParam(expr.X)
	default:
		return false
	}
}

func releaseExportLifecycleViolations(fset *token.FileSet, files []*ast.File) []string {
	sinks := []string{"signReleaseExport", "signReleaseExportWith"}
	definitions := map[string]int{}
	// Bare names intentionally merge methods across receivers. This is a source
	// reference guard, not a call graph: function values, selectors, closures,
	// shadowed names, and package-variable initializer chains all count.
	// Treat the low-level signer primitive as a sink too: an exported lifecycle
	// wrapper must not bypass the private export signing entry point.
	graph := map[string][]string{"CreateStatementBundle": nil}
	type body struct {
		name string
		node ast.Node
	}
	var bodies []body
	type root struct {
		name    *ast.Ident
		display string
		exempt  bool
	}
	var roots []root
	var violations []string
	for _, file := range files {
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				name := decl.Name.Name
				if _, ok := graph[name]; !ok {
					graph[name] = nil
				}
				if decl.Body != nil {
					bodies = append(bodies, body{name, decl.Body})
				}
				if decl.Name.IsExported() || name == "init" {
					roots = append(roots, root{decl.Name, functionName(decl), decl.Recv == nil && name == "SignHostedReleaseExport"})
				}
				for _, sink := range sinks {
					if !strings.EqualFold(name, sink) {
						continue
					}
					pos := fset.PositionFor(decl.Name.Pos(), false)
					if name != sink || decl.Name.IsExported() || decl.Recv != nil || pos.Filename != releaseExportSignerFile {
						violations = append(violations, fmt.Sprintf("%s: %s must be an unexported top-level function defined only in %s", pos, sink, releaseExportSignerFile))
					}
					if name == sink && decl.Recv == nil {
						definitions[sink]++
					}
				}
			case *ast.GenDecl:
				if decl.Tok != token.VAR {
					continue
				}
				for _, spec := range decl.Specs {
					value := spec.(*ast.ValueSpec)
					for _, name := range value.Names {
						roots = append(roots, root{name, name.Name, false})
						if _, ok := graph[name.Name]; !ok {
							graph[name.Name] = nil
						}
						for _, init := range value.Values {
							bodies = append(bodies, body{name.Name, init})
						}
					}
				}
			}
		}
	}
	for _, sink := range sinks {
		if definitions[sink] != 1 {
			violations = append(violations, fmt.Sprintf("%s:1: want exactly one definition of %s, found %d", releaseExportSignerFile, sink, definitions[sink]))
		}
	}
	for _, body := range bodies {
		ast.Inspect(body.node, func(node ast.Node) bool {
			if ident, ok := node.(*ast.Ident); ok {
				if _, known := graph[ident.Name]; known {
					graph[body.name] = append(graph[body.name], ident.Name)
				}
			}
			return true
		})
	}
	for _, root := range roots {
		// The future hosted entry point is allowed, but need not exist yet.
		if root.exempt {
			continue
		}
		for _, sink := range append(slices.Clone(sinks), "CreateStatementBundle") {
			if releaseExportReaches(graph, root.name.Name, sink, map[string]bool{}) {
				kind := "exported"
				if !root.name.IsExported() {
					kind = "initializer"
				}
				violations = append(violations, fmt.Sprintf("%s: %s %s reaches %s; only SignHostedReleaseExport may reach release-export signing", fset.PositionFor(root.name.Pos(), false), kind, root.display, sink))
			}
		}
	}
	slices.Sort(violations)
	return violations
}

func releaseExportReaches(graph map[string][]string, from, to string, seen map[string]bool) bool {
	if from == to {
		return true
	}
	if seen[from] {
		return false
	}
	seen[from] = true
	for _, next := range graph[from] {
		if releaseExportReaches(graph, next, to, seen) {
			return true
		}
	}
	return false
}

func TestReleaseExportSigningGuardSelfTests(t *testing.T) {
	const signFile = "pkg/nvkr/sign/release_export.go"
	const lifecycleFile = "pkg/nvkr/lifecycle/other.go"
	const signAPI = `package sign
const ReleaseExportPredicateType = "predicate"
type ReleaseExportStatement struct{}
type ReleaseExportSubject struct{}
type ReleaseExportSHA256 struct{}
type ReleaseExportPredicate struct{}; type ReleaseExportVerificationTrust struct{}
func ReleaseExportSubjectSHA256() {}
func DecodeReleaseExportPayload() {}
type X struct{}
func (*X) VerifyReleaseExport() {}
`
	const signer = `package lifecycle
func signReleaseExport() { signReleaseExportWith() }
func signReleaseExportWith() {}
`
	const seamImport = "package p\nimport _ \"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/cosignrun\"\n"
	type source struct{ name, text string }
	tests := []struct {
		name    string
		check   func(*token.FileSet, []*ast.File) []string
		sources []source
		want    string // a violation fragment; empty requires no violations
		file    string // offending filename, whose physical line must be reported
	}{
		{"sign forwarding method", releaseExportStatementBundleViolations, []source{{signFile, "package sign\nfunc (*X) Forward(input, digest, dir string) { s.CreateStatementBundle(input, digest, dir) }"}}, "CreateStatementBundle reference", signFile + ":2:"},
		{"other sign declaration", releaseExportStatementBundleViolations, []source{{"pkg/nvkr/sign/other.go", "package sign\nfunc CreateStatementBundle() {}"}}, "CreateStatementBundle reference", "pkg/nvkr/sign/other.go:2:"},
		{"command statement call", releaseExportStatementBundleViolations, []source{{"cmd/nvkr/leak.go", "package p\nfunc leak() { s.CreateStatementBundle() }"}}, "CreateStatementBundle reference", "cmd/nvkr/leak.go:2:"},
		{"client statement method value", releaseExportStatementBundleViolations, []source{{"client/v1/leak.go", "package p\nvar leak = s.CreateStatementBundle"}}, "CreateStatementBundle reference", "client/v1/leak.go:2:"},
		{"other package statement call", releaseExportStatementBundleViolations, []source{{"pkg/nvkr/other/leak.go", "package p\nfunc leak() { s.CreateStatementBundle() }"}}, "CreateStatementBundle reference", "pkg/nvkr/other/leak.go:2:"},
		{"internal statement call", releaseExportStatementBundleViolations, []source{{"internal/architecture/leak.go", "package p\nfunc leak() { s.CreateStatementBundle() }"}}, "CreateStatementBundle reference", "internal/architecture/leak.go:2:"},
		{"allowed statement references", releaseExportStatementBundleViolations, []source{{releaseExportSignerFile, "package lifecycle\nfunc f() { s.CreateStatementBundle() }"}, {signFile, "package sign\nfunc CreateStatementBundle() {}"}, {"cmd/nvkr/leak_test.go", "package p\nfunc f() { s.CreateStatementBundle() }"}}, "", ""},
		{"command importer", releaseExportImportViolations, []source{{"cmd/nvkr/leak.go", seamImport}}, "cosignrun import", "cmd/nvkr/leak.go:2:"},
		{"client importer", releaseExportImportViolations, []source{{"client/v1/leak.go", seamImport}}, "cosignrun import", "client/v1/leak.go:2:"},
		{"lifecycle test importer", releaseExportImportViolations, []source{{"pkg/nvkr/lifecycle/release_export_sign_test.go", seamImport}}, "cosignrun import", "pkg/nvkr/lifecycle/release_export_sign_test.go:2:"},
		{"private lifecycle importer", releaseExportImportViolations, []source{{releaseExportSignerFile, seamImport}}, "cosignrun import", releaseExportSignerFile + ":2:"},
		{"other lifecycle importer", releaseExportImportViolations, []source{{lifecycleFile, seamImport}}, "cosignrun import", lifecycleFile + ":2:"},
		{"similar sign path", releaseExportImportViolations, []source{{"pkg/nvkr/signing/leak.go", seamImport}}, "cosignrun import", "pkg/nvkr/signing/leak.go:2:"},
		{"allowed importers", releaseExportImportViolations, []source{
			{signFile, seamImport}, {"pkg/nvkr/sign/release_export_test.go", seamImport},
			{"pkg/nvkr/internal/cosignrun/run_test.go", seamImport},
		}, "", ""},
		{"exact sign API", releaseExportSignViolations, []source{{signFile, signAPI}}, "", ""},
		{"signing method", releaseExportSignViolations, []source{{signFile, signAPI + "func (*X) SignReleaseExport(s ReleaseExportStatement) {}"}}, "sign exports release-export signing name", signFile + ":11:"},
		{"signing parameter", releaseExportSignViolations, []source{{signFile, signAPI + "func (*X) Sign(s ReleaseExportStatement) {}"}}, "signing method Sign takes", signFile + ":11:"},
		{"attestation pointer parameter", releaseExportSignViolations, []source{{signFile, signAPI + "func (*X) Attest(s *ReleaseExportStatement) {}"}}, "signing method Attest takes", signFile + ":11:"},
		{"top-level attestation parameter", releaseExportSignViolations, []source{{signFile, signAPI + "func Attest(s ReleaseExportStatement) {}"}}, "signing method Attest takes", signFile + ":11:"},
		{"unrelated signing function", releaseExportSignViolations, []source{{signFile, signAPI + "func Attest(s string) {}"}}, "", ""},
		{"interface signing method", releaseExportSignViolations, []source{{signFile, signAPI + "type Y interface { SignReleaseExport() }"}}, "sign exports release-export signing name", signFile + ":11:"},
		{"interface signing parameter", releaseExportSignViolations, []source{{signFile, signAPI + "type Y interface { Sign(s *ReleaseExportStatement) }"}}, "signing method Sign takes", signFile + ":11:"},
		{"signing function", releaseExportSignViolations, []source{{signFile, signAPI + "func SIGNReleaseExport() {}"}}, "sign exports release-export signing name", signFile + ":11:"},
		{"signing type", releaseExportSignViolations, []source{{signFile, signAPI + "type ReleaseExportAttestation struct{}"}}, "sign exports release-export signing name", signFile + ":11:"},
		{"signing variable", releaseExportSignViolations, []source{{signFile, signAPI + "var SignReleaseExport = 1"}}, "sign exports release-export signing name", signFile + ":11:"},
		{"signing constant", releaseExportSignViolations, []source{{signFile, signAPI + "const AttestReleaseExport = 1"}}, "sign exports release-export signing name", signFile + ":11:"},
		{"extra API", releaseExportSignViolations, []source{{signFile, signAPI + "func NewReleaseExport() {}"}}, "unreviewed release-export API", signFile + ":11:"},
		{"verify must be method", releaseExportSignViolations, []source{{signFile, strings.Replace(signAPI, "(*X) VerifyReleaseExport", "VerifyReleaseExport", 1)}}, "unreviewed release-export API: func VerifyReleaseExport", signFile + ":10:"},
		{"missing API", releaseExportSignViolations, []source{{signFile, strings.Replace(signAPI, "func (*X) VerifyReleaseExport() {}", "", 1)}}, "missing release-export API: method VerifyReleaseExport", "pkg/nvkr/sign:1:"},
		{"init signing", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer + "func init() { signReleaseExport() }"}}, "initializer init reaches signReleaseExport", releaseExportSignerFile + ":4:"},
		{"private initializer signing", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer + "var start = func() { signReleaseExportWith() }()"}}, "initializer start reaches signReleaseExportWith", releaseExportSignerFile + ":4:"},
		{"hosted root absent", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}}, "", ""},
		{"hosted root allowed", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc SignHostedReleaseExport() { signReleaseExport() }"}}, "", ""},
		{"exported function", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc Leak() { signReleaseExport() }"}}, "exported Leak reaches signReleaseExport", lifecycleFile + ":2:"},
		{"exported method", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\ntype X struct{}\nfunc (*X) Leak() { signReleaseExportWith() }"}}, "exported (*X).Leak reaches signReleaseExportWith", lifecycleFile + ":3:"},
		{"function value", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc Leak() { _ = signReleaseExport }"}}, "exported Leak reaches signReleaseExport", lifecycleFile + ":2:"},
		{"exported primitive wrapper", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc Leak() { s.CreateStatementBundle() }"}}, "exported Leak reaches CreateStatementBundle", lifecycleFile + ":2:"},
		{"exported primitive variable", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nvar Export = s.CreateStatementBundle"}}, "exported Export reaches CreateStatementBundle", lifecycleFile + ":2:"},
		{"exported function variable", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nvar Export = signReleaseExport"}}, "exported Export reaches signReleaseExport", lifecycleFile + ":2:"},
		{"hosted variable is not exempt", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nvar SignHostedReleaseExport = signReleaseExport"}}, "exported SignHostedReleaseExport reaches signReleaseExport", lifecycleFile + ":2:"},
		{"initializer chain and closure", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nvar a = signReleaseExport\nvar b = func() { a() }\nfunc Leak() { b() }"}}, "exported Leak reaches signReleaseExport", lifecycleFile + ":4:"},
		{"bare method names", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\ntype X struct{}\nfunc (*X) helper() { signReleaseExport() }\nfunc Leak() { x.helper() }"}}, "exported Leak reaches signReleaseExport", lifecycleFile + ":4:"},
		{"duplicate method names merge", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\ntype X struct{}\ntype Y struct{}\nfunc (*X) helper() { signReleaseExport() }\nfunc (*Y) helper() {}\nfunc Leak() { y.helper() }"}}, "exported Leak reaches signReleaseExport", lifecycleFile + ":6:"},
		{"transitive across files", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc Leak() { helper() }"}, {"pkg/nvkr/lifecycle/helper.go", "package lifecycle\nfunc helper() { signReleaseExportWith() }"}}, "exported Leak reaches signReleaseExportWith", lifecycleFile + ":2:"},
		{"allowed root wrapper rejected", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc SignHostedReleaseExport() { signReleaseExport() }\nfunc Leak() { SignHostedReleaseExport() }"}}, "exported Leak reaches signReleaseExport", lifecycleFile + ":3:"},
		{"cycle terminates", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc Safe() { helper() }\nfunc helper() { Safe() }"}}, "", ""},
		{"cycle with sink", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\nfunc Leak() { helper() }\nfunc helper() { Leak(); signReleaseExport() }"}}, "exported Leak reaches signReleaseExport", lifecycleFile + ":2:"},
		{"wrong signer file", releaseExportLifecycleViolations, []source{{lifecycleFile, signer}}, "defined only in", lifecycleFile + ":2:"},
		{"exported signer", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, strings.Replace(signer, "func signReleaseExport()", "func SignReleaseExport()", 1)}}, "must be an unexported top-level function", releaseExportSignerFile + ":2:"},
		{"signer cannot be method", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, strings.Replace(signer, "func signReleaseExport()", "func (*X) signReleaseExport()", 1)}}, "must be an unexported top-level function", releaseExportSignerFile + ":2:"},
		{"comments and strings ignored", releaseExportLifecycleViolations, []source{{releaseExportSignerFile, signer}, {lifecycleFile, "package lifecycle\n// signReleaseExport()\nfunc Safe() { _ = \"signReleaseExportWith\" }"}}, "", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fset := token.NewFileSet()
			var files []*ast.File
			for _, source := range test.sources {
				file, err := parser.ParseFile(fset, source.name, source.text, parser.SkipObjectResolution)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, file)
			}
			violations := test.check(fset, files)
			if test.want == "" {
				if len(violations) != 0 {
					t.Fatalf("unexpected violations: %q", violations)
				}
				return
			}
			for _, violation := range violations {
				if strings.Contains(violation, test.want) && strings.Contains(violation, test.file) {
					return
				}
			}
			t.Fatalf("violations = %q; want %q at %s", violations, test.want, test.file)
		})
	}
}
