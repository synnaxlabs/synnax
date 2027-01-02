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
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/resolve"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/types"
	xmath "github.com/synnaxlabs/x/math"
)

// compileDivideFunctions compiles the division function of each signed integer width
// the program uses. The module holds them after bodies functions, with no export.
func compileDivideFunctions(
	rootCtx context.Context[antlr.ParserRuleContext],
	bodies int,
) []compiledFunction {
	var compiled []compiledFunction
	for _, t := range []types.Type{types.I32(), types.I64()} {
		name := resolve.DivideName(t)
		if !rootCtx.Resolver.References(name) {
			continue
		}
		rootCtx.Resolver.RegisterLocal(
			name,
			xmath.MustNarrow[uint32](bodies+len(compiled)),
		)
		compiled = append(compiled, compileDivideFunction(rootCtx, name, t))
	}
	return compiled
}

// compileDivideFunction emits a function that divides two values of type t. WASM traps
// on the minimum value divided by -1, so a divisor of -1 negates instead, which wraps.
func compileDivideFunction(
	rootCtx context.Context[antlr.ParserRuleContext],
	name string,
	t types.Type,
) compiledFunction {
	const (
		dividend = 0
		divisor  = 1
	)
	var (
		ctx      = rootCtx.WithNewWriter()
		w        = ctx.Writer
		wasmType = wasm.ConvertType(t)
		typeIdx  = ctx.Module.AddType(wasm.FunctionType{
			Params:  []wasm.ValueType{wasmType, wasmType},
			Results: []wasm.ValueType{wasmType},
		})
		constant                = w.WriteI32Const
		equal, subtract, divide = wasm.OpI32Eq, wasm.OpI32Sub, wasm.OpI32DivS
	)
	if t.Is64Bit() {
		constant = func(v int32) { w.WriteI64Const(int64(v)) }
		equal, subtract, divide = wasm.OpI64Eq, wasm.OpI64Sub, wasm.OpI64DivS
	}
	w.WriteLocalGet(divisor)
	constant(-1)
	w.WriteOpcode(equal)
	w.WriteIf(blockTypeFor(wasmType))
	constant(0)
	w.WriteLocalGet(dividend)
	w.WriteOpcode(subtract)
	w.WriteElse()
	w.WriteLocalGet(dividend)
	w.WriteLocalGet(divisor)
	w.WriteOpcode(divide)
	w.WriteEnd()
	return compiledFunction{scopeName: name, typeIdx: typeIdx, writer: w}
}
