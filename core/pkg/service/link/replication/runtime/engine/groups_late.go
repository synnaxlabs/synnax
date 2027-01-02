// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sync/errgroup"
)

// sendPart makes the groups again that the newest part of the late spans touches. It
// returns false when there is nothing to send, or when the other Core did not take the
// part.
func (s *groupSender) sendPart(ctx context.Context) (bool, error) {
	var end telem.TimeStamp
	for _, sp := range s.spans {
		if !s.waiting.Contains(sp.Channel) {
			end = max(end, sp.ranges[len(sp.ranges)-1].End)
		}
	}
	if end == 0 {
		return false, nil
	}
	part := telem.TimeRange{Start: max(0, end-telem.TimeStamp(s.window.Span)), End: end}
	start := time.Now()
	groups, err := s.touched(ctx, part)
	if err != nil || len(groups) == 0 {
		return err == nil, err
	}
	sent := make(map[channel.Key][]telem.TimeRange, len(groups))
	refused := false
	if err = s.split(lo.Keys(groups), func(keys channel.Keys) error {
		some := lo.PickByKeys(groups, keys)
		missing, err := s.missing(ctx, some)
		if err != nil {
			return err
		}
		whole, err := s.replace(ctx, missing)
		if err != nil {
			return err
		}
		if whole {
			maps.Copy(sent, some)
		}
		refused = refused || !whole
		return nil
	}); err != nil {
		return false, err
	}
	for _, sp := range s.spans {
		sp.ranges = without(sp.ranges, sent[sp.Channel])
	}
	s.confirm()
	if refused {
		s.window.Reset()
		return false, nil
	}
	s.window.Took(time.Since(start))
	return true, nil
}

// missing returns the parts of groups without each group of which the copy had a value
// when the link took it over. Such a group stays there as it is.
func (s *groupSender) missing(
	ctx context.Context, groups map[channel.Key][]telem.TimeRange,
) (map[channel.Key][]telem.TimeRange, error) {
	missing := make(map[channel.Key][]telem.TimeRange, len(groups))
	for key, ranges := range groups {
		for _, tr := range ranges {
			adopted := s.cfg.Adopted.of(key, tr)
			if len(adopted) == 0 {
				missing[key] = append(missing[key], tr)
				continue
			}
			held, err := s.cfg.Channel.TimesWithData(ctx, key, tr)
			if err != nil {
				return nil, err
			}
			for _, stretch := range within(held, tr) {
				for _, r := range without([]telem.TimeRange{stretch}, adopted) {
					if r, err = s.wholeGroups(ctx, key, r, stretch); err != nil {
						return nil, err
					}
					if r.Start < r.End {
						missing[key] = append(missing[key], r)
					}
				}
			}
		}
	}
	return missing, nil
}

// wholeGroups returns r, a part of stretch, without the groups that go on outside r, or
// an empty range when no group starts in r. A stretch here holds no part of a group
// from outside it.
func (s *groupSender) wholeGroups(
	ctx context.Context, key channel.Key, r, stretch telem.TimeRange,
) (telem.TimeRange, error) {
	var err error
	if r.Start > stretch.Start {
		if r.Start, err = s.firstStart(ctx, key, r); err != nil || r.Start >= r.End {
			return r, err
		}
	}
	if r.End < stretch.End {
		last, err := s.parts(ctx, channel.Keys{key}, r.End)
		if err != nil {
			return r, err
		}
		r.End = last[key].from(r.End)
	}
	return r, nil
}

// firstStart returns where the first group in r starts, or the end of r when none does.
func (s *groupSender) firstStart(
	ctx context.Context, key channel.Key, r telem.TimeRange,
) (telem.TimeStamp, error) {
	keys := channel.Keys{key}
	before, err := s.parts(ctx, keys, r.Start)
	if err != nil || before[key].whole {
		return r.Start, err
	}
	starts, err := s.findStarts(ctx, keys, r, false)
	if err != nil {
		return r.Start, err
	}
	if first, ok := starts[key]; ok {
		return first.at, nil
	}
	return r.End, nil
}

// replace makes the values of groups again on the copies. It returns false when the
// other Core did not store all of them.
func (s *groupSender) replace(
	ctx context.Context, groups map[channel.Key][]telem.TimeRange,
) (whole bool, err error) {
	batches, err := s.batches(ctx, groups)
	if err != nil {
		return false, err
	}
	if err = s.deleteValues(ctx, batches); err != nil {
		return false, err
	}
	whole, err = s.makeAgain(ctx, batches)
	if !errors.Is(err, cesium.ErrWriteConflict) {
		return whole, err
	}
	if batches, err = s.apart(ctx, batches); err != nil {
		return false, err
	}
	return s.makeAgain(ctx, batches)
}

// apart deletes the values in batches from the copies again, and returns the parts of
// batches for whose time the copies still hold values. Those are of samples that this
// Core has no more, such as after its cleanup rules, so the copies keep them, and what
// came late in their time stays out.
func (s *groupSender) apart(ctx context.Context, batches []batch) ([]batch, error) {
	if err := s.deleteValues(ctx, batches); err != nil {
		return nil, err
	}
	var (
		mu     sync.Mutex
		groups = make(map[channel.Key][]telem.TimeRange)
	)
	asks, askCtx := errgroup.WithContext(ctx)
	asks.SetLimit(MaxAsks)
	for _, b := range batches {
		all := b.held[0].Union(b.held[len(b.held)-1])
		for _, key := range b.keys {
			asks.Go(func() error {
				there, err := s.cfg.Remote.TimesWithData(askCtx, s.copies[key].Key, all)
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				groups[key] = append(
					groups[key], without([]telem.TimeRange{all}, there)...,
				)
				return nil
			})
		}
	}
	if err := asks.Wait(); err != nil {
		return nil, err
	}
	return s.batches(ctx, groups)
}

