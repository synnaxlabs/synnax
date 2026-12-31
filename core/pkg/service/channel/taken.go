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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// CheckMove returns the error that a write returns when it moves each channel of keys
// to the folder and the project that next returns for it, for a handle that a channel
// or
// a folder there holds, or that two of the channels share, as seen by snap. It passes
// over a handle whose holder allowed refuses, so that its answer names no record that
// the
// caller cannot see. A nil allowed accepts each record.
func (s *Service) CheckMove(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
	next func(Channel) Channel,
	allowed func(resource.ID) (bool, error),
) error {
	arrivals, err := s.Arrivals(ctx, snap, keys, next)
	if err != nil {
		return err
	}
	return clashError(s.cfg.Group.CheckArrivals(ctx, snap, arrivals, nil, allowed))
}

// Arrivals returns, for group.Service.CheckArrivals, the arrival of each channel of
// keys at the folder and the project that next returns for it, as snap sees them.
func (s *Service) Arrivals(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
	next func(Channel) Channel,
) ([]group.Arrival, error) {
	var moving []Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&moving).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	arrivals := make([]group.Arrival, len(moving))
	for i, c := range moving {
		arrivals[i] = arrivalOf(next(c))
	}
	return arrivals, nil
}

// arrivalOf returns the arrival of c at its place.
func arrivalOf(c Channel) group.Arrival {
	return group.Arrival{
		Record: targetOf(c.Key()),
		Scope:  resource.TypeChannel,
		Place:  placeOf(c),
		// The handles of channels and of their folders share one space.
		OfHandle: true,
	}
}

// targetOf returns the target that names the channel with key k as a holder.
func targetOf(k Key) gorp.Target { return gorp.NewTarget(tableName, k) }

// clashError returns err, when it is a clash of sibling handles, as the error that a
// write of one channel returns for it, and returns err unchanged otherwise.
func clashError(err error) error {
	if _, ok := errors.AsType[gorp.UniqueError](err); !ok {
		return err
	}
	return validate.PathedError(group.SiblingError(err), "0")
}
