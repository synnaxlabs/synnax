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

	"github.com/samber/lo"
)

// Change is a channel before and after a change of its units or its data type.
type Change struct {
	// Prev is the channel before the change.
	Prev Channel
	// Next is the channel after the change.
	Next Channel
}

// Moves returns whether c moves the numbers beside the channel.
func (c Change) Moves() bool {
	_, moves := unitMoveOf(c.Prev, c.Next)
	return moves
}

// Corrects returns whether c changes what a unit of the stored samples is called. It
// can give the new samples another unit too.
func (c Change) Corrects() bool {
	if c.Prev.Unit == c.Next.Unit {
		return !maps.Equal(c.Prev.Units, c.Next.Units)
	}
	for key, text := range c.Prev.Units {
		if c.Next.Units[key] != text {
			return true
		}
	}
	return false
}

// Retypes returns whether a program with uses gets the channel in another data type.
func (c Change) Retypes(uses []UnitUse) bool {
	return TypeOf(c.Prev, uses) != TypeOf(c.Next, c.uses(uses))
}

// SampleChanges returns what c changes in the samples that a program with uses reads.
// The program can start to skip each new sample, because the unit does not convert to
// the one that it reads. With a corrected text of a unit it can also convert the
// samples in another way. The conversion to another unit that the new samples get is no
// change, since the program keeps its numbers.
func (c Change) SampleChanges(uses []UnitUse) []ProgramChange {
	after := c.uses(uses)
	_, _, wasSkipped := skipped(c.Prev, uses)
	if gives, takes, skips := skipped(c.Next, after); skips {
		if wasSkipped {
			return nil
		}
		return []ProgramChange{{Message: fmt.Sprintf(
			"skips each new sample, since %s does not convert to %s", gives, takes,
		)}}
	}
	if c.Prev.Unit != c.Next.Unit {
		return nil
	}
	from, converted := conversionOf(c.Prev, uses)
	to, converts := conversionOf(c.Next, after)
	switch {
	case converted == converts && from == to && !wasSkipped:
		return nil
	case converts:
		return []ProgramChange{{Message: describeConversion(c.Next, after)}}
	case converted:
		return []ProgramChange{{
			Message: describeConversion(c.Prev, uses) + " until this change",
		}}
	default:
		return []ProgramChange{{Message: "skips each new sample until this change"}}
	}
}

// WriteChanges returns what c changes in the samples that a program with uses writes.
// The program can start to write samples that no longer convert to the unit of the
// channel. Samples that convert are no change, since each reader converts them.
func (c Change) WriteChanges(uses []UnitUse) []ProgramChange {
	has, gives, lost := skipped(c.Next, c.uses(uses))
	if _, _, wasLost := skipped(c.Prev, uses); !lost || wasLost {
		return nil
	}
	return []ProgramChange{{Message: fmt.Sprintf(
		"writes each sample in %s, which does not convert to %s", gives, has,
	)}}
}

// uses returns uses as a program that has them needs them after c. A program from
// before the first unit of the channel ignores it.
func (c Change) uses(uses []UnitUse) []UnitUse {
	if label, ok := labelChange(c.Prev, c.Next); ok && label.Old == "" {
		return pinUnit(uses, c.Next.Key(), ignoredUnit)
	}
	move, _ := unitMoveOf(c.Prev, c.Next)
	return move.Uses(uses, c.Next.Key())
}

// Changes are the changes of several channels, at most one for each.
type Changes []Change

// With returns c with the change of a channel from prev to next. A channel that c
// changes already keeps the Prev that it has there.
func (c Changes) With(prev, next Channel) Changes {
	c = slices.Clone(c)
	for i := range c {
		if c[i].Next.Key() == next.Key() {
			c[i].Next = next
			return c
		}
	}
	return append(c, Change{Prev: prev, Next: next})
}

// Keys returns the keys of the channels of c.
func (c Changes) Keys() []Key {
	return lo.Map(c, func(c Change, _ int) Key { return c.Next.Key() })
}

// Of returns the change of the channel with key, or false for none.
func (c Changes) Of(key Key) (Change, bool) {
	for i := range c {
		if c[i].Next.Key() == key {
			return c[i], true
		}
	}
	return Change{}, false
}

// Uses returns uses as a program that has them needs them after c.
func (c Changes) Uses(uses []UnitUse) []UnitUse {
	for i := range c {
		uses = c[i].uses(uses)
	}
	return uses
}
