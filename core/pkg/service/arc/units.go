// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
)

// AdoptUnits makes each Arc that uses a channel of labels which gets its first unit
// ignore that unit. The Arc has numbers from before the unit, so a unit in its text,
// such as 50psi beside a channel in bar, would change what it does. An Arc that keep
// accepts does not change, and nil keep accepts none.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	first := maps.Clone(labels)
	maps.DeleteFunc(first, func(_ channel.Key, l channel.UnitLabel) bool {
		return l.Old != "" || l.New == ""
	})
	if len(first) == 0 {
		return nil
	}
	keys := slices.Collect(maps.Keys(first))
	var arcs []Arc
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.Or(
			s.channelRefs.reads.Filter(keys...),
			s.channelRefs.writes.Filter(keys...),
		)), &arcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, a := range arcs {
		b := a.Base()
		if keep != nil && keep(gorp.NewTarget(string(resource.TypeArc), b.Key)) {
			continue
		}
		units := ignoreUnits(b, first)
		if len(units) == len(b.Units) {
			continue
		}
		if err := w.storeBase(ctx, b.Key, func(b *Base) {
			b.Units = units
		}); err != nil {
			return err
		}
	}
	return nil
}

// ignoreUnits returns the units of b with an unknown one for each channel of first that
// b uses and names no unit for.
func ignoreUnits(
	b Base,
	first map[channel.Key]channel.UnitLabel,
) []channel.UnitUse {
	units := slices.Clone(b.Units)
	for _, k := range slices.Concat(b.Reads, b.Writes) {
		named := slices.ContainsFunc(units, func(u channel.UnitUse) bool {
			return u.Channel == k
		})
		if _, ok := first[k]; ok && !named {
			units = append(units, channel.UnitUse{
				Channel: k, Unit: channel.UnitKey(telem.UnknownUnit),
			})
		}
	}
	return units
}
