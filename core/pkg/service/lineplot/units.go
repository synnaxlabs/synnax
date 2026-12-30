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
	var using []LinePlot
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(s.channels.Filter(slices.Collect(maps.Keys(fixed))...)), &using).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, p := range using {
		if keep != nil && keep(gorp.NewTarget(string(resource.TypeLineplot), p.Key)) {
			continue
		}
		acts, err := s.adoptedUnits(ctx, tx, p, fixed)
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
	for _, a := range []struct {
		key      AxisKey
		units    string
		channels []channel.Key
	}{
		{AxisKeyX1, p.Axes.X1.Units, valueChannels(p)},
		{AxisKeyY1, p.Axes.Y1.Units, p.Channels.Y1},
		{AxisKeyY2, p.Axes.Y2.Units, p.Channels.Y2},
		{AxisKeyY3, p.Axes.Y3.Units, p.Channels.Y3},
		{AxisKeyY4, p.Axes.Y4.Units, p.Channels.Y4},
	} {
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

// valueChannels returns the channel that the x1 axis of p plots the values of. A time
// axis has none.
func valueChannels(p LinePlot) []channel.Key {
	if _, ok := p.Axes.X1.Kind.Variant.(ValueXAxisKind); !ok || p.Channels.X1 == nil {
		return nil
	}
	return []channel.Key{*p.Channels.X1}
}

// axisLabel returns the label of the unit that an axis with the channels of keys takes
// from them, which is that of the first one with a unit. It returns false when fixed
// does not hold that channel. Pluto picks the unit of an axis by the same rule.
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
	var found []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return channel.UnitLabel{}, false, err
	}
	for _, key := range keys {
		i := slices.IndexFunc(found, func(c channel.Channel) bool {
			return c.Key() == key
		})
		if i < 0 || !unit.Measures(found[i].DataType) {
			continue
		}
		has := found[i].UnitText()
		if label, ok := fixed[key]; ok && has == label.New {
			return label, true, nil
		}
		if has != "" {
			return channel.UnitLabel{}, false, nil
		}
	}
	return channel.UnitLabel{}, false, nil
}
