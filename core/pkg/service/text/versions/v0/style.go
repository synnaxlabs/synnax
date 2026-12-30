// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of a text style, the latest one, and of the
// reference that an item's text holds. The text package aliases its types.
package v0

import text "github.com/synnaxlabs/x/text/versions/v0"

// Inline returns the fixed size and weight that take the place of a reference to s when
// s is deleted.
func (s Style) Inline() FixedRef { return FixedRef{Size: s.Size, Weight: s.Weight} }

// FromPageLevel returns the fixed size and weight at which version 0.62 drew text of
// level l on the page, such as a plot title. A level that is not valid drew as LevelP.
func FromPageLevel(l text.Level) Ref {
	switch l {
	case text.LevelH1:
		return fixed(33, 500)
	case text.LevelH2:
		return fixed(27, 500)
	case text.LevelH3:
		return fixed(21, 500)
	case text.LevelH4:
		return fixed(16, 500)
	case text.LevelH5:
		return fixed(14, 450)
	case text.LevelSmall:
		return fixed(12, 400)
	case text.LevelTiny:
		return fixed(11, 400)
	case text.LevelP:
	default:
	}
	return fixed(13, 400)
}

// FromCanvasLevel returns the fixed size and weight at which version 0.62 drew text of
// level l on a canvas, such as a live value. It has the size of the page, and the same
// weight at every level.
func FromCanvasLevel(l text.Level) Ref {
	r := FromPageLevel(l)
	if f, ok := r.Variant.(FixedRef); ok {
		f.Weight = 400
		r.Variant = f
	}
	return r
}

func fixed(size uint8, weight uint16) Ref {
	return Ref{Variant: FixedRef{Size: size, Weight: weight}}
}
