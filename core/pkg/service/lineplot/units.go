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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/patch"
)

func (s *Service) units() vis.UnitsConfig[Key, *LinePlot, Action] {
	return vis.UnitsConfig[Key, *LinePlot, Action]{
		Type:    resource.TypeLineplot,
		Channel: s.cfg.Channel,
		Table:   s.table,
		Actions: s.state,
		Using:   s.channels.Filter,
		Texts:   unitTexts,
		Set: func(at patch.Set, text string) Action {
			return NewSetAxisUnitsAction(
				SetAxisUnitsPayload{Key: AxisKey(at.Path[0]), Units: text},
			)
		},
		Reduce: func(p *LinePlot, acts ...Action) (err error) {
			*p, err = Reduce(*p, acts...)
			return err
		},
	}
}

// ChangeUnits keeps the limits and the rules of each axis as they are through changes
// of the units of channels, as vis.UnitsConfig.Change does. An axis with neither, and
// with no unit, follows its channel.
func (s *Service) ChangeUnits(
	ctx context.Context,
	tx gorp.Tx,
	changes map[channel.Key]channel.UnitChange,
	keep func(holder gorp.Target) bool,
) error {
	return s.units().Change(ctx, tx, changes, keep)
}

func (s *Service) prepareExport(
	ctx context.Context,
	snap gorp.Snapshot,
	p *LinePlot,
) error {
	return s.units().Export(ctx, snap, p)
}

// unitTexts returns the unit of each axis of p that names one, or that has a limit from
// a person or a rule. The path of each is the key of its axis.
func unitTexts(p *LinePlot) []vis.UnitText {
	var texts []vis.UnitText
	add := func(
		key AxisKey, units string, bounds ManualBounds, channels ...channel.Key,
	) {
		if units != "" || bounds.Lower || bounds.Upper ||
			slices.ContainsFunc(p.Rules, func(r Rule) bool { return r.Axis == key }) {
			texts = append(texts, vis.UnitText{
				At:       patch.Set{Path: []string{string(key)}},
				Text:     units,
				Channels: channels,
				Given:    true,
			})
		}
	}
	axes, channels := &p.Axes, &p.Channels
	// A time axis plots no values.
	if _, ok := axes.X1.Kind.Variant.(ValueXAxisKind); ok && channels.X1 != nil {
		add(AxisKeyX1, axes.X1.Units, axes.X1.ManualBounds, *channels.X1)
	}
	add(AxisKeyY1, axes.Y1.Units, axes.Y1.ManualBounds, channels.Y1...)
	add(AxisKeyY2, axes.Y2.Units, axes.Y2.ManualBounds, channels.Y2...)
	add(AxisKeyY3, axes.Y3.Units, axes.Y3.ManualBounds, channels.Y3...)
	add(AxisKeyY4, axes.Y4.Units, axes.Y4.ManualBounds, channels.Y4...)
	return texts
}
