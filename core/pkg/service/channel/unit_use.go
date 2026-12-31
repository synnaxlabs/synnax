// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"maps"
	"slices"

	"github.com/synnaxlabs/x/telem"
)

// UnitOf returns the text of the unit that a program reads and writes c in: the unit
// that uses name for it, or else the unit of c, as UnitTexts gives it. It is empty for
// a channel with no unit, and for one whose unit the program ignores.
func UnitOf(c Channel, uses []UnitUse) string {
	for _, u := range uses {
		if u.Channel == c.Key() {
			return c.Units[u.Unit]
		}
	}
	return unitText(c)
}

// FirstUnits returns the entries of labels that give a channel its first unit.
func FirstUnits(labels map[Key]UnitLabel) map[Key]UnitLabel {
	first := maps.Clone(labels)
	maps.DeleteFunc(first, func(_ Key, l UnitLabel) bool {
		return l.Old != "" || l.New == ""
	})
	return first
}

// IgnoreUnits returns uses with an unknown unit for each channel of used that is in
// first and that uses do not name. A program with these uses reads the numbers of the
// channel as it did before the channel had a unit.
func IgnoreUnits(uses []UnitUse, used []Key, first map[Key]UnitLabel) []UnitUse {
	uses = slices.Clone(uses)
	for _, k := range used {
		named := slices.ContainsFunc(
			uses,
			func(u UnitUse) bool { return u.Channel == k },
		)
		if _, ok := first[k]; ok && !named {
			uses = append(uses, UnitUse{Channel: k, Unit: UnitKey(telem.UnknownUnit)})
		}
	}
	return uses
}

// FollowUnits returns uses without the entries that ignore the unit of a channel. A
// program with these uses reads each of those channels in the unit that it has.
func FollowUnits(uses []UnitUse) []UnitUse {
	return slices.DeleteFunc(slices.Clone(uses), func(u UnitUse) bool {
		return u.Unit == UnitKey(telem.UnknownUnit)
	})
}

// KeepUnits returns the entries of uses whose channel is in used.
func KeepUnits(uses []UnitUse, used []Key) []UnitUse {
	return slices.DeleteFunc(slices.Clone(uses), func(u UnitUse) bool {
		return !slices.Contains(used, u.Channel)
	})
}

// WithFileUnits returns stored with the units of file, which holds each channel whose
// unit the program ignores. A file shows no other unit, so stored keeps those, less the
// ones of channels in file.
func WithFileUnits(stored, file []UnitUse) []UnitUse {
	named := FollowUnits(stored)
	ignored := slices.DeleteFunc(slices.Clone(stored), func(u UnitUse) bool {
		return slices.Contains(named, u)
	})
	if slices.Equal(ignored, file) {
		return stored
	}
	return append(slices.DeleteFunc(named, func(u UnitUse) bool {
		return slices.ContainsFunc(
			file,
			func(f UnitUse) bool { return f.Channel == u.Channel },
		)
	}), file...)
}
