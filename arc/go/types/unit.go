// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"math"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
)

// wholeFactorTolerance is the relative error under which a factor is a whole number.
// It is 4 times the float64 epsilon.
const wholeFactorTolerance = 4 * 0x1p-52

// nanosecondsPerSecond is the period of 1 hz in ns, the units of scale 1.
const nanosecondsPerSecond = 1e9

// UnitsAssignable reports whether a value with unit a may be assigned to a target with
// unit b. A nil unit on either side is treated as a wildcard, matching the WASM and
// Cesium representation where i64 and i64 ns share the same wire type (timestamp <->
// int64). Two non-nil units must have one name, so f32 psi vs f32 bar still fails.
func UnitsAssignable(a, b *Unit) bool {
	return !unitsDiffer(a, b)
}

// WithUnit returns t with unit on its value type.
func WithUnit(t Type, unit *Unit) Type {
	if (t.Kind == KindChan || t.Kind == KindSeries) && t.Elem != nil {
		elem := WithUnit(*t.Elem, unit)
		t.Elem = &elem
		return t
	}
	t.Unit = unit
	return t
}

// InputScale returns what to multiply a variable by to get the unit of the input that
// reads it, and what to divide it by. A variable in s read by an input in ns gives 1e9
// and 1e-9.
func InputScale(t Type) (up, down float64) {
	if t.Kind != KindVarRef || t.Unit == nil || t.Elem == nil || t.Elem.Unit == nil {
		return 1, 1
	}
	return UnitFactor(t.Elem.Unit, t.Unit), UnitFactor(t.Unit, t.Elem.Unit)
}

// InputPeriod returns what an input divides by the rate that it reads, or 0 if none.
func InputPeriod(t Type) float64 {
	if t.Kind != KindVarRef || t.Elem == nil || !UnitsReciprocal(t.Elem.Unit, t.Unit) {
		return 0
	}
	return PeriodFactor(t.Elem.Unit, t.Unit)
}

// withRuntimeUnits returns t with only the units that a runtime reads. The rest guide
// the compiler, which writes each conversion into the code.
func withRuntimeUnits(t Type) Type {
	up, _ := InputScale(t)
	converts := up != 1 || InputPeriod(t) != 0
	if t.Elem != nil && !converts {
		elem := withRuntimeUnits(*t.Elem)
		t.Elem = &elem
	}
	if t.Constraint != nil {
		constraint := withRuntimeUnits(*t.Constraint)
		t.Constraint = &constraint
	}
	if !converts && !IsTimestamp(t) {
		t.Unit = nil
	}
	t.Inputs = ParamsWithRuntimeUnits(t.Inputs)
	t.Outputs = ParamsWithRuntimeUnits(t.Outputs)
	return t
}

// ParamsWithRuntimeUnits returns a copy of p in which each type has only the units that
// a runtime reads: the ns of a timestamp, and both units of a variable that converts to
// the unit of the input that reads it. It gives each time span as its number.
func ParamsWithRuntimeUnits(p Params) Params {
	if len(p) == 0 {
		return p
	}
	return lo.Map(p, func(p Param, _ int) Param {
		p.Type = withRuntimeUnits(p.Type)
		if span, ok := p.Value.(telem.TimeSpan); ok {
			p.Value = int64(span)
		}
		return p
	})
}

// IsTimestamp reports whether t is a timestamp, which is an i64 in ns.
func IsTimestamp(t Type) bool {
	dt, ok := t.ToTelem()
	return ok && dt == telem.TimestampT
}

// PeriodFactor returns what to divide by a rate in from to get its period in to.
func PeriodFactor(from, to *Unit) float64 {
	return nanosecondsPerSecond / (from.Scale * to.Scale)
}

// UnitFactor returns what to multiply a value in from by to get its value in to. A
// factor that floating point puts next to a whole number is that whole number.
func UnitFactor(from, to *Unit) float64 {
	if from.Scale == to.Scale {
		return 1
	}
	factor := from.Scale / to.Scale
	if whole := math.Round(factor); whole != 0 &&
		math.Abs(factor-whole) <= wholeFactorTolerance*math.Abs(whole) {
		return whole
	}
	return factor
}

