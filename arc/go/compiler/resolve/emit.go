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

// EmitChannelRead emits a call to channels.read for the given channel type.
// The host function is polymorphic over the element type; the emitted
// import name carries a per-type suffix (channels.read_f64, ...).
func (r *Resolver) EmitChannelRead(w *wasm.Writer, wID int, chanType types.Type) {
	elemType := chanType.UnwrapChan()
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: elemType}},
	})
	r.emitImportCallWithSuffix(w, wID, "channels", "read", ct, suffixForType(elemType))
}

// EmitChannelWrite emits a call to channels.write for the given element
// type. The host function is polymorphic; suffix derives from elemType.
func (r *Resolver) EmitChannelWrite(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{{Type: types.I32()}, {Type: elemType}},
	})
	r.emitImportCallWithSuffix(w, wID, "channels", "write", ct, suffixForType(elemType))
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

// EmitSeriesConvert emits a call to series.convert, which multiplies each element of an
// integer series by an f64 factor above 1. An element that does not fit stops at the
// bounds of its type.
func (r *Resolver) EmitSeriesConvert(w *wasm.Writer, wID int, elemType types.Type) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}, {Type: types.F64()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(
		w, wID, "series", "convert", ct, suffixForType(elemType),
	)
}

// EmitUnitOverflow emits a call to series.unit_overflow, which reports a unit
// conversion that stopped at the bounds of its type.
func (r *Resolver) EmitUnitOverflow(w *wasm.Writer, wID int) {
	r.EmitImportCall(
		w, wID, "series", "unit_overflow", types.Function(types.FunctionProperties{}),
	)
}

// EmitSeriesOrder emits a call that orders each element of an integer series against
// the right operand, a series or a scalar of elemType. It gives an i8 series of -1, 0,
// or 1. Each side has an f64 factor that converts it to a common unit.
func (r *Resolver) EmitSeriesOrder(
	w *wasm.Writer,
	wID int,
	elemType types.Type,
	isScalar bool,
) {
	name, right := "order", types.I32()
	if isScalar {
		name, right = "order_scalar", elemType
	}
	ct := types.Function(types.FunctionProperties{
		Inputs: types.Params{
			{
				Type: types.I32(),
			},
			{Type: right},
			{Type: types.F64()},
			{Type: types.F64()},
		},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(w, wID, "series", name, ct, suffixForType(elemType))
}

// SeriesOperands says which operands of a series operator are series.
type SeriesOperands uint8

const (
	// SeriesBoth is a series and a series.
	SeriesBoth SeriesOperands = iota
	// SeriesLeft is a series and a scalar.
	SeriesLeft
	// SeriesRight is a scalar and a series.
	SeriesRight
)

// EmitSeriesCalculation emits a call that calculates +, -, or * with integers of
// elemType in two units. A scalar operand is an i64. Each side has an f64 factor that
// converts it to a common unit. A result that does not fit stops at the bounds of
// elemType.
func (r *Resolver) EmitSeriesCalculation(
	w *wasm.Writer,
	wID int,
	op string,
	elemType types.Type,
	operands SeriesOperands,
) error {
	name, ok := opToArithName[op]
	if !ok || op == "/" || op == "%" {
		return errors.Newf("no calculation with two units for the operator %s", op)
	}
	var (
		prefix      string
		left, right types.Type
	)
	switch operands {
	case SeriesLeft:
		prefix, left, right = "unit_element_", types.I32(), types.I64()
	case SeriesRight:
		prefix, left, right = "unit_element_r", types.I64(), types.I32()
	case SeriesBoth:
		fallthrough
	default:
		prefix, left, right = "unit_series_", types.I32(), types.I32()
	}
	r.emitImportCallWithSuffix(
		w,
		wID,
		"series",
		prefix+name,
		types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Type: left}, {Type: right}, {Type: types.F64()}, {Type: types.F64()},
			},
			Outputs: types.Params{{Type: types.I32()}},
		}),
		suffixForType(elemType),
	)
	return nil
}

// EmitSeriesWiden emits a call that converts a series of elemType, an integer of 32
// bits or less, to an i64 series.
func (r *Resolver) EmitSeriesWiden(w *wasm.Writer, wID int, elemType types.Type) {
	r.emitSeriesUnary(w, wID, "widen", elemType)
}

// EmitSeriesNarrow emits a call that converts an i64 series to a series of elemType,
// an integer of 32 bits or less. An element that does not fit wraps.
func (r *Resolver) EmitSeriesNarrow(w *wasm.Writer, wID int, elemType types.Type) {
	r.emitSeriesUnary(w, wID, "narrow", elemType)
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
	r.emitSeriesUnary(w, wID, "negate", elemType)
}

