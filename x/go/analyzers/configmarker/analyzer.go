// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package configmarker is a golangci-lint plugin that requires each field of a config
// to end its doc comment with a [REQUIRED] or [OPTIONAL] marker.
package configmarker

import (
	"go/ast"
	"go/types"
	"regexp"

	"golang.org/x/tools/go/analysis"
)

// Analyzer reports each exported or embedded field of a config whose doc comment does
// not end with a blank // line and then a paragraph that starts with a [REQUIRED] or
// [OPTIONAL] marker. A config is a struct type T with the methods Override(T) T and
// Validate() error, as config.Config requires.
var Analyzer = &analysis.Analyzer{
	Name: "configmarker",
	Doc: `requires a [REQUIRED] or [OPTIONAL] marker on each field of a config.

A config is a struct type T with the methods Override(T) T and Validate() error. The
doc comment of each exported or embedded field ends with a blank // line, then a
paragraph that starts with [REQUIRED] or [OPTIONAL], so a caller knows which fields to
set.`,
	Run: run,
}

var marker = regexp.MustCompile(`^//\s*\[(REQUIRED|OPTIONAL)\]`)

func run(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			st, ok := spec.Type.(*ast.StructType)
			if !ok || !isConfig(pass.TypesInfo.Defs[spec.Name]) {
				return true
			}
			for _, field := range st.Fields.List {
				checkField(pass, spec.Name.Name, field)
			}
			return true
		})
	}
	return nil, nil
}

// isConfig reports whether obj names a type T with the methods Override(T) T and
// Validate() error.
func isConfig(obj types.Object) bool {
	tn, ok := obj.(*types.TypeName)
	if !ok || tn.IsAlias() {
		return false
	}
	named, ok := tn.Type().(*types.Named)
	if !ok {
		return false
	}
	methods := types.NewMethodSet(types.NewPointer(named))
	override := methods.Lookup(tn.Pkg(), "Override")
	validate := methods.Lookup(tn.Pkg(), "Validate")
	if override == nil || validate == nil {
		return false
	}
	oSig, _ := override.Type().(*types.Signature)
	vSig, _ := validate.Type().(*types.Signature)
	if oSig == nil || vSig == nil {
		return false
	}
	return oSig.Params().Len() == 1 && oSig.Results().Len() == 1 &&
		isType(oSig.Params().At(0).Type(), named) &&
		isType(oSig.Results().At(0).Type(), named) &&
		vSig.Params().Len() == 0 && vSig.Results().Len() == 1 &&
		types.Identical(vSig.Results().At(0).Type(), errorType)
}

var errorType = types.Universe.Lookup("error").Type()

// isType reports whether t is named, or an instance of named when it is generic.
func isType(t types.Type, named *types.Named) bool {
	n, ok := t.(*types.Named)
	return ok && n.Origin() == named.Origin()
}

func checkField(pass *analysis.Pass, config string, field *ast.Field) {
	name := embeddedName(field.Type)
	if len(field.Names) > 0 {
		name = ""
		for _, ident := range field.Names {
			if ident.IsExported() {
				name = ident.Name
				break
			}
		}
	}
	if name == "" || hasMarker(field.Doc) {
		return
	}
	pass.Report(analysis.Diagnostic{
		Pos: field.Pos(),
		End: field.Type.End(),
		Message: "field " + name + " of config " + config +
			" must end its doc comment with a blank // line and a [REQUIRED] or" +
			" [OPTIONAL] line",
	})
}

// embeddedName returns the type name of an embedded field.
func embeddedName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return embeddedName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return embeddedName(t.X)
	case *ast.IndexListExpr:
		return embeddedName(t.X)
	default:
		return ""
	}
}

// hasMarker reports whether the last paragraph of doc starts with a marker line. A
// marker line wraps onto more lines when it is long.
func hasMarker(doc *ast.CommentGroup) bool {
	if doc == nil {
		return false
	}
	for i := len(doc.List) - 1; i >= 1; i-- {
		text := doc.List[i].Text
		if text == "//" {
			return false
		}
		if marker.MatchString(text) {
			return doc.List[i-1].Text == "//"
		}
	}
	return false
}
