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
)

// compileAbsFunctions compiles the absolute value function of each signed integer width
// the program uses. The module holds them after bodies functions, with no export.
func compileAbsFunctions(
	rootCtx context.Context[antlr.ParserRuleContext],
	bodies int,
) []compiledFunction {
	var compiled []compiledFunction
	for _, t := range []types.Type{types.I32(), types.I64()} {
		name := resolve.AbsName(t)
		if !rootCtx.Resolver.References(name) {
			continue
		}
		rootCtx.Resolver.RegisterLocal(name, uint32(bodies+len(compiled)))
		compiled = append(compiled, compileAbsFunction(rootCtx, name, t))
	}
	return compiled
}

// compileAbsFunction emits a function that negates a negative value of type t. The
// minimum value wraps and stays negative.
func compileAbsFunction(
	rootCtx context.Context[antlr.ParserRuleContext],
	name string,
	t types.Type,
) compiledFunction {
	const value = 0
	var (
		ctx      = rootCtx.WithNewWriter()
		w        = ctx.Writer
		wasmType = wasm.ConvertType(t)
		typeIdx  = ctx.Module.AddType(wasm.FunctionType{
			Params:  []wasm.ValueType{wasmType},
			Results: []wasm.ValueType{wasmType},
		})
		sub, less = wasm.OpI32Sub, wasm.OpI32LtS
	)
	if t.Is64Bit() {
		sub, less = wasm.OpI64Sub, wasm.OpI64LtS
		w.WriteI64Const(0)
	} else {
		w.WriteI32Const(0)
	}
	w.WriteLocalGet(value)
	w.WriteOpcode(sub)
	w.WriteLocalGet(value)
	w.WriteLocalGet(value)
	if t.Is64Bit() {
		w.WriteI64Const(0)
	} else {
		w.WriteI32Const(0)
	}
	w.WriteOpcode(less)
	w.WriteOpcode(wasm.OpSelect)
	return compiledFunction{scopeName: name, typeIdx: typeIdx, writer: w}
}
