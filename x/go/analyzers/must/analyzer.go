// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package must is a golangci-lint plugin that finds tests that store an error or an ok
// value in a variable before they assert on it. It suggests a fix that asserts on the
// call directly, through MustSucceed, MustBeOK, or Expect.
package must

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"strings"

	"github.com/synnaxlabs/x/set"
	"golang.org/x/tools/go/analysis"
)

const (
	testutilImport       = `"github.com/synnaxlabs/x/testutil"`
	diagnosticsPkg       = "github.com/synnaxlabs/x/diagnostics"
	diagTestutilImport   = `"` + diagnosticsPkg + `/testutil"`
	haveNoDiagnosticsFix = "HaveNoDiagnostics"
)

var Analyzer = &analysis.Analyzer{
	Name: "must",
	Doc: `detects errors and ok values that a test captures in a variable before it asserts
on them.

This analyzer finds statements where an error or an ok value is assigned from a function
call and then checked with Expect. These can assert on the call itself:

  result, err := f()                    →  result := MustSucceed(f())
  Expect(err).ToNot(HaveOccurred())

  err := f()                            →  Expect(f()).To(Succeed())
  Expect(err).To(Succeed())

  _, err := f()                         →  Expect(f()).Error().To(MatchError(e))
  Expect(err).To(MatchError(e))

  v, ok := f()                          →  v := MustBeOK(f())
  Expect(ok).To(BeTrue())

It also finds checks on diagnostics that HaveNoDiagnostics replaces:

  Expect(d.Ok()).To(BeTrue())           →  Expect(d).To(HaveNoDiagnostics())
  Expect(d.Empty()).To(BeTrue())

Error() also asserts that every other result is zero. The Expect(err) check does not
need to be immediately adjacent to the assignment; the analyzer walks backwards to find
the binding assignment as long as no intervening statement references err.`,
	Run: run,
}

// asyncGomegaFuncs are Gomega functions whose callbacks should NOT be rewritten to use
// MustSucceed, because these functions retry on failure and MustSucceed would panic
// instead of allowing the retry.
var asyncGomegaFuncs = set.New("Eventually", "Consistently")

func run(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		info := fileImportInfo(pass, file, testutilImport)
		diagInfo := fileImportInfo(pass, file, diagTestutilImport)
		if !testsDiagnostics(pass) &&
			reportNoDiagnostics(pass, file, diagInfo.qualifier) {
			reportMissingImport(pass, diagInfo)
		}
		var needsImport bool
		skipFuncLits := collectAsyncFuncLits(file)
		ast.Inspect(file, func(n ast.Node) bool {
			block, ok := n.(*ast.BlockStmt)
			if !ok {
				return true
			}
			if skipFuncLits.Contains(block) {
				return false
			}
			if analyzeBlock(pass, block.List, info.qualifier) {
				needsImport = true
			}
			return true
		})
		if needsImport {
			reportMissingImport(pass, info)
		}
	}
	return nil, nil
}

func reportMissingImport(pass *analysis.Pass, info importInfo) {
	if info.hasImport || !info.insertPos.IsValid() {
		return
	}
	pass.Report(analysis.Diagnostic{
		Pos:     info.insertPos,
		End:     info.insertPos,
		Message: "missing " + info.label + " import",
		SuggestedFixes: []analysis.SuggestedFix{
			{
				Message: "Add " + info.label + " import",
				TextEdits: []analysis.TextEdit{
					{
						Pos:     info.insertPos,
						End:     info.insertPos,
						NewText: []byte(info.insertText),
					},
				},
			},
		},
	})
}

// importInfo holds pre-computed information about one import of a file.
type importInfo struct {
	// label names the import in diagnostics.
	label     string
	hasImport bool
	// qualifier prefixes the imported calls in fixes: empty for a dot import, else the
	// import name and a dot.
	qualifier string
	// insertPos is the position where a new import line should be inserted. This is
	// right before the closing paren of the import block, or at the end of a single
	// import declaration.
	insertPos token.Pos
	// insertText is the text to insert (includes newline and tab).
	insertText string
}

