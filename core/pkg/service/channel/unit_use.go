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

// IsFirstUnit reports whether key is the first unit of c, or UnlabeledUnit when c has
// none. A program that reads c in its first unit gets the numbers that it got when c
// had no unit.
func IsFirstUnit(c Channel, key UnitKey) bool {
	return key == channel.FirstUnit(c.Units)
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

// SampleChanges returns what changes in the samples that a program reads when its
// channel changes from prev to next, and the units of the program from before to after.
// The program can start to skip each new sample, because the unit does not convert to
// the one that it reads. With a corrected text of a unit it can also convert the
// samples in another way. The conversion to another unit that the new samples get is no
// change, since the program keeps its numbers.
func SampleChanges(prev, next Channel, before, after []UnitUse) []ProgramChange {
	_, _, wasSkipped := skipped(prev, before)
	if gives, takes, skips := skipped(next, after); skips {
		if wasSkipped {
			return nil
		}
		return []ProgramChange{{Message: fmt.Sprintf(
			"skips each new sample, since %s does not convert to %s", gives, takes,
		)}}
	}
	if prev.Unit != next.Unit {
		return nil
	}
	from, converted := conversionOf(prev, before)
	to, converts := conversionOf(next, after)
	switch {
	case converted == converts && from == to && !wasSkipped:
		return nil
	case converts:
		return []ProgramChange{{Message: describeConversion(next, after)}}
	case converted:
		return []ProgramChange{{
			Message: describeConversion(prev, before) + " until this change",
		}}
	default:
		return []ProgramChange{{Message: "skips each new sample until this change"}}
	}
}

// WriteChanges returns what changes in the samples that a program writes when its
// channel changes from prev to next, and the units of the program from before to after.
// The program can start to write samples that no longer convert to the unit of the
// channel. Samples that convert are no change, since each reader converts them.
func WriteChanges(prev, next Channel, before, after []UnitUse) []ProgramChange {
	has, gives, lost := skipped(next, after)
	if _, _, wasLost := skipped(prev, before); !lost || wasLost {
		return nil
	}
	return []ProgramChange{{Message: fmt.Sprintf(
		"writes each sample in %s, which does not convert to %s", gives, has,
	)}}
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

// IgnoreUnits returns uses with an unknown unit for each channel of used that is in
// first and that uses do not name. A program with these uses reads the numbers of the
// channel as it did before the channel had a unit.
func IgnoreUnits(uses []UnitUse, used []Key, first map[Key]UnitLabel) []UnitUse {
	for _, k := range used {
		if _, ok := first[k]; ok {
			uses = PinUnit(uses, k, UnitKey(telem.UnknownUnit))
		}
	}
	return uses
}

// PinUnit returns uses with an entry that takes the channel with key in unit, unless
// uses name the channel.
func PinUnit(uses []UnitUse, key Key, unit UnitKey) []UnitUse {
	if slices.ContainsFunc(uses, func(u UnitUse) bool { return u.Channel == key }) {
		return uses
	}
	return append(slices.Clone(uses), UnitUse{Channel: key, Unit: unit})
}

// FollowUnits returns uses without the entries that ignore the unit of a channel. A
// program with these uses reads each of those channels in the unit that it has.
func FollowUnits(uses []UnitUse) []UnitUse {
	return slices.DeleteFunc(slices.Clone(uses), func(u UnitUse) bool {
		return u.Unit == UnitKey(telem.UnknownUnit)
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
