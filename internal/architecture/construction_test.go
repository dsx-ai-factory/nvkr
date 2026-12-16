// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package architecture

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestGitHubExpressionQuoting(t *testing.T) {
	checkConstruction(t, (*bindings).quotedOperand, "use an Actions string encoder for dynamic operands; for ordinary text use %q or omit the apostrophes")
}

func TestMakeSizesAvoidArithmetic(t *testing.T) {
	checkConstruction(t, (*bindings).makeSize, "use prealloc.Hint for capacities or prealloc.AddWithin with a checked limit for exact byte counts")
}

type constructionRule func(*bindings, ast.Node) ast.Expr

func checkConstruction(t *testing.T, rule constructionRule, advice string) {
	t.Helper()
	fset := token.NewFileSet()
	files, err := architectureSources("../..", "module references", fset)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no production Go files found")
	}
	for _, expr := range constructionViolations(fset, files, rule) {
		t.Errorf("%s: %s: %s", fset.PositionFor(expr.Pos(), false), advice, types.ExprString(expr))
	}
}

func constructionViolations(fset *token.FileSet, files []*ast.File, rule constructionRule) []ast.Expr {
	packages := map[string][]*ast.File{}
	for _, file := range files {
		name := fset.PositionFor(file.Pos(), false).Filename
		if strings.Contains(name, "/testdata/") {
			continue
		}
		key := path.Dir(name) + "/" + file.Name.Name
		packages[key] = append(packages[key], file)
	}
	var violations []ast.Expr
	for _, key := range slices.Sorted(maps.Keys(packages)) {
		b := resolveBindings(fset, packages[key])
		for _, file := range packages[key] {
			for _, decl := range file.Decls {
				b.function = ""
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
					b.function = fset.PositionFor(fn.Pos(), false).Filename + ":" + fn.Name.Name
				}
				ast.Inspect(decl, func(node ast.Node) bool {
					if expr := rule(b, node); expr != nil {
						violations = append(violations, expr)
						return false
					}
					return true
				})
			}
		}
	}
	return violations
}

// Resolve names by object, not spelling, across the package's source files.
// As in the context-root guard, imports are stand-ins: we want local bindings
// even in files for other platforms. This is not whole-program data flow.
type bindings struct {
	types.Info
	function string
	values   map[types.Object][]ast.Expr
	grows    map[types.Object]bool
	prefixes map[types.Object]string
}

