// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
)

// Delete deletes the samples of the channels of req in its bounds. It reads the
// channels, the access of the caller, and the ranges to keep in one snapshot, and holds
// no transaction while it deletes, because a delete that keeps many ranges is long.
func (s *Service) Delete(ctx context.Context, req DeleteRequest) (struct{}, error) {
	var (
		keys channel.Keys
		keep []telem.TimeRange
	)
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if keys, err = s.deletable(ctx, snap, req); err != nil || !req.KeepRanges {
			return err
		}
		ranges, err := s.rangesIn(ctx, snap, req.Bounds)
		keep = timesOf(ranges)
		return err
	}); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.internal.DeleteTimeRange(ctx, keys, req.Bounds, keep...)
}

// PreviewDelete returns what a Delete of req would take. It deletes nothing, and never
// makes a write wait.
func (s *Service) PreviewDelete(
	ctx context.Context,
	req DeleteRequest,
) (DeletePreview, error) {
	var (
		keys    channel.Keys
		ranges  []ranger.Range
		visible func(resource.ID) bool
	)
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if keys, err = s.deletable(ctx, snap, req); err != nil {
			return err
		}
		if ranges, err = s.rangesIn(ctx, snap, req.Bounds); err != nil {
			return err
		}
		visible, err = s.access.NewEnforcer(snap).
			Allowed(ctx, auth.GetSubject(ctx), access.ActionRetrieve)
		return err
	}); err != nil {
		return DeletePreview{}, err
	}
	var (
		inside = timesOf(ranges)
		merged = telem.MergeTimeRanges(inside)
		keep   []telem.TimeRange
	)
	if req.KeepRanges {
		keep = merged
	}
	p, err := s.internal.PreviewDelete(
		ctx, keys, req.Bounds, keep, slices.Concat(inside, merged),
	)
	if err != nil {
		return DeletePreview{}, err
	}
	res := DeletePreview{
		Size:     p.Size,
		Freed:    p.Freed,
		InRanges: lo.Sum(p.Inside[len(ranges):]),
	}
	for i, r := range ranges {
		switch {
		case p.Inside[i] == 0:
		case visible(r.ResourceID()):
			res.Ranges = append(res.Ranges, RangeLoss{
				Key: r.Key, Name: r.Name, Size: p.Inside[i],
			})
		default:
			res.HiddenRanges++
		}
	}
	return res, nil
}

// deletable returns the keys of the channels of req. It fails when one does not exist
// or when the subject of ctx cannot delete the samples of one.
func (s *Service) deletable(
	ctx context.Context,
	snap gorp.Snapshot,
	req DeleteRequest,
) (channel.Keys, error) {
	keys, err := s.lookUp(ctx, snap, access.ActionDelete, req.Keys, req.Names)
	if err != nil {
		return nil, err
	}
	return keys, s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionDelete,
		Objects: framer.ResourceIDs(keys),
	})
}

// rangesIn returns each range that overlaps tr, in the order of their starts.
func (s *Service) rangesIn(
	ctx context.Context,
	snap gorp.Snapshot,
	tr telem.TimeRange,
) ([]ranger.Range, error) {
	var ranges []ranger.Range
	if err := s.ranger.NewRetrieve().
		Where(ranger.MatchOverlaps(tr)).
		Entries(&ranges).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	slices.SortStableFunc(ranges, func(a, b ranger.Range) int {
		return cmp.Compare(a.TimeRange.Start, b.TimeRange.Start)
	})
	return ranges, nil
}

// timesOf returns the time of each range. A range that ends before it starts covers the
// time between.
func timesOf(ranges []ranger.Range) []telem.TimeRange {
	return lo.Map(ranges, func(r ranger.Range, _ int) telem.TimeRange {
		return r.TimeRange.MakeValid()
	})
}
