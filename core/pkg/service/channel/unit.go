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
	"context"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/synnaxlabs/gorp"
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
	// maxUnitLength is the most characters that the text of a unit has.
	maxUnitLength = 128
)

// setUnit returns c with the unit that text names for its new samples. The samples that
// c has keep theirs. It returns an error wrapping validate.ErrValidation when c has
// another unit, because no automation can keep reading in the old one yet, when c is a
// copy, whose unit is that of its origin, when c has no entry left for the unit, and
// when text is not one short line.
func setUnit(c Channel, text string) (Channel, error) {
	text, err := parseUnit(text)
	if err != nil {
		return Channel{}, err
	}
	has := c.UnitText()
	if text == has {
		return c, nil
	}
	if c.Origin != nil {
		return Channel{}, validate.PathedError(
			validate.Errorf(
				"channel %q is a copy: set the unit on the Core that it comes from",
				c.Name,
			),
			"unit",
		)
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
		if c, key, err = addUnit(c, text); err != nil {
			return Channel{}, err
		}
	}
	c.Unit = key
	return c, nil
}

// addUnit returns c with a new entry of c.Units for text, and the key of the entry. It
// returns an error wrapping validate.ErrValidation when c has no entry left.
func addUnit(c Channel, text string) (Channel, UnitKey, error) {
	key := nextUnit(c.Units)
	if key > maxUnit {
		return Channel{}, 0, validate.PathedError(
			validate.Errorf("channel %q has had too many units", c.Name),
			"unit",
		)
	}
	c.Units = withUnit(c.Units, key, text)
	return c, key, nil
}

// AddUnits gives each channel of units an entry of Channel.Units for the unit that its
// text names, unless the channel has one or the text is empty. The new samples of the
// channel keep their unit. It returns an error wrapping query.ErrNotFound when no
// channel has a key, and one wrapping validate.ErrValidation, at the key of the
// channel, when a channel has no entry left or when a text is not one short line.
func (w Writer) AddUnits(ctx context.Context, units map[Key]string) error {
	var channels []Channel
	if err := gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](slices.Sorted(maps.Keys(units))...)),
		&channels).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, c := range channels {
		text, err := parseUnit(units[c.Key()])
		if err != nil {
			return validate.PathedError(err, c.Key().String())
		}
		if _, ok := c.Distribution().FindUnit(text); ok || text == "" {
			continue
		}
		next, key, err := addUnit(c, text)
		if err != nil {
			return validate.PathedError(err, c.Key().String())
		}
		if err = w.svc.table.NewCreate().Entry(&next).Exec(ctx, w.tx); err != nil {
			return err
		}
		w.dispatcher.Attach(
			w.tx,
			c.Key(),
			NewLabelUnitAction(LabelUnitPayload{Key: key, Unit: text}),
		)
	}
	return nil
}

// RestoreUnits gives each channel the entries of units that it lacks, with their keys,
// such as those that this Core lost when it was rebuilt. An entry that a channel has
// keeps its text, and the new samples of the channel keep their unit. It never adds
// UnlabeledUnit, which would also label the samples that came since. It returns an
// error
// wrapping query.ErrNotFound when no channel has a key, and one wrapping
// validate.ErrValidation, at the key of the channel, when an entry is not one that a
// channel can have.
func (w Writer) RestoreUnits(
	ctx context.Context,
	units map[Key]map[UnitKey]string,
) error {
	var channels []Channel
	if err := gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](slices.Sorted(maps.Keys(units))...)),
		&channels).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, c := range channels {
		var acts []Action
		for _, key := range slices.Sorted(maps.Keys(units[c.Key()])) {
			if _, ok := c.Units[key]; ok || key == UnlabeledUnit {
				continue
			}
			text, err := parseEntry(key, units[c.Key()][key])
			if err != nil {
				return validate.PathedError(err, c.Key().String())
			}
			c.Units = withUnit(c.Units, key, text)
			acts = append(acts, NewLabelUnitAction(
				LabelUnitPayload{Key: key, Unit: text},
			))
		}
		if len(acts) == 0 {
			continue
		}
		if err := w.svc.table.NewCreate().Entry(&c).Exec(ctx, w.tx); err != nil {
			return err
		}
		w.dispatcher.Attach(w.tx, c.Key(), acts...)
	}
	return nil
}

// LabelUnit returns c with text as the unit of the entry of c.Units with key. It never
// changes the entry that new samples take, so another label undoes it. A new channel
// takes its unit as the label of UnlabeledUnit, since it has no older samples. It
// returns an error wrapping validate.ErrValidation when c has no such entry, or when
// text is not one short line.
func LabelUnit(c Channel, key UnitKey, text string) (Channel, error) {
	text, err := parseUnit(text)
	if err != nil {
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

// MirrorUnits returns c, a copy, with current and units, the Channel.Unit and
// Channel.Units of its origin. The samples of c hold the keys that they have there, so
// each text keeps its key. An entry that only c has stays, since samples of c can be in
// it. MirrorUnits returns an error wrapping validate.ErrValidation when c is no copy,
// when units has no entry for current, and when an entry is not one that a channel can
// have.
func MirrorUnits(
	c Channel,
	current UnitKey,
	units map[UnitKey]string,
) (Channel, error) {
	if c.Origin == nil {
		return Channel{}, validate.PathedError(
			validate.Errorf(
				"channel %q is no copy, so it has no units to mirror",
				c.Name,
			),
			"units",
		)
	}
	if _, ok := units[current]; !ok && current != UnlabeledUnit {
		return Channel{}, validate.PathedError(
			validate.Errorf("must have an entry for the current unit %d", current),
			"units",
		)
	}
	for _, key := range slices.Sorted(maps.Keys(units)) {
		text, err := parseEntry(key, units[key])
		if err != nil {
			return Channel{}, err
		}
		if held, ok := c.Units[key]; !ok || held != text {
			c.Units = withUnit(c.Units, key, text)
		}
	}
	c.Unit = current
	return c, nil
}

// parseEntry returns the form of text that the Core stores for the entry of
// Channel.Units with key. It returns an error wrapping validate.ErrValidation, at
// units,
// when no channel can have the entry.
func parseEntry(key UnitKey, text string) (string, error) {
	if key > maxUnit {
		return "", validate.PathedError(
			validate.Errorf("must not have the key %d", key), "units",
		)
	}
	text, err := parseUnit(text)
	if err != nil {
		return "", validate.PathedError(err, "units")
	}
	return text, nil
}

// parseUnit returns the form of text that the Core stores. It returns an error wrapping
// validate.ErrValidation when text is not one line of valid UTF-8 with at most
// maxUnitLength characters.
func parseUnit(text string) (string, error) {
	text = unit.Normalize(text)
	v := validate.New()
	v.Ternary("unit", !utf8.ValidString(text), "must be valid UTF-8")
	v.Ternary(
		"unit",
		strings.ContainsFunc(text, unicode.IsControl),
		"must be one line of text",
	)
	v.MaxLength("unit", text, maxUnitLength)
	return text, v.Error()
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
