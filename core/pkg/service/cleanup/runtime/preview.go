// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/x/telem"
)

// Preview returns what r would delete of the samples that storage holds now, at the
// time r starts, or now when r has started. r need not be saved: it takes the place of
// the rule that its target has, if any. It reads no sample, so the sizes are estimates.
// It deletes nothing and never makes a write wait. Preview returns the errors of
// cleanup.Service.Draft.
func (s *Service) Preview(
	ctx context.Context,
	r cleanup.Rule,
) (cleanup.Preview, error) {
	var (
		keys channel.Keys
		kept []telem.TimeRange
		due  telem.TimeStamp
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if r, err = s.cfg.Cleanup.Draft(ctx, snap, r); err != nil {
			return err
		}
		now := max(telem.NewTimeStamp(s.cfg.Clock.Now()), r.Starts)
		if due = limitAt(r.Keep, now); due == telem.TimeStampMin {
			return nil
		}
		if keys, err = s.channelsWith(ctx, snap, r); err != nil {
			return err
		}
		ranges, err := s.rangesBefore(ctx, snap, due)
		kept = keptAt(r, now, due, ranges)
		return err
	}); err != nil {
		return cleanup.Preview{}, err
	}
	res := cleanup.Preview{Starts: r.Starts}
	if len(keys) == 0 {
		return res, nil
	}
	var (
		tr     = telem.TimeStampMin.Range(due)
		merged = telem.MergeTimeRanges(kept)
	)
	p, err := s.cfg.Framer.PreviewDelete(ctx, keys, tr, merged, nil)
	if err != nil {
		return cleanup.Preview{}, err
	}
	res.Size, res.Freed = p.Size, p.Freed
	if len(kept) == 0 {
		return res, nil
	}
	if p, err = s.cfg.Framer.PreviewDelete(
		ctx, keys, tr, nil, slices.Concat(kept, merged),
	); err != nil {
		return cleanup.Preview{}, err
	}
	inRanges, inMerged := p.Inside[:len(kept)], p.Inside[len(kept):]
	res.KeptSize = lo.Sum(inMerged)
	res.KeptRanges = uint32(lo.CountBy(
		inRanges,
		func(size telem.Size) bool { return size > 0 },
	))
	return res, nil
}

// channelsWith returns the channels that r applies to when it takes the place of the
// stored rule of its target.
func (s *Service) channelsWith(
	ctx context.Context,
	snap gorp.Snapshot,
	r cleanup.Rule,
) (channel.Keys, error) {
	var rules []cleanup.Rule
	if err := s.cfg.Cleanup.NewRetrieve().
		Entries(&rules).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	of, err := s.channelsOf(ctx, snap, append(rules, r))
	return of[r.Key], err
}

// rangesBefore returns each range that starts before due.
func (s *Service) rangesBefore(
	ctx context.Context,
	snap gorp.Snapshot,
	due telem.TimeStamp,
) ([]ranger.Range, error) {
	var ranges []ranger.Range
	err := s.cfg.Ranger.NewRetrieve().
		Where(ranger.MatchOverlaps(telem.TimeStampMin.Range(due))).
		Entries(&ranges).
		Exec(ctx, snap)
	return ranges, err
}
