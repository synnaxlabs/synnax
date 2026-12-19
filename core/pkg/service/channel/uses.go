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
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
)

func compareUses(a, b Use) int {
	return cmp.Or(
		strings.Compare(a.Holder.Table, b.Holder.Table),
		strings.Compare(a.Holder.Key, b.Holder.Key),
		strings.Compare(string(a.Direction), string(b.Direction)),
	)
}

// Use is a record that reads or writes a channel.
type Use struct {
	// Holder is the record.
	Holder gorp.Target
	// Direction is how the record uses the channel.
	Direction Direction
}

// Uses returns, at each position of keys, each record that reads or writes the channel
// with that key, as seen by snap, once for each direction. A deleted channel keeps the
// uses of its weak references. A reference with tag 0 is not a use. Uses blocks and
// fails as gorp.Table.Dependents does, and fails on a reference whose tag names no
// direction.
func (s *Service) Uses(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) ([][]Use, error) {
	deps, err := s.table.DependentsEach(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	out := make([][]Use, len(keys))
	total := 0
	for _, held := range deps {
		total += len(held)
	}
	// One array backs the uses of every channel.
	backing := make([]Use, 0, total)
	for i, held := range deps {
		start := len(backing)
		for _, d := range held {
			if d.Tag == 0 {
				continue
			}
			dir, ok := DirectionOfTag(d.Tag)
			if !ok {
				return nil, errors.Newf(
					"reference %s of %s has unknown tag %d",
					d.Reference,
					d.Holder.Table,
					d.Tag,
				)
			}
			backing = append(backing, Use{Holder: d.Holder, Direction: dir})
		}
		uses := backing[start:len(backing):len(backing)]
		slices.SortFunc(uses, compareUses)
		out[i] = slices.Compact(uses)
	}
	return out, nil
}

type usedFilters struct{ in, out gorp.Filter[Key, *Channel] }

func newUsedFilters(table *gorp.Table[Key, *Channel]) usedFilters {
	read, write := DirectionRead.Tag(), DirectionWrite.Tag()
	return usedFilters{
		in:  table.FilterReferenced(true, read, write),
		out: table.FilterReferenced(false, read, write),
	}
}

func matchUsed(r Retrieve) gorp.Filter[Key, *Channel] { return r.filters.used.in }

func matchUnused(r Retrieve) gorp.Filter[Key, *Channel] { return r.filters.used.out }

// MatchUsed selects channels with a stored read or write link, or channels with no such
// link when used is false. It counts records the caller cannot retrieve.
func MatchUsed(used bool) Filter {
	if used {
		return matchUsed
	}
	return matchUnused
}

// PlanDelete returns the keys that a delete of the channels with keys removes, the
// index of each deleted calculated channel that no other channel uses included, and
// what that delete would do to the records that hold them, as gorp.Table.PlanDelete
// does. It reads snap, writes nothing, and fails with a validation error when keys
// holds a built-in channel.
func (s *Service) PlanDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	keys Keys,
) (Keys, gorp.DeleteEffects, error) {
	keys, err := s.deletion(ctx, snap, keys, false)
	if err != nil {
		return nil, gorp.DeleteEffects{}, err
	}
	effects, err := s.table.PlanDelete(ctx, snap, keys)
	if err != nil {
		return nil, gorp.DeleteEffects{}, err
	}
	return keys, effects, nil
}
