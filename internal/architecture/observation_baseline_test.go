// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"
)

// The Go type checker, not spelling or comments, resolves aliases and receiver
// types. New exported constructors must not turn detached data into a receipt.
func TestObservationBaselineIssuedOnlyByLifecycle(t *testing.T) {
	lifecyclePath := modulePath + "/pkg/nvkr/lifecycle"
	listed := goListExports(t, "../..", lifecyclePath, modulePath+"/pkg/nvkr/observation")
	imp := exportImporter(token.NewFileSet(), listed)
	pkg, err := imp.Import(lifecyclePath)
	if err != nil {
		t.Fatal(err)
	}
	receipt := pkg.Scope().Lookup("ObservationBaseline").Type()
	underlying := receipt.Underlying().(*types.Struct)
	for i := 0; i < underlying.NumFields(); i++ {
		if underlying.Field(i).Exported() {
			t.Fatalf("baseline exposes writable field %s", underlying.Field(i).Name())
		}
	}
	// An exported mutator or decoder could bypass a constructor-only check.
	methods := types.NewMethodSet(types.NewPointer(receipt))
	for i := 0; i < methods.Len(); i++ {
		method := methods.At(i).Obj()
		if method.Exported() && method.Name() != "Description" {
			t.Fatalf("baseline exposes authority mutator %s", method.Name())
		}
	}
	observation, err := imp.Import(modulePath + "/pkg/nvkr/observation")
	if err != nil {
		t.Fatal(err)
	}
	plan := observation.Scope().Lookup("FrozenComparisonPlan").Type()
	authenticated := pkg.Scope().Lookup("AuthenticatedRelease").Type()
	for _, owner := range []*types.Package{pkg, observation} {
		for _, violation := range observationIssuerViolations(owner, receipt, plan, authenticated) {
			t.Error(violation)
		}
	}
}

// Type identity and method sets come from go/types. Traverse result containers
// and callbacks with cycle detection rather than matching source spellings.
func observationTypeContains(typ, target types.Type, seen map[types.Type]bool) bool {
	if types.Identical(typ, target) {
		return true
	}
	if seen[typ] {
		return false
	}
	seen[typ] = true
	contains := func(t types.Type) bool { return observationTypeContains(t, target, seen) }
	switch v := typ.(type) {
	case *types.Alias:
		return contains(types.Unalias(v))
	case *types.Named:
		return contains(v.Underlying())
	case *types.Pointer:
		return contains(v.Elem())
	case *types.Slice:
		return contains(v.Elem())
	case *types.Array:
		return contains(v.Elem())
	case *types.Chan:
		return contains(v.Elem())
	case *types.Map:
		return contains(v.Key()) || contains(v.Elem())
	case *types.Struct:
		for i := 0; i < v.NumFields(); i++ {
			if contains(v.Field(i).Type()) {
				return true
			}
		}
	case *types.Signature:
		return contains(v.Results())
	case *types.Tuple:
		for i := 0; i < v.Len(); i++ {
			if contains(v.At(i).Type()) {
				return true
			}
		}
	case *types.Interface:
		for i := 0; i < v.NumMethods(); i++ {
			if contains(v.Method(i).Type()) {
				return true
			}
		}
	}
	return false
}

func observationIssuerViolations(pkg *types.Package, receipt, plan, authenticated types.Type) []string {
	var violations []string
	check := func(obj types.Object, receiver types.Type) {
		if !obj.Exported() {
			return
		}
		for _, target := range []types.Type{receipt, plan} {
			if !observationTypeContains(obj.Type(), target, map[types.Type]bool{}) {
				continue
			}
			// Function variables and wrapped results never qualify for an exception.
			f, isFunc := obj.(*types.Func)
			allowed := false
			if isFunc {
				sig := f.Type().(*types.Signature)
				direct := sig.Results().Len() == 2 && types.Identical(sig.Results().At(0).Type(), types.NewPointer(target)) && types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
				if direct && types.Identical(target, receipt) {
					allowed = pkg.Name() == "lifecycle" && receiver != nil && types.Identical(receiver, authenticated) && f.Name() == "ObservationBaseline" && sig.Params().Len() == 0
					allowed = allowed || pkg.Name() == "observation" && receiver == nil && f.Name() == "NewBaselineFromLifecycle" && sig.Params().Len() == 1 && types.Identical(sig.Params().At(0).Type(), types.NewPointer(authenticated))
				}
				if direct && types.Identical(target, plan) {
					profile := pkg.Scope().Lookup("ComparisonProfile")
					allowed = pkg.Name() == "observation" && receiver == nil && f.Name() == "AdmitComparisonPlan" && sig.Params().Len() == 2 && types.Identical(sig.Params().At(0).Type(), types.NewPointer(receipt)) && profile != nil && types.Identical(sig.Params().At(1).Type(), profile.Type())
				}
			}
			if !allowed {
				name := obj.Name()
				if receiver != nil {
					name = receiver.String() + "." + name
				}
				violations = append(violations, name)
			}
		}
	}
	for _, n := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(n)
		switch obj := obj.(type) {
		case *types.Func, *types.Var:
			check(obj, nil)
		case *types.TypeName:
			// Unexported named types can also expose exported methods via values
			// returned by other functions. Include their complete pointer method set.
			methods := types.NewMethodSet(types.NewPointer(obj.Type()))
			for i := 0; i < methods.Len(); i++ {
				check(methods.At(i).Obj(), obj.Type())
			}
		}
	}
	return violations
}

