// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fprint

import (
	"go/ast"
	"go/types"

	"github.com/synnaxlabs/x/set"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// Analyzer reports each fmt.Fprint, fmt.Fprintf, or fmt.Fprintln call that drops its
// error, unless the writer is a *strings.Builder or a *bytes.Buffer.
var Analyzer = &analysis.Analyzer{
	Name: "fprint",
	Doc: `forbids dropping the error of fmt.Fprint, fmt.Fprintf, and fmt.Fprintln.

A write to a file, a network connection, or a pipe can fail. Check the error, or write
through a writer that keeps the first error. A write to a *strings.Builder or a
*bytes.Buffer cannot fail, so the analyzer skips those writers and types that only
embed one.`,
	Run: run,
}

var (
	printFuncs = set.New("Fprint", "Fprintf", "Fprintln")
	infallible = set.New("strings.Builder", "bytes.Buffer")
)

// errorIndex is the position of the error among the results of fmt.Fprint.
const errorIndex = 1

func run(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch stmt := n.(type) {
			case *ast.ExprStmt:
				check(pass, stmt.X)
			case *ast.DeferStmt:
				check(pass, stmt.Call)
			case *ast.GoStmt:
				check(pass, stmt.Call)
			case *ast.AssignStmt:
				if len(stmt.Rhs) == 1 && len(stmt.Lhs) == 2 &&
					blank(stmt.Lhs[errorIndex]) {
					check(pass, stmt.Rhs[0])
				}
			}
			return true
		})
	}
	return nil, nil
}

func blank(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == "_"
}

func check(pass *analysis.Pass, expr ast.Expr) {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return
	}
	fn := typeutil.StaticCallee(pass.TypesInfo, call)
	if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != "fmt" ||
		!printFuncs.Contains(fn.Name()) {
		return
	}
	if cannotFail(pass.TypesInfo.TypeOf(call.Args[0])) {
		return
	}
	pass.Report(analysis.Diagnostic{
		Pos:     call.Pos(),
		End:     call.End(),
		Message: "fmt." + fn.Name() + " drops its error; check it",
	})
}

// cannotFail reports whether t, or the type t points to, is a strings.Builder, a
// bytes.Buffer, or a struct whose only field embeds one.
func cannotFail(t types.Type) bool {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok {
		return false
	}
	if infallible.Contains(qualifiedName(named)) {
		return true
	}
	st, ok := named.Underlying().(*types.Struct)
	if !ok || st.NumFields() != 1 || !st.Field(0).Embedded() {
		return false
	}
	field := st.Field(0).Type()
	if p, isPtr := field.(*types.Pointer); isPtr {
		field = p.Elem()
	}
	inner, ok := field.(*types.Named)
	return ok && infallible.Contains(qualifiedName(inner))
}

func qualifiedName(named *types.Named) string {
	obj := named.Obj()
	if obj.Pkg() == nil {
		return obj.Name()
	}
	return obj.Pkg().Path() + "." + obj.Name()
}
