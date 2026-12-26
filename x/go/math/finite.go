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
	"math"

	"github.com/synnaxlabs/x/types"
)

// Finite returns true when v is neither NaN nor infinite.
func Finite[T types.Numeric](v T) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

// float32Overflow is the least magnitude that rounds to infinity as a float32: halfway
// from the largest float32 to the next power of two.
const float32Overflow = 0x1.ffffffp127

// OverflowsFloat32 returns true when v is finite and rounds to infinity as a float32.
func OverflowsFloat32(v float64) bool {
	return Finite(v) && math.Abs(v) >= float32Overflow
}
