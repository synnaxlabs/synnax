// Copyright 2027 Synnax Labs, Inc.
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
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/unit"
)

// UnitText is the place in a document for the unit beside a number.
type UnitText struct {
	// At holds the path and the guards of the text in its document.
	At patch.Set
	// Text is the unit beside the number, which can be any text, or empty for none.
	Text string
	// Channels are the channels whose numbers the text names, or 0 for none. The text
	// goes with the first one whose numbers it can show, so a control names its command
	// channel first: a wrong number on a screen is safer than a wrong command.
	Channels []channel.Key
	// Given is whether a channel gives the text until a person picks another, as on an
	// axis. An empty one then becomes the first unit of its channel, and one that names
	// the unit of its channel goes once nobody knows that unit.
	Given bool
}

// UnitsConfig says where the documents of one type hold the units of channels.
type UnitsConfig[K gorp.Key, E gorp.Entry[K], A any] struct {
	// Type is the resource type of the documents.
	//
	// [REQUIRED]
	Type resource.Type
	// Channel holds the channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Table holds the documents.
	//
	// [REQUIRED]
	Table *gorp.Table[K, E]
	// Actions sends the actions that change a document.
	//
	// [REQUIRED]
	Actions *actions.State[K, A]
	// Using returns a filter for the documents that use a channel of keys.
	//
	// [REQUIRED]
	Using func(keys ...channel.Key) gorp.Filter[K, E]
	// Texts returns the place of each unit in e.
	//
	// [REQUIRED]
	Texts func(e E) []UnitText
	// Set returns the action that puts text at a place.
	//
	// [REQUIRED]
	Set func(at patch.Set, text string) A
	// Reduce applies acts to e.
	//
	// [REQUIRED]
	Reduce func(e E, acts ...A) error
}

// Change keeps each number, limit, and command of the documents as it is through
// changes of the units of channels. A text that goes with the unit of its channel
// becomes the new text of the unit. One that names no unit becomes the unit that a move
// leaves. A document that keep accepts does not change, and nil keep accepts none.
// Change checks nothing else in a document, so one that an older rule allowed still
// changes.
func (c UnitsConfig[K, E, A]) Change(
	ctx context.Context,
	tx gorp.Tx,
	changes map[channel.Key]channel.UnitChange,
	keep func(holder gorp.Target) bool,
) error {
	var using []E
	if err := c.Table.NewRetrieve().
		Where(c.Using(slices.Collect(maps.Keys(changes))...)).
		Entries(&using).
		Exec(ctx, tx); err != nil {
		return err
	}
	using = slices.DeleteFunc(using, func(e E) bool {
		return keep != nil && keep(gorp.NewTarget(string(c.Type), e.GorpKey()))
	})
	texts := lo.Map(using, func(e E, _ int) []UnitText {
		return lo.Filter(c.Texts(e), func(t UnitText, _ int) bool {
			return lo.SomeBy(t.Channels, func(key channel.Key) bool {
				return lo.HasKey(changes, key)
			})
		})
	})
	channels, err := c.channelsOf(ctx, tx, slices.Concat(texts...))
	if err != nil {
		return err
	}
	for i, e := range using {
		acts, err := c.set(e, texts[i], func(t UnitText) (string, bool) {
			return t.after(changes, channels)
		})
		if err != nil {
			return err
		}
		if len(acts) == 0 {
			continue
		}
		if err = c.Table.NewCreate().Entry(e).Exec(ctx, tx); err != nil {
			return err
		}
		c.Actions.Dispatcher().Attach(tx, e.GorpKey(), acts...)
	}
	return nil
}

// Export names the unit of each number, limit, and command of e, for a file. Each empty
// text becomes the unit of its channel, so the file means the same after the channel
// moves to another unit. So does a text that names no unit once the channel has left
// its first one, because Import takes the numbers beside such a text to be in the first
// unit.
func (c UnitsConfig[K, E, A]) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	e E,
) error {
	texts := c.Texts(e)
	channels, err := c.channelsOf(ctx, snap, texts)
	if err != nil {
		return err
	}
	_, err = c.set(e, texts, func(t UnitText) (string, bool) {
		for _, key := range t.Channels {
			now := t.unitOf(channels[key])
			if fits, _ := show(now, t.Text); now == "" || !fits {
				continue
			}
			_, moved := channel.MoveFromFirst(channels[key])
			return now, t.Text == "" || moved && !unit.Converts(now, t.Text)
		}
		return "", false
	})
	return err
}

