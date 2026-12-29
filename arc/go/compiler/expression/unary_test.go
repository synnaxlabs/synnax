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
	. "github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("Unary Operations", func() {
	DescribeTable("should compile unary expressions correctly",
		expectExpression,

		// Unary Minus - Integer negation
		Entry(
			"i32 negation",
			"-i32(10)",
			types.I32(),
			OpI32Const,
			int32(10),
			OpI32Const,
			int32(-1),
			OpI32Mul,
		),

		Entry(
			"i64 negation",
			"-100",
			types.I64(),
			OpI64Const,
			int64(-100),
		),

		Entry(
			"u32 negation",
			"-u32(5)",
			types.U32(),
			OpI32Const,
			int32(5),
			OpI32Const,
			int32(-1),
			OpI32Mul,
		),

		// Unary Minus - Float negation
		Entry(
			"f32 negation",
			"-f32(3.14)",
			types.F32(),
			OpF32Const,
			float32(3.14),
			OpF32Neg,
		),

		Entry(
			"f64 negation",
			"-2.5",
			types.F64(),
			OpF64Const,
			float64(-2.5),
		),

		// Unary Minus - Complex negation
		Entry(
			"double negation",
			"--i32(42)",
			types.I32(),
			OpI32Const,
			int32(42),
			OpI32Const,
			int32(-1),
			OpI32Mul,
			OpI32Const,
			int32(-1),
			OpI32Mul,
		),

		Entry(
			"negation in expression",
			"i32(10) + -i32(5)",
			types.I32(),
			OpI32Const,
			int32(10),
			OpI32Const,
			int32(5),
			OpI32Const,
			int32(-1),
			OpI32Mul,
			OpI32Add,
		),

		Entry(
			"negated parenthesized expression",
			"-(i32(10) + i32(5))",
			types.I32(),
			OpI32Const,
			int32(10),
			OpI32Const,
			int32(5),
			OpI32Add,
			OpI32Const,
			int32(-1),
			OpI32Mul,
		),

		// Logical NOT - Boolean negation
		Entry(
			"NOT of comparison",
			"not (i32(5) > i32(3))",
			types.Bool(),
			OpI32Const,
			int32(5),
			OpI32Const,
			int32(3),
			OpI32GtS,
			OpI32Eqz,
		),

		Entry(
			"NOT of equality",
			"not (i32(10) == i32(10))",
			types.Bool(),
			OpI32Const,
			int32(10),
			OpI32Const,
			int32(10),
			OpI32Eq,
			OpI32Eqz,
		),

		Entry(
			"double NOT",
			"not not (i32(5) < i32(10))",
			types.Bool(),
			OpI32Const,
			int32(5),
			OpI32Const,
			int32(10),
			OpI32LtS,
			OpI32Eqz,
			OpI32Eqz,
		),

		// NOT with other operations
		Entry(
			"NOT with arithmetic comparison",
			"not ((i32(2) + i32(3)) > i32(4))",
			types.Bool(),
			OpI32Const,
			int32(2),
			OpI32Const,
			int32(3),
			OpI32Add,
			OpI32Const,
			int32(4),
			OpI32GtS,
			OpI32Eqz,
		),

		// Mixed Unary Operations
		Entry(
			"negation and NOT in same expression",
			"not (-i32(5) < i32(0))",
			types.Bool(),
			OpI32Const,
			int32(5),
			OpI32Const,
			int32(-1),
			OpI32Mul,
			OpI32Const,
			int32(0),
			OpI32LtS,
			OpI32Eqz,
		),

		Entry(
			"operator precedence with unary",
			"-i32(2) * i32(3)",
			types.I32(),
			OpI32Const,
			int32(2),
			OpI32Const,
			int32(-1),
			OpI32Mul,
			OpI32Const,
			int32(3),
			OpI32Mul,
		),
	)

	DescribeTable("should compile series unary expressions",
		expectSeriesExpression,
		Entry("not bool series", "not a",
			[]symbol.Symbol{seriesSymbol("a", types.Bool(), 0)},
			types.Series(types.Bool()),
			OpLocalGet, 0, OpCall, uint32(0),
		),

		Entry("negate signed series", "-a",
			[]symbol.Symbol{seriesSymbol("a", types.I32(), 0)},
			types.Series(types.I32()),
			OpLocalGet, 0, OpCall, uint32(0),
		),

		Entry("negate unsigned series", "-a",
			[]symbol.Symbol{seriesSymbol("a", types.U8(), 0)},
			types.Series(types.U8()),
			OpLocalGet, 0, OpCall, uint32(0),
		),
	)

	DescribeTable(
		"should reject invalid unary operands",
		expectCompileError,
		Entry(
			"logical NOT on a non-bool series",
			"not s",
			"logical NOT on series requires a bool element type, got i64",
		),
	)
})
