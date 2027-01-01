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

// calculationOpcodes holds the i64 and the f64 opcode of each operator of a
// resolve.Calculation.
var calculationOpcodes = map[string]struct{ integer, float wasm.Opcode }{
	"+": {integer: wasm.OpI64Add, float: wasm.OpF64Add},
	"-": {integer: wasm.OpI64Sub, float: wasm.OpF64Sub},
	"*": {integer: wasm.OpI64Mul, float: wasm.OpF64Mul},
}

// compileCalculationFunctions compiles each function that calculates with two units and
// that the program uses. The module holds them after bodies functions, with no export.
func compileCalculationFunctions(
	rootCtx context.Context[antlr.ParserRuleContext],
	bodies int,
) []compiledFunction {
	var compiled []compiledFunction
	for _, c := range resolve.Calculations() {
		if !rootCtx.Resolver.References(c.Name()) {
			continue
		}
		rootCtx.Resolver.RegisterLocal(
			c.Name(), xmath.MustNarrow[uint32](bodies+len(compiled)),
		)
		compiled = append(compiled, compileCalculationFunction(rootCtx, c))
	}
	return compiled
}

// compileCalculationFunction emits a function that calculates the result of c two
// times: in i64, where it wraps, and in f64, where it is near the exact result. A
// wrapped result is at least 2^64 from the exact one, which is more than the error of
// the f64. A result that does not fit gives least or most.
func compileCalculationFunction(
	rootCtx context.Context[antlr.ParserRuleContext],
	c resolve.Calculation,
) compiledFunction {
	const left, right = 0, 1
	var (
		ctx                   = rootCtx.WithNewWriter()
		w                     = ctx.Writer
		ops                   = orderOpcodesOf(c.Type)
		opcodes               = calculationOpcodes[c.Op]
		inputs                = c.Inputs()
		most                  = len(inputs) - 1
		least, factor         = most - 1, most - 2
		estimate, result      = len(inputs), len(inputs) + 1
		larger, middle        = left, 0.0
		leftFloat, rightFloat = estimate, right
	)
	if c.LargerRight {
		larger, leftFloat, rightFloat = right, left, estimate
	}
	if c.Type.IsUnsignedInteger() {
		middle = 1 << 63
	}
	writeSmallerUnit(w, ops, c.Whole, larger, factor, estimate)

	writeFloat := func(operand int) {
		w.WriteLocalGet(operand)
		if operand != estimate {
			w.WriteOpcode(ops.toFloat)
		}
	}
	writeFloat(leftFloat)
	writeFloat(rightFloat)
	w.WriteOpcode(opcodes.float)
	w.WriteLocalSet(estimate)

	w.WriteLocalGet(left)
	w.WriteLocalGet(right)
	w.WriteOpcode(opcodes.integer)
	w.WriteLocalSet(result)

	writeBoundedResult(ctx, ops, boundedResult{
		estimate: estimate, result: result, least: least, most: most, middle: middle,
	})
	return compiledFunction{
		scopeName: c.Name(),
		typeIdx: ctx.Module.AddType(wasm.FunctionType{
			Params: lo.Map(inputs, func(p types.Param, _ int) wasm.ValueType {
				return wasm.ConvertType(p.Type)
			}),
			Results: []wasm.ValueType{wasm.I64},
		}),
		locals: []wasm.ValueType{wasm.F64, wasm.I64},
		writer: w,
	}
}

// writeSmallerUnit converts the local operand to the smaller unit, where it can wrap,
// and sets the f64 local estimate to the converted value. The local factor is an f64,
// and a whole factor is also in the i64 local before it.
func writeSmallerUnit(
	w *wasm.Writer,
	ops orderOpcodes,
	whole bool,
	operand, factor, estimate int,
) {
	w.WriteLocalGet(operand)
	w.WriteOpcode(ops.toFloat)
	w.WriteLocalGet(factor)
	w.WriteOpcode(wasm.OpF64Mul)
	if whole {
		w.WriteLocalSet(estimate)
		w.WriteLocalGet(operand)
		w.WriteLocalGet(factor - 1)
		w.WriteOpcode(wasm.OpI64Mul)
	} else {
		w.WriteOpcode(wasm.OpF64Trunc)
		w.WriteLocalSet(estimate)
		writeLowBits(w, estimate)
	}
	w.WriteLocalSet(operand)
}

// boundedResult holds the locals of a calculation: the f64 estimate, the i64 result
// that can wrap, and the limits of the type. An estimate below middle gives least.
type boundedResult struct {
	estimate, result, least, most int
	middle                        float64
}

// writeBoundedResult pushes the result of l when it did not wrap and is in the limits.
// If not, it reports the overflow and returns the limit that is nearer to the estimate.
func writeBoundedResult(
	ctx context.Context[antlr.ParserRuleContext],
	ops orderOpcodes,
	l boundedResult,
) {
	w := ctx.Writer
	w.WriteLocalGet(l.estimate)
	w.WriteLocalGet(l.result)
	w.WriteOpcode(ops.toFloat)
	w.WriteOpcode(wasm.OpF64Sub)
	w.WriteOpcode(wasm.OpF64Abs)
	w.WriteF64Const(1 << 63)
	w.WriteOpcode(wasm.OpF64Ge)
	w.WriteLocalGet(l.result)
	w.WriteLocalGet(l.least)
	w.WriteOpcode(ops.less)
	w.WriteOpcode(wasm.OpI32Or)
	w.WriteLocalGet(l.result)
	w.WriteLocalGet(l.most)
	w.WriteOpcode(ops.greater)
	w.WriteOpcode(wasm.OpI32Or)
	w.WriteIf(wasm.BlockTypeEmpty)
	ctx.Resolver.EmitUnitOverflow(w, ctx.WriterID)
	w.WriteLocalGet(l.least)
	w.WriteLocalGet(l.most)
	w.WriteLocalGet(l.estimate)
	w.WriteF64Const(l.middle)
	w.WriteOpcode(wasm.OpF64Lt)
	w.WriteOpcode(wasm.OpSelect)
	w.WriteReturn()
	w.WriteEnd()
	w.WriteLocalGet(l.result)
}

// writeLowBits pushes the low 64 bits, in two's complement, of the whole number in the
// f64 local value.
func writeLowBits(w *wasm.Writer, value int) {
	// A multiple of 2^64 has no low bits. The remainder is exact.
	remainder := func() {
		w.WriteLocalGet(value)
		w.WriteLocalGet(value)
		w.WriteF64Const(0x1p-64)
		w.WriteOpcode(wasm.OpF64Mul)
		w.WriteOpcode(wasm.OpF64Trunc)
		w.WriteF64Const(0x1p64)
		w.WriteOpcode(wasm.OpF64Mul)
		w.WriteOpcode(wasm.OpF64Sub)
	}
	// The unsigned conversion gives 0 for a negative number, so one side is always 0.
	remainder()
	w.WriteTruncSat(wasm.OpI64TruncSatF64U)
	remainder()
	w.WriteOpcode(wasm.OpF64Neg)
	w.WriteTruncSat(wasm.OpI64TruncSatF64U)
	w.WriteOpcode(wasm.OpI64Sub)
}
