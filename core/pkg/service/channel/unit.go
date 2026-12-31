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
	"hash/fnv"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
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
	// minLaterUnit is the lowest key of a unit after the first one of a channel. The
	// first one gets a key below it.
	minLaterUnit UnitKey = 1 << 15
	// maxUnitLength is the most characters that the text of a unit has.
	maxUnitLength = 128
)

// UnitLabel is a new text for a unit of a channel. The numbers of its samples stay as
// they are.
type UnitLabel struct {
	// Old is the text that the unit had, or empty for the first unit of the channel.
	Old string
	// New is the text that the unit has now, or empty when nobody knows the unit.
	New string
}

// UnitMove is a change of the unit that the new samples of a channel are in. The
// samples that the channel has keep theirs.
type UnitMove struct {
	// Key is the entry of Channel.Units that numbers beside the channel were in: the
	// unit of its new samples, or the first unit when those had none.
	Key UnitKey
	// Old is the text of the entry. It equals New when no number moves to another unit,
	// which only a heal does.
	Old string
	// New is the text of the same entry of the channel after the change.
	New string
	// Healed is nil, unless the numbers move to another channel in a heal. It then maps
	// each entry of Channel.Units of the deleted channel to the one that names the same
	// unit in the other channel, or to telem.UnknownUnit for none, and Key is an entry
	// of the other channel.
	Healed map[UnitKey]UnitKey
}

// Uses returns uses as a program that has them needs them after m, a move of the
// numbers beside the channel with key. A program that names no unit for the channel
// keeps the one that m leaves. After a heal, one that names a unit names the same one
// of the other channel, or ignores units when nobody knows the unit of that channel.
func (m UnitMove) Uses(uses []UnitUse, key Key) []UnitUse {
	at := slices.IndexFunc(uses, func(u UnitUse) bool { return u.Channel == key })
	if at < 0 {
		if m.Old == m.New {
			return uses
		}
		return pinUnit(uses, key, m.Key)
	}
	if m.Healed == nil || uses[at].Unit == UnitKey(telem.UnknownUnit) {
		return uses
	}
	to, ok := m.Healed[uses[at].Unit]
	if !ok {
		to = UnitKey(telem.UnknownUnit)
	}
	uses = slices.Clone(uses)
	uses[at].Unit = to
	return uses
}

// setUnit returns c with the unit that text names for its new samples, or with no unit
// for empty text. The samples that c has keep theirs. It returns an error wrapping
// validate.ErrValidation when c has no entry left for the unit, and when text is not
// one short line.
func setUnit(c Channel, text string) (Channel, error) {
	text, err := parseUnit(text)
	if err != nil {
		return Channel{}, err
	}
	if text == c.UnitText() {
		return c, nil
	}
	// Samples with no unit can be in any one, so each stretch of them has an entry that
	// a person can label on its own.
	found, ok := c.Distribution().FindUnit(text)
	key := UnitKey(found)
	if !ok || text == "" {
		if c, key, err = addUnit(c, text); err != nil {
			return Channel{}, err
		}
	}
	c.Unit = key
	return c, nil
}

// MoveUnit returns c as a set_unit action with text leaves it, and the move of the
// numbers beside c. The move is zero when they keep their unit, as with the first unit
// of c. It returns an error wrapping validate.ErrValidation when the action does.
func MoveUnit(c Channel, text string) (Channel, UnitMove, error) {
	next, err := setUnit(c, text)
	if err != nil {
		return Channel{}, UnitMove{}, err
	}
	move, ok := unitMove(c, next)
	if !ok {
		return next, UnitMove{}, nil
	}
	return next, move, nil
}

