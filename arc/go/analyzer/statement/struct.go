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
	"github.com/synnaxlabs/arc/types"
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
	var fields []structs.Field
	switch {
	case ctx.Scope != ctx.Scope.Root():
		ctx.Diagnostics.Add(codes.StructValue.Atf(
			local, "struct variable '%s' is valid only at the top level", variable.Name,
		))
	case local.Type_() != nil:
		ctx.Diagnostics.Add(codes.StructValue.Atf(
			local.Type_(), "struct variable '%s' cannot have a type", variable.Name,
		))
	default:
		variable.Struct, fields = structs.Bind(ctx, value)
	}
	if _, err := ctx.Scope.Add(ctx, variable); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, local))
		return true
	}
	for _, field := range fields {
		declareField(ctx, variable, field)
	}
	return true
}

// declareField declares the top-level variable that holds field of variable.
func declareField(
	ctx context.Context[parser.IVariableDeclarationContext],
	variable symbol.Symbol,
	field structs.Field,
) {
	name := symbol.FieldName(variable.Name, field.Param.Name)
	if field.Value == nil || !checkFieldValue(ctx, variable.Struct, field) {
		// A use of the field then has no second error.
		if _, err := ctx.Scope.Add(ctx, symbol.Symbol{
			Name: name,
			Type: field.Param.Type,
			AST:  ctx.AST,
		}); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		}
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

// checkFieldValue reports a channel for a value field and no channel for a chan field.
func checkFieldValue[T antlr.ParserRuleContext](
	ctx context.Context[T],
	decl *symbol.Symbol,
	field structs.Field,
) bool {
	var (
		expr     = field.Value.Expression()
		isChan   = field.Param.Type.Kind == types.KindChan
		tracks   = false
		channel  = false
		resolved = true
	)
	if n := parser.ExpressionName(expr); n.Head != "" {
		ref, err := ctx.Scope.ResolveName(ctx, n)
		// The analysis of the value reports a name that does not resolve.
		resolved = err == nil
		if resolved {
			tracks = ref.Kind == symbol.KindChannel || ref.Type.Kind == types.KindChan
			channel = ref.Kind == symbol.KindChannel || ref.IsChannelReadWrite()
		}
	}
	switch {
	case !resolved:
		return true
	case isChan && !channel:
		ctx.Diagnostics.Add(codes.StructValue.Atf(
			field.Value, "field '%s' of struct '%s' must be a channel",
			field.Param.Name, decl.Name,
		))
		return false
	case !isChan && tracks:
		ctx.Diagnostics.Add(codes.StructValue.Atf(
			field.Value, "field '%s' of struct '%s' cannot be a channel",
			field.Param.Name, decl.Name,
		))
		return false
	}
	return true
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
