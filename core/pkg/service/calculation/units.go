// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// AdoptUnits makes each calculation that reads a channel of labels which gets its first
// unit ignore that unit when the unit would change its results. The expression has
// numbers from before the unit, such as 50psi beside a channel in bar. A calculation
// whose output keep accepts does not change, and nil keep accepts none.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	first := channel.FirstUnits(labels)
	if len(first) == 0 {
		return nil
	}
	var calcs []Calculation
	if err := s.NewRetrieve().
		Where(MatchReads(slices.Collect(maps.Keys(first))...)).
		Entries(&calcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, c := range calcs {
		if keep != nil &&
			keep(gorp.NewTarget(string(resource.TypeCalculation), c.Key)) {
			continue
		}
		stored := c.Units
		c.Units = channel.IgnoreUnits(stored, c.Reads, first)
		if len(c.Units) == len(stored) {
			continue
		}
		output, err := s.output(ctx, tx, c)
		if err != nil {
			return err
		}
		units, err := w.settleUnits(ctx, output, c)
		if err != nil {
			return err
		}
		if slices.Equal(units, stored) {
			continue
		}
		if err := w.setUnits(ctx, c.Key, units); err != nil {
			return err
		}
	}
	return nil
}

// setUnits stores units as the units of the calculation with key, and broadcasts a set
// of them.
func (w Writer) setUnits(ctx context.Context, key Key, units []channel.UnitUse) error {
	var next Calculation
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Calculation](key)).
		Change(func(_ gorp.Context, stored *Calculation) *Calculation {
			stored.Units = units
			next = *stored
			return stored
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.attach(next, NewSetAction(SetPayload{Path: []string{"units"}, Value: units}))
	return nil
}
