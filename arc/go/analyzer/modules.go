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
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
)

// checkModuleRules reports a misplaced export, authority block, or flow.
func checkModuleRules(ctx acontext.Context[parser.IProgramContext]) {
	for _, item := range ctx.AST.AllTopLevelItem() {
		if ctx.Module {
			checkModuleItem(ctx, item)
		}
		if decl := item.StructDeclaration(); decl != nil && decl.EXPORT() != nil &&
			!ctx.Module {
			ctx.Diagnostics.Add(codes.ExportOutsideModule.Atf(
				decl, "export is only valid in a module",
			).WithEdits(
				"Remove export", formatter.RemoveToken(decl.EXPORT().GetSymbol()),
			))
		}
		if item.EXPORT() == nil {
			continue
		}
		if !ctx.Module {
			ctx.Diagnostics.Add(codes.ExportOutsideModule.Atf(
				item, "export is only valid in a module",
			).WithEdits(
				"Remove export", formatter.RemoveToken(item.EXPORT().GetSymbol()),
			))
			continue
		}
		if decl, name := exportedDeclaration(item); name == nil {
			ctx.Diagnostics.Add(codes.UnnamedExport.Atf(
				decl, "an exported declaration needs a name",
			).WithEdits(
				"Remove export", formatter.RemoveToken(item.EXPORT().GetSymbol()),
			))
		}
	}
}

// checkModuleItem reports item when a module cannot hold it: an authority block, a
// flow, or a declaration of a body with no name.
func checkModuleItem(
	ctx acontext.Context[parser.IProgramContext],
	item parser.ITopLevelItemContext,
) {
	if auth := item.AuthorityBlock(); auth != nil {
		ctx.Diagnostics.Add(codes.ModuleAuthority.Atf(
			auth, "a module cannot have an authority block",
		).WithEdits("Remove authority block", formatter.RemoveStatement(auth)))
	}
	if flow := item.FlowStatement(); flow != nil {
		ctx.Diagnostics.Add(codes.ModuleFlow.At(flow).
			WithEdits("Remove flow", formatter.RemoveStatement(flow)))
	}
	// A parameter list or an export with no name has an error of its own.
	if decl := parser.DeclarationOf(item); decl != nil &&
		item.EXPORT() == nil &&
		decl.IDENTIFIER() == nil && decl.LPAREN() == nil {
		noun := "sequence"
		if _, ok := decl.(parser.IStageDeclarationContext); ok {
			noun = "stage"
		}
		ctx.Diagnostics.Add(codes.ModuleFlow.Atf(
			decl, "a %s in a module needs a name", noun,
		))
	}
}

// markExports flags the root symbol of every exported declaration.
func markExports(ctx acontext.Context[parser.IProgramContext]) {
	for _, item := range ctx.AST.AllTopLevelItem() {
		if decl := item.StructDeclaration(); decl != nil && decl.EXPORT() != nil {
			if sym := ctx.Scope.FindChild(decl.GetName().GetText()); sym != nil {
				sym.Exported = true
			}
		}
		if item.EXPORT() == nil {
			continue
		}
		_, name := exportedDeclaration(item)
		if name == nil {
			continue
		}
		sym := ctx.Scope.FindChild(name.GetText())
		if sym == nil {
			continue
		}
		sym.Exported = true
		if sym.HoldsStruct() {
			for _, param := range sym.Struct.Type.Inputs {
				if field := sym.Field(param.Name); field != nil {
					field.Exported = true
				}
			}
		}
	}
}

// exportedDeclaration returns the exported declaration and its name, nil if anonymous.
func exportedDeclaration(
	item parser.ITopLevelItemContext,
) (antlr.ParserRuleContext, antlr.TerminalNode) {
	if fn := item.FunctionDeclaration(); fn != nil {
		return fn, fn.IDENTIFIER()
	}
	if seq := item.SequenceDeclaration(); seq != nil {
		return seq, seq.IDENTIFIER()
	}
	if stage := item.StageDeclaration(); stage != nil {
		return stage, stage.IDENTIFIER()
	}
	v := item.VariableDeclaration()
	if local := v.LocalVariable(); local != nil {
		return v, local.IDENTIFIER()
	}
	return v, v.StatefulVariable().IDENTIFIER()
}
