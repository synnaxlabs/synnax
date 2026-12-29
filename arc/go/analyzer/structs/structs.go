// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package structs analyzes the declarations and the values of structs.
package structs

import (
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
)

// CollectDeclarations declares each struct of the program in the scope of ctx.
func CollectDeclarations(ctx context.Context[parser.IProgramContext]) {
	for _, item := range ctx.AST.AllTopLevelItem() {
		if decl := item.StructDeclaration(); decl != nil {
			declare(ctx.Child(decl))
		}
	}
}

func declare(ctx context.Context[parser.IStructDeclarationContext]) {
	var (
		name   = ctx.AST.GetName().GetText()
		fields = make(types.Params, 0, len(ctx.AST.AllStructField()))
	)
	if len(ctx.AST.AllStructField()) == 0 {
		ctx.Diagnostics.Add(
			codes.StructValue.Atf(ctx.AST, "struct '%s' has no fields", name),
		)
	}
	for _, field := range ctx.AST.AllStructField() {
		fieldName := field.IDENTIFIER().GetText()
		if _, ok := fields.Get(fieldName); ok {
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				field, "struct '%s' has two fields with the name '%s'", name, fieldName,
			))
			continue
		}
		if field.Type_() == nil {
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				field, "field '%s' of struct '%s' cannot have the type '%s'",
				fieldName, name, field.StructType().GetText(),
			).WithNote("a field holds a channel or a value, such as `pt chan f32`"))
			continue
		}
		t, err := atypes.InferFromTypeContext(field.Type_())
		if err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, field))
			continue
		}
		fields = append(fields, types.Param{Name: fieldName, Type: t})
	}
	if _, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Name: name,
		Kind: symbol.KindStruct,
		Type: types.Type{
			Name:               name,
			FunctionProperties: types.FunctionProperties{Inputs: fields},
		},
		AST: ctx.AST,
	}); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
	}
}

// Field is one field of a struct and the value that a struct value gives it.
type Field struct {
	// Param is the name and the type of the field.
	Param types.Param
	// Type is the type node of the field in the declaration of the struct.
	Type parser.ITypeContext
	// Value is the value of the field, nil when the struct value gives none.
	Value parser.IStructFieldValueContext
}

// Bind returns the struct that value names and each field of it with its value.
func Bind[T antlr.ParserRuleContext](
	ctx context.Context[T],
	value parser.IStructValueContext,
) (*symbol.Symbol, []Field) {
	n := parser.IdentifierName(value.Identifier())
	decl, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, value.Identifier()))
		return nil, nil
	}
	if decl.Kind != symbol.KindStruct {
		ctx.Diagnostics.Add(
			codes.StructValue.Atf(value.Identifier(), "'%s' is not a struct", n),
		)
		return nil, nil
	}
	var (
		given     = make(map[string]parser.IStructFieldValueContext)
		typeNodes = make(map[string]parser.ITypeContext)
		fields    = make([]Field, 0, len(decl.Type.Inputs))
		missing   []string
	)
	if ast, ok := decl.AST.(parser.IStructDeclarationContext); ok {
		for _, field := range ast.AllStructField() {
			typeNodes[field.IDENTIFIER().GetText()] = field.Type_()
		}
	}
	for _, v := range value.AllStructFieldValue() {
		name := v.IDENTIFIER().GetText()
		if _, ok := decl.Type.Inputs.Get(name); !ok {
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				v, "struct '%s' has no field '%s'", decl.Name, name,
			))
			continue
		}
		if _, ok := given[name]; ok {
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				v, "field '%s' of struct '%s' has two values", name, decl.Name,
			))
			continue
		}
		given[name] = v
	}
	for _, param := range decl.Type.Inputs {
		v, ok := given[param.Name]
		if !ok {
			missing = append(missing, "'"+param.Name+"'")
		}
		fields = append(
			fields,
			Field{Param: param, Type: typeNodes[param.Name], Value: v},
		)
	}
	reportMissing(ctx, value, decl, missing)
	return decl, fields
}

// reportMissing reports the fields of decl, quoted in missing, that value does not
// give.
func reportMissing[T antlr.ParserRuleContext](
	ctx context.Context[T],
	value parser.IStructValueContext,
	decl *symbol.Symbol,
	missing []string,
) {
	if len(missing) == 0 {
		return
	}
	noun := "field"
	if len(missing) > 1 {
		noun = "fields"
	}
	ctx.Diagnostics.Add(codes.StructValue.Atf(
		value,
		"struct '%s' needs a value for %s %s",
		decl.Name, noun, strings.Join(missing, ", "),
	))
}
