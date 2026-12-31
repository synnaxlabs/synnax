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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// exportUnits returns the unit that the Arc with base b takes each of its channels in,
// also for a channel that the Arc follows. So the numbers in its file mean the same
// after a channel moves to another unit. It leaves out a channel that has no unit.
func (s *Service) exportUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	b Base,
) ([]v5.FileUnit, error) {
	channels, err := s.retrieveChannels(
		ctx, snap, heldChannels{params: s.params}.all(b),
	)
	if err != nil {
		return nil, err
	}
	var units []v5.FileUnit
	for _, c := range channels {
		_, text := channel.UnitOf(c, b.Units)
		named := slices.ContainsFunc(b.Units, func(u channel.UnitUse) bool {
			return u.Channel == c.Key()
		})
		if named || text != "" {
			units = append(units, v5.FileUnit{Channel: c.Key(), Unit: text})
		}
	}
	return units, nil
}

// importUnits gives a, from a file that names the units in file, an entry for each
// channel whose unit is not the one of its numbers. A channel that gets no unit from
// the file had none there, or the file is from before files named units, so the numbers
// are in the first unit of the channel.
func (s *Service) importUnits(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
	file []v5.FileUnit,
) error {
	units, err := s.fileUnits(ctx, tx, file)
	if err != nil {
		return err
	}
	b := a.Base()
	b.Units = units
	if src, ok := b.Source.Variant.(TextSource); ok {
		b.Source.Variant = withDocument(src)
	}
	a.SetBase(b)
	used, err := s.sourceChannels(ctx, tx, *a)
	if err != nil {
		return err
	}
	unnamed := lo.Without(
		used,
		lo.Map(file, func(u v5.FileUnit, _ int) channel.Key { return u.Channel })...,
	)
	moves, err := s.cfg.Channel.UnitMoves(ctx, tx, unnamed...)
	if err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(moves)) {
		b.Units = channel.PinUnit(b.Units, key, moves[key].Key)
	}
	a.SetBase(b)
	return nil
}

// fileUnits returns the entries for the units in file. A channel that never had the
// unit gets it, and one that has it now needs no entry. fileUnits skips a unit of a
// channel that does not exist or has no unit.
func (s *Service) fileUnits(
	ctx context.Context,
	tx gorp.Tx,
	file []v5.FileUnit,
) ([]channel.UnitUse, error) {
	texts := make(map[channel.Key]string, len(file))
	for _, u := range file {
		texts[u.Channel] = u.Unit
	}
	keys := slices.Collect(maps.Keys(texts))
	has, err := s.cfg.Channel.UnitTexts(ctx, tx, keys...)
	if err != nil {
		return nil, err
	}
	if err = s.cfg.Channel.NewWriter(tx).AddUnits(
		ctx,
		lo.PickBy(texts, func(key channel.Key, _ string) bool { return has[key] != "" }),
	); err != nil {
		return nil, validate.PathedError(err, "units")
	}
	channels, err := s.retrieveChannels(ctx, tx, keys)
	if err != nil {
		return nil, err
	}
	var units []channel.UnitUse
	for _, c := range channels {
		text := texts[c.Key()]
		if text == "" {
			units = channel.PinUnit(
				units, c.Key(), channel.UnitKey(telem.UnknownUnit),
			)
			continue
		}
		found, ok := c.Distribution().FindUnit(text)
		if key := channel.UnitKey(found); ok && key != c.Unit {
			units = channel.PinUnit(units, c.Key(), key)
		}
	}
	return units, nil
}

// sourceChannels returns the channels that the source of a names. The Core need not
// hold
// a, and a need not compile.
func (s *Service) sourceChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	a Arc,
) ([]channel.Key, error) {
	scope, err := s.checkedRoot(
		ctx, snap, new(resolver.Lookups), a.Base(), unitView{},
	)
	if err != nil {
		return nil, err
	}
	// scope collects the names that the compile looks up, also when it fails.
	s.compileArc(ctx, scope.root, a)
	return slices.Collect(maps.Keys(scope.named)), ctx.Err()
}
