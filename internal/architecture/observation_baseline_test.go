// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package architecture

import (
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
	returnsReceipt := func(sig *types.Signature) bool {
		for i := 0; i < sig.Results().Len(); i++ {
			typ := sig.Results().At(i).Type()
			if ptr, ok := typ.(*types.Pointer); ok {
				typ = ptr.Elem()
			}
			if types.Identical(typ, receipt) {
				return true
			}
		}
		return false
	}
	for _, n := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(n)
		if !obj.Exported() {
			continue
		}
		if f, ok := obj.(*types.Func); ok && returnsReceipt(f.Type().(*types.Signature)) {
			t.Fatalf("exported baseline constructor %s", n)
		}
		if typ, ok := obj.(*types.TypeName); ok {
			methods := types.NewMethodSet(types.NewPointer(typ.Type()))
			for i := 0; i < methods.Len(); i++ {
				method := methods.At(i).Obj()
				sig := method.Type().(*types.Signature)
				if method.Exported() && returnsReceipt(sig) && (n != "AuthenticatedRelease" || method.Name() != "ObservationBaseline" || sig.Params().Len() != 0) {
					t.Fatalf("baseline issuance through %s.%s", n, method.Name())
				}
			}
		}
	}
	observation, err := imp.Import(modulePath + "/pkg/nvkr/observation")
	if err != nil {
		t.Fatal(err)
	}
	plan := observation.Scope().Lookup("FrozenComparisonPlan").Type()
	for _, n := range observation.Scope().Names() {
		f, ok := observation.Scope().Lookup(n).(*types.Func)
		if !ok || !f.Exported() {
			continue
		}
		sig := f.Type().(*types.Signature)
		for i := 0; i < sig.Results().Len(); i++ {
			result := sig.Results().At(i).Type()
			if ptr, ok := result.(*types.Pointer); ok {
				result = ptr.Elem()
			}
			if types.Identical(result, receipt) {
				if n != "NewBaselineFromLifecycle" || sig.Params().Len() != 1 || !types.Identical(sig.Params().At(0).Type(), types.NewPointer(pkg.Scope().Lookup("AuthenticatedRelease").Type())) {
					t.Fatalf("observation baseline factory accepts non-lifecycle authority: %s", n)
				}
			}
			if types.Identical(result, plan) && (n != "AdmitComparisonPlan" || sig.Params().Len() != 2 || !types.Identical(sig.Params().At(0).Type(), types.NewPointer(receipt))) {
				t.Fatalf("comparison factory bypasses baseline admission: %s", n)
			}
		}
	}
}
