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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/set"
)

// Cumulative returns the channels among outputs whose values depend on every sample
// since their calculation started, so a read of stored samples cannot give a live value
// of one. The calculation of such a channel, or one that it reads through any number of
// others, has a min, max, or average with no window duration, or a stateful variable.
// An operation with a reset channel and no duration counts. A derivative and a window
// with a duration do not.
func (s *Service) Cumulative(
	ctx context.Context,
	snap gorp.Snapshot,
	outputs channel.Keys,
) (set.Set[channel.Key], error) {
	var (
		analyzer = s.newAnalyzer(snap, resolver.ByReader(s.channels, snap), nil)
		visited  = set.New(outputs...)
		found    channel.Keys
		readers  = make(map[channel.Key]channel.Keys)
	)
	for next := visited.Slice(); len(next) > 0; {
		calcs, err := s.Outputs(ctx, snap, next...)
		if err != nil {
			return nil, err
		}
		next = nil
		for key, c := range calcs {
			result, err := s.analyze(ctx, snap, analyzer, c)
			if err != nil {
				return nil, err
			}
			if result.Stateful || slices.ContainsFunc(c.Operations, Accumulates) {
				found = append(found, key)
			}
			for _, read := range append(result.Deps, resets(c.Operations)...) {
				readers[read] = append(readers[read], key)
				if !visited.Contains(read) {
					visited.Add(read)
					next = append(next, read)
				}
			}
		}
	}
	cumulative := make(set.Set[channel.Key])
	for len(found) > 0 {
		key := found[len(found)-1]
		found = found[:len(found)-1]
		if !cumulative.Contains(key) {
			cumulative.Add(key)
			found = append(found, readers[key]...)
		}
	}
	for key := range cumulative {
		if !slices.Contains(outputs, key) {
			cumulative.Remove(key)
		}
	}
	return cumulative, nil
}

// Accumulates returns true when op keeps the samples since it started or since its last
// reset, for no limit of time.
func Accumulates(op Operation) bool {
	switch op.Variant.(type) {
	case MinOperation, MaxOperation, AvgOperation:
		w := windowOf(op)
		return w.Duration == nil || *w.Duration <= 0
	}
	return false
}
