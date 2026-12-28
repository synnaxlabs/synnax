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
	"slices"

	"github.com/samber/lo"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	live "github.com/synnaxlabs/x/curve"
	curve "github.com/synnaxlabs/x/curve/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// step is one of the curves between the port of a v3 channel and its value.
type step struct {
	// curve is nil when the curve was not finished and so gives no value.
	curve *curve.Curve
	// reverse holds the coefficients of the polynomial that turns a value back into a
	// reading. Only a polynomial has them.
	reverse []float64
}

func newStep(old task.ScaleVariant) step {
	in, _ := scale.NewInline("", task.Scale{Variant: old})
	return step{curve: in.Curve}
}

func newPolynomialStep(forward, reverse []float64) step {
	s := newStep(task.PolynomialScale{Coeffs: forward})
	s.reverse = reverse
	return s
}

// invertedStep returns the step whose curve turns the reading that a polynomial with
// the coefficients reverse gives for a value back into that value. A line has an exact
// one, and any other polynomial a table across limits. The curve is nil when two values
// within limits have one reading.
func invertedStep(reverse []float64, limits v3.MinMaxVal) step {
	last := len(reverse) - 1
	for last > 1 && reverse[last] == 0 {
		last--
	}
	switch {
	case last < 1 || last == 1 && reverse[1] == 0:
		return step{}
	case last == 1:
		return newStep(task.LinearScale{
			Slope: 1 / reverse[1], Offset: -reverse[0] / reverse[1],
		})
	}
	values := samplesOf(spatial.ClosedBounds{
		Lower: min(limits.MinVal, limits.MaxVal),
		Upper: max(limits.MinVal, limits.MaxVal),
	})
	readings := slices.Clone(values)
	live.Evaluate(
		curve.Curve{Variant: curve.PolynomialCurve{Coeffs: reverse}}, readings,
	)
	if readings[0] > readings[len(readings)-1] {
		slices.Reverse(readings)
		slices.Reverse(values)
	}
	c := newTable(readings, values)
	if c.Validate() != nil {
		return step{}
	}
	return step{curve: &c}
}

// invert returns the lowest and the highest reading whose value is from lower to upper,
// or false when there are none.
func (s step) invert(lower, upper float64) (lowest, highest float64, ok bool) {
	if s.curve == nil {
		return 0, 0, false
	}
	ends := []float64{lower, upper}
	switch c := s.curve.Variant.(type) {
	case curve.TableCurve:
		ends[0], ends[1] = readingsWithin(c.Breakpoints, lower, upper)
	case curve.PolynomialCurve:
		if len(s.reverse) == 0 {
			return 0, 0, false
		}
		live.Evaluate(
			curve.Curve{Variant: curve.PolynomialCurve{Coeffs: s.reverse}}, ends,
		)
	default:
		line, _ := lineOf(*s.curve)
		for i, v := range ends {
			ends[i] = (v - line.Offset) / line.Slope
		}
	}
	lowest, highest = min(ends[0], ends[1]), max(ends[0], ends[1])
	return lowest, highest, !math.IsInf(lowest, 0) && !math.IsInf(highest, 0)
}