// fileImportInfo returns how file imports path, a quoted import path. Code in the
// imported package itself calls its functions without a qualifier.
func fileImportInfo(pass *analysis.Pass, file *ast.File, path string) importInfo {
	info := importInfo{label: "testutil"}
	if path == diagTestutilImport {
		info.label = "diagnostics testutil"
	}
	if `"`+pass.Pkg.Path()+`"` == path {
		info.hasImport = true
		return info
	}
	for _, imp := range file.Imports {
		if imp.Path.Value != path {
			continue
		}
		switch {
		case imp.Name == nil:
			info.qualifier = "testutil."
		case imp.Name.Name == "_":
			continue
		case imp.Name.Name != ".":
			info.qualifier = imp.Name.Name + "."
		}
		info.hasImport = true
		return info
	}
	// Find the import block to determine insertion point.
	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.IMPORT {
			continue
		}
		if genDecl.Lparen.IsValid() {
			// Grouped import: insert before closing paren.
			info.insertPos = genDecl.Rparen
			info.insertText = "\t. " + path + "\n"
		} else if len(genDecl.Specs) > 0 {
			// Single import: insert after the existing import line.
			info.insertPos = genDecl.End()
			info.insertText = "\nimport . " + path
		}
		break
	}
	if !info.insertPos.IsValid() {
		// No import block at all: insert after the package clause.
		info.insertPos = file.Name.End()
		info.insertText = "\n\nimport . " + path
	}
	return info
}

// collectAsyncFuncLits walks the file and returns the set of BlockStmts belonging to
// FuncLits that are arguments to Eventually/Consistently. These blocks should be
// skipped because those Gomega helpers retry on failure, and MustSucceed would panic
// instead of allowing retries.
func collectAsyncFuncLits(file *ast.File) set.Set[*ast.BlockStmt] {
	skip := make(set.Set[*ast.BlockStmt])
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := ""
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			name = fn.Name
		case *ast.SelectorExpr:
			name = fn.Sel.Name
		}
		if !asyncGomegaFuncs.Contains(name) {
			return true
		}
		for _, arg := range call.Args {
			if funcLit, ok := arg.(*ast.FuncLit); ok {
				skip.Add(funcLit.Body)
			}
		}
		return true
	})
	return skip
}

// analyzeBlock returns true if any fix that needs the testutil import was emitted.
// qualifier prefixes the testutil calls in fixes.
func analyzeBlock(pass *analysis.Pass, stmts []ast.Stmt, qualifier string) bool {
	var found bool
	for i := 1; i < len(stmts); i++ {
		expectStmt, ok := stmts[i].(*ast.ExprStmt)
		if !ok {
			continue
		}
		if okName, ok := matchExpectOK(pass, expectStmt.X); ok {
			if reportOK(pass, stmts, i, expectStmt, okName, qualifier) {
				found = true
			}
			continue
		}
		if errName, ok := matchExpectErrSucceeds(pass, expectStmt.X); ok {
			assignStmt, assignIdx, rhsCall := findBinding(stmts, i, errName)
			if assignStmt == nil {
				continue
			}
			replaceable, fixable := dropBinding(pass, stmts, assignStmt, i, errName)
			if replaceable && reportDiagnostic(
				pass,
				assignStmt,
				expectStmt,
				rhsCall,
				errName,
				assignIdx == i-1,
				fixable,
				qualifier,
			) {
				found = true
			}
			continue
		}
		m, ok := matchExpectErrMatches(pass, expectStmt.X)
		if !ok {
			continue
		}
		assignStmt, assignIdx, rhsCall := findBinding(stmts, i, m.errName)
		if assignStmt == nil ||
			!bindsOnlyError(pass, assignStmt, m.errName) ||
			usesIdentIn(stmts[i+1:], m.errName) {
			continue
		}
		replaceable, fixable := dropBinding(pass, stmts, assignStmt, i, m.errName)
		if !replaceable {
			continue
		}
		reportInlineDiagnostic(
			pass,
			assignStmt,
			expectStmt,
			rhsCall,
			m,
			assignIdx == i-1,
			fixable,
		)
	}
	return found
}