// addUnit returns c with a new entry of c.Units for text, and the key of the entry. It
// returns an error wrapping validate.ErrValidation when c has no entry left.
func addUnit(c Channel, text string) (Channel, UnitKey, error) {
	key, ok := nextUnit(c.Units, text)
	if !ok {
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
	labels := make(map[Key]UnitLabel)
	for _, c := range channels {
		text, err := parseUnit(units[c.Key()])
		if err != nil {
			return validate.PathedError(err, c.Key().String())
		}
		if _, ok := c.Distribution().FindUnit(text); ok || text == "" {
			continue
		}
		next, err := w.storeUnit(ctx, c, text)
		if err != nil {
			return validate.PathedError(err, c.Key().String())
		}
		if label, ok := labelChange(c, next); ok {
			labels[c.Key()] = label
		}
	}
	return w.unitsLabeled(ctx, labels, nil)
}

// storeUnit gives c, a stored channel, a new entry of Channel.Units for text, and
// returns it.
func (w Writer) storeUnit(
	ctx context.Context,
	c Channel,
	text string,
) (Channel, error) {
	c, key, err := addUnit(c, text)
	if err != nil {
		return Channel{}, err
	}
	if err = w.svc.table.NewCreate().Entry(&c).Exec(ctx, w.tx); err != nil {
		return Channel{}, err
	}
	w.dispatcher.Attach(
		w.tx,
		c.Key(),
		NewLabelUnitAction(LabelUnitPayload{Key: key, Unit: text}),
	)
	return c, nil
}

// labelChange returns the label that the unit of prev got in next, and false when it
// got none. A channel whose units all lost their text gets its first unit again.
func labelChange(prev, next Channel) (UnitLabel, bool) {
	key := unitEntry(prev)
	if prev.Units[key] == "" {
		text := unitText(next)
		return UnitLabel{New: text}, text != ""
	}
	label := UnitLabel{Old: prev.Units[key], New: next.Units[key]}
	return label, label.Old != label.New
}

// unitMove returns the change of the unit from prev to next, and false when numbers
// beside the channel stay in the same entry, or were in none.
func unitMove(prev, next Channel) (UnitMove, bool) {
	from, to := unitEntry(prev), unitEntry(next)
	move := UnitMove{Key: from, Old: next.Units[from], New: next.Units[to]}
	return move, move.Old != "" && from != to
}

// unitsChanged runs the hooks of the Service for a change of the units of a channel
// from prev to next.
func (w Writer) unitsChanged(ctx context.Context, prev, next Channel) error {
	if label, ok := labelChange(prev, next); ok {
		labels := map[Key]UnitLabel{next.Key(): label}
		if err := w.unitsLabeled(ctx, labels, nil); err != nil {
			return err
		}
	}
	move, ok := unitMove(prev, next)
	if !ok || w.svc.cfg.UnitMoved == nil {
		return nil
	}
	return w.svc.cfg.UnitMoved(ctx, w.tx, next.Key(), move, nil)
}

// healUnits keeps the numbers beside each deleted channel of moves as they are when its
// holders move to the channel that moves maps it to, one of channels. A holder of a
// channel that had no unit ignores the one of the other channel, and a holder of one
// that had a unit keeps it. The holders that keep accepts stay as they are.
func (w Writer) healUnits(
	ctx context.Context,
	channels []Channel,
	moves map[Key]Key,
	keep func(holder gorp.Target) bool,
) error {
	taken, err := w.svc.TombstonesOf(ctx, w.tx, slices.Collect(maps.Keys(moves))...)
	if err != nil {
		return err
	}
	live := lo.KeyBy(channels, Channel.Key)
	labels := make(map[Key]UnitLabel, len(taken))
	for _, t := range taken {
		dead, next := Channel{Unit: t.Unit, Units: t.Units}, live[moves[t.Key]]
		if unitText(dead) == "" {
			if text := unitText(next); text != "" {
				labels[t.Key] = UnitLabel{New: text}
			}
			continue
		}
		move, err := w.healedUnits(ctx, dead, next)
		if err != nil {
			return err
		}
		if f := w.svc.cfg.UnitMoved; f != nil {
			if err = f(ctx, w.tx, t.Key, move, keep); err != nil {
				return err
			}
		}
	}
	return w.unitsLabeled(ctx, labels, keep)
}

// healedUnits returns the move of the numbers beside dead to next. It gives next an
// entry for each unit of dead that it never had, but
// none when next has no unit at all: nobody knows that its samples are in one.
func (w Writer) healedUnits(ctx context.Context, dead, next Channel) (UnitMove, error) {
	healed := make(map[UnitKey]UnitKey, len(dead.Units))
	known := unitText(next) != ""
	for _, key := range slices.Sorted(maps.Keys(dead.Units)) {
		text := dead.Units[key]
		if !known || text == "" {
			healed[key] = UnitKey(telem.UnknownUnit)
			continue
		}
		if _, ok := next.Distribution().FindUnit(text); !ok {
			var err error
			if next, err = w.storeUnit(ctx, next, text); err != nil {
				return UnitMove{}, err
			}
		}
		found, _ := next.Distribution().FindUnit(text)
		healed[key] = UnitKey(found)
	}
	move := UnitMove{Healed: healed}
	if known {
		move.Key = healed[unitEntry(dead)]
		move.Old, move.New = unitText(dead), unitText(next)
	}
	return move, nil
}

// unitsLabeled runs the UnitsLabeled hook of the Service for the channels of labels,
// except for the holders that keep accepts.
func (w Writer) unitsLabeled(
	ctx context.Context,
	labels map[Key]UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	if f := w.svc.cfg.UnitsLabeled; f != nil && len(labels) > 0 {
		return f(ctx, w.tx, labels, keep)
	}
	return nil
}

// UnitTexts returns the text of the unit of each channel of keys, as snap holds them,
// without the channels that have no unit or do not exist. A channel with samples in a
// unit, but no unit for its new ones, gives the one with the lowest key.
func (s *Service) UnitTexts(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...Key,
) (map[Key]string, error) {
	return s.unitTexts(ctx, snap, gorp.MatchKeys[Key, *Channel](keys...))
}

// AllUnitTexts returns what UnitTexts returns for every channel that snap holds.
func (s *Service) AllUnitTexts(
	ctx context.Context,
	snap gorp.Snapshot,
) (map[Key]string, error) {
	return s.unitTexts(ctx, snap, gorp.Match(
		func(_ gorp.Context, c *Channel) (bool, error) { return len(c.Units) > 0, nil },
	))
}

// UnitMoves returns the move of each channel of keys from its first unit to the one of
// UnitTexts, as snap holds them, without the channels where both are the same. It keeps
// the numbers of a record that names no unit and can be older than the moves, such as
// one from a file.
func (s *Service) UnitMoves(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...Key,
) (map[Key]UnitMove, error) {
	var channels []Channel
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys(), &channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	moves := make(map[Key]UnitMove)
	for _, c := range channels {
		if first := channel.FirstUnit(c.Units); first != unitEntry(c) {
			moves[c.Key()] = UnitMove{
				Key: first, Old: c.Units[first], New: unitText(c),
			}
		}
	}
	return moves, nil
}

func (s *Service) unitTexts(
	ctx context.Context,
	snap gorp.Snapshot,
	filter gorp.Filter[Key, *Channel],
) (map[Key]string, error) {
	var channels []Channel
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(filter).
		SkipMissingKeys(), &channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	units := make(map[Key]string)
	for _, c := range channels {
		if text := unitText(c); text != "" {
			units[c.Key()] = text
		}
	}
	return units, nil
}

// unitText returns the text of the unitEntry of c, or empty text for none.
func unitText(c Channel) string { return c.Units[unitEntry(c)] }

// unitEntry returns the entry of c.Units for the new samples of c when it has text, or
// else the first unit of c.
func unitEntry(c Channel) UnitKey {
	if c.UnitText() != "" {
		return c.Unit
	}
	return channel.FirstUnit(c.Units)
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

// nextUnit returns the key of a new entry of units for text, and false when none is
// left. The key comes from the text. So when an older copy of a channel takes the place
// of the record, its next unit does not get the key of samples in another unit. The
// first unit of a channel has a lower key than each later one, and a new unit is never
// the first one while another has text. The TypeScript client follows the same rule.
func nextUnit(units map[UnitKey]string, text string) (UnitKey, bool) {
	low, high := UnlabeledUnit+1, minLaterUnit-1
	for key, other := range units {
		// A first unit that lost its text keeps its place.
		if key != UnlabeledUnit || other != "" {
			later := max(channel.FirstUnit(units)+1, minLaterUnit)
			low, high = min(later, maxUnit), maxUnit
			break
		}
	}
	h := fnv.New32a()
	lo.Must(h.Write([]byte(text)))
	size := uint32(high-low) + 1
	start := h.Sum32() % size
	for i := range size {
		key := low + UnitKey((start+i)%size)
		if _, ok := units[key]; !ok {
			return key, true
		}
	}
	return 0, false
}

func withUnit(units map[UnitKey]string, key UnitKey, text string) map[UnitKey]string {
	next := make(map[UnitKey]string, len(units)+1)
	maps.Copy(next, units)
	next[key] = text
	return next
}
