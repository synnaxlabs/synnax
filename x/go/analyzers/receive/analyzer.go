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

A receive such as <-ch, v := <-ch, or v, ok := <-ch blocks forever when no value comes,
and the suite then stops at its timeout with no failure that names the spec. Use
Eventually(ch).Should(Receive()), Receive(&v), Receive(Equal(x)), or BeClosed().

The analyzer checks the func literals passed to the Ginkgo nodes that run spec code,
such as It, BeforeEach, DeferCleanup, and DescribeTable. It does not check a receive in
a nested func literal, a go statement, or a select statement.`,
	Run: run,
}

const ginkgoPath = "github.com/onsi/ginkgo/v2"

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
)

func run(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !isNode(pass, call) {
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

func isNode(pass *analysis.Pass, call *ast.CallExpr) bool {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == ginkgoPath &&
		nodes.Contains(fn.Name())
}

// reportReceives reports each receive in body that is a statement or the value of an
// assignment or declaration. It skips func literals, which other code may run, and go
// and select statements, which do not block the spec on one channel.
func reportReceives(pass *analysis.Pass, body *ast.BlockStmt) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.GoStmt, *ast.SelectStmt:
			return false
		case *ast.ExprStmt:
			report(pass, n.X)
		case *ast.AssignStmt:
			for _, rhs := range n.Rhs {
				report(pass, rhs)
			}
		case *ast.ValueSpec:
			for _, value := range n.Values {
				report(pass, value)
			}
		}
		return true
	})
}

func report(pass *analysis.Pass, expr ast.Expr) {
	recv, ok := ast.Unparen(expr).(*ast.UnaryExpr)
	if !ok || recv.Op != token.ARROW {
		return
	}
	pass.Reportf(
		recv.Pos(),
		"receive with Eventually(ch).Should(Receive()), not a bare receive that can "+
			"block forever",
	)
}