// usesIdent reports whether any identifier with the given name appears anywhere inside
// the given AST node. Used to check whether intervening statements between an
// assignment and an Expect(err) call still reference err.
//
// The match is purely by identifier name, not by lexical scope or types.Object — an
// unrelated identifier that happens to share name (a struct field accessed as obj.err,
// a label, a parameter in a nested function literal) will also stop the backward walk.
// This is a deliberate, conservative trade-off: a stricter scope-aware check would
// require running the analyzer with type information, and the cost of a false-negative
// here is only that a valid MustSucceed rewrite is skipped — never that an incorrect
// rewrite is emitted.
func usesIdent(node ast.Node, name string) bool {
	var found bool
	ast.Inspect(node, func(n ast.Node) bool {
		if found {
			return false
		}
		if ident, ok := n.(*ast.Ident); ok && ident.Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

// usesIdentIn reports whether any of the given statements references name.
func usesIdentIn(stmts []ast.Stmt, name string) bool {
	for _, s := range stmts {
		if usesIdent(s, name) {
			return true
		}
	}
	return false
}

// dropBinding reports whether an assertion on the call can replace assign's binding of
// name, which stmts[i] asserts: no later code reads the bound value. fixable reports
// whether deleting the binding also keeps the code compiling. It holds only when the
// binding declares name, since a declaration left behind may have no reads.
func dropBinding(
	pass *analysis.Pass,
	stmts []ast.Stmt,
	assign *ast.AssignStmt,
	i int,
	name string,
) (replaceable, fixable bool) {
	var ident *ast.Ident
	for _, lhs := range assign.Lhs {
		if id, ok := lhs.(*ast.Ident); ok && id.Name == name {
			ident = id
		}
	}
	declares := pass.TypesInfo.Defs[ident] != nil
	// A variable declared in this block is out of scope after it.
	local := pass.TypesInfo.ObjectOf(ident).Pos() >= stmts[0].Pos()
	for _, s := range stmts[i+1:] {
		if !usesIdent(s, name) {
			continue
		}
		next, ok := s.(*ast.AssignStmt)
		if !ok || !assignsToName(next, name) {
			return false, false
		}
		for _, rhs := range next.Rhs {
			if usesIdent(rhs, name) {
				return false, false
			}
		}
		if next.Tok == token.ASSIGN {
			return true, false
		}
		return local, declares
	}
	return local, declares
}

// findBinding walks backwards from stmts[i] to the assignment that binds name from a
// single call. It stops at the first statement that references name, since name must
// stay bound for that statement.
func findBinding(
	stmts []ast.Stmt,
	i int,
	name string,
) (*ast.AssignStmt, int, *ast.CallExpr) {
	for j := i - 1; j >= 0; j-- {
		if a, ok := stmts[j].(*ast.AssignStmt); ok && assignsToName(a, name) {
			if len(a.Rhs) != 1 {
				return nil, -1, nil
			}
			call, ok := a.Rhs[0].(*ast.CallExpr)
			if !ok {
				return nil, -1, nil
			}
			return a, j, call
		}
		if usesIdent(stmts[j], name) {
			return nil, -1, nil
		}
	}
	return nil, -1, nil
}

// matchExpectErrSucceeds checks if an expression matches:
//
//	Expect(<name>).ToNot(HaveOccurred())
//	Expect(<name>).To(Not(HaveOccurred()))
//	Expect(<name>).To(Succeed())
//	Expect(<name>).Should(Succeed())
//
// Returns the name used in Expect() and true if matched.
func matchExpectErrSucceeds(pass *analysis.Pass, expr ast.Expr) (string, bool) {
	outerCall, ok := expr.(*ast.CallExpr)
	if !ok {
		return "", false
	}
	sel, ok := outerCall.Fun.(*ast.SelectorExpr)
	if !ok || len(outerCall.Args) != 1 {
		return "", false
	}
	arg := outerCall.Args[0]
	switch sel.Sel.Name {
	case "ToNot", "NotTo":
		if !isCallTo(arg, "HaveOccurred", 0) {
			return "", false
		}
	case "To", "Should":
		if isCallTo(arg, "Succeed", 0) {
			break
		}
		notCall, ok := arg.(*ast.CallExpr)
		if !ok || sel.Sel.Name != "To" {
			return "", false
		}
		if !isNamedFunc(notCall, "Not") || len(notCall.Args) != 1 {
			return "", false
		}
		if !isCallTo(notCall.Args[0], "HaveOccurred", 0) {
			return "", false
		}
	default:
		return "", false
	}
	return expectedIdent(pass, sel.X)
}

// matchExpectOK checks if an expression matches Expect(<name>).To(BeTrue()) or
// Expect(<name>).Should(BeTrue()), where <name> is a bool with an ok name. Returns the
// name and true if matched.
func matchExpectOK(pass *analysis.Pass, expr ast.Expr) (string, bool) {
	outerCall, ok := expr.(*ast.CallExpr)
	if !ok || len(outerCall.Args) != 1 || !isCallTo(outerCall.Args[0], "BeTrue", 0) {
		return "", false
	}
	sel, ok := outerCall.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "To" && sel.Sel.Name != "Should") {
		return "", false
	}
	expectCall, ok := sel.X.(*ast.CallExpr)
	if !ok || !isFuncCall(pass, expectCall, "Expect") || len(expectCall.Args) != 1 {
		return "", false
	}
	ident, ok := expectCall.Args[0].(*ast.Ident)
	if !ok || !isOKName(ident.Name) || !isBool(pass.TypesInfo.TypeOf(ident)) {
		return "", false
	}
	return ident.Name, true
}

// isOKName reports whether a bool named name says only that a value exists. MustBeOK
// would hide what a bool such as changed or refused means.
func isOKName(name string) bool {
	switch name {
	case "ok", "found", "exists":
		return true
	}
	return strings.HasSuffix(name, "Ok") || strings.HasSuffix(name, "OK")
}

func isBool(t types.Type) bool {
	return t != nil && types.Identical(t, types.Typ[types.Bool])
}

// reportOK reports an Expect(ok) assertion on the ok value of a call that returns a
// value and a bool, which MustBeOK replaces. Returns true if the fix needs the testutil
// import.
func reportOK(
	pass *analysis.Pass,
	stmts []ast.Stmt,
	i int,
	expectStmt *ast.ExprStmt,
	okName string,
	qualifier string,
) bool {
	assign, assignIdx, rhsCall := findBinding(stmts, i, okName)
	if assign == nil || len(assign.Lhs) != 2 {
		return false
	}
	if last, ok := assign.Lhs[1].(*ast.Ident); !ok || last.Name != okName {
		return false
	}
	// MustBeOK(MustSucceed2(f())) reads worse than the assertion it replaces.
	if isNamedFunc(rhsCall, "MustSucceed2") {
		return false
	}
	results, ok := pass.TypesInfo.TypeOf(rhsCall).(*types.Tuple)
	if !ok || results.Len() != 2 || !isBool(results.At(1).Type()) {
		return false
	}
	replaceable, fixable := dropBinding(pass, stmts, assign, i, okName)
	if !replaceable {
		return false
	}
	fixText := fmt.Sprintf("%sMustBeOK(%s)", qualifier, nodeString(pass.Fset, rhsCall))
	if !isBlank(assign.Lhs[0]) {
		fixText = fmt.Sprintf(
			"%s %s %s",
			nodeString(pass.Fset, assign.Lhs[0]),
			resultTok(pass, assign),
			fixText,
		)
	}
	d := analysis.Diagnostic{
		Pos: assign.Pos(),
		End: expectStmt.End(),
		Message: assertionString(pass.Fset, expectStmt.X) +
			" can be replaced with MustBeOK",
	}
	if fixable {
		d.SuggestedFixes = []analysis.SuggestedFix{{
			Message: "Replace with MustBeOK",
			TextEdits: replacementEdits(
				pass.Fset,
				assign,
				expectStmt,
				fixText,
				assignIdx == i-1,
			),
		}}
	}
	pass.Report(d)
	return fixable
}

// testsDiagnostics reports whether pass is the diagnostics package or its tests, which
// check Ok and Empty themselves.
func testsDiagnostics(pass *analysis.Pass) bool {
	path := pass.Pkg.Path()
	return path == diagnosticsPkg || path == diagnosticsPkg+"_test"
}

// reportNoDiagnostics reports each Expect(d.Ok()) or Expect(d.Empty()) assertion that
// d holds no diagnostics, which HaveNoDiagnostics replaces. qualifier prefixes
// HaveNoDiagnostics in fixes. Returns true if a fix was emitted.
func reportNoDiagnostics(pass *analysis.Pass, file *ast.File, qualifier string) bool {
	var found bool
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		m, ok := matchExpectNoDiagnostics(pass, call)
		if !ok {
			return true
		}
		matcher := qualifier + haveNoDiagnosticsFix + "()"
		recvStr := nodeString(pass.Fset, m.recv)
		pass.Report(analysis.Diagnostic{
			Pos: call.Pos(),
			End: call.End(),
			Message: fmt.Sprintf(
				"%s can be replaced with Expect(%s).%s(%s)",
				assertionString(pass.Fset, call),
				recvStr,
				m.verb,
				haveNoDiagnosticsFix+"()",
			),
			SuggestedFixes: []analysis.SuggestedFix{{
				Message: "Replace with " + haveNoDiagnosticsFix,
				TextEdits: []analysis.TextEdit{
					{Pos: m.check.Pos(), End: m.check.End(), NewText: []byte(recvStr)},
					{
						Pos:     call.Args[0].Pos(),
						End:     call.Args[0].End(),
						NewText: []byte(matcher),
					},
				},
			}},
		})
		found = true
		return true
	})
	return found
}

