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
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

const (
	// UnlabeledUnit is the entry of Channel.Units for the samples from before the
	// channel had a unit, or for the first unit of a channel created with one.
	UnlabeledUnit UnitKey = 0
	// lostUnit is the key of the samples whose unit a repair lost. Channel.Units never
	// has it, because two repairs can lose two units.
	lostUnit = UnitKey(telem.UnknownUnit)
	// maxUnitLength is the most characters that the text of a unit has.
	maxUnitLength = 128
)

// setUnit returns c with the unit that text names for its new samples. The samples that
// c has keep theirs. It returns an error wrapping validate.ErrValidation when c has
// another unit, because no automation can keep reading in the old one yet, when c has
// no entry left for the unit, and when text is not one short line.
func setUnit(c Channel, text string) (Channel, error) {
	has, text := c.UnitText(), normalizeUnit(text)
	if err := checkUnit(text); err != nil {
		return Channel{}, err
	}
	if text == has {
		return c, nil
	}
	if has != "" {
		return Channel{}, validate.PathedError(
			validate.Errorf("channel %q already has the unit %q", c.Name, has),
			"unit",
		)
	}
	key, ok := findUnit(c.Units, text)
	if !ok {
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

// LabelUnit returns c with text as the unit of the entry of c.Units with key. It never
// changes the entry that new samples take, so another label undoes it. A new channel
// takes its unit as the label of UnlabeledUnit, since it has no older samples. It
// returns an error wrapping validate.ErrValidation when c has no such entry, or when
// text is not one short line.
func LabelUnit(c Channel, key UnitKey, text string) (Channel, error) {
	text = normalizeUnit(text)
	if err := checkUnit(text); err != nil {
		return Channel{}, err
	}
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

// normalizeUnit returns the form of text that the Core stores: the symbol of a unit
// that Synnax knows, or else text with no space around it.
func normalizeUnit(text string) string {
	if u, ok := unit.Find(text); ok {
		return u.Symbol
	}
	return strings.TrimSpace(text)
}

// checkUnit returns an error wrapping validate.ErrValidation when text is not one line
// of valid UTF-8 with at most maxUnitLength characters.
func checkUnit(text string) error {
	v := validate.New()
	v.Ternary("unit", !utf8.ValidString(text), "must be valid UTF-8")
	v.Ternary(
		"unit",
		strings.ContainsFunc(text, unicode.IsControl),
		"must be one line of text",
	)
	v.MaxLength("unit", text, maxUnitLength)
	return v.Error()
}

// findUnit returns the highest entry of units with text, and whether there is one.
func findUnit(units map[UnitKey]string, text string) (key UnitKey, ok bool) {
	for k, t := range units {
		if t == text && k >= key {
			key, ok = k, true
		}
	}
	return key, ok
}

// nextUnit returns the key of the next entry of units, or lostUnit when none is left.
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
