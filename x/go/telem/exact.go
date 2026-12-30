// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"fmt"
	"math"
	"math/bits"
	"strconv"

	"github.com/synnaxlabs/x/validate"
)

// ConvertExact returns s converted to dt as Convert does, and a validation error for
// the first sample whose value the conversion would change: a float with a fraction
// for an integer type, an integer with more significant bits than a float type holds,
// or a number other than 0 or 1 for a boolean. A float64 for a float32 converts and
// rounds. It returns the errors of Convert for every other sample.
func ConvertExact(s Series, dt DataType) (Series, error) {
	if err := checkExact(s, dt); err != nil {
		return Series{}, err
	}
	return Convert(s, dt)
}

// checkExact returns the error of ConvertExact for the first sample of s that dt does
// not hold exactly. A NaN for an integer type passes, since Convert refuses it.
func checkExact(s Series, dt DataType) error {
	from, ok := targetOf(s.DataType)
	if !ok || s.DataType == dt {
		return nil
	}
	to, ok := targetOf(dt)
	if !ok || (to.kind != 'b' && (from.kind == 'f') == (to.kind == 'f')) {
		return nil
	}
	switch from.kind {
	case 'f':
		return checkFloats(s, dt)
	case 'i':
		return checkIntegers[int64](s, dt)
	default:
		return checkIntegers[uint64](s, dt)
	}
}

// checkFloats is checkExact for s, a float series.
func checkFloats(s Series, dt DataType) error {
	bitSize := int(s.DataType.Density()) * 8
	for i := range int(s.Len()) {
		f, err := ValueAs[float64](s, i)
		if err != nil {
			return err
		}
		var reason string
		switch {
		case dt == BooleanT && f != 0 && f != 1:
			reason = "is not 0 or 1"
		case dt != BooleanT && !math.IsNaN(f) && f != math.Trunc(f):
			reason = "is not a whole number"
		default:
			continue
		}
		text := strconv.FormatFloat(f, 'g', -1, bitSize)
		return inexactError(text, s.DataType, reason, dt)
	}
	return nil
}

// checkIntegers is checkExact for s, an integer or boolean series whose samples T
// holds.
func checkIntegers[T int64 | uint64](s Series, dt DataType) error {
	for i := range int(s.Len()) {
		v, err := ValueAs[T](s, i)
		if err != nil {
			return err
		}
		magnitude := uint64(v)
		if v < 0 {
			magnitude = uint64(-v)
		}
		var reason string
		switch {
		case dt == BooleanT && v != 0 && v != 1:
			reason = "is not 0 or 1"
		case dt != BooleanT && !holdsExactly(magnitude, dt):
			reason = "has too many significant bits"
		default:
			continue
		}
		return inexactError(fmt.Sprint(v), s.DataType, reason, dt)
	}
	return nil
}

// holdsExactly reports whether the float type dt holds an integer of magnitude m with
// no rounding: its significant bits fit the precision of dt.
func holdsExactly(m uint64, dt DataType) bool {
	precision := 53
	if dt == Float32T {
		precision = 24
	}
	return m == 0 || bits.Len64(m)-bits.TrailingZeros64(m) <= precision
}

// inexactError returns the validation error for text, a sample that to cannot hold.
func inexactError(text string, from DataType, reason string, to DataType) error {
	return validate.Errorf(
		"value %s of %s series %s, so %s cannot hold it",
		text,
		withArticle(from),
		reason,
		to,
	)
}
