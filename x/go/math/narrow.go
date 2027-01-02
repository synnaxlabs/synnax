// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math

import (
	"fmt"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/types"
)

// ErrOverflow is returned when an integer does not fit in the target type.
var ErrOverflow = errors.New("integer overflow")

// Narrow converts v to the integer type D. It returns ErrOverflow if D cannot hold v,
// so the conversion never wraps or truncates.
func Narrow[D, S types.Integer](v S) (D, error) {
	d := D(v)
	if S(d) != v || (d < 0) != (v < 0) {
		return 0, errors.Wrapf(ErrOverflow, "%d does not fit in %T", v, d)
	}
	return d, nil
}

// MustNarrow converts v to the integer type D, for a v the caller knows fits. It panics
// with an ErrOverflow error if D cannot hold v.
func MustNarrow[D, S types.Integer](v S) D {
	d := D(v)
	if S(d) != v || (d < 0) != (v < 0) {
		panic(overflowError[D, S]{v})
	}
	return d
}

// Reinterpret converts v to the integer type D as a two's complement bit cast, so
// int32(-1) becomes math.MaxUint32 and back. It panics with an ErrOverflow error if D
// drops bits of v, which never happens for two types of the same width.
func Reinterpret[D, S types.Integer](v S) D {
	d := D(v)
	if S(d) != v {
		panic(overflowError[D, S]{v})
	}
	return d
}

// overflowError reports that v does not fit in D. MustNarrow and Reinterpret panic with
// it because a call that builds the error is too large for the compiler to inline them.
type overflowError[D, S types.Integer] struct{ v S }

// Error implements error.
func (e overflowError[D, S]) Error() string {
	return fmt.Sprintf("%d does not fit in %T: %s", e.v, D(e.v), ErrOverflow)
}

// Unwrap returns ErrOverflow.
func (overflowError[D, S]) Unwrap() error { return ErrOverflow }
