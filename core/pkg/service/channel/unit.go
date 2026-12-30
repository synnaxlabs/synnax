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

	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

const (
	// UnlabeledUnit is the entry of Channel.Units for the samples from before the
	// channel had a unit, or for the first unit of a channel created with one.
	UnlabeledUnit UnitKey = 0
	// maxUnit is the highest key that Channel.Units can have. It never has
	// telem.NamedUnit or telem.UnknownUnit: two repairs can lose two units.
	maxUnit = UnitKey(telem.NamedUnit) - 1
)

// setUnit returns c with the unit that text names for its new samples. The samples that
// c has keep theirs. It returns an error wrapping validate.ErrValidation when c has
// another unit, because no automation can keep reading in the old one yet, and when c
// has no entry left for the unit.
func setUnit(c Channel, text string) (Channel, error) {
	has, text := c.UnitText(), unit.Normalize(text)
	if text == has {
		return c, nil
	}
	if has != "" {
		return Channel{}, validate.PathedError(
			validate.Errorf("channel %q already has the unit %q", c.Name, has),
			"unit",
		)
	}
	found, ok := c.Distribution().FindUnit(text)
	key := UnitKey(found)
	if !ok {
		if key = nextUnit(c.Units); key > maxUnit {
			return Channel{}, validate.PathedError(
				validate.Errorf("channel %q has had too many units", c.Name),
				"unit",
			)
		}
		c.Units = withUnit(c.Units, key, text)
	}
	c.Unit = key
	return c, nil
}

// LabelUnit returns c with text as the unit of the entry of c.Units with key. It never
// changes the entry that new samples take, so another label undoes it. A new channel
// takes its unit as the label of UnlabeledUnit, since it has no older samples. It
// returns an error wrapping validate.ErrValidation when c has no such entry.
func LabelUnit(c Channel, key UnitKey, text string) (Channel, error) {
	text = unit.Normalize(text)
	if _, ok := c.Units[key]; !ok && key != UnlabeledUnit {
		return Channel{}, validate.PathedError(
			validate.Errorf("channel %q has no unit %d", c.Name, key),
			"key",
		)
	}
	if text == c.Units[key] {
		return c, nil
	}
	c.Units = withUnit(c.Units, key, text)
	return c, nil
}

// nextUnit returns the key of the next entry of units, which is above maxUnit when none
// is left.
func nextUnit(units map[UnitKey]string) UnitKey {
	var last UnitKey
	for k := range units {
		last = max(last, k)
	}
	return last + 1
}

func withUnit(units map[UnitKey]string, key UnitKey, text string) map[UnitKey]string {
	next := make(map[UnitKey]string, len(units)+1)
	maps.Copy(next, units)
	next[key] = text
	return next
}
