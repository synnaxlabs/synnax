// Copyright 2026 Synnax Labs, Inc.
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
	"io"
	"maps"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
	"github.com/synnaxlabs/synnax/pkg/storage"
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
		if !s.waits.Contains(sp.Channel) {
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
		whole, err := s.replace(ctx, some)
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

// replace makes the values of groups again on the copies. It returns false when the
// other Core did not store all of them.
func (s *groupSender) replace(
	ctx context.Context, groups map[channel.Key][]telem.TimeRange,
) (whole bool, err error) {
	batches, err := s.batches(ctx, groups)
	if err != nil {
		return false, err
	}
	if err = s.clear(ctx, batches); err != nil {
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
	if err := s.clear(ctx, batches); err != nil {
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
		if s.waits.Contains(sp.Channel) {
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
	keys = lo.Uniq(keys)
	clocks, err := s.cfg.Framer.ClockGroups(ctx, keys, all)
	if err != nil {
		return false, err
	}
	whole = true
	w, err := s.open(ctx, framer.WriterModePersistOnly, keys, clocks,
		func(res writer.Response, _ []late.Fill) {
			whole = false
			// The spans stay as they are, so there is nothing to add.
			s.onRefuse(res, nil)
		},
	)
	if err != nil {
		return false, err
	}
	defer func() {
		err = errors.Combine(errors.Skip(err, io.EOF), w.Close())
		if errors.Is(err, storage.ErrDiskFull) {
			// The new values still stream there, so the attempt goes on.
			s.onRefuse(writer.Response{Unsaved: true}, nil)
			whole, err = false, nil
		}
	}()
	committed := time.Now()
	for _, b := range batches {
		// The copies can hold values between those of two batches.
		w.Break()
		if err = s.values(ctx, b, func(points framer.Frame) error {
			if err := w.Write(ctx, points); err != nil {
				return err
			}
			if err := w.TakeAnswers(); err != nil {
				return err
			}
			if time.Since(committed) < s.cfg.CommitInterval.Duration() {
				return nil
			}
			committed = time.Now()
			return w.Commit()
		}); err != nil {
			return false, err
		}
	}
	return whole, nil
}

// deleteThere makes d, a delete here, on the other Core. The groups that d cut then get
// the values of what is left of them, and of what came in the time of d since.
func (s *groupSender) deleteThere(ctx context.Context, d Delete) error {
	if !s.cfg.KeepsDeleted {
		if err := s.free(d.Channels, d.TimeRange.End); err != nil {
			return err
		}
		if err := s.cfg.Remote.DeleteTimeRange(
			ctx, s.there(d.Channels), d.TimeRange,
		); err != nil {
			return err
		}
		starts, ends, err := s.around(ctx, d.Channels, d.TimeRange)
		if err != nil {
			return err
		}
		for _, key := range d.Channels {
			if tr := starts[key].Range(ends[key]); tr.Start < tr.End {
				s.owe([]late.Fill{{Channel: key, TimeRange: tr}})
			}
		}
	}
	cut := lo.Filter(d.Channels, func(key channel.Key, _ int) bool {
		sent := s.heads[key].sent
		return s.back(key, sent) < sent
	})
	// The writer writes no value older than its last one.
	if err := s.free(cut, telem.TimeStampMax); err != nil {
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