// noDiagnosticsCheck is an Expect(<check>).<verb>(BeTrue()) assertion, where check is
// <recv>.Ok() or <recv>.Empty(), optionally after <recv> == nil ||.
type noDiagnosticsCheck struct {
	check ast.Expr
	recv  ast.Expr
	verb  string
}

// matchExpectNoDiagnostics checks if call matches Expect(<d>.Ok()).To(BeTrue()) or
// Expect(<d>.Empty()).To(BeTrue()), or the same with Should or with <d> == nil ||
// before
// the call, where <d> is a diagnostics.Diagnostics, a *diagnostics.Diagnostics, or a
// *diagnostics.Files. Returns the match.
func matchExpectNoDiagnostics(
	pass *analysis.Pass,
	call *ast.CallExpr,
) (noDiagnosticsCheck, bool) {
	if len(call.Args) == 0 || !isCallTo(call.Args[0], "BeTrue", 0) {
		return noDiagnosticsCheck{}, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "To" && sel.Sel.Name != "Should") {
		return noDiagnosticsCheck{}, false
	}
	expectCall, ok := sel.X.(*ast.CallExpr)
	if !ok || !isFuncCall(pass, expectCall, "Expect") || len(expectCall.Args) != 1 {
		return noDiagnosticsCheck{}, false
	}
	check := expectCall.Args[0]
	recv, ok := checkedDiagnostics(pass, check)
	if !ok {
		return noDiagnosticsCheck{}, false
	}
	return noDiagnosticsCheck{check: check, recv: recv, verb: sel.Sel.Name}, true
}

