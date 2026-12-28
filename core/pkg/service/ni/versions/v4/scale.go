// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"math"
	"reflect"

	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/curve"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// Prefixes of the KV keys under which the stage migrations keep the scales of each
// config. The rest of a key is the config key as a string.
const (
	// StagedAnalogScalesKVPrefix is the prefix of the scales of analog read configs.
	StagedAnalogScalesKVPrefix = "sy_ni_analog_read_staged_scales/"
	// StagedCounterScalesKVPrefix is the prefix of the scales of counter read configs.
	StagedCounterScalesKVPrefix = "sy_ni_counter_read_staged_scales/"
)

// StageAnalogScalesMigration stages the scales of stored v3 analog read configs, which
// AnalogReadMigration drops. It must run before that migration.
var StageAnalogScalesMigration = scale.NewStageMigration[v3.AnalogReadConfig](
	"v63_ni_analog_read_stage_scales",
	StagedAnalogScalesKVPrefix,
	analogScales,
)

// StageCounterScalesMigration stages the scales of stored v3 counter read configs,
// which CounterReadMigration drops. It must run before that migration.
var StageCounterScalesMigration = scale.NewStageMigration[v3.CounterReadConfig](
	"v63_ni_counter_read_stage_scales",
	StagedCounterScalesKVPrefix,
	counterScales,
)

func analogScales(old v3.AnalogReadConfig) *scale.InlineList {
	return scalesOf(old.Channels, func(ch v3.AIChannel) any { return ch.Variant })
}

func counterScales(old v3.CounterReadConfig) *scale.InlineList {
	return scalesOf(old.Channels, func(ch v3.CIChannel) any { return ch.Variant })
}

// scalesOf returns the scales of channels, or nil when there are none.
func scalesOf[C any](channels []C, variantOf func(C) any) *scale.InlineList {
	var l scale.InlineList
	for _, ch := range channels {
		if s, ok := inputScaleOf(variantOf(ch)); ok {
			l.Scales = append(l.Scales, s.Inline)
		}
	}
	return l.OrNil()
}

// inputScale is the scale that a v3 input held.
type inputScale struct {
	scale.Inline
	// reverse holds the coefficients of the polynomial that turns a scaled value back
	// into a reading. Only a polynomial scale has them.
	reverse []float64
}

// inputScaleOf returns the scale of variant, a v3 analog or counter input, or false
// when the input has none.
func inputScaleOf(variant any) (inputScale, bool) {
	custom, ok := embedded[v3.CustomScale](variant, "CustomScale")
	if !ok {
		return inputScale{}, false
	}
	var (
		s             inputScale
		common        task.Scale
		input, output string
	)
	switch c := custom.CustomScale.Variant.(type) {
	case v3.LinearScale:
		common.Variant = task.LinearScale{Slope: c.Slope, Offset: c.YIntercept}
		input, output = string(c.PreScaledUnits), c.ScaledUnits
	case v3.MapScale:
		common.Variant = task.MapScale{
			PreScaledMin: c.PreScaledMin,
			PreScaledMax: c.PreScaledMax,
			ScaledMin:    c.ScaledMin,
			ScaledMax:    c.ScaledMax,
		}
		input, output = string(c.PreScaledUnits), c.ScaledUnits
	case v3.TableScale:
		common.Variant = task.TableScale{
			PreScaledVals: c.PreScaledVals,
			ScaledVals:    c.ScaledVals,
		}
		input, output = string(c.PreScaledUnits), c.ScaledUnits
	case v3.PolynomialScale:
		common.Variant = task.PolynomialScale{Coeffs: c.ForwardCoeffs}
		s.reverse = c.ReverseCoeffs
		input, output = string(c.PreScaledUnits), c.ScaledUnits
	}
	key, _ := embedded[string](variant, "Key")
	if s.Inline, ok = scale.NewInline(key, common); !ok {
		return inputScale{}, false
	}
	s.InputUnit, s.OutputUnit = input, output
	return s, true
}

// unscale returns migrated, the v4 form of old, with the units and the range of its
// reading. In v3, a scale named the units of the reading again and DAQmx used those,
// and the range was in scaled units. unscale returns migrated unchanged when old has no
// scale.
func unscale[V any](old any, migrated V) V {
	s, ok := inputScaleOf(old)
	if !ok {
		return migrated
	}
	ptr := reflect.New(reflect.TypeOf(migrated))
	ptr.Elem().Set(reflect.ValueOf(migrated))
	setUnits(ptr, s.InputUnit)
	// The range of a duty cycle input is the frequency of its signal, which no scale
	// changes.
	if _, duty := old.(v3.CIDutyCycleChannel); !duty {
		if r, ok := embeddedRange(ptr); ok {
			if r.Range, ok = s.readingRange(old); !ok {
				r.Range = wideRange(migrated)
			}
		}
	}
	return as[V](ptr.Elem().Interface())
}

