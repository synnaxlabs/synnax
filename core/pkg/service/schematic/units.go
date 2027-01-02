// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/patch"
)

func (s *Service) units() vis.UnitsConfig[Key, *Schematic, Action] {
	return vis.UnitsConfig[Key, *Schematic, Action]{
		Type:    resource.TypeSchematic,
		Channel: s.cfg.Channel,
		Table:   s.table,
		Actions: s.state,
		Using: func(keys ...channel.Key) gorp.Filter[Key, *Schematic] {
			return gorp.Or(
				s.indexes.nodesConfigChannel.Filter(keys...),
				s.indexes.nodesConfigTargetChannel.Filter(keys...),
				s.indexes.nodesConfigCommandChannel.Filter(keys...),
				s.indexes.nodesConfigStateChannel.Filter(keys...),
				s.indexes.nodesConfigStatesSourceKey.Filter(keys...),
				s.indexes.nodesConfigStatesSourceCommand.Filter(keys...),
				s.indexes.nodesConfigCommandsChannel.Filter(keys...),
				s.indexes.edgesConfigStatesSourceKey.Filter(keys...),
				s.indexes.edgesConfigStatesSourceCommand.Filter(keys...),
			)
		},
		Texts: unitTexts,
		Set: func(at patch.Set, text string) Action {
			at.Value = text
			return newSetAction(at)
		},
		Reduce: func(sch *Schematic, acts ...Action) (err error) {
			*sch, err = Reduce(*sch, acts...)
			return err
		},
	}
}

// ChangeUnits keeps each number, limit, and command of the schematics as it is through
// changes of the units of channels, as vis.UnitsConfig.Change does.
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
	sch *Schematic,
) error {
	return s.units().Export(ctx, snap, sch)
}

// unitTexts returns the place for the unit of each symbol and line of s that shows or
// commands a number of a channel.
func unitTexts(s *Schematic) []vis.UnitText {
	var texts []vis.UnitText
	add := func(
		list, key, variant string,
		text string,
		path []string,
		channels ...channel.Key,
	) {
		texts = append(texts, vis.UnitText{
			At:       unitSet(list, key, variant, path),
			Text:     text,
			Channels: channels,
		})
	}
	addStates := func(list, key, variant string, states []StateBinding) {
		for _, b := range states {
			if b.Source == nil {
				continue
			}
			if src, ok := b.Source.Variant.(ChannelSource); ok {
				add(list, key, variant, lo.FromPtr(b.Units), []string{"states", b.Key},
					lo.FromPtr(src.Command), lo.FromPtr(src.Key))
			}
		}
	}
	for _, n := range s.Nodes {
		node := func(kind NodeConfigType, text string, channels ...channel.Key) {
			add("nodes", n.Key, string(kind), text, nil, channels...)
		}
		switch c := n.Config.Variant.(type) {
		case ReadoutNodeConfig:
			node(ReadoutNodeConfigType, c.Units, c.Channel)
		case GaugeNodeConfig:
			node(GaugeNodeConfigType, c.Units, c.Channel, c.TargetChannel)
		case ScaleNodeConfig:
			node(ScaleNodeConfigType, c.Units, c.Channel, c.TargetChannel)
		case TankNodeConfig:
			node(TankNodeConfigType, c.Units, c.Channel, c.TargetChannel)
		case SetpointNodeConfig:
			node(SetpointNodeConfigType, c.Units, c.CommandChannel, c.StateChannel)
		case SelectNodeConfig:
			node(SelectNodeConfigType, c.Units, c.CommandChannel, c.StateChannel)
		case SymbolNodeConfig:
			kind := string(SymbolNodeConfigType)
			addStates("nodes", n.Key, kind, c.States)
			for _, b := range c.Commands {
				add("nodes", n.Key, kind, lo.FromPtr(b.Units),
					[]string{"commands", b.Key}, b.Channel)
			}
		}
	}
	for _, e := range s.Edges {
		kind, states := lineBindings(e.Config)
		addStates("edges", e.Key, string(kind), states)
	}
	return texts
}

// unitSet returns a set of the units at path in the config of the entry of list with
// key, guarded by the variant of the config.
func unitSet(list, key, variant string, path []string) patch.Set {
	config := []string{list, key, "config"}
	return patch.Set{
		Path: slices.Concat(config, path, []string{"units"}),
		Guards: []patch.Guard{{
			Path:  slices.Concat(config, []string{"variant"}),
			Value: variant,
		}},
	}
}
