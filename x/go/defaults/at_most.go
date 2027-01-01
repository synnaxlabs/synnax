// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package defaults

import "math"

// AtMost fits the defaults of two numbers to a rule that keeps the first at or below
// the second, when a decode gives only one of them. The zero value does nothing.
type AtMost[T ~float32 | ~float64] struct {
	low, high               *T
	lowDefault, highDefault T
}

// UnsetAtMost takes the defaults that low and high hold and marks both as absent, so
// that Fill can tell which of them the decode in between set. The mark is NaN, which a
// caller must not store before it calls Fill.
func UnsetAtMost[T ~float32 | ~float64](low, high *T) AtMost[T] {
	a := AtMost[T]{low: low, high: high, lowDefault: *low, highDefault: *high}
	*low, *high = T(math.NaN()), T(math.NaN())
	return a
}

// Fill sets each number that is still absent to its default. When the other number was
// set, valid accepts it, and the default would break the rule, the absent number takes
// the value of the other one instead.
func (a AtMost[T]) Fill(valid func(T) bool) {
	if a.low == nil {
		return
	}
	low, high := *a.low, *a.high
	if math.IsNaN(float64(low)) {
		*a.low = a.lowDefault
		if high < a.lowDefault && valid(high) {
			*a.low = high
		}
	}
	if math.IsNaN(float64(high)) {
		*a.high = a.highDefault
		if low > a.highDefault && valid(low) {
			*a.high = low
		}
	}
}
