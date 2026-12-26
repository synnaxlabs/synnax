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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
)

// Recomputed returns the output of each calculation that c changes the values of: a
// create, a delete, or a new expression, operation, primary, or read. An edit that only
// follows a renamed or moved channel changes no value. The readers of c share the
// result, so a reader must not modify it.
func (s *Service) Recomputed(c gorp.Commit) []channel.Key { return s.recomputed.Of(c) }

// Dependents returns keys and the output of each calculation that reads one of them, or
// resets a window on one, directly or through other calculations, as snap sees them.
func (s *Service) Dependents(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...channel.Key,
) (set.Set[channel.Key], error) {
	found := set.New(keys...)
	for next := found.Slice(); len(next) > 0; {
		var readers []Calculation
		if err := s.NewRetrieve().
			Where(Or(MatchReads(next...), matchResets(next...))).
			Entries(&readers).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		next = nil
		for _, r := range readers {
			if !found.Contains(r.Output) {
				found.Add(r.Output)
				next = append(next, r.Output)
			}
		}
	}
	return found, nil
}

// matchResets selects the calculations with an operation that a channel in keys resets.
func matchResets(keys ...channel.Key) Filter {
	return func(r Retrieve) gorp.Filter[Key, *Calculation] {
		return r.indexes.operationsReset.Filter(keys...)
	}
}