// checkedDiagnostics returns <d> if expr is <d>.Ok() or <d>.Empty() on diagnostics, or
// that call after <d> == nil ||.
func checkedDiagnostics(pass *analysis.Pass, expr ast.Expr) (ast.Expr, bool) {
	if or, ok := expr.(*ast.BinaryExpr); ok {
		if or.Op != token.LOR {
			return nil, false
		}
		recv, ok := diagnosticsCall(pass, or.Y)
		if !ok || !isNilCheck(pass.Fset, or.X, recv) {
			return nil, false
		}
		return recv, true
	}
	return diagnosticsCall(pass, expr)
}

// diagnosticsCall returns <d> if expr is <d>.Ok() or <d>.Empty() on diagnostics.
func diagnosticsCall(pass *analysis.Pass, expr ast.Expr) (ast.Expr, bool) {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return nil, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "Ok" && sel.Sel.Name != "Empty") {
		return nil, false
	}
	if !isDiagnosticsType(pass.TypesInfo.TypeOf(sel.X)) {
		return nil, false
	}
	return sel.X, true
}

// isNilCheck reports whether expr is recv == nil or nil == recv.
func isNilCheck(fset *token.FileSet, expr, recv ast.Expr) bool {
	eq, ok := expr.(*ast.BinaryExpr)
	if !ok || eq.Op != token.EQL {
		return false
	}
	want := nodeString(fset, recv)
	return (isNil(eq.Y) && nodeString(fset, eq.X) == want) ||
		(isNil(eq.X) && nodeString(fset, eq.Y) == want)
}

