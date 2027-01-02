// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	aexpression "github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/compiler/expression"
	"github.com/synnaxlabs/arc/compiler/resolve"
	. "github.com/synnaxlabs/arc/compiler/testutil"
	. "github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Type Cast Compilation", func() {
	DescribeTable("should compile type casts correctly",
		expectExpression,

		// Integer to Integer
		Entry(
			"i64 to i32",
			"i32(42)",
			types.I32(),
			OpI32Const,
			int32(42),
		),

		Entry(
			"i32 expression to i64",
			"i64(i32(42))",
			types.I64(),
			OpI32Const,
			int32(42),
			OpI64ExtendI32S,
		),

		// Integer to Float
		Entry(
			"i64 to f32",
			"f32(42)",
			types.F32(),
			OpF32Const,
			float32(42),
		),

		Entry(
			"i64 to f64",
			"f64(42)",
			types.F64(),
			OpF64Const,
			float64(42),
		),

		// Float to Integer (only exact conversions allowed for literals)
		Entry(
			"f64 to i32 (exact)",
			"i32(3.0)",
			types.I32(),
			OpI32Const,
			int32(3),
		),

		Entry(
			"f64 to i64 (exact)",
			"i64(3.0)",
			types.I64(),
			OpI64Const,
			int64(3),
		),

		// Float to Float
		Entry(
			"f64 to f32",
			"f32(3.14)",
			types.F32(),
			OpF32Const,
			float32(3.14),
		),

		Entry(
			"f32 expression to f64",
			"f64(f32(3.14))",
			types.F64(),
			OpF32Const,
			float32(3.14),
			OpF64PromoteF32,
		),

		// Unsigned Types
		Entry(
			"i64 to u32",
			"u32(42)",
			types.U32(),
			OpI32Const,
			int32(42),
		),

		Entry(
			"u32 to f32",
			"f32(u32(42))",
			types.F32(),
			OpI32Const,
			int32(42),
			OpF32ConvertI32U,
		),

		// Numeric to String — dispatches via Resolver.EmitNumericToString. The Call
		// index here is uint32(0) because each entry compiles in a fresh context, so
		// the relevant string.from_* host fn is the first call registered.
		Entry(
			"i8 to str",
			"str(i8(42))",
			types.String(),
			OpI32Const, int32(42),
			OpCall, uint32(0),
		),
		Entry(
			"i8 to str (negative)",
			"str(i8(-127))",
			types.String(),
			OpI32Const, int32(-127),
			OpCall, uint32(0),
		),
		Entry(
			"i16 to str",
			"str(i16(42))",
			types.String(),
			OpI32Const, int32(42),
			OpCall, uint32(0),
		),
		Entry(
			"i16 to str (negative)",
			"str(i16(-32767))",
			types.String(),
			OpI32Const, int32(-32767),
			OpCall, uint32(0),
		),
		Entry(
			"i32 to str",
			"str(i32(42))",
			types.String(),
			OpI32Const, int32(42),
			OpCall, uint32(0),
		),
		Entry(
			"i32 to str (negative)",
			"str(i32(-2147483647))",
			types.String(),
			OpI32Const, int32(-2147483647),
			OpCall, uint32(0),
		),
		Entry(
			"i64 to str",
			"str(i64(42))",
			types.String(),
			OpI64Const, int64(42),
			OpCall, uint32(0),
		),
		Entry(
			"i64 to str (negative)",
			"str(i64(-9223372036854775807))",
			types.String(),
			OpI64Const, int64(-9223372036854775807),
			OpCall, uint32(0),
		),
		Entry(
			"u8 to str",
			"str(u8(255))",
			types.String(),
			OpI32Const, int32(255),
			OpCall, uint32(0),
		),
		Entry(
			"u16 to str",
			"str(u16(42))",
			types.String(),
			OpI32Const, int32(42),
			OpCall, uint32(0),
		),
		Entry(
			"u32 to str",
			"str(u32(42))",
			types.String(),
			OpI32Const, int32(42),
			OpCall, uint32(0),
		),
		Entry(
			"u64 to str",
			"str(u64(42))",
			types.String(),
			OpI64Const, int64(42),
			OpCall, uint32(0),
		),
		Entry(
			"f32 to str",
			"str(f32(3.14))",
			types.String(),
			OpF32Const, float32(3.14),
			OpCall, uint32(0),
		),
		Entry(
			"f32 to str (negative)",
			"str(f32(-3.14))",
			types.String(),
			OpF32Const, float32(-3.14),
			OpCall, uint32(0),
		),
		Entry(
			"f32 to str (integer-valued, trailing zero)",
			"str(f32(1.0))",
			types.String(),
			OpF32Const, float32(1.0),
			OpCall, uint32(0),
		),
		Entry(
			"f32 to str (single trailing zero)",
			"str(f32(3.10))",
			types.String(),
			OpF32Const, float32(3.10),
			OpCall, uint32(0),
		),
		Entry(
			"f32 to str (multiple trailing zeros)",
			"str(f32(100.000))",
			types.String(),
			OpF32Const, float32(100.000),
			OpCall, uint32(0),
		),
		Entry(
			"f64 to str",
			"str(f64(3.14))",
			types.String(),
			OpF64Const, float64(3.14),
			OpCall, uint32(0),
		),
		Entry(
			"f64 to str (negative)",
			"str(f64(-3.14))",
			types.String(),
			OpF64Const, float64(-3.14),
			OpCall, uint32(0),
		),
		Entry(
			"f64 to str (integer-valued, trailing zero)",
			"str(f64(1.0))",
			types.String(),
			OpF64Const, float64(1.0),
			OpCall, uint32(0),
		),
		Entry(
			"f64 to str (single trailing zero)",
			"str(f64(3.10))",
			types.String(),
			OpF64Const, float64(3.10),
			OpCall, uint32(0),
		),
		Entry(
			"f64 to str (multiple trailing zeros)",
			"str(f64(100.000))",
			types.String(),
			OpF64Const, float64(100.000),
			OpCall, uint32(0),
		),
		Entry(
			"integer literal to str (natural i64)",
			"str(42)",
			types.String(),
			OpI64Const, int64(42),
			OpCall, uint32(0),
		),
		Entry(
			"integer literal to str (negative)",
			"str(-42)",
			types.String(),
			OpI64Const, int64(-42),
			OpCall, uint32(0),
		),
		Entry(
			"float literal to str (natural f64)",
			"str(3.14)",
			types.String(),
			OpF64Const, float64(3.14),
			OpCall, uint32(0),
		),
		Entry(
			"float literal to str (negative)",
			"str(-3.14)",
			types.String(),
			OpF64Const, float64(-3.14),
			OpCall, uint32(0),
		),
		Entry(
			"float literal to str (negative zero)",
			"str(-0.0)",
			types.String(),
			OpF64Const, math.Copysign(0, -1),
			OpCall, uint32(0),
		),
		Entry(
			"float literal to str (negative zero with trailing zeros)",
			"str(-0.0000)",
			types.String(),
			OpF64Const, math.Copysign(0, -1),
			OpCall, uint32(0),
		),
		Entry(
			"float literal to str (trailing zero)",
			"str(1.0)",
			types.String(),
			OpF64Const, float64(1.0),
			OpCall, uint32(0),
		),
		Entry(
			"float literal to str (multiple trailing zeros)",
			"str(100.000)",
			types.String(),
			OpF64Const, float64(100.000),
			OpCall, uint32(0),
		),
		Entry(
			"str to str (no-op)",
			`str("hello")`,
			types.String(),
			OpI32Const, int32(0),
			OpI32Const, int32(5),
			OpCall, uint32(0),
		),

		// Bool to String — dispatches via strings.from_bool.
		Entry(
			"true to str",
			"str(true)",
			types.String(),
			OpI32Const, int32(1),
			OpCall, uint32(0),
		),
		Entry(
			"false to str",
			"str(false)",
			types.String(),
			OpI32Const, int32(0),
			OpCall, uint32(0),
		),
	)

	DescribeTable(
		"should reject str to numeric casts (analyzer-gated)",
		func(bCtx SpecContext, source string) {
			expr := MustSucceed(parser.ParseExpression(source))
			analyzerCtx := acontext.NewRoot(bCtx, expr, NewRoot(nil))
			aexpression.Analyze(analyzerCtx)
			Expect(analyzerCtx.Diagnostics.Ok()).To(BeFalse())
			Expect(analyzerCtx.Diagnostics.String()).To(ContainSubstring("cannot cast"))
		},
		Entry("str to i8", `i8("hello")`),
		Entry("str to i16", `i16("hello")`),
		Entry("str to i32", `i32("hello")`),
		Entry("str to i64", `i64("hello")`),
		Entry("str to u8", `u8("hello")`),
		Entry("str to u16", `u16("hello")`),
		Entry("str to u32", `u32("hello")`),
		Entry("str to u64", `u64("hello")`),
		Entry("str to f32", `f32("hello")`),
		Entry("str to f64", `f64("hello")`),
	)

	DescribeTable(
		"should reject boolean conversions (analyzer-gated)",
		func(bCtx SpecContext, source string) {
			expr := MustSucceed(parser.ParseExpression(source))
			analyzerCtx := acontext.NewRoot(bCtx, expr, NewRoot(nil))
			aexpression.Analyze(analyzerCtx)
			Expect(analyzerCtx.Diagnostics.Ok()).To(BeFalse())
			Expect(analyzerCtx.Diagnostics.String()).To(
				ContainSubstring("boolean conversions are not supported"),
			)
		},
		Entry("integer literal", `bool(1)`),
		Entry("float literal", `bool(1.5)`),
		Entry("bool literal", `bool(true)`),
		Entry("str literal", `bool("hello")`),
		Entry("typed numeric", `bool(i32(5))`),
	)

	DescribeTable("should compile bool to numeric casts",
		expectExpression,
		Entry("bool to u8", `u8(true)`, types.U8(), OpI32Const, int32(1)),
		Entry(
			"bool to i64",
			`i64(true)`,
			types.I64(),
			OpI32Const,
			int32(1),
			OpI64ExtendI32U,
		),
		Entry(
			"bool to f64",
			`f64(false)`,
			types.F64(),
			OpI32Const,
			int32(0),
			OpF64ConvertI32U,
		),
	)

	It("Should propagate literal parsing errors", func(bCtx SpecContext) {
		// Test that non-exact float-to-int conversions are rejected
		expr := MustSucceed(parser.ParseExpression("i32(3.14)"))
		ctx := NewContext(bCtx)
		Expect(
			expression.Compile(ctx.Child(expr)),
		).Error().
			To(MatchError(ContainSubstring("cannot convert non-integer float")))
	})

	It("Should propagate overflow errors from literals", func(bCtx SpecContext) {
		// Test that overflow validation is enforced
		expr := MustSucceed(parser.ParseExpression("i8(128)"))
		ctx := NewContext(bCtx)
		Expect(
			expression.Compile(ctx.Child(expr)),
		).Error().
			To(MatchError(ContainSubstring("out of range for i8")))
	})
})