func resolveBindings(fset *token.FileSet, files []*ast.File) *bindings {
	b := &bindings{
		Info: types.Info{
			Types: map[ast.Expr]types.TypeAndValue{},
			Defs:  map[*ast.Ident]types.Object{},
			Uses:  map[*ast.Ident]types.Object{},
		},
		values:   map[types.Object][]ast.Expr{},
		grows:    map[types.Object]bool{},
		prefixes: map[types.Object]string{},
	}
	config := types.Config{Importer: contextOnlyImporter{}, Error: func(error) {}}
	_, _ = config.Check(files[0].Name.Name, fset, files, &b.Info)
	record := func(id *ast.Ident, expr ast.Expr) {
		if obj := b.ObjectOf(id); obj != nil {
			b.values[obj] = append(b.values[obj], expr)
		}
	}
	for _, file := range files {
		for n := range ast.Preorder(file) {
			switch stmt := n.(type) {
			case *ast.ValueSpec:
				if len(stmt.Names) == len(stmt.Values) {
					for i, name := range stmt.Names {
						record(name, stmt.Values[i])
					}
				} else if len(stmt.Values) == 1 {
					for _, name := range stmt.Names {
						record(name, stmt.Values[0]) // Multi-result call, as in the assignment case.
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range stmt.Lhs {
					id, ok := ast.Unparen(lhs).(*ast.Ident)
					if !ok {
						continue
					}
					switch stmt.Tok {
					case token.ADD_ASSIGN, token.MUL_ASSIGN, token.SHL_ASSIGN:
						b.grows[b.ObjectOf(id)] = true
					case token.ASSIGN, token.DEFINE:
						if len(stmt.Lhs) == len(stmt.Rhs) {
							record(id, stmt.Rhs[i])
						} else if len(stmt.Rhs) == 1 {
							record(id, stmt.Rhs[0]) // Inspect arguments of multi-result calls such as AddWithin.
						}
					}
				}
			case *ast.IncDecStmt:
				if id, ok := ast.Unparen(stmt.X).(*ast.Ident); ok && stmt.Tok == token.INC {
					b.grows[b.ObjectOf(id)] = true
				}
			case *ast.FuncDecl:
				if stmt.Body != nil && stmt.Type.Results.NumFields() == 1 {
					ast.Inspect(stmt.Body, func(node ast.Node) bool {
						if ret, ok := node.(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
							record(stmt.Name, ret.Results[0])
						}
						_, nested := node.(*ast.FuncLit)
						return !nested
					})
				}
			}
		}
	}
	return b
}

func (b *bindings) makeSize(node ast.Node) ast.Expr {
	call, ok := node.(*ast.CallExpr)
	if !ok || len(call.Args) < 2 {
		return nil
	}
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || id.Name != "make" {
		return nil
	}
	if obj := b.ObjectOf(id); obj != nil && obj != types.Universe.Lookup("make") {
		return nil
	}
	for _, size := range call.Args[1:] {
		if b.sizeGrowth(size, map[types.Object]bool{}) {
			return size
		}
	}
	return nil
}

// Follow assignments, counter mutations and direct local helpers. Inspect
// arguments even inside Hint: an overflow can occur before the call.
func (b *bindings) sizeGrowth(expr ast.Expr, seen map[types.Object]bool) bool {
	if b.Types[expr].Value != nil {
		return false // Go checked the constant expression.
	}
	switch x := ast.Unparen(expr).(type) {
	case *ast.BinaryExpr:
		return x.Op == token.ADD || x.Op == token.MUL || x.Op == token.SHL ||
			b.sizeGrowth(x.X, seen) || b.sizeGrowth(x.Y, seen)
	case *ast.Ident:
		obj := b.ObjectOf(x)
		if _, fixed := obj.(*types.Const); fixed || obj == nil || seen[obj] {
			return false
		}
		seen[obj] = true
		if b.grows[obj] {
			return true
		}
		for _, value := range b.values[obj] {
			if b.sizeGrowth(value, seen) {
				return true
			}
		}
	case *ast.CallExpr:
		if id, ok := ast.Unparen(x.Fun).(*ast.Ident); ok {
			if obj := b.ObjectOf(id); obj == types.Universe.Lookup("len") || obj == types.Universe.Lookup("cap") {
				return false // Index arithmetic and string joins are not sizes.
			}
			if b.sizeGrowth(id, seen) {
				return true
			}
		}
		for _, arg := range x.Args {
			if b.sizeGrowth(arg, seen) {
				return true
			}
		}
	case *ast.UnaryExpr:
		return b.sizeGrowth(x.X, seen)
	}
	return false
}

// Look for the start of a quoted operand, not an apostrophe in prose.
// Doubled apostrophes are part of the operand. Numeric verbs other than %c are safe.
var (
	actionOperand = regexp.MustCompile(`(?:^|\$\{\{|\bif:|==|!=|[<>]=?|&&|\|\||[\[(,!])\s*'(?:[^']|'')*\x00`)
	stringVerb    = regexp.MustCompile(`%%|%[-+# 0-9.*\[\]]*[cqsv]`)
)

func (b *bindings) quotedOperand(node ast.Node) ast.Expr {
	var expr ast.Expr
	var appendTo types.Object
	switch x := node.(type) {
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return nil
		}
		expr = x
	case *ast.AssignStmt:
		if x.Tok == token.ASSIGN || x.Tok == token.DEFINE {
			b.replacePrefixes(x)
		}
		if x.Tok != token.ADD_ASSIGN {
			return nil
		}
		expr = &ast.BinaryExpr{X: x.Lhs[0], Op: token.ADD, Y: x.Rhs[0]}
		if id, ok := ast.Unparen(x.Lhs[0]).(*ast.Ident); ok {
			appendTo = b.ObjectOf(id)
		}
	case *ast.CallExpr:
		if formatArgument(x) == nil {
			return nil
		}
		expr = x
	default:
		return nil
	}
	switch b.function {
	case factoryDir + "/github.go:yamlSingle", factoryDir + "/github.go:shellQuote",
		"pkg/nvkr/qualification/generate.go:qualificationYAML", "pkg/nvkr/qualification/generate.go:qualificationShell":
		return nil // YAML and shell encoders, not Actions string interpolation.
	}
	text := b.template(expr, map[types.Object]bool{})
	if actionOperand.MatchString(text) {
		return expr
	}
	if appendTo != nil {
		b.prefixes[appendTo] = text
	}
	return nil
}

// A replaced string no longer ends with an appended prefix. Track the new value,
// evaluated against the old one, so later appends see what precedes them.
func (b *bindings) replacePrefixes(assign *ast.AssignStmt) {
	for i, lhs := range assign.Lhs {
		id, ok := ast.Unparen(lhs).(*ast.Ident)
		if !ok {
			continue
		}
		obj := b.ObjectOf(id)
		if len(assign.Lhs) != len(assign.Rhs) {
			delete(b.prefixes, obj)
			continue
		}
		b.prefixes[obj] = b.template(assign.Rhs[i], map[types.Object]bool{})
	}
}

func formatArgument(call *ast.CallExpr) ast.Expr {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	switch {
	case sel.Sel.Name == "Sprintf" && len(call.Args) >= 2:
		return call.Args[0]
	case (sel.Sel.Name == "Fprintf" || sel.Sel.Name == "Appendf") && len(call.Args) >= 3:
		return call.Args[1]
	}
	return nil
}

// Represent dynamic operands with NUL so the same rule checks concatenations,
// named prefixes, += and formatted strings. Do not expand cycles or joins.
func (b *bindings) template(expr ast.Expr, seen map[types.Object]bool) string {
	if val := b.Types[expr].Value; val != nil && val.Kind() == constant.String {
		return constant.StringVal(val)
	}
	switch x := ast.Unparen(expr).(type) {
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			return b.template(x.X, seen) + b.template(x.Y, seen)
		}
	case *ast.Ident:
		obj := b.ObjectOf(x)
		if prefix, ok := b.prefixes[obj]; ok {
			return prefix
		}
		if values := b.values[obj]; len(values) == 1 && !seen[obj] {
			seen[obj] = true // Only on the active path: repeated uses expand, cycles stop.
			text := b.template(values[0], seen)
			delete(seen, obj)
			return text
		}
	case *ast.CallExpr:
		if format := formatArgument(x); format != nil {
			return stringVerb.ReplaceAllStringFunc(b.template(format, seen), func(verb string) string {
				if verb == "%%" {
					return "%"
				}
				return "\x00"
			})
		}
	}
	return "\x00"
}

