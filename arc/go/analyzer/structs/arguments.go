// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package structs

import (
	"fmt"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
)

// typeOf returns the type of a parameter that takes the struct decl.
func typeOf(decl *symbol.Symbol) types.Type {
	return types.Struct(decl.QualifiedName(), decl.Type.Inputs)
}

// ParamType returns the struct that the parameter type node names, and its type.
func ParamType[T antlr.ParserRuleContext](
	ctx context.Context[T],
	node parser.IStructTypeContext,
) (types.Type, *symbol.Symbol) {
	n := parser.IdentifierName(node.Identifier())
	decl, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, node))
		return types.Type{}, nil
	}
	if decl.Kind != symbol.KindStruct {
		ctx.Diagnostics.Add(codes.StructValue.Atf(node, "'%s' is not a struct", n))
		return types.Type{}, nil
	}
	return typeOf(decl), decl
}

// Holder returns the struct variable or struct parameter that expr names, or nil.
func Holder[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) *symbol.Symbol {
	n := parser.ExpressionName(parser.Unparen(expr))
	if n.Head == "" {
		return nil
	}
	sym, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil || !sym.HoldsStruct() {
		return nil
	}
	return sym
}

// RejectChannelValue reports value, which reads a channel, for a value field.
func RejectChannelValue(diags *diagnostics.Diagnostics, value context.FieldValue) {
	diags.Add(codes.StructValue.Atf(
		value.Expr,
		"field '%s' of struct '%s' has the type %s, which cannot follow a channel",
		value.Field.Name, value.Struct, value.Field.Type,
	).WithNote(fmt.Sprintf(
		"declare the field as `chan %s` and give it a channel", value.Field.Type,
	)))
}

// checkValue reports expr, a value for the value field of the struct decl, when it is a
// channel outside a function. There, a value field cannot follow a channel, and a
// post-pass finds each other value that reads one.
func checkValue[T antlr.ParserRuleContext](
	ctx context.Context[T],
	decl *symbol.Symbol,
	field types.Param,
	expr parser.IExpressionContext,
) bool {
	if ctx.Scope.InFunctionBody() {
		return true
	}
	value := context.FieldValue{
		Expr: expr, Scope: ctx.Scope, Struct: decl.Name, Field: field,
	}
	if n := parser.ExpressionName(parser.Unparen(expr)); n.Head != "" {
		if ref, err := ctx.Scope.ResolveName(ctx, n); err == nil &&
			ref.Type.Kind == types.KindChan {
			RejectChannelValue(ctx.Diagnostics, value)
			return false
		}
	}
	*ctx.FieldValues = append(*ctx.FieldValues, value)
	return true
}

// CheckFieldValue reports a channel for a value field outside a function, and no
// channel for a chan field.
func CheckFieldValue[T antlr.ParserRuleContext](
	ctx context.Context[T],
	decl *symbol.Symbol,
	field Field,
) bool {
	expr := field.Value.Expression()
	if field.Param.Type.Kind != types.KindChan {
		return checkValue(ctx, decl, field.Param, expr)
	}
	if n := parser.ExpressionName(expr); n.Head != "" {
		ref, err := ctx.Scope.ResolveName(ctx, n)
		// The analysis of the value reports a name that does not resolve.
		if err != nil || ref.Kind == symbol.KindChannel || ref.IsChannelReadWrite() ||
			(ref.Kind == symbol.KindInput && ref.Type.Kind == types.KindChan) {
			return true
		}
	}
	ctx.Diagnostics.Add(codes.StructValue.Atf(
		field.Value, "field '%s' of struct '%s' must be a channel",
		field.Param.Name, decl.Name,
	))
	return false
}

// Expand returns fnType and args with each struct argument replaced by its fields.
func Expand[T antlr.ParserRuleContext](
	ctx context.Context[T],
	noun, name string,
	fnType types.Type,
	args []symbol.Argument,
	trigger string,
) (types.Type, []symbol.Argument) {
	isStruct := func(p types.Param) bool { return p.Type.Kind == types.KindStruct }
	if !slices.ContainsFunc(fnType.Inputs, isStruct) {
		return fnType, args
	}
	var (
		positional = fnType.Inputs.Positional(trigger)
		signature  = ir.FormatFunctionSignature(name, fnType)
		fields     = make(map[string]types.Params)
		expanded   = make([]symbol.Argument, 0, len(args))
	)
	for _, arg := range args {
		param, ok := fnType.Inputs.Get(arg.Name)
		if arg.Name == "" {
			if ok = arg.Index < len(positional); ok {
				param = positional[arg.Index]
			} else if arg.Index == len(positional) {
				ctx.Diagnostics.Add(codes.FuncArgExtra.Atf(
					arg.AST, "too many arguments: %s '%s' takes at most %d",
					noun, name, len(positional),
				).WithNote("signature: " + signature))
			}
		}
		if !ok {
			// The check of the call reports a name that no parameter has.
			if arg.Name != "" {
				expanded = append(expanded, arg)
			}
			continue
		}
		if !isStruct(param) {
			arg.Name = param.Name
			expanded = append(expanded, arg)
			continue
		}
		if _, given := fields[param.Name]; given {
			ctx.Diagnostics.Add(codes.FuncArgDuplicate.Atf(
				arg.AST, "duplicate argument: parameter '%s' of %s '%s'",
				param.Name, noun, name,
			).WithNote("signature: " + signature))
			continue
		}
		params, values := fieldArguments(ctx, noun, name, param, arg)
		fields[param.Name] = params
		expanded = append(expanded, values...)
	}
	inputs := make(types.Params, 0, len(fnType.Inputs))
	for _, param := range fnType.Inputs {
		if params, given := fields[param.Name]; given {
			inputs = append(inputs, params...)
			continue
		}
		inputs = append(inputs, param)
	}
	fnType.Inputs = inputs
	return fnType, expanded
}

// fieldArguments returns a parameter and an argument for each field that arg gives.
func fieldArguments[T antlr.ParserRuleContext](
	ctx context.Context[T],
	noun, name string,
	param types.Param,
	arg symbol.Argument,
) (types.Params, []symbol.Argument) {
	mismatch := func() {
		ctx.Diagnostics.Add(codes.FuncArgValue.Atf(arg.AST,
			"argument for parameter '%s' of %s '%s' must be a '%s' struct",
			param.Name, noun, name, param.Type.Name,
		))
	}
	value := parser.StructValueOf(arg.Expr)
	if value == nil {
		if holder := Holder(ctx, arg.Expr); holder == nil ||
			typeOf(holder.Struct).Name != param.Type.Name {
			mismatch()
		}
		return nil, nil
	}
	decl, fields := Bind(ctx, value)
	if decl == nil {
		return nil, nil
	}
	if typeOf(decl).Name != param.Type.Name {
		mismatch()
		return nil, nil
	}
	var (
		params = make(types.Params, 0, len(fields))
		values = make([]symbol.Argument, 0, len(fields))
	)
	for _, field := range fields {
		if field.Value == nil || !CheckFieldValue(ctx, decl, field) {
			continue
		}
		fieldName := symbol.FieldName(param.Name, field.Param.Name)
		params = append(params, types.Param{Name: fieldName, Type: field.Param.Type})
		values = append(values, symbol.Argument{
			Name: fieldName,
			Expr: field.Value.Expression(),
			AST:  field.Value,
		})
	}
	return params, values
}