var _ = Describe("Type Cast of Mixed Expressions", func() {
	DescribeTable("should type the operand independently of the cast target",
		func(
			bCtx SpecContext,
			source string,
			varType types.Type,
			expectedType types.Type,
			expectedOpcodes ...any,
		) {
			bytecode, exprType := compileWithAnalyzer(bCtx, source, []symbol.Symbol{
				{Name: "n", Kind: symbol.KindVariable, Type: varType},
			})
			Expect(exprType).To(Equal(expectedType))
			Expect(bytecode).To(MatchOpcodes(expectedOpcodes...))
		},

		Entry(
			"i64: literal * var to f64",
			"f64(2 * n)",
			types.I64(), types.F64(),
			OpI64Const, int64(2), OpLocalGet, 0, OpI64Mul, OpF64ConvertI64S,
		),
		Entry(
			"i64: var * literal to f64",
			"f64(n * 2)",
			types.I64(), types.F64(),
			OpLocalGet, 0, OpI64Const, int64(2), OpI64Mul, OpF64ConvertI64S,
		),
		Entry(
			"i64: literal + var to f64",
			"f64(10 + n)",
			types.I64(), types.F64(),
			OpI64Const, int64(10), OpLocalGet, 0, OpI64Add, OpF64ConvertI64S,
		),
		Entry(
			"i64: literal - var to f64",
			"f64(100 - n)",
			types.I64(), types.F64(),
			OpI64Const, int64(100), OpLocalGet, 0, OpI64Sub, OpF64ConvertI64S,
		),
		Entry(
			"i64: literal / var to f64",
			"f64(7 / n)",
			types.I64(), types.F64(),
			OpI64Const, int64(7), OpLocalGet, 0, OpI64DivS, OpF64ConvertI64S,
		),
		Entry(
			"i64: literal % var to f64",
			"f64(7 % n)",
			types.I64(), types.F64(),
			OpI64Const, int64(7), OpLocalGet, 0, OpI64RemS, OpF64ConvertI64S,
		),
		Entry(
			"i64: literal * var to f32",
			"f32(3 * n)",
			types.I64(), types.F32(),
			OpI64Const, int64(3), OpLocalGet, 0, OpI64Mul, OpF32ConvertI64S,
		),
		Entry(
			"i64: negative literal * var to f64",
			"f64(-2 * n)",
			types.I64(), types.F64(),
			OpI64Const, int64(-2), OpLocalGet, 0, OpI64Mul, OpF64ConvertI64S,
		),
		Entry(
			"i64: three operands to f64",
			"f64(2 * n + 1)",
			types.I64(), types.F64(),
			OpI64Const, int64(2), OpLocalGet, 0, OpI64Mul,
			OpI64Const, int64(1), OpI64Add, OpF64ConvertI64S,
		),
		Entry(
			"i64: product of parenthesized mixed terms to f64",
			"f64((2 * n) * (2 * n + 1))",
			types.I64(), types.F64(),
			OpI64Const, int64(2), OpLocalGet, 0, OpI64Mul,
			OpI64Const, int64(2), OpLocalGet, 0, OpI64Mul,
			OpI64Const, int64(1), OpI64Add,
			OpI64Mul, OpF64ConvertI64S,
		),
		Entry(
			"i64: parenthesized literal * var to f64",
			"f64((5) * n)",
			types.I64(), types.F64(),
			OpI64Const, int64(5), OpLocalGet, 0, OpI64Mul, OpF64ConvertI64S,
		),

		Entry(
			"i64: literal * var to i32",
			"i32(2 * n)",
			types.I64(), types.I32(),
			OpI64Const, int64(2), OpLocalGet, 0, OpI64Mul, OpI32WrapI64,
		),
		Entry(
			"i64: literal + var to i64 (no-op cast)",
			"i64(1 + n)",
			types.I64(), types.I64(),
			OpI64Const, int64(1), OpLocalGet, 0, OpI64Add,
		),

		Entry(
			"i32: literal * var to f64",
			"f64(2 * n)",
			types.I32(), types.F64(),
			OpI32Const, int32(2), OpLocalGet, 0, OpI32Mul, OpF64ConvertI32S,
		),
		Entry(
			"i32: literal * var to i64",
			"i64(2 * n)",
			types.I32(), types.I64(),
			OpI32Const, int32(2), OpLocalGet, 0, OpI32Mul, OpI64ExtendI32S,
		),
		Entry(
			"i16: literal - var to f32",
			"f32(1000 - n)",
			types.I16(),
			types.F32(),
			OpI32Const,
			int32(1000),
			OpLocalGet,
			0,
			OpI32Sub,
			OpI32Const,
			int32(16),
			OpI32Shl,
			OpI32Const,
			int32(16),
			OpI32ShrS,
			OpF32ConvertI32S,
		),
		Entry(
			"i8: literal + var to i32 (no-op cast)",
			"i32(1 + n)",
			types.I8(),
			types.I32(),
			OpI32Const,
			int32(1),
			OpLocalGet,
			0,
			OpI32Add,
			OpI32Const,
			int32(24),
			OpI32Shl,
			OpI32Const,
			int32(24),
			OpI32ShrS,
		),

		Entry(
			"u64: literal * var to f64",
			"f64(2 * n)",
			types.U64(), types.F64(),
			OpI64Const, int64(2), OpLocalGet, 0, OpI64Mul, OpF64ConvertI64U,
		),
		Entry(
			"u32: literal + var to f64",
			"f64(1 + n)",
			types.U32(), types.F64(),
			OpI32Const, int32(1), OpLocalGet, 0, OpI32Add, OpF64ConvertI32U,
		),
		Entry(
			"u32: literal / var to f32",
			"f32(100 / n)",
			types.U32(), types.F32(),
			OpI32Const, int32(100), OpLocalGet, 0, OpI32DivU, OpF32ConvertI32U,
		),
		Entry(
			"u16: literal - var to f64",
			"f64(1000 - n)",
			types.U16(),
			types.F64(),
			OpI32Const,
			int32(1000),
			OpLocalGet,
			0,
			OpI32Sub,
			OpI32Const,
			int32(65535),
			OpI32And,
			OpF64ConvertI32U,
		),
		Entry(
			"u8: literal * var to i64",
			"i64(3 * n)",
			types.U8(),
			types.I64(),
			OpI32Const,
			int32(3),
			OpLocalGet,
			0,
			OpI32Mul,
			OpI32Const,
			int32(255),
			OpI32And,
			OpI64ExtendI32U,
		),

		Entry(
			"f32: literal * var to f64",
			"f64(2 * n)",
			types.F32(), types.F64(),
			OpF32Const, float32(2), OpLocalGet, 0, OpF32Mul, OpF64PromoteF32,
		),
		Entry(
			"f32: float literal + var to i32",
			"i32(0.5 + n)",
			types.F32(), types.I32(),
			OpF32Const, float32(0.5), OpLocalGet, 0, OpF32Add, OpI32TruncSatF32S,
		),
		Entry(
			"f64: literal * var to f32",
			"f32(2.5 * n)",
			types.F64(), types.F32(),
			OpF64Const, float64(2.5), OpLocalGet, 0, OpF64Mul, OpF32DemoteF64,
		),
		Entry(
			"f64: literal * var to i64",
			"i64(2 * n)",
			types.F64(), types.I64(),
			OpF64Const, float64(2), OpLocalGet, 0, OpF64Mul, OpI64TruncSatF64S,
		),
		Entry(
			"f64: literal * var to u32",
			"u32(2 * n)",
			types.F64(), types.U32(),
			OpF64Const, float64(2), OpLocalGet, 0, OpF64Mul, OpI32TruncSatF64U,
		),
	)
})

