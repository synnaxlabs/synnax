// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wrapverb

import (
	"go/ast"
	"go/token"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// formatForms maps each function of the errors package that takes a message to the
// function that takes a format instead.
var formatForms = map[string]string{"New": "Newf", "Wrap": "Wrapf"}

// checkSprint reports a message argument of errors.New or errors.Wrap built with
// fmt.Sprintf or fmt.Sprint. It suggests a fix only when the formatting form gives the
// same message.
func checkSprint(pass *analysis.Pass, call *ast.CallExpr, name string) error {
	formatName := formatForms[name]
	if len(call.Args) == 0 {
		return nil
	}
	last := call.Args[len(call.Args)-1]
	msg, ok := ast.Unparen(last).(*ast.CallExpr)
	if !ok {
		return nil
	}
	inner := typeutil.StaticCallee(pass.TypesInfo, msg)
	if inner == nil || inner.Pkg() == nil || inner.Pkg().Path() != "fmt" ||
		(inner.Name() != "Sprintf" && inner.Name() != "Sprint") {
		return nil
	}
	diag := analysis.Diagnostic{
		Pos: call.Pos(),
		End: call.End(),
		Message: "errors." + name + " with fmt." + inner.Name() +
			"; use errors." + formatName,
	}
	var prefix string
	switch {
	case inner.Name() == "Sprintf" && len(msg.Args) > 0:
	case inner.Name() == "Sprint" && len(msg.Args) == 1 && !msg.Ellipsis.IsValid():
		prefix = `"%v", `
	default:
		pass.Report(diag)
		return nil
	}
	args, err := argsText(pass, msg)
	if err != nil {
		return err
	}
	diag.SuggestedFixes = []analysis.SuggestedFix{{
		Message: "Use errors." + formatName,
		TextEdits: []analysis.TextEdit{
			{Pos: ast.Unparen(call.Fun).End(), NewText: []byte("f")},
			{Pos: last.Pos(), End: last.End(), NewText: []byte(prefix + args)},
		},
	}}
	pass.Report(diag)
	return nil
}

// argsText returns the source text of the arguments of call, from the start of the
// first to the end of the last, with a trailing ellipsis when call has one.
func argsText(pass *analysis.Pass, call *ast.CallExpr) (string, error) {
	end := call.Args[len(call.Args)-1].End()
	if call.Ellipsis.IsValid() {
		end = call.Ellipsis + token.Pos(len("..."))
	}
	file := pass.Fset.File(call.Pos())
	src, err := pass.ReadFile(file.Name())
	if err != nil {
		return "", err
	}
	start, stop := file.Offset(call.Args[0].Pos()), file.Offset(end)
	if stop > len(src) {
		return "", errors.Newf("%s changed during analysis", file.Name())
	}
	return string(src[start:stop]), nil
}