// readingsOf returns the range of readings whose values after steps are within limits.
// The range is not valid when there is none.
func readingsOf(steps []step, limits v3.MinMaxVal) spatial.ClosedBounds {
	lower := min(limits.MinVal, limits.MaxVal)
	upper := max(limits.MinVal, limits.MaxVal)
	for _, s := range slices.Backward(steps) {
		var ok bool
		if lower, upper, ok = s.invert(lower, upper); !ok {
			return spatial.ClosedBounds{}
		}
	}
	r := spatial.ClosedBounds{Lower: lower, Upper: upper}
	if r.Validate() != nil {
		return spatial.ClosedBounds{}
	}
	// The error of the math could put a bound that is at the end of a device range past
	// it.
	precision := math.Pow10(
		11 - int(math.Log10(max(math.Abs(r.Lower), math.Abs(r.Upper)))),
	)
	return spatial.ClosedBounds{
		Lower: roundTo(r.Lower, precision),
		Upper: roundTo(r.Upper, precision),
	}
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

// compose returns the curve that gives the same values as steps, or nil when one of
// them was not finished. For two steps that are both not a line, it matches them across
// the points of the first when that is a table, and else across readings.
func compose(steps []step, readings spatial.ClosedBounds) *curve.Curve {
	composed := steps[0].curve
	for _, s := range steps[1:] {
		if composed == nil || s.curve == nil {
			return nil
		}
		composed = new(then(*composed, *s.curve, readings))
	}
	if composed == nil || composed.Validate() != nil {
		return nil
	}
	return composed
}

// then returns the curve that gives the values of second for the values of first.
func then(first, second curve.Curve, readings spatial.ClosedBounds) curve.Curve {
	if line, ok := lineOf(second); ok {
		return beforeLine(first, line)
	}
	if line, ok := lineOf(first); ok {
		return afterLine(line, second)
	}
	return sample(first, second, readings)
}

// lineOf returns c as a line, or false when it is not one.
func lineOf(c curve.Curve) (curve.LinearCurve, bool) {
	switch v := c.Variant.(type) {
	case curve.LinearCurve:
		return v, true
	case curve.MapCurve:
		slope := (v.Scaled.Upper - v.Scaled.Lower) /
			(v.PreScaled.Upper - v.PreScaled.Lower)
		return curve.LinearCurve{
			Slope:  slope,
			Offset: v.Scaled.Lower - slope*v.PreScaled.Lower,
		}, true
	case curve.PolynomialCurve:
		if len(v.Coeffs) == 2 {
			return curve.LinearCurve{Slope: v.Coeffs[1], Offset: v.Coeffs[0]}, true
		}
	}
	return curve.LinearCurve{}, false
}

// beforeLine returns the curve that gives the values of line for the values of c.
func beforeLine(c curve.Curve, line curve.LinearCurve) curve.Curve {
	on := func(v float64) float64 { return line.Slope*v + line.Offset }
	switch v := c.Variant.(type) {
	case curve.LinearCurve:
		c.Variant = curve.LinearCurve{Slope: line.Slope * v.Slope, Offset: on(v.Offset)}
	case curve.MapCurve:
		v.Scaled.Lower, v.Scaled.Upper = on(v.Scaled.Lower), on(v.Scaled.Upper)
		c.Variant = v
	case curve.TableCurve:
		c.Variant = curve.TableCurve{Breakpoints: lo.Map(
			v.Breakpoints,
			func(p curve.Breakpoint, _ int) curve.Breakpoint {
				p.Scaled = on(p.Scaled)
				return p
			},
		)}
	case curve.PolynomialCurve:
		coeffs := lo.Map(v.Coeffs, func(k float64, _ int) float64 {
			return line.Slope * k
		})
		coeffs[0] += line.Offset
		c.Variant = curve.PolynomialCurve{Coeffs: coeffs}
	}
	return c
}

// afterLine returns the curve that gives the values of c, a table or a polynomial, for
// the values of line.
func afterLine(line curve.LinearCurve, c curve.Curve) curve.Curve {
	switch v := c.Variant.(type) {
	case curve.TableCurve:
		points := lo.Map(
			v.Breakpoints,
			func(p curve.Breakpoint, _ int) curve.Breakpoint {
				p.PreScaled = (p.PreScaled - line.Offset) / line.Slope
				return p
			},
		)
		if line.Slope < 0 {
			slices.Reverse(points)
		}
		c.Variant = curve.TableCurve{Breakpoints: points}
	case curve.PolynomialCurve:
		// Horner's method, where each step multiplies a polynomial by the line.
		coeffs := make([]float64, len(v.Coeffs))
		for _, k := range slices.Backward(v.Coeffs) {
			for i := len(coeffs) - 1; i > 0; i-- {
				coeffs[i] = coeffs[i]*line.Offset + coeffs[i-1]*line.Slope
			}
			coeffs[0] = coeffs[0]*line.Offset + k
		}
		c.Variant = curve.PolynomialCurve{Coeffs: coeffs}
	}
	return c
}

// samplePoints is the number of points of a table that stands in for another curve.
const samplePoints = 1000

// sample returns a table of the values of second for the values of first, across the
// points of first when that is a table, and else across readings. It is not valid when
// readings is not.
func sample(first, second curve.Curve, readings spatial.ClosedBounds) curve.Curve {
	if t, ok := first.Variant.(curve.TableCurve); ok && readings.Validate() == nil {
		readings.Lower = t.Breakpoints[0].PreScaled
		readings.Upper = t.Breakpoints[len(t.Breakpoints)-1].PreScaled
	}
	at := samplesOf(readings)
	values := slices.Clone(at)
	live.Evaluate(first, values)
	live.Evaluate(second, values)
	return newTable(at, values)
}

// samplesOf returns numbers at equal distances across bounds, both ends included.
func samplesOf(bounds spatial.ClosedBounds) []float64 {
	width := bounds.Upper - bounds.Lower
	return lo.Times(samplePoints, func(i int) float64 {
		if i == samplePoints-1 {
			return bounds.Upper
		}
		return bounds.Lower + width*float64(i)/(samplePoints-1)
	})
}

// newTable returns the table that gives each of values for the reading at the same
// position.
func newTable(readings, values []float64) curve.Curve {
	return curve.Curve{Variant: curve.TableCurve{Breakpoints: lo.Map(
		readings,
		func(reading float64, i int) curve.Breakpoint {
			return curve.Breakpoint{PreScaled: reading, Scaled: values[i]}
		},
	)}}
}