var _ = Describe("EmitCast", func() {
	var (
		ns  = &types.Unit{Dimensions: types.DimTime, Scale: 1, Name: "ns"}
		ms  = &types.Unit{Dimensions: types.DimTime, Scale: 1e6, Name: "ms"}
		s   = &types.Unit{Dimensions: types.DimTime, Scale: 1e9, Name: "s"}
		h   = &types.Unit{Dimensions: types.DimTime, Scale: 3600e9, Name: "h"}
		pa  = &types.Unit{Dimensions: types.DimPressure, Scale: 1, Name: "Pa"}
		ppa = &types.Unit{Dimensions: types.DimPressure, Scale: 1e-12, Name: "pPa"}
		gpa = &types.Unit{Dimensions: types.DimPressure, Scale: 1e9, Name: "GPa"}
		psi = &types.Unit{Dimensions: types.DimPressure, Scale: 6894.76, Name: "psi"}
		hz  = &types.Unit{Dimensions: types.DimFrequency, Scale: 1, Name: "hz"}
		khz = &types.Unit{Dimensions: types.DimFrequency, Scale: 1e3, Name: "khz"}
	)
	in := func(t types.Type, unit *types.Unit) types.Type {
		t.Unit = unit
		return t
	}

	DescribeTable("should cast a value to a type in another unit",
		func(bCtx SpecContext, from, to types.Type, opcodes ...any) {
			ctx := NewContext(bCtx)
			for _, t := range []types.Type{types.I64(), types.U64(), types.F64()} {
				ctx.Resolver.RegisterLocal(resolve.BoundName(t), 0)
			}
			Expect(expression.EmitCast(ctx, from, to)).To(Succeed())
			Expect(FinalizeContext(ctx)).To(MatchOpcodes(opcodes...))
		},
		Entry("the same type", in(types.I64(), s), in(types.I64(), ms),
			OpI64Const, int64(1000),
			OpI64Const, int64(-9223372036854775),
			OpI64Const, int64(9223372036854775),
			OpI64Const, int64(math.MinInt64), OpI64Const, int64(math.MaxInt64),
			OpCall, uint32(0)),
		Entry("the same type in a larger unit",
			in(types.I64(), ms), in(types.I64(), s),
			OpI64Const, int64(1000), OpI64DivS),
		Entry("a float in a larger unit", in(types.F64(), ms), in(types.F64(), s),
			OpF64Const, float64(1e-3), OpF64Mul),
		Entry("a 32-bit integer by a factor that fits",
			in(types.I32(), s), in(types.I32(), ms),
			OpI64ExtendI32S, OpI64Const, int64(1000),
			OpI64Const, int64(-2147483), OpI64Const, int64(2147483),
			OpI64Const, int64(math.MinInt32), OpI64Const, int64(math.MaxInt32),
			OpCall, uint32(0), OpI32WrapI64),
		Entry("a 32-bit integer by a factor that does not fit",
			in(types.I32(), h), in(types.I32(), ns),
			OpI64ExtendI32S, OpI64Const, int64(3600e9),
			OpI64Const, int64(0), OpI64Const, int64(0),
			OpI64Const, int64(math.MinInt32), OpI64Const, int64(math.MaxInt32),
			OpCall, uint32(0), OpI32WrapI64),
		Entry("a 32-bit integer by a factor that is not whole",
			in(types.I32(), psi), in(types.I32(), pa),
			OpF64ConvertI32S, OpF64Const, float64(6894.76), OpF64Mul, OpF64Trunc,
			OpF64Const, float64(-1<<31), OpF64Const, float64(1<<31),
			OpCall, uint32(0), OpI32TruncSatF64S),
		Entry("a 64-bit integer by a factor above its range",
			in(types.I64(), gpa), in(types.I64(), ppa),
			OpI64Const, int64(3875820019684212736),
			OpI64Const, int64(0), OpI64Const, int64(0),
			OpI64Const, int64(math.MinInt64), OpI64Const, int64(math.MaxInt64),
			OpCall, uint32(0)),
		Entry("a signed 64-bit integer by a divisor above its range",
			in(types.I64(), ppa), in(types.I64(), gpa),
			OpI64Const, int64(math.MaxInt64), OpI64DivS),
		Entry("an unsigned 64-bit integer by a divisor above its range",
			in(types.U64(), ppa), in(types.U64(), gpa),
			OpI64Const, int64(-1), OpI64DivU),
		Entry("an integer by a factor that is not whole",
			in(types.I64(), psi), in(types.I64(), pa),
			OpF64ConvertI64S, OpF64Const, float64(6894.76), OpF64Mul, OpF64Trunc,
			OpF64Const, float64(-1<<63), OpF64Const, float64(1<<63),
			OpCall, uint32(0), OpI64TruncSatF64S),
		Entry("a 32-bit float in a smaller unit",
			in(types.F32(), s), in(types.F32(), ms),
			OpF32Const, float32(1000), OpF32Mul),
		Entry("a 32-bit integer to a 64-bit integer",
			in(types.I32(), s), in(types.I64(), ms),
			OpI64ExtendI32S, OpI64Const, int64(1000), OpI64Mul),
		Entry("a 64-bit integer to a 32-bit integer",
			in(types.I64(), ms), in(types.I32(), s),
			OpI64Const, int64(1000), OpI64DivS, OpI64Const, int64(1),
			OpI64Const, int64(math.MinInt32), OpI64Const, int64(math.MaxInt32),
			OpI64Const, int64(math.MinInt32), OpI64Const, int64(math.MaxInt32),
			OpCall, uint32(0), OpI32WrapI64),
		Entry("a 32-bit integer to an 8-bit integer in a larger unit",
			in(types.I32(), ms), in(types.I8(), s),
			OpI64ExtendI32S, OpI64Const, int64(1000), OpI64DivS, OpI64Const, int64(1),
			OpI64Const, int64(math.MinInt8), OpI64Const, int64(math.MaxInt8),
			OpI64Const, int64(math.MinInt8), OpI64Const, int64(math.MaxInt8),
			OpCall, uint32(0), OpI32WrapI64,
			OpI32Const, int32(24), OpI32Shl, OpI32Const, int32(24), OpI32ShrS),
		Entry("an unsigned integer to a signed integer in a larger unit",
			in(types.U32(), ms), in(types.I32(), s),
			OpI64ExtendI32U, OpI64Const, int64(1000), OpI64DivU, OpI64Const, int64(1),
			OpI64Const, int64(0), OpI64Const, int64(math.MaxInt32),
			OpI64Const, int64(math.MinInt32), OpI64Const, int64(math.MaxInt32),
			OpCall, uint32(0), OpI32WrapI64),
		Entry("a signed integer to a wider unsigned integer",
			in(types.I32(), s), in(types.U64(), ms),
			OpI64ExtendI32S, OpI64Const, int64(1000),
			OpI64Const, int64(0), OpI64Const, int64(math.MaxInt32),
			OpI64Const, int64(0), OpI64Const, int64(-1),
			OpCall, uint32(0)),
		Entry("an integer to a float", in(types.I32(), s), in(types.F64(), ms),
			OpF64ConvertI32S, OpF64Const, float64(1000), OpF64Mul),
		Entry("a float to an integer", in(types.F64(), s), in(types.I64(), ms),
			OpF64Const, float64(1000), OpF64Mul, OpF64Trunc,
			OpF64Const, float64(-1<<63), OpF64Const, float64(1<<63),
			OpCall, uint32(0), OpI64TruncSatF64S),
		Entry("a 32-bit float to an integer", in(types.F32(), s), in(types.I32(), ms),
			OpF32Const, float32(1000), OpF32Mul, OpF64PromoteF32, OpF64Trunc,
			OpF64Const, float64(-1<<31), OpF64Const, float64(1<<31),
			OpCall, uint32(0), OpI32TruncSatF64S),
		Entry("the same unit", in(types.I32(), s), in(types.I64(), s),
			OpI64ExtendI32S),
		Entry("a type with no unit", in(types.I32(), s), types.I64(),
			OpI64ExtendI32S),
		Entry("a rate to an integer time span",
			in(types.I64(), hz), in(types.I64(), ns),
			OpF64ConvertI64S, OpF64Const, float64(-1), OpCall, uint32(0),
			OpF64Const, float64(1e9), OpF64Mul, OpF64Nearest,
			OpF64Const, float64(-1<<63), OpF64Const, float64(1<<63),
			OpCall, uint32(1), OpI64TruncSatF64S),
		Entry("a rate in a larger unit to a larger time span",
			in(types.I64(), khz), in(types.I64(), ms),
			OpF64ConvertI64S, OpF64Const, float64(-1), OpCall, uint32(0),
			OpF64Const, float64(1), OpF64Mul, OpF64Nearest,
			OpF64Const, float64(-1<<63), OpF64Const, float64(1<<63),
			OpCall, uint32(1), OpI64TruncSatF64S),
		Entry("a float rate to an integer time span",
			in(types.F64(), hz), in(types.I64(), ns),
			OpF64Const, float64(-1), OpCall, uint32(0),
			OpF64Const, float64(1e9), OpF64Mul, OpF64Nearest,
			OpF64Const, float64(-1<<63), OpF64Const, float64(1<<63),
			OpCall, uint32(1), OpI64TruncSatF64S),
		Entry("a rate to a float time span", in(types.F64(), hz), in(types.F64(), s),
			OpF64Const, float64(-1), OpCall, uint32(0),
			OpF64Const, float64(1), OpF64Mul),
		Entry("a 32-bit float rate to a 32-bit float time span",
			in(types.F32(), hz), in(types.F32(), s),
			OpF64PromoteF32, OpF64Const, float64(-1), OpCall, uint32(0),
			OpF64Const, float64(1), OpF64Mul, OpF32DemoteF64),
		Entry("a time span to a rate keeps the number",
			in(types.I32(), s), in(types.I64(), hz), OpI64ExtendI32S),
		Entry("a series by a whole factor",
			types.Series(in(types.I64(), s)), types.Series(in(types.I64(), ms)),
			OpF64Const, float64(1000), OpCall, uint32(0)),
		Entry("a series to the same unit",
			types.Series(in(types.I64(), s)), types.Series(in(types.I64(), s))),
		Entry("a narrow series by a divisor that its type cannot hold",
			types.Series(in(types.I8(), ms)), types.Series(in(types.I8(), s)),
			OpF64Const, float64(0.001), OpCall, uint32(0)),
		Entry("a 32-bit series by a factor that does not fit",
			types.Series(in(types.I32(), h)), types.Series(in(types.I32(), ns)),
			OpI32Const, int32(int64(3600e9)%(1<<32)), OpCall, uint32(0)),
		Entry("a 32-bit series by a divisor that does not fit",
			types.Series(in(types.I32(), ns)), types.Series(in(types.I32(), h)),
			OpF64Const, types.UnitFactor(ns, h), OpCall, uint32(0)),
	)
})

