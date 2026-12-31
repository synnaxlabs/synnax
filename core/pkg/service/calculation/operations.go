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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// WindowOf returns the window of op, or the zero window for an operation that has none.
func WindowOf(op Operation) Window {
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

// Resets returns the reset channel of each windowed operation of ops that has one.
func Resets(ops []Operation) []channel.Key {
	var keys []channel.Key
	for _, op := range ops {
		if w := WindowOf(op); w.Reset != nil {
			keys = append(keys, *w.Reset)
		}
	}
	return keys
}

// sameOperations reports whether a and b apply the same operations in the same order.
func sameOperations(a, b Calculation) bool {
	return slices.EqualFunc(a.Operations, b.Operations, func(x, y Operation) bool {
		wx, wy := WindowOf(x), WindowOf(y)
		return x.Type() == y.Type() &&
			lo.FromPtr(wx.Duration) == lo.FromPtr(wy.Duration) &&
			lo.FromPtr(wx.Reset) == lo.FromPtr(wy.Reset)
	})
}
