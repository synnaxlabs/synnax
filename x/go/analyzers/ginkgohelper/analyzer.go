// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ginkgohelper provides an analyzer that requires a test helper that asserts to
// open with GinkgoHelper().
package ginkgohelper

import (
	"go/ast"
	"go/types"
	"strconv"
	"strings"

	"github.com/synnaxlabs/x/set"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// Analyzer reports each test helper that asserts but does not open with
// GinkgoHelper().
var Analyzer = &analysis.Analyzer{
	Name: "ginkgohelper",
	Doc: `requires a test helper that asserts to open with GinkgoHelper().

Without GinkgoHelper(), a failure reports the line inside the helper, which is the same
line for every caller. With it, the report points at the spec that called the helper.

The analyzer checks each function declaration and each func literal assigned to a
variable. It skips a function that takes a value of the testing package, such as a
benchmark, and the func literals inside it, and a _test.go file that imports testing
but not Ginkgo, such as a file of benchmarks. It reports one when its body calls
Expect, Ω, Eventually, Consistently, or Fail, or an assertion of x/testutil such as
MustSucceed or MustOpen, outside a nested func literal, and its first statement is not
a GinkgoHelper() call. It skips a function that is passed as the body of a Ginkgo
node, such as It or DescribeTable, because Ginkgo reports the location of the node
itself. Gomega methods, such as g.Expect in an Eventually poll, and the WithOffset
forms do not count.`,
	Run: run,
}

const (
	ginkgoPath   = "github.com/onsi/ginkgo/v2"
	gomegaPath   = "github.com/onsi/gomega"
	testutilPath = "github.com/synnaxlabs/x/testutil"
)

// assertions are the package-level functions, by package path, whose failure reports
// the location of their caller.
var assertions = map[string]set.Set[string]{
	ginkgoPath: set.New("Fail"),
	gomegaPath: set.New("Expect", "Ω", "Eventually", "Consistently"),
	testutilPath: set.New(
		"MustSucceed",
		"MustSucceed2",
		"MustCommit",
		"MustBeOk",
		"MustOpen",
		"MustOpenContext",
	),
}

// nodes are the Ginkgo functions whose failures report the location of the node, so a
// function passed to one as its body needs no GinkgoHelper(). DeferCleanup and Entry
// are left out: a failure in a function passed to them reports a line in the function.
var nodes = set.New(
	"It", "FIt", "PIt", "XIt",
	"Specify", "FSpecify", "PSpecify", "XSpecify",
	"BeforeEach", "AfterEach", "JustBeforeEach", "JustAfterEach",
	"BeforeAll", "AfterAll",
	"BeforeSuite", "AfterSuite", "SynchronizedBeforeSuite", "SynchronizedAfterSuite",
	"ReportBeforeEach", "ReportAfterEach", "ReportBeforeSuite", "ReportAfterSuite",
	"DescribeTable", "FDescribeTable", "PDescribeTable", "XDescribeTable",
)

func run(pass *analysis.Pass) (any, error) {
	nodeFuncs := collectNodeFuncs(pass)
	for _, file := range pass.Files {
		if isTestFile(pass, file) && imports(file, "testing") &&
			!imports(file, ginkgoPath) {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool { return visit(pass, nodeFuncs, n) })
	}
	return nil, nil
}

func isTestFile(pass *analysis.Pass, file *ast.File) bool {
	return strings.HasSuffix(pass.Fset.File(file.Pos()).Name(), "_test.go")
}

func imports(file *ast.File, path string) bool {
	for _, imp := range file.Imports {
		if imp.Path.Value == strconv.Quote(path) {
			return true
		}
	}
	return false
}

// visit checks n when it declares a function, and reports whether to check the nodes
// inside it.
func visit(pass *analysis.Pass, nodeFuncs set.Set[types.Object], n ast.Node) bool {
	switch n := n.(type) {
	case *ast.FuncDecl:
		if n.Body == nil || takesTesting(pass, n.Type) {
			return false
		}
		if !nodeFuncs.Contains(pass.TypesInfo.Defs[n.Name]) {
			check(pass, n.Name, n.Body)
		}
	case *ast.FuncLit:
		return !takesTesting(pass, n.Type)
	case *ast.AssignStmt:
		if len(n.Lhs) == len(n.Rhs) {
			for i, rhs := range n.Rhs {
				checkLit(pass, nodeFuncs, n.Lhs[i], rhs)
			}
		}
	case *ast.ValueSpec:
		if len(n.Names) == len(n.Values) {
			for i, v := range n.Values {
				checkLit(pass, nodeFuncs, n.Names[i], v)
			}
		}
	}
	return true
}

// takesTesting reports whether a function takes a value of the testing package, such
// as *testing.B. Such a function reports failures through testing and its Helper
// method, not through Ginkgo.
func takesTesting(pass *analysis.Pass, fn *ast.FuncType) bool {
	for _, field := range fn.Params.List {
		t := pass.TypesInfo.TypeOf(field.Type)
		if ptr, ok := t.(*types.Pointer); ok {
			t = ptr.Elem()
		}
		named, ok := t.(*types.Named)
		if ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "testing" {
			return true
		}
	}
	return false
}

func checkLit(
	pass *analysis.Pass,
	nodeFuncs set.Set[types.Object],
	lhs, rhs ast.Expr,
) {
	lit, ok := ast.Unparen(rhs).(*ast.FuncLit)
	if !ok || takesTesting(pass, lit.Type) {
		return
	}
	id, ok := ast.Unparen(lhs).(*ast.Ident)
	if !ok || id.Name == "_" || nodeFuncs.Contains(pass.TypesInfo.ObjectOf(id)) {
		return
	}
	check(pass, id, lit.Body)
}

// collectNodeFuncs returns the functions and variables that the package passes by name
// to a Ginkgo node, such as the body of a DescribeTable.
func collectNodeFuncs(pass *analysis.Pass) set.Set[types.Object] {
	funcs := make(set.Set[types.Object])
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !isNode(pass, call) {
				return true
			}
			for _, arg := range call.Args {
				var id *ast.Ident
				switch arg := ast.Unparen(arg).(type) {
				case *ast.Ident:
					id = arg
				case *ast.SelectorExpr:
					id = arg.Sel
				}
				if id == nil {
					continue
				}
				if obj := pass.TypesInfo.ObjectOf(id); obj != nil {
					funcs.Add(obj)
				}
			}
			return true
		})
	}
	return funcs
}

