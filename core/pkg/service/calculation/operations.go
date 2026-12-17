// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"slices"

	"github.com/samber/lo"
)

// windowOf returns the window of op, or the zero window for an operation that has none.
func windowOf(op Operation) Window {
	switch v := op.Variant.(type) {
	case MinOperation:
		return v.Window
	case MaxOperation:
		return v.Window
	case AvgOperation:
		return v.Window
	}
	return Window{}
}

// sameOperations reports whether a and b apply the same operations in the same order.
func sameOperations(a, b Calculation) bool {
	return slices.EqualFunc(a.Operations, b.Operations, func(x, y Operation) bool {
		wx, wy := windowOf(x), windowOf(y)
		return x.Type() == y.Type() &&
			lo.FromPtr(wx.Duration) == lo.FromPtr(wy.Duration) &&
			lo.FromPtr(wx.Reset) == lo.FromPtr(wy.Reset)
	})
}
