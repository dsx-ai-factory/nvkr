// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path"
	"strconv"
	"strings"
	"testing"
)

func TestGitHubExpressionQuoting(t *testing.T) {
	fset := token.NewFileSet()
	files, err := architectureSources("../..", factoryDir, fset)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := path.Base(fset.PositionFor(file.Pos(), false).Filename)
		if !strings.HasPrefix(name, "github") && !containsActionsExpression(file) {
			continue
		}
		for _, decl := range file.Decls {
			// These two encoders quote different languages, not Actions operands.
			if fn, ok := decl.(*ast.FuncDecl); ok && name == "github.go" && (fn.Name.Name == "yamlSingle" || fn.Name.Name == "shellQuote") {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if expr, ok := n.(*ast.BinaryExpr); ok && expr.Op == token.ADD && interpolatesQuotedValue(expr) {
					t.Errorf("%s: use githubExpressionString, githubIndex or githubFormat instead of concatenating inside quotes: %s",
						fset.PositionFor(expr.Pos(), false), types.ExprString(expr))
					return false
				}
				return true
			})
		}
	}
}

// Shared emitters such as object_publication.go also build Actions expressions.
func containsActionsExpression(file *ast.File) bool {
	for n := range ast.Preorder(file) {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "${{") {
			return true
		}
	}
	return false
}

// Walk the operands of one concatenation in order. A doubled apostrophe
// leaves the quote state unchanged. Calls are operands, not part of the text.
func interpolatesQuotedValue(expr ast.Expr) bool {
	quoted := false
	var visit func(ast.Expr) bool
	visit = func(operand ast.Expr) bool {
		switch part := ast.Unparen(operand).(type) {
		case *ast.BinaryExpr:
			if part.Op == token.ADD {
				return visit(part.X) || visit(part.Y)
			}
		case *ast.BasicLit:
			if part.Kind == token.STRING {
				text, _ := strconv.Unquote(part.Value) // Already parsed as Go.
				if strings.Count(text, "'")%2 != 0 {
					quoted = !quoted
				}
				return false
			}
		}
		return quoted
	}
	return visit(expr)
}

func TestMakeSizesAvoidArithmetic(t *testing.T) {
	fset := token.NewFileSet()
	files, err := architectureSources("../..", "module references", fset)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := fset.PositionFor(file.Pos(), false).Filename
		if name == "pkg/nvkr/internal/prealloc/hint.go" || strings.Contains(name, "/testdata/") {
			continue
		}
		for n := range ast.Preorder(file) {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				continue
			}
			if id, ok := ast.Unparen(call.Fun).(*ast.Ident); !ok || id.Name != "make" {
				continue
			}
			for _, size := range call.Args[1:] {
				if hasSizeArithmetic(size) {
					t.Errorf("%s: arithmetic in make size %s; use prealloc.Hint for combined capacities, never for an exact length",
						fset.PositionFor(size.Pos(), false), types.ExprString(size))
				}
			}
		}
	}
}

// Inspect nested conversions and helper arguments too: Hint cannot bound
// an addition that overflowed before the call. Fixed buffers such as 128<<10
// are checked by the compiler.
func hasSizeArithmetic(size ast.Expr) bool {
	for n := range ast.Preorder(size) {
		expr, ok := n.(*ast.BinaryExpr)
		if !ok {
			continue
		}
		switch expr.Op {
		case token.ADD, token.SUB, token.MUL, token.QUO, token.REM, token.SHL, token.SHR:
			_, left := ast.Unparen(expr.X).(*ast.BasicLit)
			_, right := ast.Unparen(expr.Y).(*ast.BasicLit)
			if !left || !right {
				return true
			}
		}
	}
	return false
}

func TestConstructionRules(t *testing.T) {
	for _, tc := range []struct {
		source string
		check  func(ast.Expr) bool
		want   bool
	}{
		{`"needs['" + id + "']"`, interpolatesQuotedValue, true},
		{`prefix + (" == 'refs/heads/" + branch) + "'"`, interpolatesQuotedValue, true},
		{"`format('{{` + strings.Join(fields, \",\") + `}}')`", interpolatesQuotedValue, true},
		{`"needs" + githubIndex(id) + ".result == 'success'"`, interpolatesQuotedValue, false},
		{`"x == 'it''s' && " + guard`, interpolatesQuotedValue, false},
		{`len(a) + len(b)`, hasSizeArithmetic, true},
		{`int(2 * n)`, hasSizeArithmetic, true},
		{`prealloc.Hint((len(a) + 1))`, hasSizeArithmetic, true},
		{`prealloc.Hint(len(a), 1)`, hasSizeArithmetic, false},
		{`128 << 10`, hasSizeArithmetic, false},
	} {
		expr, err := parser.ParseExpr(tc.source)
		if err != nil {
			t.Fatal(err)
		}
		if got := tc.check(expr); got != tc.want {
			t.Errorf("%s: violation = %t, want %t", tc.source, got, tc.want)
		}
	}
}
