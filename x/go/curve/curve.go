// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package curve defines the curves that turn raw readings into scaled values, and
// evaluates them.
package curve

import (
	"fmt"
	"math"
	"slices"
	"sort"
)

// Evaluate replaces each reading in readings with its value on c, which must pass its
// Validate. A NaN reading gives NaN.
func Evaluate(c Curve, readings []float64) {
	switch v := c.Variant.(type) {
	case LinearCurve:
		for i, r := range readings {
			readings[i] = v.Slope*r + v.Offset
		}
	case MapCurve:
		var (
			from  = v.Raw.Lower
			width = v.Raw.Upper - from
			to    = v.Scaled.Lower
			rise  = v.Scaled.Upper - to
		)
		for i, r := range readings {
			readings[i] = (r-from)/width*rise + to
		}
	case TableCurve:
		for i, r := range readings {
			readings[i] = interpolate(v.Breakpoints, r)
		}
	case PolynomialCurve:
		for i, r := range readings {
			value := 0.0
			for _, coeff := range slices.Backward(v.Coeffs) {
				value = value*r + coeff
			}
			readings[i] = value
		}
	default:
		panic(fmt.Sprintf("curve has no variant: %T", v))
	}
}

// interpolate returns the value of reading on the straight lines between points, which
// holds the first or the last value outside of them.
func interpolate(points []Breakpoint, reading float64) float64 {
	first, last := points[0], points[len(points)-1]
	switch {
	case math.IsNaN(reading):
		return reading
	case reading <= first.Raw:
		return first.Scaled
	case reading >= last.Raw:
		return last.Scaled
	}
	i := sort.Search(len(points), func(i int) bool {
		return points[i].Raw > reading
	})
	lo, hi := points[i-1], points[i]
	t := (reading - lo.Raw) / (hi.Raw - lo.Raw)
	return lo.Scaled + t*(hi.Scaled-lo.Scaled)
}