func TestObservationIssuerGuard(t *testing.T) {
	const declarations = `
 type ObservationBaseline struct{}
 type FrozenComparisonPlan struct{}
 type AuthenticatedRelease struct{}
 type ComparisonProfile struct{}
 type Snapshot struct{}
 type private struct{}
 `
	for _, owner := range []string{"lifecycle", "observation"} {
		allowed := `func (*AuthenticatedRelease) ObservationBaseline() (*ObservationBaseline, error) { return nil, nil }`
		if owner == "observation" {
			allowed = `func NewBaselineFromLifecycle(*AuthenticatedRelease) (*ObservationBaseline, error) { return nil, nil }
 func AdmitComparisonPlan(*ObservationBaseline, ComparisonProfile) (*FrozenComparisonPlan, error) { return nil, nil }`
		}
		for _, tc := range []struct {
			name, extra string
			invalid     bool
		}{
			{"allowed issuers", "", false},
			{"top-level baseline", `func Issue() (*ObservationBaseline, error) { return nil, nil }`, true},
			{"top-level plan", `func Issue() *FrozenComparisonPlan { return nil }`, true},
			{"baseline method", `func (*Snapshot) Issue() *ObservationBaseline { return nil }`, true},
			{"plan method", `func (*Snapshot) Issue() *FrozenComparisonPlan { return nil }`, true},
			{"private receiver", `func (*private) Issue() *FrozenComparisonPlan { return nil }`, true},
			{"baseline variable", `var Issue = func() *ObservationBaseline { return nil }`, true},
			{"plan variable", `var Issue = func() *FrozenComparisonPlan { return nil }`, true},
			{"wrapped slice", `func Issue() []*ObservationBaseline { return nil }`, true},
			{"wrapped map", `func Issue() map[string]*FrozenComparisonPlan { return nil }`, true},
			{"wrapped struct", `func Issue() struct{ V *ObservationBaseline } { panic("unused") }`, true},
			{"wrapped function", `func Issue() func() *FrozenComparisonPlan { return nil }`, true},
			{"aliased result", `type Alias = ObservationBaseline; func Issue() *Alias { return nil }`, true},
			{"recursive wrapper", `type wrapper struct{ Next *wrapper; V *ObservationBaseline }; func Issue() *wrapper { return nil }`, true},
			{"recursive description", `type wrapper struct{ Next *wrapper; Text string }; func Description() *wrapper { return nil }`, false},
			{"receipt input only", `func Describe(*ObservationBaseline) string { return "" }`, false},
			{"allowed name variable", `var IssueObservationBaseline = func() *ObservationBaseline { return nil }`, true},
		} {
			t.Run(owner+"/"+tc.name, func(t *testing.T) {
				fset := token.NewFileSet()
				file, err := parser.ParseFile(fset, "fixture.go", "package "+owner+"\n"+declarations+allowed+"\n"+tc.extra, 0)
				if err != nil {
					t.Fatal(err)
				}
				pkg, err := new(types.Config).Check("fixture", fset, []*ast.File{file}, nil)
				if err != nil {
					t.Fatal(err)
				}
				violations := observationIssuerViolations(pkg, pkg.Scope().Lookup("ObservationBaseline").Type(), pkg.Scope().Lookup("FrozenComparisonPlan").Type(), pkg.Scope().Lookup("AuthenticatedRelease").Type())
				if (len(violations) != 0) != tc.invalid {
					t.Fatalf("issuer guard violations = %v, invalid = %t", violations, tc.invalid)
				}
			})
		}
	}
}
