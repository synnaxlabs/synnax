// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot

import (
	"context"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/unit"
)

// AdoptUnits gives each axis that stores the unit of its first channel with one the new
// text of that unit, where labels corrects it. Its bounds and its rules keep their
// numbers. The first unit of a channel changes no axis: an axis stores a unit only once
// a channel gave it one, so its numbers are in that unit. A line plot that keep accepts
// does not change, and nil keep accepts none. AdoptUnits checks nothing else in a line
// plot, so one that an older rule allowed still changes.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	fixed := maps.Clone(labels)
	maps.DeleteFunc(fixed, func(_ channel.Key, l channel.UnitLabel) bool {
		return l.Old == ""
	})
	if len(fixed) == 0 {
		return nil
	}
	return s.editUnits(ctx, tx, slices.Collect(maps.Keys(fixed)), keep, func(
		p LinePlot,
	) ([]Action, error) {
		return s.adoptedUnits(ctx, tx, p, fixed)
	})
}

// KeepUnits gives each axis that takes its unit from the channel with key, and that has
// a limit from a person or a rule, the unit that move leaves. So its bounds and its
// rules keep their numbers. An axis with neither follows the channel. Like AdoptUnits,
// KeepUnits checks nothing else.
func (s *Service) KeepUnits(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	move channel.UnitMove,
	keep func(holder gorp.Target) bool,
) error {
	if move.Old == move.New {
		return nil
	}
	return s.editUnits(ctx, tx, []channel.Key{key}, keep, func(
		p LinePlot,
	) ([]Action, error) {
		return s.keptUnits(ctx, tx, p, key, move)
	})
}

// editUnits applies the edits that edit returns for each line plot that uses a channel
// of keys, except for one that keep accepts.
func (s *Service) editUnits(
	ctx context.Context,
	tx gorp.Tx,
	keys []channel.Key,
	keep func(holder gorp.Target) bool,
	edit func(LinePlot) ([]Action, error),
) error {
	var using []LinePlot
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(s.channels.Filter(keys...)), &using).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, p := range using {
		if keep != nil && keep(gorp.NewTarget(string(resource.TypeLineplot), p.Key)) {
			continue
		}
		acts, err := edit(p)
		if err != nil {
			return err
		}
		if len(acts) == 0 {
			continue
		}
		if p, err = Reduce(p, acts...); err != nil {
			return err
		}
		if err = s.table.NewCreate().Entry(&p).Exec(ctx, tx); err != nil {
			return err
		}
		s.state.Dispatcher().Attach(tx, p.Key, acts...)
	}
	return nil
}

// adoptedUnits returns the edits that give each axis of p the new text of its unit.
func (s *Service) adoptedUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	p LinePlot,
	fixed map[channel.Key]channel.UnitLabel,
) ([]Action, error) {
	var acts []Action
	for _, a := range axisUnits(p) {
		if a.units == "" {
			continue
		}
		label, ok, err := s.axisLabel(ctx, snap, a.channels, fixed)
		if err != nil {
			return nil, err
		}
		if ok && vis.Follows(a.units, label) {
			acts = append(acts, NewSetAxisUnitsAction(
				SetAxisUnitsPayload{Key: a.key, Units: label.New},
			))
		}
	}
	return acts, nil
}

// keptUnits returns the edits that give each axis of p with a number, and no unit of
// its own, the unit that the channel with key leaves with move.
func (s *Service) keptUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	p LinePlot,
	key channel.Key,
	move channel.UnitMove,
) ([]Action, error) {
	var acts []Action
	for _, a := range axisUnits(p) {
		if a.units != "" || !hasNumber(p, a) || !slices.Contains(a.channels, key) {
			continue
		}
		_, moved, err := s.unitChannel(ctx, snap, a.channels, func(
			k channel.Key, _ channel.Channel,
		) bool {
			return k == key
		})
		if err != nil {
			return nil, err
		}
		if moved {
			acts = append(acts, NewSetAxisUnitsAction(
				SetAxisUnitsPayload{Key: a.key, Units: move.Old},
			))
		}
	}
	return acts, nil
}

