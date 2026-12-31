// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package op

import "github.com/synnaxlabs/x/telem"

// Numeric holds one operation for each numeric data type.
type Numeric[F any] struct {
	F64, F32, I64, I32, I16, I8, U64, U32, U16, U8 F
}

// For returns the operation for the data type dt. A timestamp uses the int64 operation.
// ok is false when dt is not numeric.
func (n Numeric[F]) For(dt telem.DataType) (f F, ok bool) {
	switch dt {
	case telem.Float64T:
		return n.F64, true
	case telem.Float32T:
		return n.F32, true
	case telem.Int64T, telem.TimestampT:
		return n.I64, true
	case telem.Int32T:
		return n.I32, true
	case telem.Int16T:
		return n.I16, true
	case telem.Int8T:
		return n.I8, true
	case telem.Uint64T:
		return n.U64, true
	case telem.Uint32T:
		return n.U32, true
	case telem.Uint16T:
		return n.U16, true
	case telem.Uint8T:
		return n.U8, true
	case telem.UUIDT, telem.StringT, telem.BytesT, telem.JSONT, telem.BooleanT,
		telem.VideoT:
		fallthrough
	default:
		return f, false
	}
}