// isDiagnosticsType reports whether HaveNoDiagnostics accepts a value of type t.
func isDiagnosticsType(t types.Type) bool {
	names := set.New("Diagnostics")
	if ptr, ok := types.Unalias(t).(*types.Pointer); ok {
		t = ptr.Elem()
		names.Add("Files")
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	return obj.Pkg() != nil &&
		obj.Pkg().Path() == diagnosticsPkg &&
		names.Contains(obj.Name())
}

// errorMatchers are the matchers on a captured error that the check moves inline.
var errorMatchers = set.New(
	"MatchError",
	"SatisfyAll",
	"SatisfyAny",
	"And",
	"Or",
	"Equal",
)

// errMatch is an Expect(<errName>).<verb>(<matcher>) assertion on a captured error.
type errMatch struct {
	errName string
	verb    string
	matcher *ast.CallExpr
}

// matchExpectErrMatches checks if an expression matches Expect(<name>).To(<m>) or
// Expect(<name>).Should(<m>), where <m> is one of errorMatchers.
func matchExpectErrMatches(pass *analysis.Pass, expr ast.Expr) (errMatch, bool) {
	outerCall, ok := expr.(*ast.CallExpr)
	if !ok || len(outerCall.Args) != 1 {
		return errMatch{}, false
	}
	sel, ok := outerCall.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "To" && sel.Sel.Name != "Should") {
		return errMatch{}, false
	}
	matcher, ok := outerCall.Args[0].(*ast.CallExpr)
	if !ok || !isErrorMatcher(matcher) {
		return errMatch{}, false
	}
	expectCall, ok := sel.X.(*ast.CallExpr)
	if !ok || !isFuncCall(pass, expectCall, "Expect") || len(expectCall.Args) != 1 {
		return errMatch{}, false
	}
	ident, ok := expectCall.Args[0].(*ast.Ident)
	if !ok {
		return errMatch{}, false
	}
	return errMatch{errName: ident.Name, verb: sel.Sel.Name, matcher: matcher}, true
}

func isErrorMatcher(call *ast.CallExpr) bool {
	for name := range errorMatchers {
		if !isNamedFunc(call, name) {
			continue
		}
		if name == "Equal" {
			return len(call.Args) == 1 && !isNil(call.Args[0])
		}
		return len(call.Args) > 0
	}
	return false
}

func isNil(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == "nil"
}

var errorType = errorInterface()

func errorInterface() *types.Interface {
	i, ok := types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
	if !ok {
		panic("the universe error type is not an interface")
	}
	return i
}

// bindsOnlyError reports whether assign binds errName, of an error type, as its last
// value and discards every other value.
func bindsOnlyError(pass *analysis.Pass, assign *ast.AssignStmt, errName string) bool {
	if pass.TypesInfo == nil {
		return false
	}
	last, ok := assign.Lhs[len(assign.Lhs)-1].(*ast.Ident)
	if !ok || last.Name != errName {
		return false
	}
	t := pass.TypesInfo.TypeOf(last)
	if t == nil || !types.Implements(t, errorType) {
		return false
	}
	for _, lhs := range assign.Lhs[:len(assign.Lhs)-1] {
		if !isBlank(lhs) {
			return false
		}
	}
	return true
}

// reportInlineDiagnostic reports an Expect(err) assertion on a captured error that
// can assert on the call itself. A call with more than one result asserts through
// Error(), which checks that every other result is zero only when the error is not
// nil.
func reportInlineDiagnostic(
	pass *analysis.Pass,
	assign *ast.AssignStmt,
	expectStmt *ast.ExprStmt,
	rhsCall *ast.CallExpr,
	m errMatch,
	adjacent bool,
	fixable bool,
) {
	callStr := nodeString(pass.Fset, rhsCall)
	errorCall := ""
	if len(assign.Lhs) > 1 {
		errorCall = ".Error()"
	}
	fixText := fmt.Sprintf(
		"Expect(%s)%s.%s(%s)",
		callStr,
		errorCall,
		m.verb,
		nodeString(pass.Fset, m.matcher),
	)
	d := analysis.Diagnostic{
		Pos: assign.Pos(),
		End: expectStmt.End(),
		Message: fmt.Sprintf(
			"assert the error inline with Expect(%s)%s.%s(...)",
			callStr,
			errorCall,
			m.verb,
		),
	}
	if fixable {
		d.SuggestedFixes = []analysis.SuggestedFix{{
			Message: "Assert the error inline",
			TextEdits: replacementEdits(
				pass.Fset,
				assign,
				expectStmt,
				fixText,
				adjacent,
			),
		}}
	}
	pass.Report(d)
}

