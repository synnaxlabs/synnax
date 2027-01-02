// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/resolve"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/types"
	xmath "github.com/synnaxlabs/x/math"
)

// compileBoundFunctions compiles each function that stops a unit conversion at the
// bounds of its type and that the program uses. The module holds them after bodies
// functions, with no export.
func compileBoundFunctions(
	rootCtx context.Context[antlr.ParserRuleContext],
	bodies int,
) []compiledFunction {
	var compiled []compiledFunction
	for _, t := range []types.Type{types.I64(), types.U64(), types.F64()} {
		name := resolve.BoundName(t)
		if !rootCtx.Resolver.References(name) {
			continue
		}
		rootCtx.Resolver.RegisterLocal(
			name, xmath.MustNarrow[uint32](bodies+len(compiled)),
		)
		var (
			inputs = resolve.BoundInputs(t)
			ctx    = rootCtx.WithNewWriter()
			result = wasm.ConvertType(t)
		)
		if t.IsFloat() {
			writeFloatBound(ctx)
		} else {
			writeIntegerBound(ctx, t)
		}
		compiled = append(compiled, compiledFunction{
			scopeName: name,
			typeIdx: ctx.Module.AddType(wasm.FunctionType{
				Params: lo.Map(inputs, func(p types.Param, _ int) wasm.ValueType {
					return wasm.ConvertType(p.Type)
				}),
				Results: []wasm.ValueType{result},
			}),
			writer: ctx.Writer,
		})
	}
	return compiled
}

// writeIntegerBound writes a body that multiplies a 64-bit integer by a factor. It
// gives least for a value below lower, and most for a value above upper.
func writeIntegerBound(
	ctx context.Context[antlr.ParserRuleContext],
	t types.Type,
) {
	const value, factor, lower, upper, least, most = 0, 1, 2, 3, 4, 5
	w, less, greater := ctx.Writer, wasm.OpI64LtU, wasm.OpI64GtU
	if t.IsSignedInteger() {
		less, greater = wasm.OpI64LtS, wasm.OpI64GtS
	}
	returnWhen := func(op wasm.Opcode, limit, result int) {
		w.WriteLocalGet(value)
		w.WriteLocalGet(limit)
		w.WriteOpcode(op)
		w.WriteIf(wasm.BlockTypeEmpty)
		ctx.Resolver.EmitUnitOverflow(w, ctx.WriterID)
		w.WriteLocalGet(result)
		w.WriteReturn()
		w.WriteEnd()
	}
	returnWhen(greater, upper, most)
	returnWhen(less, lower, least)
	w.WriteLocalGet(value)
	w.WriteLocalGet(factor)
	w.WriteOpcode(wasm.OpI64Mul)
}

// writeFloatBound writes a body that returns its value, and reports one that is not in
// the range [first, past). The cast to the integer type stops the value.
func writeFloatBound(ctx context.Context[antlr.ParserRuleContext]) {
	const value, first, past = 0, 1, 2
	w := ctx.Writer
	w.WriteLocalGet(value)
	w.WriteLocalGet(first)
	w.WriteOpcode(wasm.OpF64Lt)
	w.WriteLocalGet(value)
	w.WriteLocalGet(past)
	w.WriteOpcode(wasm.OpF64Ge)
	w.WriteOpcode(wasm.OpI32Or)
	w.WriteIf(wasm.BlockTypeEmpty)
	ctx.Resolver.EmitUnitOverflow(w, ctx.WriterID)
	w.WriteEnd()
	w.WriteLocalGet(value)
}
