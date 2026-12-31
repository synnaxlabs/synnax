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
	"context"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
)

// Change is a channel before and after a change of its units or its data type.
type Change struct {
	Prev, Next Channel
	// Move is the move of the numbers beside the channel. The zero value moves none.
	Move UnitMove
}

// Moves returns whether c moves the numbers beside the channel.
func (c Change) Moves() bool { return c.Move.Old != c.Move.New }

// Corrects returns whether c changes the text of a unit and keeps the unit of the new
// samples.
func (c Change) Corrects() bool {
	return c.Prev.Unit == c.Next.Unit && !maps.Equal(c.Prev.Units, c.Next.Units)
}

// Retypes returns whether a program with uses gets the channel in another data type.
func (c Change) Retypes(uses []UnitUse) bool {
	return TypeOf(c.Prev, uses) != TypeOf(c.Next, c.Move.Uses(uses, c.Next.Key()))
}

// Changes are the changes of several channels, at most one for each.
type Changes []Change

// Keys returns the keys of the channels of c.
func (c Changes) Keys() []Key {
	return lo.Map(c, func(c Change, _ int) Key { return c.Next.Key() })
}

// Of returns the change of the channel with key, or false for none.
func (c Changes) Of(key Key) (Change, bool) {
	for i := range c {
		if c[i].Next.Key() == key {
			return c[i], true
		}
	}
	return Change{}, false
}

// Uses returns uses as a program that has them needs them after each move of c.
func (c Changes) Uses(uses []UnitUse) []UnitUse {
	for i := range c {
		uses = c[i].Move.Uses(uses, c[i].Next.Key())
	}
	return uses
}

// ChangesTo returns the change that makes each channel of next from the one that snap
// holds, in the order of their keys. It leaves out a channel that snap does not hold.
func (s *Service) ChangesTo(
	ctx context.Context,
	snap gorp.Snapshot,
	next ...Channel,
) (Changes, error) {
	byKey := lo.KeyBy(next, Channel.Key)
	var stored []Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(slices.Sorted(maps.Keys(byKey))...)).
		SkipMissingKeys().
		Entries(&stored).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.Map(stored, func(prev Channel, _ int) Change {
		c := Change{Prev: prev, Next: byKey[prev.Key()]}
		c.Move, _ = UnitMoveOf(c.Prev, c.Next)
		return c
	}), nil
}