// assertionString prints an Expect assertion that the analyzer matched on one line,
// so a diagnostic quotes the code in the file.
func assertionString(fset *token.FileSet, expr ast.Expr) string {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		panic("matched an assertion that is not a call")
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		panic("matched an assertion without a selector")
	}
	return fmt.Sprintf(
		"%s.%s(%s)",
		nodeString(fset, sel.X),
		sel.Sel.Name,
		nodeString(fset, call.Args[0]),
	)
}

// expectedIdent returns the name of the identifier that an Expect or ExpectWithOffset
// call asserts on.
func expectedIdent(pass *analysis.Pass, expr ast.Expr) (string, bool) {
	expectCall, ok := expr.(*ast.CallExpr)
	if !ok {
		return "", false
	}
	if !isFuncCall(pass, expectCall, "Expect") &&
		!isFuncCall(pass, expectCall, "ExpectWithOffset") {
		return "", false
	}
	var errArg ast.Expr
	if isNamedFunc(expectCall, "Expect") {
		if len(expectCall.Args) != 1 {
			return "", false
		}
		errArg = expectCall.Args[0]
	} else {
		if len(expectCall.Args) != 2 {
			return "", false
		}
		errArg = expectCall.Args[1]
	}
	ident, ok := errArg.(*ast.Ident)
	if !ok {
		return "", false
	}
	return ident.Name, true
}

func isCallTo(expr ast.Expr, name string, nArgs int) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	return isNamedFunc(call, name) && len(call.Args) == nArgs
}

func isNamedFunc(call *ast.CallExpr, name string) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name == name
	case *ast.SelectorExpr:
		return fn.Sel.Name == name
	}
	return false
}

// isFuncCall reports whether call is to a function with the given name and not to a
// method, so g.Expect on a Gomega value does not count as the global Expect.
func isFuncCall(pass *analysis.Pass, call *ast.CallExpr, name string) bool {
	if !isNamedFunc(call, name) {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return true
	}
	_, method := pass.TypesInfo.Selections[sel]
	return !method
}

func isBlank(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == "_"
}

func assignsToName(assign *ast.AssignStmt, name string) bool {
	for _, lhs := range assign.Lhs {
		if ident, ok := lhs.(*ast.Ident); ok && ident.Name == name {
			return true
		}
	}
	return false
}

// reportDiagnostic reports a single code replacement diagnostic. The adjacent flag
// indicates whether the assignment and Expect statements are directly adjacent in the
// source — when they are, a single text edit can rewrite both at once; otherwise the
// fix needs two edits (rewrite the assignment, delete the Expect line). The diagnostic
// carries a fix only when fixable. Returns true if the fix uses MustSucceed or
// MustSucceed2, which need the testutil import.
func reportDiagnostic(
	pass *analysis.Pass,
	assign *ast.AssignStmt,
	expectStmt *ast.ExprStmt,
	rhsCall *ast.CallExpr,
	errName string,
	adjacent bool,
	fixable bool,
	qualifier string,
) bool {
	callStr := nodeString(pass.Fset, rhsCall)
	assertion := assertionString(pass.Fset, expectStmt.X)
	msg, fixText, needsImport, ok := replacement(
		pass,
		assign,
		errName,
		assertion,
		callStr,
		qualifier,
	)
	if !ok {
		return false
	}
	d := analysis.Diagnostic{Pos: assign.Pos(), End: expectStmt.End(), Message: msg}
	if fixable {
		d.SuggestedFixes = []analysis.SuggestedFix{{
			Message: "Replace with MustSucceed",
			TextEdits: replacementEdits(
				pass.Fset,
				assign,
				expectStmt,
				fixText,
				adjacent,
			),
		}}
	}
	pass.Report(d)
	return needsImport && fixable
}

