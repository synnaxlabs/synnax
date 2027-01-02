// Copyright 2027 Synnax Labs, Inc.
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

// AdoptUnits gives each axis that names the unit of one of its channels the new text of
// that unit, where labels corrects it. An axis that names none gets the first unit of
// its channel when it has a limit from a person or a rule, so they mean the same once
// the channel leaves the axis. Its bounds and its rules keep their numbers. A line plot
// that keep accepts does not change, and nil keep accepts none. AdoptUnits checks
// nothing else in a line plot, so one that an older rule allowed still changes.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	return s.editUnits(ctx, tx, slices.Collect(maps.Keys(labels)), keep, func(
		p LinePlot,
	) ([]Action, error) {
		return s.adoptedUnits(ctx, tx, p, labels)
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
	labels map[channel.Key]channel.UnitLabel,
) ([]Action, error) {
	var acts []Action
	for _, a := range axisUnits(p) {
		if a.units == "" && !hasNumber(p, a) {
			continue
		}
		key, adopts, err := s.unitChannel(ctx, snap, a, func(
			key channel.Key, c channel.Channel,
		) bool {
			label, ok := labels[key]
			// A label can name only older samples, which gives an axis no unit. The one
			// of a deleted channel is the unit of the channel that takes its place.
			deleted := c.Key() == 0
			if !ok || !deleted && c.UnitText() != label.New {
				return false
			}
			// An axis names a unit only once a channel gave it one, so the first unit
			// of another channel leaves it.
			if label.Old == "" {
				return a.units == ""
			}
			return vis.Follows(a.units, label)
		})
		if err != nil {
			return nil, err
		}
		if adopts {
			acts = append(acts, NewSetAxisUnitsAction(
				SetAxisUnitsPayload{Key: a.key, Units: labels[key].New},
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
		_, moved, err := s.unitChannel(ctx, snap, a, func(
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

// prepareExport names the unit that each axis of p with a number shows, so the file
// means the same after its channel moves to another unit.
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
		var units string
		if _, _, err := s.unitChannel(ctx, snap, a, func(
			_ channel.Key, c channel.Channel,
		) bool {
			units = c.UnitText()
			return units != ""
		}); err != nil {
			return err
		}
		acts = append(acts, NewSetAxisUnitsAction(
			SetAxisUnitsPayload{Key: a.key, Units: units},
		))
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

// unitChannel returns the key of the channel that gives the axis a its unit, and
// whether changed accepts it. It is the first one that changed accepts, or whose unit
// shows in the one that a names, and 0 for none. changed gets a zero Channel for a key
// that snap does not hold, as in a heal, which moves the numbers of a deleted channel.
// Pluto picks the unit of an axis that names none by the same rule.
func (s *Service) unitChannel(
	ctx context.Context,
	snap gorp.Snapshot,
	a axisUnit,
	changed func(channel.Key, channel.Channel) bool,
) (channel.Key, bool, error) {
	var found []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(a.channels...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return 0, false, err
	}
	byKey := lo.KeyBy(found, channel.Channel.Key)
	for _, key := range a.channels {
		c, ok := byKey[key]
		if ok && !unit.Measures(c.DataType) {
			continue
		}
		has := c.UnitText()
		shows := has != "" && (a.units == "" || unit.Converts(has, a.units))
		if accepted := changed(key, c); accepted || shows {
			return key, accepted, nil
		}
	}
	return 0, false, nil
}