// setUnits sets the units of the input that ptr points to, when its type has units with
// the given name.
func setUnits(ptr reflect.Value, name string) {
	field := ptr.Elem().FieldByName("Units")
	if !field.IsValid() {
		return
	}
	units := reflect.New(field.Type()).Elem()
	units.SetString(name)
	if as[interface{ IsValid() bool }](units.Interface()).IsValid() {
		field.Set(units)
	}
}

// readingRange returns the range of old in the unit of its reading, or false when no
// valid range of readings has the values of the old one.
func (s inputScale) readingRange(old any) (spatial.ClosedBounds, bool) {
	o, ok := embedded[v3.MinMaxVal](old, "MinMaxVal")
	if !ok || s.Curve == nil {
		return spatial.ClosedBounds{}, false
	}
	lower, upper := min(o.MinVal, o.MaxVal), max(o.MinVal, o.MaxVal)
	switch c := s.Curve.Variant.(type) {
	case curve.LinearCurve:
		lower, upper = (lower-c.Offset)/c.Slope, (upper-c.Offset)/c.Slope
	case curve.MapCurve:
		lower, upper = readingsWithin([]curve.Breakpoint{
			{PreScaled: c.PreScaled.Lower, Scaled: c.Scaled.Lower},
			{PreScaled: c.PreScaled.Upper, Scaled: c.Scaled.Upper},
		}, lower, upper)
	case curve.TableCurve:
		lower, upper = readingsWithin(c.Breakpoints, lower, upper)
	case curve.PolynomialCurve:
		if len(s.reverse) == 0 {
			return spatial.ClosedBounds{}, false
		}
		ends := []float64{lower, upper}
		curve.Evaluate(
			curve.Curve{Variant: curve.PolynomialCurve{Coeffs: s.reverse}}, ends,
		)
		lower, upper = ends[0], ends[1]
	}
	r := spatial.ClosedBounds{Lower: min(lower, upper), Upper: max(lower, upper)}
	if r.Validate() != nil {
		return spatial.ClosedBounds{}, false
	}
	// The error of the math could put a bound that is at the end of a device range past
	// it.
	precision := math.Pow10(
		11 - int(math.Log10(max(math.Abs(r.Lower), math.Abs(r.Upper)))),
	)
	r.Lower, r.Upper = roundTo(r.Lower, precision), roundTo(r.Upper, precision)
	return r, r.Validate() == nil
}

// roundTo returns v rounded to a multiple of 1/precision.
func roundTo(v, precision float64) float64 {
	if rounded := math.Round(v*precision) / precision; rounded != 0 {
		return rounded
	}
	// A negative zero reads as -0 in a form.
	return 0
}

// readingsWithin returns the lowest and the highest reading between the first and the
// last of points whose value is from lower to upper. The two are infinite when no
// reading has such a value.
func readingsWithin(
	points []curve.Breakpoint,
	lower, upper float64,
) (lowest, highest float64) {
	lowest, highest = math.Inf(1), math.Inf(-1)
	include := func(reading float64) {
		lowest, highest = min(lowest, reading), max(highest, reading)
	}
	for i, p := range points {
		if lower <= p.Scaled && p.Scaled <= upper {
			include(p.PreScaled)
		}
		prev := points[max(i-1, 0)]
		for _, end := range []float64{lower, upper} {
			if (prev.Scaled < end) != (p.Scaled < end) {
				part := (end - prev.Scaled) / (p.Scaled - prev.Scaled)
				include(prev.PreScaled + part*(p.PreScaled-prev.PreScaled))
			}
		}
	}
	return lowest, highest
}

// wideRange returns a range that does not cut the signal of variant, a v4 input whose
// range has no match in the unit of its reading, or a zero range for the default of its
// type.
func wideRange(variant any) spatial.ClosedBounds {
	switch v := variant.(type) {
	case AIVoltageChannel:
		return spatial.ClosedBounds{Lower: -10, Upper: 10}
	case AIVoltageWithExcitChannel:
		if v.ScaledByExcitation {
			return spatial.ClosedBounds{Lower: -1, Upper: 1}
		}
		return spatial.ClosedBounds{Lower: -10, Upper: 10}
	case AIVoltageRMSChannel:
		return spatial.ClosedBounds{Lower: 0, Upper: 10}
	default:
		return spatial.ClosedBounds{}
	}
}
