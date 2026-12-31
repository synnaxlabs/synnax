// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package vis holds what the visualizations share: the configs that they store, and how
// a unit beside a number follows the channel of the number.
package vis

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/unit"
)

// UnitText is the place in a document for the unit beside a number.
type UnitText struct {
	// At holds the path and the guards of the text in its document.
	At patch.Set
	// Text is the unit that a person typed, which can be any text, or empty for none.
	Text string
	// Channels are the channels whose numbers the text names, or 0 for none. The text
	// goes with the first one whose numbers it can show, so a control names its command
	// channel first: a wrong number on a screen is safer than a wrong command.
	Channels []channel.Key
}

// UnitsFunc returns the text of the unit of each channel of keys, as snap holds them,
// without the channels that have no unit.
type UnitsFunc func(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...channel.Key,
) (map[channel.Key]string, error)

// AdoptUnits returns the sets that keep each number, limit, and command of a document
// with texts as it is while the units of channels get labels. Each text that Follows
// the label of its channel becomes the new one. units returns the units of the channels
// that labels does not hold. A label with no text sets nothing, because no text changes
// a number whose unit nobody knows.
func AdoptUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	texts []UnitText,
	labels map[channel.Key]channel.UnitLabel,
	units UnitsFunc,
) ([]patch.Set, error) {
	others, err := otherUnits(
		ctx,
		snap,
		texts,
		func(key channel.Key) bool { _, ok := labels[key]; return ok },
		units,
	)
	if err != nil {
		return nil, err
	}
	return setTexts(texts, func(t UnitText) (string, bool) {
		return adopted(t, labels, others)
	}), nil
}

// KeepUnits returns the sets that keep each number, limit, and command of a document
// with texts as it is while the channel with key moves to another unit. Each text that
// names no unit for the channel becomes the unit that move leaves. units returns the
// units of the other channels.
func KeepUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	texts []UnitText,
	key channel.Key,
	move channel.UnitMove,
	units UnitsFunc,
) ([]patch.Set, error) {
	others, err := otherUnits(
		ctx,
		snap,
		texts,
		func(k channel.Key) bool { return k == key },
		units,
	)
	if err != nil {
		return nil, err
	}
	return setTexts(texts, func(t UnitText) (string, bool) {
		return kept(t, key, move, others)
	}), nil
}

// setTexts returns a set of each of texts that change gives another text.
func setTexts(texts []UnitText, change func(UnitText) (string, bool)) []patch.Set {
	var sets []patch.Set
	for _, t := range texts {
		if text, ok := change(t); ok {
			t.At.Value = text
			sets = append(sets, t.At)
		}
	}
	return sets
}

// AdoptAllUnits returns what AdoptUnits returns when every channel of texts that has a
// unit gets it now. It is for a document from before its texts converted numbers.
func AdoptAllUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	texts []UnitText,
	units UnitsFunc,
) ([]patch.Set, error) {
	var keys []channel.Key
	for _, t := range texts {
		keys = append(keys, t.Channels...)
	}
	if units == nil || len(keys) == 0 {
		return nil, nil
	}
	has, err := units(ctx, snap, keys...)
	if err != nil {
		return nil, err
	}
	return AdoptUnits(ctx, snap, texts, FirstLabels(has), nil)
}

// FirstLabels returns the labels that give each channel of units its first unit.
func FirstLabels(units map[channel.Key]string) map[channel.Key]channel.UnitLabel {
	labels := make(map[channel.Key]channel.UnitLabel, len(units))
	for key, text := range units {
		labels[key] = channel.UnitLabel{New: text}
	}
	return labels
}

// Follows reports whether text, a unit that shows beside the numbers of a channel, must
// become label.New to keep them as they are. It must when text left the numbers as they
// were, and would now convert or refuse them, or still names the old unit. A text that
// converted the numbers names a unit of its own, so it stays.
func Follows(text string, label channel.UnitLabel) bool {
	if _, plain := show(label.Old, text); !plain {
		return false
	}
	_, plain := show(label.New, text)
	return !plain || label.Old != "" && unit.Normalize(text) == label.Old
}

// otherUnits returns the units of the channels that share a text with a channel that
// changed accepts.
func otherUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	texts []UnitText,
	changed func(channel.Key) bool,
	units UnitsFunc,
) (map[channel.Key]string, error) {
	var keys []channel.Key
	for _, t := range texts {
		if len(t.Channels) < 2 {
			continue
		}
		for _, key := range t.Channels {
			if key != 0 && !changed(key) {
				keys = append(keys, key)
			}
		}
	}
	if units == nil || len(keys) == 0 {
		return nil, nil
	}
	return units(ctx, snap, keys...)
}

// adopted returns the unit that t must have, and false when t keeps its text.
func adopted(
	t UnitText,
	labels map[channel.Key]channel.UnitLabel,
	others map[channel.Key]string,
) (string, bool) {
	for _, key := range t.Channels {
		has := others[key]
		if label, ok := labels[key]; ok {
			has = label.New
			if has != "" && Follows(t.Text, label) {
				return has, true
			}
		}
		// The numbers of this channel depend on the text, so no later one changes it.
		if fits, _ := show(has, t.Text); has != "" && fits {
			return "", false
		}
	}
	return "", false
}

// kept returns the unit that t must have to keep its numbers when the channel with key
// moves to another unit, and false when t keeps its text.
func kept(
	t UnitText,
	key channel.Key,
	move channel.UnitMove,
	others map[channel.Key]string,
) (string, bool) {
	for _, k := range t.Channels {
		has := others[k]
		if k == key {
			has = move.Old
		}
		// The numbers of the first channel that the text fits depend on it.
		if fits, _ := show(has, t.Text); has != "" && fits {
			return has, k == key && !names(has, t.Text)
		}
	}
	return "", false
}

// names reports whether text names has, or a unit that a number in has converts to. A
// number beside such a text shows in the unit of the text, whatever unit it comes in.
func names(has, text string) bool {
	from, ok := unit.Find(has)
	to, named := unit.Find(text)
	if !ok || !named {
		return unit.Normalize(text) == has
	}
	_, ok = unit.NewConversion(from, to)
	return ok
}

// show returns whether a number in the unit has can show beside text, and whether it
// then shows as it is. Every number shows as it is beside a text that names no unit,
// and so does a number whose unit nobody knows. Pluto shows numbers by the same rule.
func show(has, text string) (fits, plain bool) {
	to, ok := unit.Find(text)
	if !ok || has == "" {
		return true, true
	}
	from, ok := unit.Find(has)
	if !ok {
		return false, false
	}
	if c, ok := unit.NewConversion(from, to); ok {
		same, _ := unit.NewConversion(to, to)
		return true, c == same
	}
	plain = !unit.Differ(has, text)
	return plain, plain
}
