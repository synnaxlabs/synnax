// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolve

import (
	"context"

	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

// EmitFixedImportCall looks up the host import's type signature in scope
// and emits a call with that exact signature. Use for monomorphic host
// functions whose signatures the compiler does not want to redeclare
// inline (e.g., string.from_i32 dispatched from EmitNumericToString).
func (r *Resolver) EmitFixedImportCall(
	ctx context.Context,
	w *wasm.Writer,
	writerID int,
	scope *symbol.Symbol,
	module, name string,
) error {
	if scope == nil {
		return errors.Newf("cannot resolve %s.%s: no scope", module, name)
	}
	modSym, err := scope.Resolve(ctx, module, symbol.IncludeInternal)
	if err != nil {
		return errors.Wrapf(err, "resolve module %s", module)
	}
	sym, err := modSym.Resolve(ctx, name, symbol.IncludeInternal)
	if err != nil {
		return errors.Wrapf(err, "resolve %s.%s", module, name)
	}
	if sym.Type.Kind != types.KindFunction {
		return errors.Newf("symbol %s.%s is not a function", module, name)
	}
	r.EmitCall(w, writerID, sym, sym.Type)
	return nil
}

// EmitChannelRead emits a call to channels.read for the given channel type. The host
// function is polymorphic over the element type; the emitted import name carries a
// per-type suffix (channels.read_f64, ...). A read of a chan series T calls
// channels.read_series, whose suffix derives from T.
func (r *Resolver) EmitChannelRead(w *wasm.Writer, wID int, chanType types.Type) {
	elemType := chanType.UnwrapChan()
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: elemType}},
	})
	name, suffix := channelFunction("read", elemType)
	r.emitImportCallWithSuffix(w, wID, "channels", name, ct, suffix)
}

// EmitChannelWrite emits a call to channels.write for the given element type. The host
// function is polymorphic; suffix derives from elemType. A write of a series calls
// channels.write_series, whose suffix derives from the type of its samples.
func (r *Resolver) EmitChannelWrite(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{{Type: types.I32()}, {Type: elemType}},
	})
	name, suffix := channelFunction("write", elemType)
	r.emitImportCallWithSuffix(w, wID, "channels", name, ct, suffix)
}

// channelFunction returns the name and the suffix of the host function that does op,
// read or write, on a channel whose reads give a t.
func channelFunction(op string, t types.Type) (name, suffix string) {
	if t.Kind == types.KindSeries {
		return op + "_series", suffixForType(t.Unwrap())
	}
	return op, suffixForType(t)
}

// EmitStateLoad emits a call to stateful.load for the given type. The host
// function is polymorphic; suffix derives from t.
func (r *Resolver) EmitStateLoad(w *wasm.Writer, wID int, t types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: t}},
		Outputs: types.Params{{Type: t}},
	})
	r.emitImportCallWithSuffix(w, wID, "stateful", "load", ct, suffixForType(t))
}

// EmitStateStore emits a call to stateful.store for the given type. The
// host function is polymorphic; suffix derives from t.
func (r *Resolver) EmitStateStore(w *wasm.Writer, wID int, t types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{{Type: types.I32()}, {Type: t}},
	})
	r.emitImportCallWithSuffix(w, wID, "stateful", "store", ct, suffixForType(t))
}

// EmitStateLoadSeries emits a call to stateful.load_series. The elemType
// is used to derive the type suffix (e.g., "f64") even though the WASM
// params are all i32.
func (r *Resolver) EmitStateLoadSeries(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"stateful",
		"load_series",
		ct,
		suffixForType(elemType),
	)
}

// EmitStateStoreSeries emits a call to stateful.store_series. The
// elemType is used to derive the type suffix.
func (r *Resolver) EmitStateStoreSeries(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{{Type: types.I32()}, {Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"stateful",
		"store_series",
		ct,
		suffixForType(elemType),
	)
}

// EmitStateSetSeriesElement emits a call to stateful.set_series_element, which sets an
// element of a series handle and of the stateful series it was loaded from.
func (r *Resolver) EmitStateSetSeriesElement(
	w *wasm.Writer,
	wID int,
	elemType types.Type,
) {
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{
			{Type: types.I32()},
			{Type: types.I32()},
			{Type: types.I32()},
			{Type: elemType},
		},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"stateful",
		"set_series_element",
		ct,
		suffixForType(elemType),
	)
}

var opToArithName = map[string]string{
	"+": "add",
	"-": "sub",
	"*": "mul",
	"/": "div",
	"%": "mod",
}

// EmitSeriesArithmetic emits a call to a series arithmetic function.
// If isScalar is true, emits series_element_<op>; otherwise series_series_<op>.
func (r *Resolver) EmitSeriesArithmetic(
	w *wasm.Writer,
	wID int,
	op string,
	elemType types.Type,
	isScalar bool,
) error {
	name, ok := opToArithName[op]
	if !ok {
		return errors.Newf("unknown arithmetic operator: %s", op)
	}
	if isScalar {
		ct := types.Function(types.FunctionProperties{
			Inputs:  types.Params{{Type: types.I32()}, {Type: elemType}},
			Outputs: types.Params{{Type: types.I32()}},
		})
		r.emitImportCallWithSuffix(
			w,
			wID,
			"series",
			"element_"+name,
			ct,
			suffixForType(elemType),
		)
		return nil
	}
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"series",
		"series_"+name,
		ct,
		suffixForType(elemType),
	)
	return nil
}