// replacement returns the diagnostic message and fix text for assign. needsImport is
// true when the fix uses the testutil import, whose calls qualifier prefixes. ok is
// false when errName is not the last of one to three results.
func replacement(
	pass *analysis.Pass,
	assign *ast.AssignStmt,
	errName string,
	assertion string,
	callStr string,
	qualifier string,
) (msg, fixText string, needsImport, ok bool) {
	numLHS := len(assign.Lhs)
	errIdx := -1
	for i, lhs := range assign.Lhs {
		if ident, ok := lhs.(*ast.Ident); ok && ident.Name == errName {
			errIdx = i
			break
		}
	}
	switch {
	case numLHS == 1 && errIdx == 0:
		msg = fmt.Sprintf(
			"%s can be replaced with Expect(%s).To(Succeed())",
			assertion,
			callStr,
		)
		return msg, fmt.Sprintf("Expect(%s).To(Succeed())", callStr), false, true
	case numLHS == 2 && errIdx == 1:
		msg = assertion + " can be replaced with MustSucceed"
		if isBlank(assign.Lhs[0]) {
			fixText = fmt.Sprintf("%sMustSucceed(%s)", qualifier, callStr)
			return msg, fixText, true, true
		}
		resultName := nodeString(pass.Fset, assign.Lhs[0])
		tok := resultTok(pass, assign)
		fixText = fmt.Sprintf(
			"%s %s %sMustSucceed(%s)",
			resultName,
			tok,
			qualifier,
			callStr,
		)
		return msg, fixText, true, true
	case numLHS == 3 && errIdx == 2:
		msg = assertion + " can be replaced with MustSucceed2"
		if isBlank(assign.Lhs[0]) && isBlank(assign.Lhs[1]) {
			fixText = fmt.Sprintf("%sMustSucceed2(%s)", qualifier, callStr)
			return msg, fixText, true, true
		}
		r1 := nodeString(pass.Fset, assign.Lhs[0])
		r2 := nodeString(pass.Fset, assign.Lhs[1])
		tok := resultTok(pass, assign)
		fixText = fmt.Sprintf(
			"%s, %s %s %sMustSucceed2(%s)",
			r1,
			r2,
			tok,
			qualifier,
			callStr,
		)
		return msg, fixText, true, true
	default:
		return "", "", false, false
	}
}

// resultTok returns the token that assigns the results once the error leaves assign.
// := needs at least one new variable among them.
func resultTok(pass *analysis.Pass, assign *ast.AssignStmt) string {
	if assign.Tok != token.DEFINE {
		return "="
	}
	for _, lhs := range assign.Lhs[:len(assign.Lhs)-1] {
		if ident, ok := lhs.(*ast.Ident); ok && !isBlank(ident) &&
			pass.TypesInfo.Defs[ident] != nil {
			return ":="
		}
	}
	return "="
}

// replacementEdits replaces an assignment and its Expect statement with fixText. When
// the two are adjacent, one edit rewrites both. Otherwise, the assignment becomes
// fixText and the Expect statement's lines are deleted.
func replacementEdits(
	fset *token.FileSet,
	assign *ast.AssignStmt,
	expectStmt *ast.ExprStmt,
	fixText string,
	adjacent bool,
) []analysis.TextEdit {
	if adjacent {
		return []analysis.TextEdit{{
			Pos:     assign.Pos(),
			End:     expectStmt.End(),
			NewText: []byte(fixText),
		}}
	}
	deleteStart, deleteEnd := lineRange(fset, expectStmt)
	return []analysis.TextEdit{
		{Pos: assign.Pos(), End: assign.End(), NewText: []byte(fixText)},
		{Pos: deleteStart, End: deleteEnd},
	}
}

// lineRange returns the start of the first line that stmt occupies and the start of the
// line after the last line stmt occupies — i.e. the half-open range that covers every
// physical line of the statement, including leading whitespace and the trailing
// newline. Multi-line statements (e.g. an Expect chain split across lines) are covered
// in full so that deleting the range does not leave dangling tokens behind.
func lineRange(fset *token.FileSet, stmt ast.Stmt) (token.Pos, token.Pos) {
	f := fset.File(stmt.Pos())
	startLine := fset.Position(stmt.Pos()).Line
	endLine := fset.Position(stmt.End()).Line
	start := f.LineStart(startLine)
	var end token.Pos
	if endLine < f.LineCount() {
		end = f.LineStart(endLine + 1)
	} else {
		end = token.Pos(f.Base() + f.Size())
	}
	return start, end
}

func nodeString(fset *token.FileSet, node ast.Node) string {
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, node); err != nil {
		return ""
	}
	return buf.String()
}
