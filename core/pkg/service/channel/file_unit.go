// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// FileUnits returns the unit that a program with uses takes each channel of keys in, as
// the file of the program names it, also for a channel that uses do not name. So the
// numbers in the file mean the same after a channel moves to another unit. The units
// are in the order of the paths of the channels. A channel that has no unit is not in
// them.
func (s *Service) FileUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
	uses []UnitUse,
) ([]v3.FileUnit, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	channels, err := s.retrieveHeld(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	channels = lo.Filter(channels, func(c Channel, _ int) bool {
		_, text := UnitOf(c, uses)
		return text != "" || slices.ContainsFunc(uses, func(u UnitUse) bool {
			return u.Channel == c.Key()
		})
	})
	if len(channels) == 0 {
		return nil, nil
	}
	paths, err := Paths(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	named := lo.Zip2(channels, PathTexts(paths))
	slices.SortFunc(named, func(a, b lo.Tuple2[Channel, string]) int {
		return cmp.Or(cmp.Compare(a.B, b.B), cmp.Compare(a.A.Key(), b.A.Key()))
	})
	return lo.Map(named, func(n lo.Tuple2[Channel, string], _ int) v3.FileUnit {
		_, text := UnitOf(n.A, uses)
		return v3.FileUnit{Channel: n.A.Key(), Unit: text}
	}), nil
}

// UsesOfFile returns the units of a program from a file that names file, and the
// channels whose unit they settle. stored are the units of the stored program that the
// file changes, and keys its channels, both nil for a new program. They stay when file
// is nil, and when file names the same units as stored. A channel that never had its
// unit in file gets it.
func (w Writer) UsesOfFile(
	ctx context.Context,
	file []v3.FileUnit,
	stored []UnitUse,
	keys []Key,
) (uses []UnitUse, settled []Key, err error) {
	if file == nil {
		return stored, keys, nil
	}
	now, err := w.svc.FileUnits(ctx, w.tx, keys, stored)
	if err != nil {
		return nil, nil, err
	}
	texts := fileTexts(file)
	if maps.Equal(fileTexts(now), texts) {
		return stored, keys, nil
	}
	if uses, err = w.fileUses(ctx, texts); err != nil {
		return nil, nil, err
	}
	return uses, slices.Collect(maps.Keys(texts)), nil
}

// fileTexts returns the text of each unit of file by its channel.
func fileTexts(file []v3.FileUnit) map[Key]string {
	return lo.SliceToMap(file, func(u v3.FileUnit) (Key, string) {
		return u.Channel, u.Unit
	})
}

// fileUses returns the entries for texts, the units of a file. A channel that has the
// unit now needs no entry. fileUses skips a channel that does not exist or has no unit.
func (w Writer) fileUses(
	ctx context.Context,
	texts map[Key]string,
) ([]UnitUse, error) {
	keys := slices.Collect(maps.Keys(texts))
	has, err := w.svc.UnitTexts(ctx, w.tx, keys...)
	if err != nil {
		return nil, err
	}
	if err = w.AddUnits(ctx, lo.PickBy(texts, func(key Key, _ string) bool {
		return has[key] != ""
	})); err != nil {
		return nil, validate.PathedError(err, v3.UnitsField)
	}
	channels, err := w.svc.retrieveHeld(ctx, w.tx, keys)
	if err != nil {
		return nil, err
	}
	var uses []UnitUse
	for _, c := range channels {
		text := texts[c.Key()]
		if text == "" {
			uses = PinUnit(uses, c.Key(), UnitKey(telem.UnknownUnit))
			continue
		}
		found, ok := c.Distribution().FindUnit(text)
		if key := UnitKey(found); ok && key != c.Unit {
			uses = PinUnit(uses, c.Key(), key)
		}
	}
	return uses, nil
}

// PinFirstUnits returns uses with an entry for the first unit of each channel of keys
// that moved to another one. The numbers of a file that names no unit for a channel are
// in that unit.
func (s *Service) PinFirstUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	uses []UnitUse,
	keys []Key,
) ([]UnitUse, error) {
	moves, err := s.UnitMoves(ctx, snap, keys...)
	if err != nil {
		return nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(moves)) {
		uses = PinUnit(uses, key, moves[key].Key)
	}
	return uses, nil
}

// retrieveHeld returns the channels of keys that snap holds, each one once, in the
// order of their keys.
func (s *Service) retrieveHeld(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) ([]Channel, error) {
	var channels []Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	slices.SortFunc(channels, func(a, b Channel) int {
		return cmp.Compare(a.Key(), b.Key())
	})
	return channels, nil
}
