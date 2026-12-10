// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package op

import "github.com/synnaxlabs/x/telem/op"

var (
	logicalOps = map[string]op.Binary{
		orSymbolName:  op.Or,
		andSymbolName: op.And,
	}
	unaryOps = map[string]op.Unary{notSymbolName: op.Not}
	typedOps = map[string]op.Numeric[op.Binary]{
		geSymbolName: {
			F64: op.GreaterThanOrEqualF64,
			F32: op.GreaterThanOrEqualF32,
			I64: op.GreaterThanOrEqualI64,
			I32: op.GreaterThanOrEqualI32,
			I16: op.GreaterThanOrEqualI16,
			I8:  op.GreaterThanOrEqualI8,
			U64: op.GreaterThanOrEqualU64,
			U32: op.GreaterThanOrEqualU32,
			U16: op.GreaterThanOrEqualU16,
			U8:  op.GreaterThanOrEqualU8,
		},
		gtSymbolName: {
			F64: op.GreaterThanF64,
			F32: op.GreaterThanF32,
			I64: op.GreaterThanI64,
			I32: op.GreaterThanI32,
			I16: op.GreaterThanI16,
			I8:  op.GreaterThanI8,
			U64: op.GreaterThanU64,
			U32: op.GreaterThanU32,
			U16: op.GreaterThanU16,
			U8:  op.GreaterThanU8,
		},
		leSymbolName: {
			F64: op.LessThanOrEqualF64,
			F32: op.LessThanOrEqualF32,
			I64: op.LessThanOrEqualI64,
			I32: op.LessThanOrEqualI32,
			I16: op.LessThanOrEqualI16,
			I8:  op.LessThanOrEqualI8,
			U64: op.LessThanOrEqualU64,
			U32: op.LessThanOrEqualU32,
			U16: op.LessThanOrEqualU16,
			U8:  op.LessThanOrEqualU8,
		},
		ltSymbolName: {
			F64: op.LessThanF64,
			F32: op.LessThanF32,
			I64: op.LessThanI64,
			I32: op.LessThanI32,
			I16: op.LessThanI16,
			I8:  op.LessThanI8,
			U64: op.LessThanU64,
			U32: op.LessThanU32,
			U16: op.LessThanU16,
			U8:  op.LessThanU8,
		},
		eqSymbolName: {
			F64: op.EqualF64,
			F32: op.EqualF32,
			I64: op.EqualI64,
			I32: op.EqualI32,
			I16: op.EqualI16,
			I8:  op.EqualI8,
			U64: op.EqualU64,
			U32: op.EqualU32,
			U16: op.EqualU16,
			U8:  op.EqualU8,
		},
		neSymbolName: {
			F64: op.NotEqualF64,
			F32: op.NotEqualF32,
			I64: op.NotEqualI64,
			I32: op.NotEqualI32,
			I16: op.NotEqualI16,
			I8:  op.NotEqualI8,
			U64: op.NotEqualU64,
			U32: op.NotEqualU32,
			U16: op.NotEqualU16,
			U8:  op.NotEqualU8,
		},
	}
)