var _ = Describe("CompileWrite", func() {
	seconds := types.Series(
		types.WithUnit(types.I64(), MustBeOK(units.Resolve("s"))),
	)
	millis := types.Series(
		types.WithUnit(types.I64(), MustBeOK(units.Resolve("ms"))),
	)
	DescribeTable("should give a lone series literal the type of the target",
		func(bCtx SpecContext, source string, target, expected types.Type) {
			ctx := NewContext(bCtx)
			expr := MustSucceed(parser.ParseExpression(source))
			if lit := parser.GetLiteral(
				expr,
			); lit != nil &&
				lit.SeriesLiteral() != nil {
				ctx.TypeMap[lit.SeriesLiteral()] = seconds
			}
			Expect(expression.CompileWrite(ctx.Child(expr), target)).To(Equal(expected))
		},
		Entry("a series literal", "[1s, 2s]", millis, millis),
		Entry("a series literal for a scalar", "[1s, 2s]", types.I64(), seconds),
		Entry("a scalar literal", "42", millis, types.I64()),
	)

	It("should add a number to a series in the unit of the series", func(
		bCtx SpecContext,
	) {
		_, t := compileWithAnalyzerAndHint(bCtx, "[1s, 2s] + 500", millis, nil)
		Expect(t.Elem.Unit.Name).To(Equal("s"))
	})
})