// touched returns, for each channel, the times of the groups that the late spans touch
// in part, up to its head. It drops the spans after the heads, whose samples go out as
// new ones.
func (s *groupSender) touched(
	ctx context.Context,
	part telem.TimeRange,
) (map[channel.Key][]telem.TimeRange, error) {
	var (
		reads = make(map[telem.TimeRange]channel.Keys)
		known = make(set.Set[begin])
	)
	for _, sp := range s.spans {
		if s.waiting.Contains(sp.Channel) {
			continue
		}
		sp.ranges = within(sp.ranges, telem.TimeRange{End: s.heads[sp.Channel].sent})
		for _, r := range within(sp.ranges, part) {
			reads[r] = append(reads[r], sp.Channel)
			known.Add(begin{channel: sp.Channel, at: r.Start})
		}
	}
	touched := make(map[channel.Key][]telem.TimeRange)
	for r, keys := range reads {
		starts, ends, err := s.around(ctx, keys, r)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			touched[key] = append(touched[key], starts[key].Range(ends[key]))
		}
	}
	err := s.addDivided(ctx, touched, known)
	s.confirm()
	return touched, err
}

// begin is the time of the first of some late samples.
type begin struct {
	channel channel.Key
	at      telem.TimeStamp
}

// addDivided adds the group before each late range that begins in touched. Its samples
// can divide that group, and once they are sent, no span shows where they began. known
// holds the begins that touched has the groups before of.
func (s *groupSender) addDivided(
	ctx context.Context,
	touched map[channel.Key][]telem.TimeRange,
	known set.Set[begin],
) error {
	for {
		found := make(map[telem.TimeStamp]channel.Keys)
		for _, sp := range s.spans {
			for _, r := range sp.ranges {
				b := begin{channel: sp.Channel, at: r.Start}
				if !known.Contains(b) && lo.SomeBy(
					touched[sp.Channel],
					func(tr telem.TimeRange) bool { return tr.ContainsStamp(b.at) },
				) {
					known.Add(b)
					found[b.at] = append(found[b.at], b.channel)
				}
			}
		}
		if len(found) == 0 {
			break
		}
		for at, keys := range found {
			before, err := s.parts(ctx, keys, at)
			if err != nil {
				return err
			}
			for _, key := range keys {
				from := max(before[key].from(at), s.cfg.Start)
				touched[key] = append(touched[key], from.Range(at))
			}
		}
	}
	for key, groups := range touched {
		touched[key] = join(groups)
	}
	return nil
}

// makeAgain writes the values of batches, which the copies do not hold. It returns
// false when the other Core did not store all of them.
func (s *groupSender) makeAgain(
	ctx context.Context,
	batches []batch,
) (whole bool, err error) {
	if len(batches) == 0 {
		return true, nil
	}
	var (
		all  = batches[0].held[0]
		keys channel.Keys
	)
	for _, b := range batches {
		all = all.Union(b.held[0]).Union(b.held[len(b.held)-1])
		keys = append(keys, b.keys...)
	}
	return s.writeLate(ctx, s.copies, lo.Uniq(keys), all,
		func([]late.Fill) { s.works() },
		func(w *lateWriter) error {
			for _, b := range batches {
				// The copies can hold values between those of two batches.
				w.Break()
				if err := s.values(ctx, b, func(points framer.Frame) error {
					return w.Write(ctx, points)
				}); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// loseThere deletes the samples in tr of the copies of keys, and owes the values of the
// groups that this cut.
func (s *groupSender) loseThere(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) error {
	if err := s.closeBefore(keys, tr.End); err != nil {
		return err
	}
	if err := s.cfg.Remote.DeleteTimeRange(ctx, s.there(keys), tr); err != nil {
		return err
	}
	starts, ends, err := s.around(ctx, keys, tr)
	if err != nil {
		return err
	}
	for _, key := range keys {
		// What is left of these groups gets a new value, also in an adopted time.
		s.cfg.Adopted.lose(key, tr)
		if cut := starts[key].Range(ends[key]); cut.Start < cut.End {
			s.cfg.Adopted.lose(key, cut)
			s.owe([]late.Fill{{Channel: key, TimeRange: cut}})
		}
	}
	return nil
}

// deleteThere makes d, a delete here, on the other Core. The groups that d cut then get
// the values of what is left of them, and of what came in the time of d since.
func (s *groupSender) deleteThere(ctx context.Context, d Delete) error {
	crossing, err := s.crossing(ctx, d)
	if err != nil {
		return err
	}
	if len(crossing) > 0 {
		if err := s.loseThere(ctx, crossing, d.TimeRange); err != nil {
			return err
		}
	}
	cut := lo.Filter(d.Channels, func(key channel.Key, _ int) bool {
		sent := s.heads[key].sent
		return s.back(key, sent) < sent
	})
	// The writer writes no value older than its last one.
	if err := s.closeBefore(cut, telem.TimeStampMax); err != nil {
		return err
	}
	for _, key := range cut {
		h := s.heads[key]
		h.sent, h.unsure = s.back(key, h.sent), true
	}
	// Where the delete waited long, the copies have most of what came since.
	if err := s.oweEnded(ctx, cut); err != nil {
		return err
	}
	// The deletes must not lose an end that the positions do not hold yet.
	s.update(func(st *State) {
		for _, key := range cut {
			st.Positions[key] = min(st.Positions[key], s.heads[key].sent)
		}
	})
	s.cfg.Deletes.made(d)
	return nil
}
