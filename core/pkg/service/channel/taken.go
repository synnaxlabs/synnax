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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// CheckMove returns the error that Writer.SetGroup of keys to the folder to, or out of
// any folder for nil, returns for a name that a channel or a folder in to holds, or
// that two of the channels share, as seen by snap. It covers each index that a channel
// takes along, and passes over a free index that the move deletes. It also passes over
// a name whose holder allowed refuses, so that its answer names no record that the
// caller cannot see. A nil allowed accepts each record.
func (s *Service) CheckMove(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
	to *group.Key,
	allowed func(resource.ID) (bool, error),
) error {
	moves := make(map[Key]*group.Key, len(keys))
	for _, k := range keys {
		moves[k] = to
	}
	displaced, err := s.Displaced(ctx, snap, moves)
	if err != nil {
		return err
	}
	if moves, err = s.Moving(ctx, snap, moves); err != nil {
		return err
	}
	var moving []Channel
	// A repeated key matches once, so the channels keep the order of keys, as the move
	// writes them, with the indexes that they take along after them.
	order := slices.Concat(keys, slices.Sorted(maps.Keys(moves)))
	if err = s.NewRetrieve().
		Where(MatchKeys(order...)).
		Entries(&moving).
		Exec(ctx, snap); err != nil {
		return err
	}
	arrived := make(map[group.Sibling]gorp.Target, len(moving))
	for _, c := range moving {
		if sameGroup(c.Group, to) {
			continue
		}
		place := siblingOf(to, c.Name)
		holder, found := arrived[place]
		if !found {
			arrived[place] = targetOf(c.Key())
			holder, found, err = s.indexes.sibling.Holder(ctx, snap, place)
			if err != nil {
				return err
			}
		}
		if !found || slices.ContainsFunc(displaced, func(k Key) bool {
			return targetOf(k) == holder
		}) {
			continue
		}
		if err = checkHolder(place, holder, allowed); err != nil {
			return err
		}
	}
	return nil
}

// targetOf returns the target that names the channel with key k as a holder.
func targetOf(k Key) gorp.Target {
	return gorp.NewTarget(tableName, k)
}

// checkHolder returns the error of a write of a channel to place, which holder holds,
// or nil when allowed refuses holder. A nil allowed accepts each record.
func checkHolder(
	place group.Sibling,
	holder gorp.Target,
	allowed func(resource.ID) (bool, error),
) error {
	if allowed != nil {
		id := resource.ID{Type: resource.Type(holder.Table), Key: holder.Key}
		if ok, err := allowed(id); err != nil || !ok {
			return err
		}
	}
	return nameTaken(gorp.UniqueError{
		Space:  group.SiblingSpace(resource.TypeChannel),
		Holder: holder,
		Value:  place,
	}, []group.Sibling{place}, nil)
}
