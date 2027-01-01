// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/compiler/expression"
	. "github.com/synnaxlabs/arc/compiler/testutil"
	. "github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ExecContext", func() {
	It("Should reject a flow-only function in a func block", func(bCtx SpecContext) {
		ctx := NewContext(bCtx)
		funcType := types.Function(types.FunctionProperties{
			Inputs:  types.Params{{Name: "a", Type: types.I64()}},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
		})
		MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
			Name: "avg",
			Kind: symbol.KindFunction,
			Type: funcType,
			Exec: symbol.ExecFlow,
		}))
		expr := MustSucceed(parser.ParseExpression("avg(10)"))
		Expect(expression.Compile(ctx.Child(expr))).Error().
			To(MatchError(ContainSubstring("cannot be called inside a func block")))
	})

	It("Should allow a WASM function in a func block", func(bCtx SpecContext) {
		ctx := NewContext(bCtx)
		ctx.Resolver.RegisterLocal("pow", 3)
		funcType := types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: "base", Type: types.I64()},
				{Name: "exp", Type: types.I64()},
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
		})
		MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
			Name: "pow",
			Kind: symbol.KindFunction,
			Type: funcType,
			Exec: symbol.ExecWASM,
		}))
		_, exprType := compileWithCtx(ctx, "pow(2, 3)")
		Expect(exprType).To(Equal(types.I64()))
	})

	It("Should allow an ExecBoth function in a func block", func(bCtx SpecContext) {
		ctx := NewContext(bCtx)
		ctx.Resolver.RegisterLocal("dual", 4)
		funcType := types.Function(types.FunctionProperties{
			Inputs:  types.Params{{Name: "x", Type: types.I64()}},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
		})
		MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
			Name: "dual",
			Kind: symbol.KindFunction,
			Type: funcType,
			Exec: symbol.ExecBoth,
		}))
		_, exprType := compileWithCtx(ctx, "dual(5)")
		Expect(exprType).To(Equal(types.I64()))
	})
})

var _ = Describe("Unary Minus", func() {
	It("Should preserve signed types for unary minus", func(bCtx SpecContext) {
		extras := []symbol.Symbol{
			{Name: "x", Kind: symbol.KindVariable, Type: types.I32(), ID: 0},
		}
		_, exprType := compileWithAnalyzer(bCtx, "-x", extras)
		Expect(exprType).To(Equal(types.I32()))
	})
})

var _ = Describe("Builtin Len", func() {
	It("Should compile len on a string literal", func(bCtx SpecContext) {
		bytecode, exprType := compileExpression(bCtx, `len("hello")`)
		Expect(exprType).To(Equal(types.I64()))
		Expect(bytecode).To(MatchOpcodes(
			OpI32Const, int32(0), OpI32Const, int32(5), OpCall, uint32(0),
			OpCall, uint32(1),
		))
	})

	It("Should compile string.len on a string literal", func(bCtx SpecContext) {
		bytecode, exprType := compileExpression(bCtx, `string.len("hello")`)
		Expect(exprType).To(Equal(types.I64()))
		Expect(bytecode).To(MatchOpcodes(
			OpI32Const, int32(0), OpI32Const, int32(5), OpCall, uint32(0),
			OpCall, uint32(1),
		))
	})

	It("Should compile len on a series operand", func(bCtx SpecContext) {
		ctx := NewContext(bCtx)
		MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
			Name: "s",
			Kind: symbol.KindVariable,
			Type: types.Series(types.I64()),
		}))
		bytecode, exprType := compileWithCtx(ctx, "len(s)")
		Expect(exprType).To(Equal(types.I64()))
		Expect(bytecode).To(MatchOpcodes(OpLocalGet, 0, OpCall, uint32(0)))
	})

	DescribeTable(
		"should reject mismatched len operands",
		expectCompileError,
		Entry(
			"string.len on a series",
			"string.len(s)",
			"string.len() requires a string argument, got series",
		),
		Entry(
			"len with no arguments",
			"len()",
			"len() requires exactly 1 argument, got 0",
		),
	)
})