// UnitScale returns the factor that converts a value of type t to the unit to, and
// whether to divide by it. exact is false for an integer with no whole factor.
func UnitScale(t Type, to *Unit) (factor float64, divide, exact bool) {
	whole := func(f float64) bool {
		return f == math.Trunc(f) && (t.Is64Bit() || f <= math.MaxInt32)
	}
	factor = UnitFactor(t.Unit, to)
	if t.IsFloat() || whole(factor) {
		return factor, false, true
	}
	if down := UnitFactor(to, t.Unit); whole(down) {
		return down, true, true
	}
	return factor, false, false
}

// CommonUnit returns the smaller of a and b, or the one that is not nil. For two of one
// size, it returns the one that says what it measures.
func CommonUnit(a, b *Unit) *Unit {
	if a == nil {
		return b
	}
	if b == nil || a.Scale < b.Scale ||
		a.Scale == b.Scale && (UnitKind(a) != "" || UnitKind(b) == "") {
		return a
	}
	return b
}

// UnitsIncompatible reports whether a and b are different units that do not convert:
// they measure two things, such as a torque and an energy, or one of them has no scale.
func UnitsIncompatible(a, b *Unit) bool {
	return unitsDiffer(a, b) && !unitsConvert(a, b)
}

// UnitsConvertible reports whether a and b are different units that measure the same
// and both have a scale.
func UnitsConvertible(a, b *Unit) bool {
	return unitsDiffer(a, b) && unitsConvert(a, b)
}

func unitsDiffer(a, b *Unit) bool { return a != nil && b != nil && a.Name != b.Name }

// unitsConvert reports whether a and b measure the same. A product has no kind, so it
// converts to each kind of its dimensions.
func unitsConvert(a, b *Unit) bool {
	kindA, kindB := UnitKind(a), UnitKind(b)
	return a.Scale != 0 && b.Scale != 0 && sameDimensions(a.Dimensions, b.Dimensions) &&
		(kindA == "" || kindB == "" || kindA == kindB)
}

// UnitsReciprocal reports whether from is a rate that converts to the time span to.
func UnitsReciprocal(from, to *Unit) bool {
	return from != nil && to != nil && from.Dimensions.Equal(dimFrequency) &&
		to.Dimensions.Equal(DimTime)
}

// TemperaturesDiffer reports whether a and b are two temperatures that count from two
// zeros, such as °C and K. A reading converts between them, and a difference does not.
func TemperaturesDiffer(a, b *Unit) bool {
	return unitsDiffer(a, b) && UnitKind(a) == unit.KindTemperature &&
		UnitKind(b) == unit.KindTemperature && (a.Scale == 0 || b.Scale == 0)
}

// ConvertReading returns the reading v, in from, in the unit to. The units convert, or
// they are two temperatures.
func ConvertReading(v float64, from, to *Unit) float64 {
	if !TemperaturesDiffer(from, to) {
		return v * UnitFactor(from, to)
	}
	zero, up, down, offset := TemperatureFactors(from, to)
	return (v-zero)*up/down + offset
}

// TemperatureFactors returns the numbers of (v - zero) * up / down + offset, which
// converts a reading v between from and to.
func TemperatureFactors(from, to *Unit) (zero, up, down, offset float64) {
	f, _ := unit.Find(from.Name)
	t, _ := unit.Find(to.Name)
	return f.Zero, f.Factor * t.Divisor, f.Divisor * t.Factor, t.Zero
}

// WriteConverts reports whether a value in from converts on its way to a target in to.
// The analyzer refuses a temperature that is not one reading.
func WriteConverts(from, to *Unit) bool {
	return UnitsConvertible(from, to) || UnitsReciprocal(from, to) ||
		TemperaturesDiffer(from, to)
}
