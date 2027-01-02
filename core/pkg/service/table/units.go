// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table

import (
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/patch"
)

// AdoptUnits gives each cell that shows a channel of labels the new text of its unit
// where the text in the cell would change a number or a command, as vis.AdoptUnits
// says. A table that keep accepts does not change, and nil keep accepts none.
// AdoptUnits checks nothing else in a table, so one that an older rule allowed still
// changes.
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

// KeepUnits gives each cell that shows the channel with key the unit that move leaves
// where it names none, so no number, limit, or command changes, as vis.KeepUnits says.
// Like AdoptUnits, it checks nothing else.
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

// editUnits applies the sets that edit returns for the units of each table that uses a
// channel of keys, except for one that keep accepts.
func (s *Service) editUnits(
	ctx context.Context,
	tx gorp.Tx,
	keys []channel.Key,
	keep func(holder gorp.Target) bool,
	edit func([]vis.UnitText) ([]patch.Set, error),
) error {
	var using []Table
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.Or(
			s.indexes.rowsCellsConfigChannel.Filter(keys...),
			s.indexes.rowsCellsConfigCommandChannel.Filter(keys...),
			s.indexes.rowsCellsConfigStateChannel.Filter(keys...),
		)), &using).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, t := range using {
		if keep != nil && keep(gorp.NewTarget(string(resource.TypeTable), t.Key)) {
			continue
		}
		sets, err := edit(unitTexts(t))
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
		if t, err = reduceBatch(t, acts...); err != nil {
			return err
		}
		if err = s.table.NewCreate().Entry(&t).Exec(ctx, tx); err != nil {
			return err
		}
		s.state.Dispatcher().Attach(tx, t.Key, acts...)
	}
	return nil
}

// prepareExport names the unit of each number of t, as vis.ExportUnits does.
func (s *Service) prepareExport(
	ctx context.Context,
	snap gorp.Snapshot,
	t *Table,
) error {
	sets, err := vis.ExportUnits(ctx, snap, unitTexts(*t), s.cfg.Units)
	if err != nil {
		return err
	}
	return setUnits(t, sets)
}

// prepareImport gives each number of t, from a file, its unit, as vis.ImportUnits
// does. converts is false for a file whose typed units are only text.
func (s *Service) prepareImport(
	ctx context.Context,
	snap gorp.Snapshot,
	t *Table,
	converts bool,
) error {
	sets, err := vis.ImportUnits(ctx, snap, unitTexts(*t), converts, s.cfg.Units)
	if err != nil {
		return err
	}
	return setUnits(t, sets)
}

// setUnits applies sets, which hold units, to t.
func setUnits(t *Table, sets []patch.Set) error {
	for _, set := range sets {
		var err error
		if *t, err = apply(*t, set); err != nil {
			return err
		}
	}
	return nil
}

// unitTexts returns the place for the unit of each cell of t that shows a number. The
// other channels of a sparkline take no part, because the cell shows no number of
// theirs.
func unitTexts(t Table) []vis.UnitText {
	var texts []vis.UnitText
	for _, r := range t.Rows {
		for _, c := range r.Cells {
			var (
				kind     CellConfigType
				text     string
				channels []channel.Key
			)
			switch cfg := c.Config.Variant.(type) {
			case ReadoutCellConfig:
				kind, text = ReadoutCellConfigType, cfg.Units
				channels = []channel.Key{cfg.Channel}
			case SetpointCellConfig:
				kind, text = SetpointCellConfigType, cfg.Units
				channels = []channel.Key{cfg.CommandChannel, cfg.StateChannel}
			case SelectCellConfig:
				kind, text = SelectCellConfigType, cfg.Units
				channels = []channel.Key{cfg.CommandChannel, cfg.StateChannel}
			}
			if channels == nil {
				continue
			}
			at := []string{"rows", r.Key, "cells", c.Key, "config"}
			texts = append(texts, vis.UnitText{
				At: patch.Set{
					Path: append(slices.Clip(at), "units"),
					Guards: []patch.Guard{{
						Path:  append(slices.Clip(at), "variant"),
						Value: string(kind),
					}},
				},
				Text:     text,
				Channels: channels,
			})
		}
	}
	return texts
}
