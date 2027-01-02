// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/set"
)

// builtinNames holds the functions that Arc text calls with no import. A declaration
// with one of these names would hide the function.
var builtinNames = set.New("select", "len")

// rejectBuiltinNames reports each declaration that has the name of a built-in function.
// An importer reads an exported declaration through its module, so it hides nothing
// there and can have any name.
func rejectBuiltinNames(ctx acontext.Context[parser.IProgramContext]) {
	reported := make(set.Set[antlr.ParserRuleContext])
	var visit func(*symbol.Symbol)
	visit = func(scope *symbol.Symbol) {
		for _, sym := range scope.Children() {
			// A copy of a stage or a sequence shares the declarations of its original.
			if builtinNames.Contains(sym.Name) && sym.AST != nil && !sym.Exported &&
				sym.Kind != symbol.KindChannel && !reported.Contains(sym.AST) {
				reported.Add(sym.AST)
				ctx.Diagnostics.Add(codes.SymbolRedefined.Atf(sym.AST,
					"%s is the name of a built-in function, use another name", sym.Name,
				))
			}
			visit(sym)
		}
	}
	visit(ctx.Scope)
}
