// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package statement

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/flow"
	"github.com/synnaxlabs/arc/analyzer/structs"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/diagnostics"
)

// declareStruct declares the variable of ctx and its fields if its value is a struct.
func declareStruct(ctx context.Context[parser.IVariableDeclarationContext]) bool {
	local := ctx.AST.LocalVariable()
	if local == nil {
		return false
	}
	value := parser.StructValueOf(local.Expression())
	if value == nil {
		return false
	}
	variable := symbol.Symbol{Name: local.IDENTIFIER().GetText(), AST: local}
	var (
		fields   []structs.Field
		topLevel = ctx.Scope == ctx.Scope.Root()
	)
	switch {
	case !topLevel:
		ctx.Diagnostics.Add(codes.StructValue.Atf(
			local, "struct variable '%s' is valid only at the top level", variable.Name,
		))
		variable.Struct, fields = structs.Bind(ctx, value)
	case local.Type_() != nil:
		ctx.Diagnostics.Add(codes.StructValue.Atf(
			local.Type_(), "struct variable '%s' cannot have a type", variable.Name,
		))
	default:
		variable.Struct, fields = structs.Bind(ctx, value)
	}
	// The value of a field can read a channel that has the name of the variable.
	for _, field := range fields {
		if !topLevel {
			declarePlaceholder(ctx, variable, field)
			continue
		}
		declareField(ctx, variable, field)
	}
	if _, err := ctx.Scope.Add(ctx, variable); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, local))
	}
	return true
}

// declarePlaceholder declares field so that a use of it has no second error.
func declarePlaceholder(
	ctx context.Context[parser.IVariableDeclarationContext],
	variable symbol.Symbol,
	field structs.Field,
) {
	if _, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Name: symbol.FieldName(variable.Name, field.Param.Name),
		Type: field.Param.Type,
		AST:  ctx.AST,
	}); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
	}
}

// declareField declares the top-level variable that holds field of variable.
func declareField(
	ctx context.Context[parser.IVariableDeclarationContext],
	variable symbol.Symbol,
	field structs.Field,
) {
	name := symbol.FieldName(variable.Name, field.Param.Name)
	if field.Value == nil || !structs.CheckFieldValue(ctx, variable.Struct, field) {
		declarePlaceholder(ctx, variable, field)
		return
	}
	var (
		fieldCtx = ctx.Child(field.Value)
		expr     = field.Value.Expression()
	)
	declareLocal(fieldCtx, name, field.Type, expr)
	sym := ctx.Scope.FindChild(name)
	if sym == nil || !sym.IsComputed() || !sym.Type.IsValid() {
		return
	}
	if n := parser.ExpressionName(expr); n.Head != "" {
		if ref, err := ctx.Scope.ResolveName(ctx, n); err != nil ||
			!ref.IsValueVariable() {
			return
		}
	}
	flow.AnalyzeSingleExpression(fieldCtx.Child(expr))
	flow.BindOutput(fieldCtx, expr, sym.Type)
}

// CheckFieldValues rejects a value of a struct field that reads a channel.
func CheckFieldValues[T antlr.ParserRuleContext](ctx context.Context[T]) {
	for _, c := range ctx.Scope.Root().Children() {
		expr, ok := c.AST.(parser.IExpressionContext)
		if !ok || c.Kind != symbol.KindFunction || !synthReadsChannel(ctx, c, expr) {
			continue
		}
		if value, ok := expr.GetParent().(parser.IStructFieldValueContext); ok {
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				value, "the value of field '%s' cannot read a channel",
				value.IDENTIFIER().GetText(),
			))
		}
	}
}