func check(pass *analysis.Pass, name *ast.Ident, body *ast.BlockStmt) {
	if len(body.List) > 0 && isGinkgoHelper(pass, body.List[0]) {
		return
	}
	if !asserts(pass, body) {
		return
	}
	pass.Reportf(
		name.Pos(),
		"%s asserts, so it must open with GinkgoHelper() for a failure to name its caller",
		name.Name,
	)
}

func isGinkgoHelper(pass *analysis.Pass, stmt ast.Stmt) bool {
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := expr.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	fn := callee(pass, call)
	return fn != nil && fn.Pkg().Path() == ginkgoPath && fn.Name() == "GinkgoHelper"
}

// asserts reports whether body calls an assertion outside a nested func literal.
func asserts(pass *analysis.Pass, body *ast.BlockStmt) bool {
	var found bool
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if fn := callee(pass, n); fn != nil {
				names, ok := assertions[fn.Pkg().Path()]
				found = ok && names.Contains(fn.Name())
			}
		}
		return true
	})
	return found
}

// callee returns the package-level function that call calls, or nil for a method, a
// builtin, or a func value.
func callee(pass *analysis.Pass, call *ast.CallExpr) *types.Func {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil {
		return nil
	}
	if sig, ok := fn.Type().(*types.Signature); !ok || sig.Recv() != nil {
		return nil
	}
	return fn
}

func isNode(pass *analysis.Pass, call *ast.CallExpr) bool {
	fn := callee(pass, call)
	return fn != nil && fn.Pkg().Path() == ginkgoPath && nodes.Contains(fn.Name())
}
