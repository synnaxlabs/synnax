// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package errvar is a golangci-lint plugin that requires each package-level error
// variable to start with Err when exported and err when unexported.
package errvar

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Analyzer reports each package-level variable of type error whose name does not start
// with Err when exported or err when unexported.
var Analyzer = &analysis.Analyzer{
	Name: "errvar",
	Doc: `requires an Err or err prefix on each package-level variable of type error.

A package-level error variable is a sentinel that callers match with errors.Is. The
prefix marks it as one: ErrNotFound when exported, errClosed when unexported.`,
	Run: run,
}

var errorType = types.Universe.Lookup("error").Type()

func run(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				if value, isValue := spec.(*ast.ValueSpec); isValue {
					for _, name := range value.Names {
						check(pass, name)
					}
				}
			}
		}
	}
	return nil, nil
}

func check(pass *analysis.Pass, name *ast.Ident) {
	obj := pass.TypesInfo.Defs[name]
	if obj == nil || name.Name == "_" || !types.Identical(obj.Type(), errorType) {
		return
	}
	prefix := "err"
	if name.IsExported() {
		prefix = "Err"
	}
	if strings.HasPrefix(name.Name, prefix) {
		return
	}
	pass.Report(analysis.Diagnostic{
		Pos:     name.Pos(),
		End:     name.End(),
		Message: "error variable " + name.Name + " must start with " + prefix,
	})
}