// emitSeriesUnary emits a call to a series host function that takes one series handle
// and returns a series handle.
func (r *Resolver) emitSeriesUnary(
	w *wasm.Writer,
	wID int,
	name string,
	elemType types.Type,
) {
	ct := types.Function(types.FunctionProperties{
		Inputs:  types.Params{{Type: types.I32()}},
		Outputs: types.Params{{Type: types.I32()}},
	})
	r.emitImportCallWithSuffix(w, wID, "series", name, ct, suffixForType(elemType))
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

// BoundName returns the name of the module function that stops a unit conversion at the
// bounds of its type. t is i64 or u64 for a whole factor, and f64 for another one.
func BoundName(t types.Type) string { return "$bound_" + t.String() }

// BoundInputs returns the inputs of the module function BoundName(t). For an integer
// they are the value, the factor, the smallest and the largest value that the factor
// can multiply, and the bounds of the result. For a float they are the value after the
// factor, and the range that it can have as [first, past).
func BoundInputs(t types.Type) types.Params {
	if t.IsFloat() {
		return types.Params{{Type: t}, {Type: t}, {Type: t}}
	}
	return types.Params{
		{Type: t}, {Type: t}, {Type: t}, {Type: t}, {Type: t}, {Type: t},
	}
}

// EmitBound emits a call to the module function BoundName(t).
func (r *Resolver) EmitBound(w *wasm.Writer, wID int, t types.Type) {
	r.EmitLocalCall(w, wID, BoundName(t), types.Function(types.FunctionProperties{
		Inputs:  BoundInputs(t),
		Outputs: types.Params{{Type: t}},
	}))
}

// Order identifies a module function that orders two 64-bit integers in two units of
// one dimension.
type Order struct {
	// Type is the type of the two integers.
	Type types.Type
	// Whole is true when a whole factor converts the larger unit to the smaller one.
	Whole bool
	// LargerRight is true when the right integer is the one in the larger unit.
	LargerRight bool
}

// Orders returns each order function that a module can hold.
func Orders() []Order {
	orders := make([]Order, 0, 8)
	for _, t := range []types.Type{types.I64(), types.U64()} {
		for _, whole := range []bool{true, false} {
			for _, right := range []bool{false, true} {
				orders = append(
					orders,
					Order{Type: t, Whole: whole, LargerRight: right},
				)
			}
		}
	}
	return orders
}

// Name returns the name of the module function.
func (o Order) Name() string {
	factor, side := "scaled", "left"
	if o.Whole {
		factor = "whole"
	}
	if o.LargerRight {
		side = "right"
	}
	return "$order_" + o.Type.String() + "_" + factor + "_" + side
}

// Inputs returns the inputs of the module function: the two integers, and then the
// factor. A whole factor has the smallest and the largest integer that it can multiply
// after it.
func (o Order) Inputs() types.Params {
	if o.Whole {
		return types.Params{
			{Type: o.Type},
			{Type: o.Type},
			{Type: o.Type},
			{Type: o.Type},
			{Type: o.Type},
		}
	}
	return types.Params{{Type: o.Type}, {Type: o.Type}, {Type: types.F64()}}
}

// EmitOrder emits a call to the module function o, which gives an i32 of -1, 0, or 1.
func (r *Resolver) EmitOrder(w *wasm.Writer, wID int, o Order) {
	r.EmitLocalCall(w, wID, o.Name(), types.Function(types.FunctionProperties{
		Inputs:  o.Inputs(),
		Outputs: types.Params{{Type: types.I32()}},
	}))
}

// Calculation identifies a module function that calculates with two 64-bit integers in
// two units of one dimension.
type Calculation struct {
	// Op is "+", "-", or "*".
	Op string
	// Type is the type of the two integers, i64 or u64.
	Type types.Type
	// Whole is true when a whole factor converts the larger unit to the smaller one.
	Whole bool
	// LargerRight is true when the right integer is the one in the larger unit.
	LargerRight bool
}

// Calculations returns each calculation function that a module can hold.
func Calculations() []Calculation {
	calculations := make([]Calculation, 0, 24)
	for _, op := range []string{"+", "-", "*"} {
		for _, o := range Orders() {
			calculations = append(calculations, Calculation{
				Op: op, Type: o.Type, Whole: o.Whole, LargerRight: o.LargerRight,
			})
		}
	}
	return calculations
}

// Name returns the name of the module function.
func (c Calculation) Name() string {
	factor, side := "scaled", "left"
	if c.Whole {
		factor = "whole"
	}
	if c.LargerRight {
		side = "right"
	}
	return "$" + opToArithName[c.Op] + "_" + c.Type.String() + "_" + factor + "_" + side
}

// Inputs returns the inputs of the module function: the two integers, the low bits of a
// whole factor, the factor, and the bounds of the result.
func (c Calculation) Inputs() types.Params {
	inputs := types.Params{{Type: c.Type}, {Type: c.Type}}
	if c.Whole {
		inputs = append(inputs, types.Param{Type: c.Type})
	}
	return append(
		inputs,
		types.Param{Type: types.F64()},
		types.Param{Type: c.Type},
		types.Param{Type: c.Type},
	)
}

// EmitCalculation emits a call to the module function c.
func (r *Resolver) EmitCalculation(w *wasm.Writer, wID int, c Calculation) {
	r.EmitLocalCall(w, wID, c.Name(), types.Function(types.FunctionProperties{
		Inputs:  c.Inputs(),
		Outputs: types.Params{{Type: c.Type}},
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