// Import keeps each number, limit, and command of e, from a file, as it was in the
// file. A text that names no unit for its channel stands for the first unit of the
// channel, because every older file leaves the unit out. converts is false for a file
// from before its texts converted numbers: a text that would now convert or refuse them
// becomes that first unit too.
func (c UnitsConfig[K, E, A]) Import(
	ctx context.Context,
	snap gorp.Snapshot,
	e E,
	converts bool,
) error {
	texts := c.Texts(e)
	channels, err := c.channelsOf(ctx, snap, texts)
	if err != nil {
		return err
	}
	labels := make(map[channel.Key]channel.UnitChange, len(channels))
	moves := make(map[channel.Key]channel.UnitChange)
	for key, ch := range channels {
		move, moved := channel.MoveFromFirst(ch)
		labels[key] = channel.UnitChange{New: move.Old}
		if moved {
			moves[key] = move
		}
	}
	_, err = c.set(e, texts, func(t UnitText) (string, bool) {
		changed := false
		if !converts {
			var text string
			if text, changed = t.after(labels, nil); changed {
				t.Text = text
			}
		}
		if text, ok := t.after(moves, channels); ok {
			return text, true
		}
		return t.Text, changed
	})
	return err
}

// set gives each of texts, which e holds, the text that change returns for it, and
// returns the actions that did so.
func (c UnitsConfig[K, E, A]) set(
	e E,
	texts []UnitText,
	change func(UnitText) (string, bool),
) ([]A, error) {
	var acts []A
	for _, t := range texts {
		if text, ok := change(t); ok {
			acts = append(acts, c.Set(t.At, text))
		}
	}
	return acts, c.Reduce(e, acts...)
}

// channelsOf returns the channels of texts that snap holds.
func (c UnitsConfig[K, E, A]) channelsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	texts []UnitText,
) (map[channel.Key]channel.Channel, error) {
	var (
		keys  []channel.Key
		found []channel.Channel
	)
	for _, t := range texts {
		keys = append(keys, t.Channels...)
	}
	err := c.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap)
	return lo.KeyBy(found, channel.Channel.Key), err
}

// unitOf returns the unit of the numbers of c beside t, or empty text for none. A unit
// that only older samples have gives t no text.
func (t UnitText) unitOf(c channel.Channel) string {
	if !t.Given {
		_, text := channel.UnitOf(c, nil)
		return text
	}
	if !unit.Measures(c.DataType) {
		return ""
	}
	return c.UnitText()
}

// after returns the unit that t must have to keep its numbers through changes, and
// false when t keeps its text. channels holds the channels of t that exist. A heal also
// changes the unit of one that does not.
func (t UnitText) after(
	changes map[channel.Key]channel.UnitChange,
	channels map[channel.Key]channel.Channel,
) (string, bool) {
	for _, key := range t.Channels {
		c, exists := channels[key]
		if t.Given && exists && !unit.Measures(c.DataType) {
			continue
		}
		has := t.unitOf(c)
		change, changed := changes[key]
		if changed && change.Moved {
			has = change.Old
		} else if changed && (!t.Given || !exists || has == change.New) {
			has = change.New
			if t.follows(change) {
				return has, true
			}
		}
		// The numbers of this channel depend on the text, so no later one changes it.
		if fits, _ := show(has, t.Text); has != "" && fits {
			// A number beside a text that its unit converts to shows in the unit of the
			// text, whatever unit it comes in.
			return has, change.Moved && change.Old != change.New &&
				!unit.Converts(has, t.Text)
		}
	}
	return "", false
}

// follows reports whether t must become label.New to keep its numbers as they are. It
// must when its text left the numbers as they were, and would now convert or refuse
// them, or still names the old unit. A text that converted the numbers names a unit of
// its own, so it stays. So does a given text at the first unit of a channel, since
// another channel gave it.
func (t UnitText) follows(label channel.UnitChange) bool {
	if t.Given && label.Old == "" {
		return t.Text == ""
	}
	if _, plain := show(label.Old, t.Text); !plain || label.New == "" && !t.Given {
		return false
	}
	_, plain := show(label.New, t.Text)
	return !plain || label.Old != "" && unit.Normalize(t.Text) == label.Old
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
		return true, c.Identity()
	}
	plain = !unit.Differ(has, text)
	return plain, plain
}
