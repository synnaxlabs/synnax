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
	"math"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

// floatCheck tests |x| against +Inf with op. Each op is false for NaN, so a check that
// must pass for NaN negates a comparison that passes for all other values.
type floatCheck struct {
	op      string
	negated bool
}

// floatChecks compile inline, so they need no host function in either runtime.
var floatChecks = map[string]floatCheck{
	"math.is_nan":      {op: "<=", negated: true},
	"math.is_infinite": {op: "=="},
	"math.is_finite":   {op: "<"},
}

func emitFloatCheck[T antlr.ParserRuleContext](
	ctx context.Context[T],
	check floatCheck,
	t types.Type,
) (types.Type, error) {
	switch t.Kind {
	case types.KindF32:
		ctx.Writer.WriteOpcode(wasm.OpF32Abs)
		ctx.Writer.WriteF32Const(float32(math.Inf(1)))
	case types.KindF64:
		ctx.Writer.WriteOpcode(wasm.OpF64Abs)
		ctx.Writer.WriteF64Const(math.Inf(1))
	case types.KindInvalid, types.KindU8, types.KindU16, types.KindU32, types.KindU64,
		types.KindI8, types.KindI16, types.KindI32, types.KindI64, types.KindString,
		types.KindChan, types.KindSeries, types.KindVariable, types.KindNumericConstant,
		types.KindIntegerConstant, types.KindFloatConstant,
		types.KindExactIntegerFloatConstant, types.KindFunction, types.KindSequence,
		types.KindStage, types.KindVarRef, types.KindBool, types.KindStruct:
		fallthrough
	default:
		return types.Type{}, errors.Newf(
			"float check requires an f32 or f64, got %s",
			t,
		)
	}
	if err := ctx.Writer.WriteBinaryOpInferred(check.op, t); err != nil {
		return types.Type{}, err
	}
	if check.negated {
		ctx.Writer.WriteI32Eqz()
	}
	return types.Bool(), nil
}

// compileFloatConstant emits sym as the float type inferred for this reference. Its
// value stays out of IR nodes because NaN and infinity have no JSON form.
func compileFloatConstant[T antlr.ParserRuleContext](
	ctx context.Context[T],
	sym *symbol.Symbol,
) (types.Type, error) {
	value, ok := sym.DefaultValue.(float64)
	if !ok {
		return types.Type{}, errors.Newf("constant %s has no float value", sym.Name)
	}
	t := ctx.Hint.UnwrapChan()
	if !t.IsFloat() {
		t = ctx.TypeMap[ctx.AST]
	}
	if !t.IsFloat() {
		t = types.F64()
	}
	t.Unit = nil
	if t.Kind == types.KindF32 {
		ctx.Writer.WriteF32Const(float32(value))
	} else {
		ctx.Writer.WriteF64Const(value)
	}
	return t, nil
}