// EmitSeriesReverseArithmetic emits a call to a reverse series arithmetic function
// (scalar op series).
func (r *Resolver) EmitSeriesReverseArithmetic(
	w *wasm.Writer,
	wID int,
	op string,
	elemType types.Type,
) error {
	name, ok := opToArithName[op]
	if !ok {
		return errors.Newf("unknown arithmetic operator: %s", op)
	}
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: elemType}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"series",
		"element_r"+name,
		ct,
		suffixForType(elemType),
	)
	return nil
}

// EmitSeriesScale emits a call to series.scale, which multiplies each element of an
// integer series by an f64 factor that is not whole and truncates it toward zero.
func (r *Resolver) EmitSeriesScale(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.F64()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(w, wID, "series", "scale", ct, suffixForType(elemType))
}

var opToCompareName = map[string]string{
	">":  "gt",
	"<":  "lt",
	">=": "ge",
	"<=": "le",
	"==": "eq",
	"!=": "ne",
}

// EmitSeriesComparison emits a call to a series comparison function. If isScalar is
// true, the right operand is a scalar of elemType; otherwise it is a series.
func (r *Resolver) EmitSeriesComparison(
	w *wasm.Writer,
	wID int,
	op string,
	elemType types.Type,
	isScalar bool,
) error {
	name, ok := opToCompareName[op]
	if !ok {
		return errors.Newf("unknown comparison operator: %s", op)
	}
	if !isScalar {
		r.emitSeriesBinary(w, wID, "compare_"+name, elemType)
		return nil
	}
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: elemType}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"series",
		"compare_"+name+"_scalar",
		ct,
		suffixForType(elemType),
	)
	return nil
}

// emitSeriesBinary emits a call to a series host function taking two series
// handles and returning a series handle.
func (r *Resolver) emitSeriesBinary(
	w *wasm.Writer,
	wID int,
	name string,
	elemType types.Type,
) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(w, wID, "series", name, ct, suffixForType(elemType))
}

// EmitSeriesCreateEmpty emits a call to series.create_empty for the given element type.
func (r *Resolver) EmitSeriesCreateEmpty(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"series",
		"create_empty",
		ct,
		suffixForType(elemType),
	)
}

// EmitSeriesSetElement emits a call to series.set_element for the given element type.
func (r *Resolver) EmitSeriesSetElement(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{
			{Type: types.I32()},
			{Type: types.I32()},
			{Type: elemType},
		},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w,
		wID,
		"series",
		"set_element",
		ct,
		suffixForType(elemType),
	)
}

// EmitSeriesIndex emits a call to series.index for the given element type.
func (r *Resolver) EmitSeriesIndex(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: elemType}},
	})
	r.emitImportCallWithSuffix(w, wID, "series", "index", ct, suffixForType(elemType))
}

// EmitSeriesNegate emits a call to series.negate for the given element type.
func (r *Resolver) EmitSeriesNegate(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(w, wID, "series", "negate", ct, suffixForType(elemType))
}

// EmitSeriesLogical emits a call to a series logical operation. A scalar
// right operand broadcasts against every element.
func (r *Resolver) EmitSeriesLogical(
	w *wasm.Writer,
	wID int,
	op string,
	isScalar bool,
) error {
	if op != "and" && op != "or" {
		return errors.Newf("unknown logical operator: %s", op)
	}
	if isScalar {
		op += "_scalar"
	}
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.EmitImportCall(w, wID, "series", op, ct)
	return nil
}

// EmitSeriesNot emits a call to series.not.
func (r *Resolver) EmitSeriesNot(w *wasm.Writer, wID int) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.EmitImportCall(w, wID, "series", "not", ct)
}

// EmitSeriesLen emits a call to series.len.
func (r *Resolver) EmitSeriesLen(w *wasm.Writer, wID int) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: types.I64()}},
	})
	r.EmitImportCall(w, wID, "series", "len", ct)
}

// IndexFromName returns the name of the module function that narrows a 64-bit series
// index of type t to i32.
func IndexFromName(t types.Type) string {
	if t.Kind == types.KindU64 {
		return "$index_from_u64"
	}
	return "$index_from_i64"
}

func indexFromType(t types.Type) types.Type {
	return types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: t}},
		Outputs: types.Params{{Type: types.I32()}},
	})
}

// EmitIndexFrom emits a call to the module function that narrows a 64-bit series index
// of type t to i32.
func (r *Resolver) EmitIndexFrom(w *wasm.Writer, wID int, t types.Type) {
	r.EmitLocalCall(w, wID, IndexFromName(t), indexFromType(t))
}

// AbsName returns the name of the module function for the absolute value of type t.
func AbsName(t types.Type) string {
	if t.Is64Bit() {
		return "$abs_i64"
	}
	return "$abs_i32"
}

