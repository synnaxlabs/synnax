// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

const absName = "math.abs"

// emitAbs replaces the value of type t on the stack with its absolute value. It
// compiles inline, so it needs no host function in either runtime.
func emitAbs[T antlr.ParserRuleContext](
	ctx context.Context[T],
	t types.Type,
) (types.Type, error) {
	switch t.Kind {
	case types.KindF32:
		ctx.Writer.WriteOpcode(wasm.OpF32Abs)
	case types.KindF64:
		ctx.Writer.WriteOpcode(wasm.OpF64Abs)
	case types.KindI8, types.KindI16, types.KindI32, types.KindI64:
		ctx.Resolver.EmitAbs(ctx.Writer, ctx.WriterID, t)
		ctx.Writer.WriteNarrow(t)
	case types.KindU8, types.KindU16, types.KindU32, types.KindU64:
	case types.KindInvalid, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindNumericConstant, types.KindIntegerConstant,
		types.KindFloatConstant, types.KindExactIntegerFloatConstant,
		types.KindFunction, types.KindSequence, types.KindStage, types.KindVarRef,
		types.KindBool:
		fallthrough
	default:
		return types.Type{}, errors.Newf("math.abs requires a number, got %s", t)
	}
	return t, nil
}
