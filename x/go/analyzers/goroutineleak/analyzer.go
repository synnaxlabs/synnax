// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package goroutineleak is a golangci-lint plugin that makes every Ginkgo suite check
// for goroutine leaks. It requires the per-spec leak check and a leak check at the
// start of each BeforeSuite, SynchronizedBeforeSuite, and BeforeAll function, and
// reports a leak check in any place where it does not cover the fixtures.
package goroutineleak

import (
	"go/ast"
	"go/token"
	"strings"

	"github.com/synnaxlabs/x/set"
	"golang.org/x/tools/go/analysis"
)

const (
	// leakCheck is the goroutine-leak assertion that the function of each of the
	// setupNodes must call first.
	leakCheck = "ShouldNotLeakGoroutines"
	// perSpecCheck is the suite-wide per-spec goroutine-leak assertion that every suite
	// must register at package scope.
	perSpecCheck = "ShouldNotLeakGoroutinesPerSpec"
	// runSpecs is the Ginkgo entry point whose presence marks a package as a test
	// suite.
	runSpecs = "RunSpecs"
	// beforeEach is the Ginkgo node that may, but need not, start with leakCheck.
	// perSpecCheck takes its snapshot after BeforeEach, so it does not see a goroutine
	// that BeforeEach leaks.
	beforeEach = "BeforeEach"
	// testutilPath is the package that declares both checks. Its specs place them where
	// they test them.
	testutilPath = "github.com/synnaxlabs/x/testutil"
)

// setupNodes are the Ginkgo lifecycle nodes whose fixtures persist across specs and so
// must verify their own teardown with leakCheck.
var setupNodes = set.New("BeforeSuite", "SynchronizedBeforeSuite", "BeforeAll")

var Analyzer = &analysis.Analyzer{
	Name: "goroutineleak",
	Doc: `enforces goroutine-leak checks in Ginkgo suites.

This analyzer enforces three conventions from github.com/synnaxlabs/x/testutil:

  1. Every package that calls RunSpecs (a Ginkgo suite) must register the per-spec
     leak check at package scope, e.g. ` + "`var _ = ShouldNotLeakGoroutinesPerSpec()`" + `.

  2. Every BeforeSuite, SynchronizedBeforeSuite, and BeforeAll function must call
     ShouldNotLeakGoroutines() as its first statement, so the goroutine snapshot is
     taken before the node creates its fixtures and the matching teardown is verified
     to release them.

  3. Neither check may stand in another place. ShouldNotLeakGoroutines() may also open
     a BeforeEach. In an It, the per-spec check already covers it.`,
	Run: run,
}

func run(pass *analysis.Pass) (any, error) {
	registered := packageScopePerSpec(pass)
	checkSuiteHasPerSpec(pass, registered)
	placed := make(set.Set[*ast.CallExpr])
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				checkSetup(pass, call, placed)
			}
			return true
		})
	}
	if strings.TrimSuffix(pass.Pkg.Path(), "_test") != testutilPath {
		reportMisplaced(pass, registered, placed)
	}
	return nil, nil
}

// checkSetup adds each leakCheck that opens a function of the node call to placed, and
// reports a setup node with a function that does not open with one. A named function is
// not checked, because its body is not visible here.
func checkSetup(
	pass *analysis.Pass,
	call *ast.CallExpr,
	placed set.Set[*ast.CallExpr],
) {
	name := calleeName(call)
	required := setupNodes.Contains(name)
	if !required && name != beforeEach {
		return
	}
	for _, arg := range call.Args {
		lit, ok := arg.(*ast.FuncLit)
		if !ok {
			continue
		}
		if check := openingLeakCheck(lit.Body); check != nil {
			placed.Add(check)
		} else if required {
			pass.Report(analysis.Diagnostic{
				Pos: call.Pos(),
				End: call.End(),
				Message: name + " must call " + leakCheck +
					"() as its first statement so the goroutine snapshot is taken " +
					"before fixtures are created",
			})
		}
	}
}

// reportMisplaced reports every perSpecCheck that is not in registered and every
// leakCheck that is not in placed.
func reportMisplaced(pass *analysis.Pass, registered, placed set.Set[*ast.CallExpr]) {
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var message string
			switch name := calleeName(call); {
			case name == perSpecCheck && !registered.Contains(call):
				message = perSpecCheck + "() must be registered at package scope, " +
					"where it covers every spec of the suite; use `var _ = " +
					perSpecCheck + "()`"
			case name == leakCheck && !placed.Contains(call):
				message = leakCheck + "() must be the first statement of a " +
					"BeforeSuite, SynchronizedBeforeSuite, BeforeAll, or BeforeEach " +
					"function; " + perSpecCheck +
					"() already covers the body of each spec"
			default:
				return true
			}
			pass.Report(analysis.Diagnostic{
				Pos:     call.Pos(),
				End:     call.End(),
				Message: message,
			})
			return true
		})
	}
}

// checkSuiteHasPerSpec reports every RunSpecs call in a package with no perSpecCheck
// in registered.
func checkSuiteHasPerSpec(pass *analysis.Pass, registered set.Set[*ast.CallExpr]) {
	if len(registered) > 0 {
		return
	}
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || calleeName(call) != runSpecs {
				return true
			}
			pass.Report(analysis.Diagnostic{
				Pos: call.Pos(),
				End: call.End(),
				Message: "test suite calls " + runSpecs + " but does not register " +
					perSpecCheck + "() at package scope; add `var _ = " +
					perSpecCheck + "()`",
			})
			return true
		})
	}
}

// packageScopePerSpec returns the perSpecCheck calls that initialize a package-scope
// variable. A call inside a function literal, such as the body of a Describe, does not
// count: it covers only that container.
func packageScopePerSpec(pass *analysis.Pass) set.Set[*ast.CallExpr] {
	calls := make(set.Set[*ast.CallExpr])
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			ast.Inspect(gen, func(n ast.Node) bool {
				if _, ok := n.(*ast.FuncLit); ok {
					return false
				}
				if call, ok := n.(*ast.CallExpr); ok &&
					calleeName(call) == perSpecCheck {
					calls.Add(call)
				}
				return true
			})
		}
	}
	return calls
}

// openingLeakCheck returns the leakCheck call that is the first statement of body, or
// nil if body opens with anything else.
func openingLeakCheck(body *ast.BlockStmt) *ast.CallExpr {
	if len(body.List) == 0 {
		return nil
	}
	stmt, ok := body.List[0].(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := stmt.X.(*ast.CallExpr)
	if !ok || calleeName(call) != leakCheck {
		return nil
	}
	return call
}

// calleeName returns the called function's identifier for both unqualified F(...) (the
// dot-imported case) and qualified pkg.F(...) calls. It returns "" for any other callee
// expression.
func calleeName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}