// EmitAbs emits a call to the module function for the absolute value of type t.
func (r *Resolver) EmitAbs(w *wasm.Writer, wID int, t types.Type) {
	r.EmitLocalCall(w, wID, AbsName(t), types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: t}},
		Outputs: types.Params{{Type: t}},
	}))
}

// EmitSeriesIndexFrom emits a call to the host function that traps for a 64-bit index
// of type t that does not fit in an i32.
func (r *Resolver) EmitSeriesIndexFrom(w *wasm.Writer, wID int, t types.Type) {
	name := "index_from_i64"
	if t.Kind == types.KindU64 {
		name = "index_from_u64"
	}
	r.EmitImportCall(w, wID, "series", name, indexFromType(t))
}

// EmitSeriesSlice emits a call to series.slice.
func (r *Resolver) EmitSeriesSlice(w *wasm.Writer, wID int) {
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{
			{Type: types.I32()},
			{Type: types.I32()},
			{Type: types.I32()},
		},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.EmitImportCall(w, wID, "series", "slice", ct)
}

// EmitStringFromLiteral emits a call to string.from_literal.
func (r *Resolver) EmitStringFromLiteral(w *wasm.Writer, wID int) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.EmitImportCall(w, wID, "strings", "from_literal", ct)
}

// EmitStringConcat emits a call to string.concat.
func (r *Resolver) EmitStringConcat(w *wasm.Writer, wID int) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.EmitImportCall(w, wID, "strings", "concat", ct)
}

// EmitStringEqual emits a call to string.equal.
func (r *Resolver) EmitStringEqual(w *wasm.Writer, wID int) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.EmitImportCall(w, wID, "strings", "equal", ct)
}

// EmitStringLen emits a call to string.len.
func (r *Resolver) EmitStringLen(w *wasm.Writer, wID int) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: types.I64()}},
	})
	r.EmitImportCall(w, wID, "strings", "len", ct)
}

// EmitNumericToString emits a call to the string.from_* host fn matching
// the source numeric type. Shared by the str() typecast and f-strings.
// The scope is consulted to look up the host function's signature.
func (r *Resolver) EmitNumericToString(
	ctx context.Context,
	w *wasm.Writer,
	wID int,
	scope *symbol.Symbol,
	from types.Type,
) error {
	suffix, err := numericSuffix(from)
	if err != nil {
		return err
	}
	return r.EmitFixedImportCall(ctx, w, wID, scope, "strings", "from_"+suffix)
}

// EmitNumericFormat emits a call to string.format_<suffix> for the given
// source numeric type. Used by backtick f-strings with format specs.
func (r *Resolver) EmitNumericFormat(
	ctx context.Context,
	w *wasm.Writer,
	wID int,
	scope *symbol.Symbol,
	from types.Type,
) error {
	suffix, err := numericSuffix(from)
	if err != nil {
		return err
	}
	return r.EmitFixedImportCall(ctx, w, wID, scope, "strings", "format_"+suffix)
}

// EmitStringFormat emits a call to string.format_str. Used by backtick
// f-strings to apply a format spec to an already-string value.
func (r *Resolver) EmitStringFormat(
	ctx context.Context,
	w *wasm.Writer,
	wID int,
	scope *symbol.Symbol,
) error {
	return r.EmitFixedImportCall(ctx, w, wID, scope, "strings", "format_str")
}

func numericSuffix(t types.Type) (string, error) {
	switch t.Kind {
	case types.KindI8, types.KindI16, types.KindI32:
		return "i32", nil
	case types.KindU8, types.KindU16, types.KindU32:
		return "u32", nil
	case types.KindI64, types.KindIntegerConstant:
		return "i64", nil
	case types.KindU64:
		return "u64", nil
	case types.KindF32:
		return "f32", nil
	case types.KindF64,
		types.KindFloatConstant, types.KindNumericConstant,
		types.KindExactIntegerFloatConstant:
		return "f64", nil
	case types.KindInvalid, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindFunction, types.KindSequence, types.KindStage,
		types.KindVarRef, types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + t.Kind.String())
	}
	return "", errors.Newf("cannot convert %s to str", t)
}

// EmitArithmetic emits the arithmetic operator op for two scalars of type t.
func (r *Resolver) EmitArithmetic(
	w *wasm.Writer,
	wID int,
	op string,
	t types.Type,
) error {
	if op != "%" || !t.IsFloat() {
		return w.WriteArithmetic(op, t)
	}
	// WASM has no float remainder.
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: t}, {Type: t}},
		Outputs: types.Params{{Type: t}},
	})
	r.emitImportCallWithSuffix(w, wID, "math", "mod", ct, suffixForType(t))
	return nil
}

// EmitMathPow emits a call to math.pow for the given type. The host
// function is polymorphic; suffix derives from t.
func (r *Resolver) EmitMathPow(w *wasm.Writer, wID int, t types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: t}, {Type: t}},
		Outputs: types.Params{{Type: t}},
	})
	r.emitImportCallWithSuffix(w, wID, "math", "pow", ct, suffixForType(t))
}
