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
	"math"
	"strings"

	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

const (
	// UnlabeledUnit is the entry of Channel.Units for the samples from before the
	// channel had a unit, or for the first unit of a channel created with one.
	UnlabeledUnit UnitKey = 0
	// lostUnit is the entry of Channel.Units for the samples whose unit a repair lost.
	lostUnit UnitKey = math.MaxUint16
)

// setUnit returns c with the unit that text names for its new samples, or with none
// when text is blank. The samples that c has keep theirs. It returns an error wrapping
// validate.ErrValidation when c holds no numbers, or has no entry left for the unit.
func setUnit(c Channel, text string) (Channel, error) {
	text = normalizeUnit(text)
	if text == c.UnitText() {
		return c, nil
	}
	if err := checkHoldsUnit(c, text); err != nil {
		return Channel{}, err
	}
	key, ok := findUnit(c.Units, text)
	// Each stretch of samples with no unit gets its own entry, so that a later label of
	// one never covers another.
	if !ok || text == "" {
		if key = nextUnit(c.Units); key == lostUnit {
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

// LabelUnit returns c with text as the unit of the entry of c.Units with key. A new
// channel takes its unit as the label of UnlabeledUnit, since it has no older samples.
// It returns an error wrapping validate.ErrValidation when c has no such entry, or
// holds no numbers.
func LabelUnit(c Channel, key UnitKey, text string) (Channel, error) {
	text = normalizeUnit(text)
	if _, ok := c.Units[key]; !ok && key != UnlabeledUnit && key != lostUnit {
		return Channel{}, validate.PathedError(
			validate.Errorf("channel %q has no unit %d", c.Name, key),
			"key",
		)
	}
	if err := checkHoldsUnit(c, text); err != nil {
		return Channel{}, err
	}
	if text == c.Units[key] {
		return c, nil
	}
	c.Units = withUnit(c.Units, key, text)
	// Another entry can now have the text of the current one.
	c.Unit, _ = findUnit(c.Units, c.UnitText())
	return c, nil
}

// dropUnit returns c without its unit when c does not hold numbers, as after a change
// of its data type, and the action that does this.
func dropUnit(c Channel) (Channel, []Action, error) {
	if holdsNumbers(c) || c.UnitText() == "" {
		return c, nil, nil
	}
	next, err := setUnit(c, "")
	return next, []Action{NewSetUnitAction(SetUnitPayload{})}, err
}

// normalizeUnit returns the form of text that the Core stores: the symbol of a unit
// that Synnax knows, or else text with no space around it.
func normalizeUnit(text string) string {
	if u, ok := unit.Find(text); ok {
		return u.Symbol
	}
	return strings.TrimSpace(text)
}

func checkHoldsUnit(c Channel, text string) error {
	if text == "" || holdsNumbers(c) {
		return nil
	}
	return validate.PathedError(
		validate.Errorf(
			"channel %q holds no numbers, so it cannot have a unit",
			c.Name,
		),
		"unit",
	)
}

func holdsNumbers(c Channel) bool { return telem.NumericDataType(c.DataType).IsValid() }

// findUnit returns the highest entry of units with text, and whether there is one. New
// samples never take lostUnit.
func findUnit(units map[UnitKey]string, text string) (key UnitKey, ok bool) {
	ok = units[UnlabeledUnit] == text
	for k, t := range units {
		if t == text && k != lostUnit && k >= key {
			key, ok = k, true
		}
	}
	return key, ok
}

// nextUnit returns the key of the next entry of units, or lostUnit when none is left.
func nextUnit(units map[UnitKey]string) UnitKey {
	var last UnitKey
	for k := range units {
		if k != lostUnit {
			last = max(last, k)
		}
	}
	return last + 1
}

func withUnit(units map[UnitKey]string, key UnitKey, text string) map[UnitKey]string {
	next := make(map[UnitKey]string, len(units)+1)
	maps.Copy(next, units)
	next[key] = text
	return next
}
