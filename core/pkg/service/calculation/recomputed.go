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
	"maps"
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Recomputed returns the output of each calculation that c changes the values of: a
// create, a delete, or a new expression, operation, primary, or read. An edit that only
// follows a renamed or moved channel changes no value. The readers of c share the
// result, so a reader must not modify it.
func (s *Service) Recomputed(c gorp.Commit) []channel.Key { return s.recomputed.Of(c) }

// Dependents returns the output of each calculation that reads a channel in changed, or
// resets a window on one, directly or through other calculations, as snap sees them.
// Each output has a time range that holds every value that changes when the samples of
// the channels in changed change over their time ranges.
func (s *Service) Dependents(
	ctx context.Context,
	snap gorp.Snapshot,
	changed map[channel.Key]telem.TimeRange,
) (map[channel.Key]telem.TimeRange, error) {
	found := make(map[channel.Key]telem.TimeRange)
	for next := changed; len(next) > 0; {
		var (
			keys    = slices.Collect(maps.Keys(next))
			readers []Calculation
		)
		if err := s.NewRetrieve().
			Where(Or(MatchReads(keys...), matchResets(keys...))).
			Entries(&readers).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		grown := make(map[channel.Key]telem.TimeRange)
		for _, r := range readers {
			before, known := found[r.Output]
			after := before
			for _, key := range slices.Concat(r.Reads, resets(r.Operations)) {
				tr, ok := next[key]
				if !ok {
					continue
				}
				tr = affected(r, tr)
				if known {
					tr = tr.Union(after)
				}
				after, known = tr, true
			}
			if after != before {
				found[r.Output], grown[r.Output] = after, after
			}
		}
		next = grown
	}
	return found, nil
}

// affected returns a range that holds every output of c that changes when a channel
// that c reads or resets on changes over tr. It is all time unless c is known to use
// only samples near each output: it reads one channel, has no stateful variable, and
// each of its operations has a window with a duration.
func affected(c Calculation, tr telem.TimeRange) telem.TimeRange {
	// A second channel holds its last sample until its next one, however late that is.
	if len(set.New(c.Reads...)) > 1 || strings.Contains(c.Expression, "$=") {
		return telem.TimeRangeMax
	}
	for _, op := range c.Operations {
		d := windowOf(op).Duration
		if d == nil || *d <= 0 {
			return telem.TimeRangeMax
		}
		// The output of a window has the stamp of its last sample, which a change can
		// move to any sample of the window.
		window := telem.TimeStamp(*d)
		tr.Start -= tr.Start % window
		if past := tr.End % window; past > 0 {
			if tr.End > telem.TimeStampMax-window {
				tr.End = telem.TimeStampMax
			} else {
				tr.End += window - past
			}
		}
	}
	return tr
}

// matchResets selects the calculations with an operation that a channel in keys resets.
func matchResets(keys ...channel.Key) Filter {
	return func(r Retrieve) gorp.Filter[Key, *Calculation] {
		return r.indexes.operationsReset.Filter(keys...)
	}
}
