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

	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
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
// the channels in changed change over their time ranges. It reads the stored samples
// after a change to find where a held sample ends. When that read fails, the range has
// no end.
func (s *Service) Dependents(
	ctx context.Context,
	snap gorp.Snapshot,
	changed map[channel.Key]telem.TimeRange,
) (map[channel.Key]telem.TimeRange, error) {
	var (
		found = make(map[channel.Key]telem.TimeRange)
		reach = reach{
			svc:    s,
			calcs:  make(map[channel.Key]Calculation),
			stamps: make(map[sampleAfter]telem.TimeStamp),
		}
	)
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
			reach.calcs[r.Output] = r
			before, known := found[r.Output]
			after := before
			for _, key := range slices.Concat(r.Reads, resets(r.Operations)) {
				tr, ok := next[key]
				if !ok {
					continue
				}
				tr = reach.of(ctx, r, key, tr)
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return found, nil
}

// reach finds how far a change to an input reaches in the output of a calculation.
type reach struct {
	svc *Service
	// calcs holds the calculations that the search passed, by output.
	calcs map[channel.Key]Calculation
	// stamps holds each stamp that the search read.
	stamps map[sampleAfter]telem.TimeStamp
}

// sampleAfter names the nth stored sample of a channel at or after a stamp.
type sampleAfter struct {
	key channel.Key
	at  telem.TimeStamp
	n   int64
}

// of returns a range that holds every output of c that changes when the channel with
// key, which c reads or resets on, changes over tr. It is all time when c can keep a
// sample for no limit of time: with a stateful variable, or with an operation that
// Accumulates.
func (r reach) of(
	ctx context.Context,
	c Calculation,
	key channel.Key,
	tr telem.TimeRange,
) telem.TimeRange {
	if strings.Contains(c.Expression, "$=") ||
		slices.ContainsFunc(c.Operations, Accumulates) {
		return telem.TimeRangeMax
	}
	reads := set.New(c.Reads...)
	if len(reads) > 1 && reads.Contains(key) {
		tr = r.joined(ctx, c, key, tr)
	}
	for i, op := range c.Operations {
		if d := windowOf(op).Duration; d != nil {
			tr = wholeWindows(tr, *d)
			continue
		}
		// A derivative also uses the sample before each output. Only the first
		// operation of a calculation with one input has an output at each sample.
		if i > 0 || len(reads) > 1 {
			tr.End = telem.TimeStampMax
		} else if reads.Contains(key) {
			tr.End = r.after(ctx, key, tr.End, 1)
			if tr.End < telem.TimeStampMax {
				tr.End++
			}
		}
	}
	return tr
}

// joined returns a range that holds every output that a change to the input with key
// over tr changes in the join of c, which has several inputs.
func (r reach) joined(
	ctx context.Context,
	c Calculation,
	key channel.Key,
	tr telem.TimeRange,
) telem.TimeRange {
	if c.Primary == nil || !slices.Contains(c.Reads, *c.Primary) {
		// The samples of each input also decide which of them times the output. An
		// input leads between two samples at most join.Stop apart, by its last
		// join.LookBack samples.
		if tr.Start > telem.TimeStampMin.Add(join.Stop) {
			tr.Start = tr.Start.Add(-join.Stop)
		}
		tr.End = r.after(ctx, key, tr.End, join.LookBack)
	} else if *c.Primary != key {
		// The input holds its last sample until its next one.
		tr.End = r.after(ctx, key, tr.End, 1)
	}
	return tr
}

// after returns the stamp of the nth sample at or after at of the channel with key. It
// returns telem.TimeStampMax when there is none, or when the samples of the channel are
// not known to be those of a stored one.
func (r reach) after(
	ctx context.Context,
	key channel.Key,
	at telem.TimeStamp,
	n int64,
) telem.TimeStamp {
	if at == telem.TimeStampMax {
		return at
	}
	// A calculation of one input with no operation has an output at each sample of it.
	for range r.calcs {
		c, ok := r.calcs[key]
		if !ok {
			break
		}
		if len(set.New(c.Reads...)) != 1 || len(c.Operations) > 0 {
			return telem.TimeStampMax
		}
		key = c.Reads[0]
	}
	sample := sampleAfter{key: key, at: at, n: n}
	stamp, ok := r.stamps[sample]
	if !ok {
		var err error
		if stamp, err = stampAfter(ctx, r.svc.framer, sample); err != nil {
			stamp = telem.TimeStampMax
			if ctx.Err() == nil && !errors.Is(err, query.ErrNotFound) {
				r.svc.handleError(errors.Wrapf(
					err,
					"failed to read the samples of channel %d after a change to its history",
					key,
				))
			}
		}
		r.stamps[sample] = stamp
	}
	return stamp
}

// stampAfter returns the stamp of sample, or telem.TimeStampMax when the channel does
// not store that many.
func stampAfter(
	ctx context.Context,
	frm *framer.Service,
	sample sampleAfter,
) (telem.TimeStamp, error) {
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{sample.key},
		Bounds:    telem.TimeRange{Start: sample.at, End: telem.TimeStampMax},
		ChunkSize: sample.n,
	})
	if err != nil {
		return 0, err
	}
	stamp, left := telem.TimeStampMax, sample.n
	for ok := it.SeekFirst(); ok && left > 0; {
		if ok = it.Next(framer.IteratorAutoSpan); !ok {
			break
		}
		for _, p := range partsOf(it.Value(), channel.Channel{RawKey: sample.key}) {
			if n := p.Time.Len(); n < left {
				left -= n
				continue
			}
			stamp, left = p.Time.ValueAt[telem.TimeStamp](int(left-1)), 0
			break
		}
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return 0, err
	}
	return stamp, nil
}

// wholeWindows widens tr at both ends to whole windows of duration d. The output of a
// window has the stamp of its last sample, which a change can move to any sample of the
// window.
func wholeWindows(tr telem.TimeRange, d telem.TimeSpan) telem.TimeRange {
	window := telem.TimeStamp(d)
	tr.Start -= tr.Start % window
	if past := tr.End % window; past > 0 {
		if tr.End > telem.TimeStampMax-window {
			tr.End = telem.TimeStampMax
		} else {
			tr.End += window - past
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
