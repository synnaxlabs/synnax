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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/patch"
)

func (s *Service) units() vis.UnitsConfig[Key, *Table, Action] {
	return vis.UnitsConfig[Key, *Table, Action]{
		Type:    resource.TypeTable,
		Channel: s.cfg.Channel,
		Table:   s.table,
		Actions: s.state,
		Using: func(keys ...channel.Key) gorp.Filter[Key, *Table] {
			return gorp.Or(
				s.indexes.rowsCellsConfigChannel.Filter(keys...),
				s.indexes.rowsCellsConfigCommandChannel.Filter(keys...),
				s.indexes.rowsCellsConfigStateChannel.Filter(keys...),
			)
		},
		Texts: unitTexts,
		Set: func(at patch.Set, text string) Action {
			at.Value = text
			return newSetAction(at)
		},
		Reduce: func(t *Table, acts ...Action) (err error) {
			*t, err = reduceBatch(*t, acts...)
			return err
		},
	}
}

// ChangeUnits keeps each number, limit, and command of the tables as it is through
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
	t *Table,
) error {
	return s.units().Export(ctx, snap, t)
}

// unitTexts returns the place for the unit of each cell of t that shows a number. The
// other channels of a sparkline take no part, because the cell shows no number of
// theirs.
func unitTexts(t *Table) []vis.UnitText {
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
