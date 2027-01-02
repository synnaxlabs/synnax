// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"fmt"
	"maps"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
)

// UnitOf returns the key and the text of the unit that a program reads and writes c in:
// the unit that uses names for it, or else the unit of c, as UnitTexts gives it. A
// program from before c had a unit ignores the unit, so it gets no text, and the key of
// the first unit, which says what the numbers already were. A channel with no unit
// gives UnlabeledUnit and no text. A unit that lost its text keeps its key.
func UnitOf(c Channel, uses []UnitUse) (UnitKey, string) {
	for _, u := range uses {
		if u.Channel != c.Key() {
			continue
		}
		text, ok := c.Units[u.Unit]
		if !ok {
			return channel.FirstUnit(c.Units), ""
		}
		return u.Unit, text
	}
	key := unitEntry(c)
	return key, c.Units[key]
}

// IsFirstUnit reports whether key is the first unit of c, or UnlabeledUnit while that
// has no other text than the first unit. A program that reads c in its first unit gets
// the numbers that it got when c had no unit. A label moves no unit to another place. A
// channel whose units all lost their text gets its first unit again.
func IsFirstUnit(c Channel, key UnitKey) bool {
	if key != UnlabeledUnit {
		return key < minLaterUnit || key == channel.FirstUnit(c.Units)
	}
	text := c.Units[key]
	for other, first := range c.Units {
		if other < minLaterUnit && text != "" && first != "" && first != text {
			return false
		}
	}
	return true
}

// DataTypeIn returns the data type that a program reads and writes c in when it takes c
// in the unit with key. A whole number does not hold a converted one, so a channel of
// whole numbers whose new samples are in another unit gives float64.
func DataTypeIn(c Channel, key UnitKey) telem.DataType {
	now, asked := c.UnitText(), c.Units[key]
	if now == asked || now == "" || asked == "" ||
		c.DataType == telem.Float32T || !unit.Measures(c.DataType) {
		return c.DataType
	}
	return telem.Float64T
}

// TypeOf returns the data type that a program with uses reads and writes c in, as
// DataTypeIn does.
func TypeOf(c Channel, uses []UnitUse) telem.DataType {
	key, _ := UnitOf(c, uses)
	return DataTypeIn(c, key)
}

// conversionOf returns the conversion of the new samples of c for a program with uses,
// and false when the program takes them as they are or skips them.
func conversionOf(c Channel, uses []UnitUse) (unit.Conversion, bool) {
	key, _ := UnitOf(c, uses)
	from, okFrom := unit.Find(c.UnitText())
	to, okTo := unit.Find(c.Units[key])
	if !okFrom || !okTo {
		return unit.Conversion{}, false
	}
	conversion, ok := unit.NewConversion(from, to)
	if same, _ := unit.NewConversion(to, to); !ok || conversion == same {
		return unit.Conversion{}, false
	}
	return conversion, true
}

func describeConversion(c Channel, uses []UnitUse) string {
	key, _ := UnitOf(c, uses)
	return fmt.Sprintf(
		"converts each new sample from %s to %s", c.UnitText(), c.Units[key],
	)
}

// skipped returns the unit of the new samples of c, the unit that a program with uses
// takes c in, and whether the first does not convert to the second.
func skipped(c Channel, uses []UnitUse) (gives, takes string, ok bool) {
	key, _ := UnitOf(c, uses)
	gives, takes = c.UnitText(), c.Units[key]
	return gives, takes, gives != "" && takes != "" && !unit.Converts(gives, takes)
}

// FirstUnits returns the entries of labels that give a channel its first unit.
func FirstUnits(labels map[Key]UnitLabel) map[Key]UnitLabel {
	first := maps.Clone(labels)
	maps.DeleteFunc(first, func(_ Key, l UnitLabel) bool {
		return l.Old != "" || l.New == ""
	})
	return first
}

// IgnoreUnits returns uses with ignoredUnit for each channel of used that is in first
// and that uses do not name.
func IgnoreUnits(uses []UnitUse, used []Key, first map[Key]UnitLabel) []UnitUse {
	for _, k := range used {
		if _, ok := first[k]; ok {
			uses = pinUnit(uses, k, ignoredUnit)
		}
	}
	return uses
}

// pinUnit returns uses with an entry that takes the channel with key in unit, unless
// uses name the channel.
func pinUnit(uses []UnitUse, key Key, unit UnitKey) []UnitUse {
	if slices.ContainsFunc(uses, func(u UnitUse) bool { return u.Channel == key }) {
		return uses
	}
	return append(slices.Clone(uses), UnitUse{Channel: key, Unit: unit})
}

// FollowUnits returns uses without the entries that ignore the unit of a channel. A
// program with these uses reads each of those channels in the unit that it has.
func FollowUnits(uses []UnitUse) []UnitUse {
	return slices.DeleteFunc(slices.Clone(uses), func(u UnitUse) bool {
		return u.Unit == ignoredUnit
	})
}

// DropUnit returns uses without the entry of the channel with key.
func DropUnit(uses []UnitUse, key Key) []UnitUse {
	return slices.DeleteFunc(slices.Clone(uses), func(u UnitUse) bool {
		return u.Channel == key
	})
}

// UsedUnits returns the entries of uses whose channel is in used.
func UsedUnits(uses []UnitUse, used []Key) []UnitUse {
	return slices.DeleteFunc(slices.Clone(uses), func(u UnitUse) bool {
		return !slices.Contains(used, u.Channel)
	})
}
