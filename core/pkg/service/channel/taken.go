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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// CheckMove returns the error that Writer.SetGroup of keys to the folder to, or out of
// any folder for nil, returns for a name that a channel or a folder in to holds, or
// that two of the channels share, as seen by snap. It covers each index that a channel
// takes along. It passes over a name whose holder allowed refuses, so that its answer
// names no record that the caller cannot see. A nil allowed accepts each record.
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
	arrivals, gone, err := s.Arrivals(ctx, snap, moves)
	if err != nil {
		return err
	}
	return clashError(s.cfg.Group.CheckArrivals(ctx, snap, arrivals, gone, allowed))
}

// Arrivals returns, for group.Service.CheckArrivals, the arrival of each channel in
// moves at the folder that it maps to, or out of any folder for nil, and of each index
// that a channel takes along, by key, as snap sees them. It also returns the free
// indexes that the moves delete, as Displaced reports them.
func (s *Service) Arrivals(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[Key]*group.Key,
) ([]group.Arrival, set.Set[gorp.Target], error) {
	displaced, err := s.Displaced(ctx, snap, moves)
	if err != nil {
		return nil, nil, err
	}
	if moves, err = s.Moving(ctx, snap, moves); err != nil {
		return nil, nil, err
	}
	var moving []Channel
	if err = s.NewRetrieve().
		Where(MatchKeys(slices.Sorted(maps.Keys(moves))...)).
		Entries(&moving).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	arrivals := make([]group.Arrival, len(moving))
	for i, c := range moving {
		c.Group = moves[c.Key()]
		arrivals[i] = arrivalOf(c)
	}
	return arrivals, set.New(lo.Map(displaced, func(k Key, _ int) gorp.Target {
		return targetOf(k)
	})...), nil
}

// arrivalOf returns the arrival of c at its name and folder.
func arrivalOf(c Channel) group.Arrival {
	return group.Arrival{
		Record: targetOf(c.Key()),
		Scope:  resource.TypeChannel,
		Place:  siblingOf(c.Group, c.Name),
	}
}

// targetOf returns the target that names the channel with key k as a holder.
func targetOf(k Key) gorp.Target { return gorp.NewTarget(tableName, k) }

// clashError returns err, when it is a clash of sibling names, as the error that a
// write of one channel returns for it, and returns err unchanged otherwise.
func clashError(err error) error {
	if _, ok := errors.AsType[gorp.UniqueError](err); !ok {
		return err
	}
	return validate.PathedError(group.SiblingError(err), "0")
}
