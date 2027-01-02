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
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/telem"
)

// Preview returns what r would delete of the samples that storage holds now, at the
// time r starts, or now when r has started. r need not be saved: it takes the place of
// the rule that its target has, if any. It reads no sample, so the sizes are estimates.
// For a rule that has started, they count what a pass still holds back, such as data
// that lost its range less than retention.Grace ago. Preview deletes nothing and never
// makes a write wait. It returns the errors of retention.Service.Draft.
func (s *Service) Preview(
	ctx context.Context,
	r retention.Rule,
) (retention.Preview, error) {
	var (
		keys        channel.Keys
		kept        []telem.TimeRange
		starts, due telem.TimeStamp
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if r, starts, err = s.cfg.Retention.Draft(ctx, snap, r); err != nil {
			return err
		}
		now := max(telem.NewTimeStamp(s.cfg.Clock.Now()), starts)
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
		return retention.Preview{}, err
	}
	res := retention.Preview{Starts: starts}
	if len(keys) == 0 {
		return res, nil
	}
	var (
		tr     = telem.TimeStampMin.Range(due)
		merged = telem.MergeTimeRanges(kept)
	)
	p, err := s.cfg.Framer.PreviewDelete(ctx, keys, tr, merged, nil)
	if err != nil {
		return retention.Preview{}, err
	}
	res.Size, res.Freed = p.Size, p.Freed
	if len(kept) == 0 {
		return res, nil
	}
	if p, err = s.cfg.Framer.PreviewDelete(
		ctx, keys, tr, nil, slices.Concat(kept, merged),
	); err != nil {
		return retention.Preview{}, err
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
	r retention.Rule,
) (channel.Keys, error) {
	var rules []retention.Rule
	if err := s.cfg.Retention.NewRetrieve().
		Entries(&rules).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	of, err := s.channelsOf(ctx, snap, append(rules, r))
	return of[r.Key], err
}
