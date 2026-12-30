// Copyright 2026 Synnax Labs, Inc.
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

// AdoptUnits gives each cell that shows a channel of first the unit of that channel in
// place of a typed unit that would change its number, as vis.AdoptUnits says. first
// maps each channel that has its first unit now to the text of the unit. A table that
// keep accepts does not change, and nil keep accepts none. AdoptUnits checks nothing
// else in a table, so one that an older rule allowed still changes.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	first map[channel.Key]string,
	keep func(holder gorp.Target) bool,
) error {
	keys := slices.Collect(maps.Keys(first))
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
		sets, err := vis.AdoptUnits(ctx, tx, unitTexts(t), first, s.cfg.Units)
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

// adoptAllUnits gives t, from a file whose typed units are only text, the units of its
// channels, as vis.AdoptAllUnits does.
func (s *Service) adoptAllUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	t *Table,
) error {
	sets, err := vis.AdoptAllUnits(ctx, snap, unitTexts(*t), s.cfg.Units)
	if err != nil {
		return err
	}
	for _, set := range sets {
		if *t, err = apply(*t, set); err != nil {
			return err
		}
	}
	return nil
}

// unitTexts returns the unit of each cell of t that shows one. The other channels of a
// sparkline take no part, because the cell shows no number of theirs.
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
			}
			if text == "" {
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