func TestConstructionGuardSelfTests(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		rule       constructionRule
		want       int
	}{
		{"index", `return "needs['" + id + "']"`, (*bindings).quotedOperand, 1},
		{"expression start", `return "${{ '" + id + "' }}"`, (*bindings).quotedOperand, 1},
		{"condition", `return "if: '" + id + "' == github.ref"`, (*bindings).quotedOperand, 1},
		{"comparison", `return "x >= '" + id + "'"`, (*bindings).quotedOperand, 1},
		{"inequality", `return "x != '" + id + "'"`, (*bindings).quotedOperand, 1},
		{"and", `return "x && '" + id + "'"`, (*bindings).quotedOperand, 1},
		{"or", `return "x || '" + id + "'"`, (*bindings).quotedOperand, 1},
		{"negation", `return "if: ${{ !'" + id + "' }}"`, (*bindings).quotedOperand, 1},
		{"argument", `return "contains(x, '" + id + "')"`, (*bindings).quotedOperand, 1},
		{"constant", `return open + id + "']"`, (*bindings).quotedOperand, 1},
		{"local", `s := " == 'refs/heads/"; return s + id + "'"`, (*bindings).quotedOperand, 1},
		{"append", `s := "needs['"; s += id; s += "']"; return s`, (*bindings).quotedOperand, 1},
		{"split append", `s := "needs"; s += "['"; s += id; return s`, (*bindings).quotedOperand, 1},
		{"replaced append", `s := "needs"; s += "['"; s = "label: "; return s + id`, (*bindings).quotedOperand, 0},
		{"self append", `s := "needs"; s += "['"; s = s + "a"; s += id; return s`, (*bindings).quotedOperand, 1},
		{"branch replace", `s := "needs"; s += "['"; if n > 0 { s = "other['" }; s += id; return s`, (*bindings).quotedOperand, 1},
		{"replaced prefix", `s := "x"; s += "y"; s = "needs['"; s += id; return s`, (*bindings).quotedOperand, 1},
		{"repeated local", `part := "release"; return "${{ x == '" + part + part + "' }}"`, (*bindings).quotedOperand, 0},
		{"format", `return fmt.Sprintf("needs['%s']", id)`, (*bindings).quotedOperand, 1},
		{"named format", `const f = "${{ vars['%[1]v'] }}"; return fmt.Sprintf(f, id)`, (*bindings).quotedOperand, 1},
		{"writer", `fmt.Fprintf(w, "if: ${{ github.ref == 'refs/heads/%q' }}\n", id)`, (*bindings).quotedOperand, 1},
		{"append format", `_ = fmt.Appendf(nil, "needs['%s']", id)`, (*bindings).quotedOperand, 1},
		{"literal percent", `return fmt.Sprintf("x == '%%s' && %s", id)`, (*bindings).quotedOperand, 0},
		{"integer", `return fmt.Sprintf("${{ inputs.days || '%d' }}", n)`, (*bindings).quotedOperand, 0},
		{"character", `return fmt.Sprintf("${{ x == '%c' }}", n)`, (*bindings).quotedOperand, 1},
		{"quoted helper", `return "needs" + githubIndex(id) + ".result == 'success'"`, (*bindings).quotedOperand, 0},
		{"raw format", "return `format('{{` + strings.Join(fields, \",\") + `}}')`", (*bindings).quotedOperand, 1},
		{"escaped", `return "x == 'it''s' && " + id`, (*bindings).quotedOperand, 0},
		{"escaped inside operand", `return "x == 'it''s " + id + "'"`, (*bindings).quotedOperand, 1},
		{"prose", `return "can't read " + id`, (*bindings).quotedOperand, 0},
		{"shell", `return "echo '" + shellQuote(id) + "'"`, (*bindings).quotedOperand, 0},
		{"capacity", `_ = make([]byte, 0, len(a)+len(b))`, (*bindings).makeSize, 1},
		{"length", `_ = make([]byte, int(2*n))`, (*bindings).makeSize, 1},
		{"shift", `_ = make(chan bool, n<<1)`, (*bindings).makeSize, 1},
		{"alias", `size := n+1; m := size; _ = make([]byte, m)`, (*bindings).makeSize, 1},
		{"var product", `var size = 2*len(a); _ = make(map[int]int, size)`, (*bindings).makeSize, 1},
		{"assigned", `var size int; size = len(a)+len(b); _ = make([]int, 0, size)`, (*bindings).makeSize, 1},
		{"compound", `n += len(a); _ = make(map[int]int, n)`, (*bindings).makeSize, 1},
		{"multiply", `n *= 2; _ = make([]byte, n)`, (*bindings).makeSize, 1},
		{"shift assign", `n <<= 1; _ = make([]byte, n)`, (*bindings).makeSize, 1},
		{"increment", `n++; _ = make([]byte, n)`, (*bindings).makeSize, 1},
		{"decrement", `n--; _ = make([]byte, n)`, (*bindings).makeSize, 0},
		{"subtract assign", `n -= len(a); _ = make([]byte, n)`, (*bindings).makeSize, 0},
		{"unary", `_ = make([]byte, +(n+1))`, (*bindings).makeSize, 1},
		{"exact size", `size, _ := prealloc.AddWithin(int64(n+1), 1, 1024); _ = make([]byte, size)`, (*bindings).makeSize, 1},
		{"var multi-result", `var size, ok = prealloc.AddWithin(int64(n+1), 1, 1024); _ = ok; _ = make([]byte, size)`, (*bindings).makeSize, 1},
		{"helper", `_ = make([]int, 0, sum(a,b))`, (*bindings).makeSize, 1},
		{"nested", `_ = make([]int, 0, prealloc.Hint(len(a)+1))`, (*bindings).makeSize, 1},
		{"hoisted hint", `total := len(a)+1; _ = make([]int, 0, prealloc.Hint(total))`, (*bindings).makeSize, 1},
		{"constants", `const k = 1024; _ = make([]byte, 4*k*k)`, (*bindings).makeSize, 0},
		{"imported limit", `const limit = 2*sha256.Size; _ = make([]byte, limit)`, (*bindings).makeSize, 0},
		{"literal expression", `_ = make([]byte, (1<<10)*64)`, (*bindings).makeSize, 0},
		{"index arithmetic", `_ = make([]byte, len(a[n+1:])/2)`, (*bindings).makeSize, 0},
		{"shadowed", `size := n+1; { size := len(a); _ = make([]byte, size) }`, (*bindings).makeSize, 0},
		{"shadowed make", `make := f; _ = make(n, n+1)`, (*bindings).makeSize, 0},
		{"hint", `_ = make([]int, 0, prealloc.Hint(len(a), 1))`, (*bindings).makeSize, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			const prefix = `package qualification
import ("fmt"; "crypto/sha256")
const open = "needs['"
func sum(a,b []int) int { return len(a)+len(b) }
func probe(id string, n int, a,b []int) string { `
			const name = "pkg/nvkr/qualification/plain.go"
			file, err := parser.ParseFile(fset, name, prefix+tc.body+" }", parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			got := constructionViolations(fset, []*ast.File{file}, tc.rule)
			if len(got) != tc.want {
				t.Fatalf("%s: got %d violations, want %d", tc.body, len(got), tc.want)
			}
			for _, expr := range got {
				if pos := fset.PositionFor(expr.Pos(), false); pos.Filename != name || pos.Line != 5 {
					t.Errorf("unexpected diagnostic location: %s", pos)
				}
			}
		})
	}
}

func TestConstructionEncoderScope(t *testing.T) {
	// The exemptions apply only to the existing encoders, not namesakes
	// in new emitters, other functions in the same file, or same-named methods.
	const src = `package factory
type encoder struct{}
func (encoder) yamlSingle(v string) string { return "'" + v + "'" }
func yamlSingle(v string) string { return "'" + v + "'" }
func operand(v string) string { return "'" + v + "'" }`
	for _, tc := range []struct {
		name string
		want int
	}{
		{factoryDir + "/github.go", 2},
		{factoryDir + "/nested/github.go", 3},
		{"pkg/nvkr/catalogmaintenance/workflow.go", 3},
		{factoryDir + "/testdata/github.go", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, tc.name, src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if got := constructionViolations(fset, []*ast.File{file}, (*bindings).quotedOperand); len(got) != tc.want {
				t.Fatalf("got %d violations, want %d", len(got), tc.want)
			}
		})
	}
}