// prepareExport names the unit of each axis of p with a number, so the file means the
// same after its channel moves to another unit.
func (s *Service) prepareExport(
	ctx context.Context,
	snap gorp.Snapshot,
	p *LinePlot,
) error {
	var acts []Action
	for _, a := range axisUnits(*p) {
		if a.units != "" || !hasNumber(*p, a) {
			continue
		}
		units, err := s.cfg.Channel.UnitTexts(ctx, snap, a.channels...)
		if err != nil {
			return err
		}
		found, ok, err := s.unitChannel(ctx, snap, a.channels, func(
			key channel.Key, _ channel.Channel,
		) bool {
			return units[key] != ""
		})
		if err != nil {
			return err
		}
		if ok {
			acts = append(acts, NewSetAxisUnitsAction(
				SetAxisUnitsPayload{Key: a.key, Units: units[found]},
			))
		}
	}
	var err error
	*p, err = Reduce(*p, acts...)
	return err
}

// prepareImport gives each axis of p, from a file, with a number and no unit the first
// unit of its channel, because every older file leaves the unit out.
func (s *Service) prepareImport(
	ctx context.Context,
	snap gorp.Snapshot,
	p *LinePlot,
) error {
	var keys []channel.Key
	for _, a := range axisUnits(*p) {
		keys = append(keys, a.channels...)
	}
	moves, err := s.cfg.Channel.UnitMoves(ctx, snap, keys...)
	if err != nil {
		return err
	}
	var acts []Action
	for key, move := range moves {
		kept, err := s.keptUnits(ctx, snap, *p, key, move)
		if err != nil {
			return err
		}
		acts = append(acts, kept...)
	}
	*p, err = Reduce(*p, acts...)
	return err
}

// axisUnit is the unit of an axis, and what gives it one.
type axisUnit struct {
	key      AxisKey
	units    string
	bounds   ManualBounds
	channels []channel.Key
}

// axisUnits returns the unit of each axis of p.
func axisUnits(p LinePlot) [5]axisUnit {
	x1, y1, y2 := &p.Axes.X1, &p.Axes.Y1, &p.Axes.Y2
	y3, y4 := &p.Axes.Y3, &p.Axes.Y4
	return [5]axisUnit{
		{AxisKeyX1, x1.Units, x1.ManualBounds, valueChannels(p)},
		{AxisKeyY1, y1.Units, y1.ManualBounds, p.Channels.Y1},
		{AxisKeyY2, y2.Units, y2.ManualBounds, p.Channels.Y2},
		{AxisKeyY3, y3.Units, y3.ManualBounds, p.Channels.Y3},
		{AxisKeyY4, y4.Units, y4.ManualBounds, p.Channels.Y4},
	}
}

// hasNumber reports whether a person gave the axis a of p a limit or a rule.
func hasNumber(p LinePlot, a axisUnit) bool {
	return a.bounds.Lower || a.bounds.Upper ||
		slices.ContainsFunc(p.Rules, func(r Rule) bool { return r.Axis == a.key })
}

// valueChannels returns the channel that the x1 axis of p plots the values of. A time
// axis has none.
func valueChannels(p LinePlot) []channel.Key {
	if _, ok := p.Axes.X1.Kind.Variant.(ValueXAxisKind); !ok || p.Channels.X1 == nil {
		return nil
	}
	return []channel.Key{*p.Channels.X1}
}

// axisLabel returns the label of the unit that an axis with the channels of keys takes
// from them. It returns false when fixed does not hold the channel that gives the unit.
func (s *Service) axisLabel(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	fixed map[channel.Key]channel.UnitLabel,
) (channel.UnitLabel, bool, error) {
	if !slices.ContainsFunc(keys, func(key channel.Key) bool {
		_, ok := fixed[key]
		return ok
	}) {
		return channel.UnitLabel{}, false, nil
	}
	found, ok, err := s.unitChannel(ctx, snap, keys, func(
		key channel.Key, c channel.Channel,
	) bool {
		label, ok := fixed[key]
		return ok && c.UnitText() == label.New
	})
	return fixed[found], ok, err
}

// unitChannel returns the key of the channel that gives an axis with the channels of
// keys its unit, which is the first one that has a unit or that changed accepts, and
// whether changed accepts it. It returns 0 for none. changed gets a zero Channel for a
// key that snap does not hold, as in a heal, which moves the numbers of a deleted
// channel. Pluto picks the unit of an axis by the same rule.
func (s *Service) unitChannel(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	changed func(channel.Key, channel.Channel) bool,
) (channel.Key, bool, error) {
	var found []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return 0, false, err
	}
	byKey := lo.KeyBy(found, channel.Channel.Key)
	for _, key := range keys {
		c, ok := byKey[key]
		if ok && !unit.Measures(c.DataType) {
			continue
		}
		if accepted := changed(key, c); accepted || c.UnitText() != "" {
			return key, accepted, nil
		}
	}
	return 0, false, nil
}
