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
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/patch"
)

// AdoptUnits gives each symbol and line that shows a channel of labels the new text of
// its unit where the text on the symbol would change a number or a command, as
// vis.AdoptUnits says. A schematic that keep accepts does not change, and nil keep
// accepts none. AdoptUnits checks nothing else in a schematic, so one that an older
// rule allowed still changes.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	return s.editUnits(ctx, tx, slices.Collect(maps.Keys(labels)), keep, func(
		texts []vis.UnitText,
	) ([]patch.Set, error) {
		return vis.AdoptUnits(ctx, tx, texts, labels, s.cfg.Units)
	})
}

// KeepUnits gives each symbol and line that shows the channel with key the unit that
// move leaves where it names none, so no number, limit, or command changes, as
// vis.KeepUnits says. Like AdoptUnits, it checks nothing else.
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
		texts []vis.UnitText,
	) ([]patch.Set, error) {
		moves := map[channel.Key]channel.UnitMove{key: move}
		return vis.KeepUnits(ctx, tx, texts, moves, s.cfg.Units)
	})
}

// editUnits applies the sets that edit returns for the units of each schematic that
// uses a channel of keys, except for one that keep accepts.
func (s *Service) editUnits(
	ctx context.Context,
	tx gorp.Tx,
	keys []channel.Key,
	keep func(holder gorp.Target) bool,
	edit func([]vis.UnitText) ([]patch.Set, error),
) error {
	var using []Schematic
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.Or(
			s.indexes.nodesConfigChannel.Filter(keys...),
			s.indexes.nodesConfigTargetChannel.Filter(keys...),
			s.indexes.nodesConfigCommandChannel.Filter(keys...),
			s.indexes.nodesConfigStateChannel.Filter(keys...),
			s.indexes.nodesConfigStatesSourceKey.Filter(keys...),
			s.indexes.nodesConfigStatesSourceCommand.Filter(keys...),
			s.indexes.nodesConfigCommandsChannel.Filter(keys...),
			s.indexes.edgesConfigStatesSourceKey.Filter(keys...),
			s.indexes.edgesConfigStatesSourceCommand.Filter(keys...),
		)), &using).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, sch := range using {
		if keep != nil &&
			keep(gorp.NewTarget(string(resource.TypeSchematic), sch.Key)) {
			continue
		}
		sets, err := edit(unitTexts(sch))
		if err != nil {
			return err
		}
		if len(sets) == 0 {
			continue
		}
		acts := make([]Action, len(sets))
		for i, set := range sets {
			acts[i] = newSetAction(set)
		}
		if sch, err = Reduce(sch, acts...); err != nil {
			return err
		}
		if err = s.table.NewCreate().Entry(&sch).Exec(ctx, tx); err != nil {
			return err
		}
		s.state.Dispatcher().Attach(tx, sch.Key, acts...)
	}
	return nil
}

// prepareExport names the unit of each number of sch, as vis.ExportUnits does.
func (s *Service) prepareExport(
	ctx context.Context,
	snap gorp.Snapshot,
	sch *Schematic,
) error {
	sets, err := vis.ExportUnits(ctx, snap, unitTexts(*sch), s.cfg.Units)
	if err != nil {
		return err
	}
	return setUnits(sch, sets)
}

// prepareImport gives each number of sch, from a file, its unit, as vis.ImportUnits
// does. converts is false for a file whose typed units are only text.
func (s *Service) prepareImport(
	ctx context.Context,
	snap gorp.Snapshot,
	sch *Schematic,
	converts bool,
) error {
	sets, err := vis.ImportUnits(ctx, snap, unitTexts(*sch), converts, s.cfg.Units)
	if err != nil {
		return err
	}
	return setUnits(sch, sets)
}

// setUnits applies sets, which hold units, to sch.
func setUnits(sch *Schematic, sets []patch.Set) error {
	for _, set := range sets {
		var err error
		if *sch, err = apply(*sch, set); err != nil {
			return err
		}
	}
	return nil
}

// unitTexts returns the place for the unit of each symbol and line of s that shows or
// commands a number of a channel.
func unitTexts(s Schematic) []vis.UnitText {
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
