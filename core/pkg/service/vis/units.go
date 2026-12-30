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

// UnitText is a unit that a document shows beside a number.
type UnitText struct {
	// At holds the path and the guards of the text in its document.
	At patch.Set
	// Text is the unit that a person typed, which can be any text.
	Text string
	// Channels are the channels whose numbers the text names, or 0 for none. The text
	// follows the first one that it converts for, so a control names its command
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
// with texts as it is while channels get their first unit. first maps each of those
// channels to the text of its unit, and units returns the units of the others.
//
// Until a channel has a unit, a text beside its number changes nothing. From then on,
// the number converts into the text. So AdoptUnits sets each text that would change its
// number to the unit of the channel. It leaves a text that names no known unit, one
// that measures another quantity, and one that gives the same number, such as hPa for
// mbar.
func AdoptUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	texts []UnitText,
	first map[channel.Key]string,
	units UnitsFunc,
) ([]patch.Set, error) {
	others, err := otherUnits(ctx, snap, texts, first, units)
	if err != nil {
		return nil, err
	}
	var sets []patch.Set
	for _, t := range texts {
		if text, ok := adopted(t, first, others); ok {
			t.At.Value = text
			sets = append(sets, t.At)
		}
	}
	return sets, nil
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
	first, err := units(ctx, snap, keys...)
	if err != nil {
		return nil, err
	}
	return AdoptUnits(ctx, snap, texts, first, nil)
}

// otherUnits returns the units of the channels that share a text with a channel of
// first.
func otherUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	texts []UnitText,
	first map[channel.Key]string,
	units UnitsFunc,
) (map[channel.Key]string, error) {
	var keys []channel.Key
	for _, t := range texts {
		if len(t.Channels) < 2 {
			continue
		}
		for _, key := range t.Channels {
			if _, ok := first[key]; !ok && key != 0 {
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
func adopted(t UnitText, first, others map[channel.Key]string) (string, bool) {
	typed, ok := unit.Find(t.Text)
	if !ok {
		return "", false
	}
	same, _ := unit.NewConversion(typed, typed)
	for _, key := range t.Channels {
		text, isFirst := first[key]
		if !isFirst {
			text = others[key]
		}
		has, ok := unit.Find(text)
		if !ok {
			continue
		}
		if c, ok := unit.NewConversion(has, typed); ok {
			return text, isFirst && c != same
		}
	}
	return "", false
}
