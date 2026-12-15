// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package receive provides an analyzer that forbids a bare channel receive in the body
// of a Ginkgo node.
package receive

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/synnaxlabs/x/set"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// Analyzer reports each bare channel receive in the body of a Ginkgo node.
var Analyzer = &analysis.Analyzer{
	Name: "receive",
	Doc: `forbids a bare channel receive in the body of a Ginkgo node.

A receive such as <-ch, v, ok := <-ch, or Expect(<-ch) blocks forever when no value
comes, and the suite then stops at its timeout with no failure that names the spec. Use
Eventually(ch).Should(Receive()), Receive(&v), Receive(Equal(x)), or BeClosed().

The analyzer checks the func literals passed to the Ginkgo nodes that run spec code,
such as It, BeforeEach, DeferCleanup, DescribeTable, and Entry. It does not check a
receive in a nested func literal, a go statement, a select statement, or the arguments
of Eventually and Consistently.`,
	Run: run,
}

const (
	ginkgoPath = "github.com/onsi/ginkgo/v2"
	gomegaPath = "github.com/onsi/gomega"
)

// nodes are the Ginkgo functions that run the func literals passed to them as spec
// code.
var nodes = set.New(
	"It", "FIt", "PIt", "XIt",
	"Specify", "FSpecify", "PSpecify", "XSpecify",
	"BeforeEach", "AfterEach", "JustBeforeEach", "JustAfterEach",
	"BeforeAll", "AfterAll",
	"BeforeSuite", "AfterSuite", "SynchronizedBeforeSuite", "SynchronizedAfterSuite",
	"ReportBeforeEach", "ReportAfterEach", "ReportBeforeSuite", "ReportAfterSuite",
	"DeferCleanup",
	"DescribeTable", "FDescribeTable", "PDescribeTable", "XDescribeTable",
	"Entry", "FEntry", "PEntry", "XEntry",
)

// pollers are the Gomega functions whose arguments are not checked.
var pollers = set.New("Eventually", "Consistently")

func run(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !calls(pass, call, ginkgoPath, nodes) {
				return true
			}
			for _, arg := range call.Args {
				if lit, ok := arg.(*ast.FuncLit); ok {
					reportReceives(pass, lit.Body)
				}
			}
			return true
		})
	}
	return nil, nil
}

// calls reports whether call calls a function of the package at path that is in names.
func calls(
	pass *analysis.Pass,
	call *ast.CallExpr,
	path string,
	names set.Set[string],
) bool {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == path && names.Contains(fn.Name())
}

// reportReceives reports each receive in body, at any depth of an expression. It skips
// func literals, which other code may run, and go and select statements, which do not
// block the spec on one channel.
func reportReceives(pass *analysis.Pass, body *ast.BlockStmt) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.GoStmt, *ast.SelectStmt:
			return false
		case *ast.CallExpr:
			return !calls(pass, n, gomegaPath, pollers)
		case *ast.UnaryExpr:
			if n.Op == token.ARROW {
				pass.Reportf(
					n.Pos(),
					"receive with Eventually(ch).Should(Receive()), not a bare "+
						"receive that can block forever",
				)
			}
		}
		return true
	})
}
