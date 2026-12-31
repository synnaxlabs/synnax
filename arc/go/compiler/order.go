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
	"math"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/resolve"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/types"
	xmath "github.com/synnaxlabs/x/math"
)

// compileOrderFunctions compiles each order function that the program uses. The module
// holds them after bodies functions, with no export.
func compileOrderFunctions(
	rootCtx context.Context[antlr.ParserRuleContext],
	bodies int,
) []compiledFunction {
	var compiled []compiledFunction
	for _, o := range resolve.Orders() {
		if !rootCtx.Resolver.References(o.Name()) {
			continue
		}
		rootCtx.Resolver.RegisterLocal(
			o.Name(), xmath.MustNarrow[uint32](bodies+len(compiled)),
		)
		compiled = append(compiled, compileOrderFunction(rootCtx, o))
	}
	return compiled
}

// orderOpcodes holds the opcodes that order two 64-bit integers of one signedness, and
// the range of their type as [lower, above).
type orderOpcodes struct {
	less, greater wasm.Opcode
	toFloat       wasm.Opcode
	fromFloat     wasm.TruncSatOpcode
	lower, above  float64
}

func orderOpcodesOf(t types.Type) orderOpcodes {
	if t.IsSignedInteger() {
		return orderOpcodes{
			less: wasm.OpI64LtS, greater: wasm.OpI64GtS,
			toFloat: wasm.OpF64ConvertI64S, fromFloat: wasm.OpI64TruncSatF64S,
			lower: math.MinInt64, above: 1 << 63,
		}
	}
	return orderOpcodes{
		less: wasm.OpI64LtU, greater: wasm.OpI64GtU,
		toFloat: wasm.OpF64ConvertI64U, fromFloat: wasm.OpI64TruncSatF64U,
		lower: 0, above: 1 << 64,
	}
}

// compileOrderFunction emits a function that returns -1, 0, or 1 for a left integer
// that is less than, equal to, or greater than the right one. An integer that does not
// fit its type in the smaller unit is past each value of the other side.
func compileOrderFunction(
	rootCtx context.Context[antlr.ParserRuleContext],
	o resolve.Order,
) compiledFunction {
	var (
		ctx    = rootCtx.WithNewWriter()
		w      = ctx.Writer
		ops    = orderOpcodesOf(o.Type)
		locals []wasm.ValueType
		inputs = o.Inputs()
		params = make([]wasm.ValueType, 0, len(inputs))
	)
	for _, p := range inputs {
		params = append(params, wasm.ConvertType(p.Type))
	}
	if !o.Whole {
		locals = append(locals, wasm.F64)
	}
	emitOrderConversion(w, o, ops)
	w.WriteLocalGet(0)
	w.WriteLocalGet(1)
	w.WriteOpcode(ops.greater)
	w.WriteLocalGet(0)
	w.WriteLocalGet(1)
	w.WriteOpcode(ops.less)
	w.WriteOpcode(wasm.OpI32Sub)
	return compiledFunction{
		scopeName: o.Name(),
		typeIdx: ctx.Module.AddType(wasm.FunctionType{
			Params: params, Results: []wasm.ValueType{wasm.I32},
		}),
		locals: locals,
		writer: w,
	}
}

// emitOrderConversion converts the integer in the larger unit to the smaller one, in
// its own local. It returns the order from the function when the result does not fit.
func emitOrderConversion(w *wasm.Writer, o resolve.Order, ops orderOpcodes) {
	const factor, lower, upper, scaled = 2, 3, 4, 3
	larger, above := 0, int32(1)
	if o.LargerRight {
		larger, above = 1, -1
	}
	returnWhen := func(op wasm.Opcode, result int32) {
		w.WriteOpcode(op)
		w.WriteIf(wasm.BlockTypeEmpty)
		w.WriteI32Const(result)
		w.WriteReturn()
		w.WriteEnd()
	}
	w.WriteLocalGet(larger)
	if o.Whole {
		w.WriteLocalGet(upper)
		returnWhen(ops.greater, above)
		w.WriteLocalGet(larger)
		w.WriteLocalGet(lower)
		returnWhen(ops.less, -above)
		w.WriteLocalGet(larger)
		w.WriteLocalGet(factor)
		w.WriteOpcode(wasm.OpI64Mul)
	} else {
		w.WriteOpcode(ops.toFloat)
		w.WriteLocalGet(factor)
		w.WriteOpcode(wasm.OpF64Mul)
		w.WriteOpcode(wasm.OpF64Trunc)
		w.WriteLocalTee(scaled)
		w.WriteF64Const(ops.above)
		returnWhen(wasm.OpF64Ge, above)
		w.WriteLocalGet(scaled)
		w.WriteF64Const(ops.lower)
		returnWhen(wasm.OpF64Lt, -above)
		w.WriteLocalGet(scaled)
		w.WriteTruncSat(ops.fromFloat)
	}
	w.WriteLocalSet(larger)
}
