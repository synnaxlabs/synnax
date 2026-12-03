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
	. "github.com/synnaxlabs/arc/compiler/testutil"
	. "github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("math.abs", func() {
	channel := func(name string, t types.Type, id int) symbol.Symbol {
		return symbol.Symbol{
			Name: name, Kind: symbol.KindChannel, Type: types.Chan(t), ID: id,
		}
	}
	channels := []symbol.Symbol{
		channel("a", types.F32(), 1),
		channel("b", types.F64(), 2),
		channel("c", types.I8(), 3),
		channel("d", types.I32(), 4),
		channel("e", types.I64(), 5),
		channel("f", types.U8(), 6),
	}

	DescribeTable("Should emit the absolute value without a host call",
		func(ctx SpecContext, source string, t types.Type, expected ...any) {
			bytecode, exprType := compileWithAnalyzer(ctx, source, channels)
			Expect(exprType).To(Equal(t))
			Expect(bytecode).To(MatchOpcodes(expected...))
		},
		Entry("f32", "math.abs(a)", types.F32(),
			OpI32Const, int32(1), OpCall, uint32(0), OpF32Abs),
		Entry("f64", "math.abs(b)", types.F64(),
			OpI32Const, int32(2), OpCall, uint32(0), OpF64Abs),
		Entry("i8", "math.abs(c)", types.I8(),
			OpI32Const, int32(3), OpCall, uint32(0), OpCall, uint32(3),
			OpI32Const, int32(24), OpI32Shl, OpI32Const, int32(24), OpI32ShrS),
		Entry("i32", "math.abs(d)", types.I32(),
			OpI32Const, int32(4), OpCall, uint32(0), OpCall, uint32(3)),
		Entry("i64", "math.abs(e)", types.I64(),
			OpI32Const, int32(5), OpCall, uint32(0), OpCall, uint32(4)),
		Entry("u8", "math.abs(f)", types.U8(),
			OpI32Const, int32(6), OpCall, uint32(0)),
	)
})
