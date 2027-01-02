// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// FileUnits returns the unit that a program with uses takes each channel of keys in, as
// the file of the program names it, also for a channel that uses do not name. So the
// numbers in the file mean the same after a channel gets its first unit or moves to
// another one. The units are in the order of the paths of the channels. A channel that
// has no unit has empty text, and a channel of no numbers is not in them.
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
		return unit.Measures(c.DataType)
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

// UsesOfFile returns the units of a program from a file that names file. stored are the
// units of the stored program that the file changes, and keys its channels, both nil
// for a new program. A channel of keys keeps its unit when file names the same one, or
// none. Another channel that file does not name gets no entry, so the program takes it
// in the unit that it has now. A channel that never had its unit in file gets it.
func (w Writer) UsesOfFile(
	ctx context.Context,
	file []v3.FileUnit,
	stored []UnitUse,
	keys []Key,
) ([]UnitUse, error) {
	now, err := w.svc.FileUnits(ctx, w.tx, keys, stored)
	if err != nil {
		return nil, err
	}
	changed := make(map[Key]string, len(file))
	for _, u := range file {
		if !slices.Contains(now, u) {
			changed[u.Channel] = u.Unit
		}
	}
	if len(changed) == 0 {
		return stored, nil
	}
	next, err := w.fileUses(ctx, changed)
	if err != nil {
		return nil, err
	}
	kept := lo.Reject(stored, func(u UnitUse, _ int) bool {
		_, ok := changed[u.Channel]
		return ok
	})
	return append(kept, next...), nil
}

// fileUses returns the entries for texts, the units of a file. A channel that has the
// unit now needs no entry. fileUses skips a channel that does not exist or has no unit.
func (w Writer) fileUses(
	ctx context.Context,
	texts map[Key]string,
) ([]UnitUse, error) {
	has, err := w.svc.UnitTexts(ctx, w.tx, slices.Collect(maps.Keys(texts))...)
	if err != nil {
		return nil, err
	}
	texts = lo.PickBy(texts, func(key Key, _ string) bool { return has[key] != "" })
	if err = w.AddUnits(ctx, texts); err != nil {
		return nil, validate.PathedError(err, v3.UnitsField)
	}
	channels, err := w.svc.retrieveHeld(ctx, w.tx, slices.Collect(maps.Keys(texts)))
	if err != nil {
		return nil, err
	}
	var uses []UnitUse
	for _, c := range channels {
		text := texts[c.Key()]
		if text == "" {
			uses = pinUnit(uses, c.Key(), UnitKey(telem.UnknownUnit))
			continue
		}
		found, ok := c.Distribution().FindUnit(text)
		if key := UnitKey(found); ok && key != c.Unit {
			uses = pinUnit(uses, c.Key(), key)
		}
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
