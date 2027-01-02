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
	"io"
	"maps"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// stopGrace is how long the last samples may take to reach the other Core once the
// Engine stops.
const stopGrace = 5 * time.Second

// joinWithin is how soon after the last dropped sample of a channel a new drop joins
// its late span, so that a slow line gives one span for each channel, not thousands.
const joinWithin = 30 * telem.Second

// liveSender sends the live samples of an Engine, and makes its deletes.
type liveSender struct {
	*Engine
	*plain
	frames *queue
	writer *writer.Writer
	// stored holds, for each channel, the end of what this Core stored at the last
	// scan.
	stored map[channel.Key]telem.TimeStamp
	// known holds, for each channel, a time before which every sample is in the late
	// spans or with the other Core: those from before a scan, and later ones since this
	// Core reports each sample that it stores before its newest.
	known map[channel.Key]telem.TimeStamp
	// dropped holds the last late span of each channel that a slow line left.
	dropped map[channel.Key]telem.TimeRange
}

// run sends live samples until ctx ends or a call fails.
func (s *liveSender) run(ctx context.Context) (err error) {
	// The writer outlives ctx, so that a stop can store the last samples.
	wCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(stopGrace, cancel) })
	defer stop()
	s.dropped = make(map[channel.Key]telem.TimeRange)
	s.cfg.Deletes.restart()
	if err = s.scan(ctx); err != nil {
		return err
	}
	if err = s.open(wCtx, lo.PickByKeys(s.State().Positions, s.keys)); err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, s.close()) }()
	s.skipStored()
	s.counted()
	return s.serve(ctx, wCtx)
}

// serve handles one event at a time until ctx ends or a call fails.
func (s *liveSender) serve(ctx, wCtx context.Context) error {
	commits := time.NewTicker(s.cfg.CommitInterval.Duration())
	defer commits.Stop()
	scans := time.NewTicker(s.cfg.ScanInterval.Duration())
	defer scans.Stop()
	for {
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res, ok := <-s.writer.Answers():
			if !ok {
				return s.writer.Err()
			}
			s.writer.Answer(res)
		case <-commits.C:
			err = s.writer.Commit()
		case <-scans.C:
			// No sample waits for the line as long as a scan interval. So one from
			// before the last scan that the writer does not know never streamed, or
			// its writer stored it later.
			s.skipStored()
			if err = s.scan(ctx); err == nil && s.held() {
				// No live sample came that moves the hold on.
				err = s.reopen(wCtx)
			}
		case <-s.cfg.Deletes.added:
			err = s.deleteThere(ctx, wCtx)
		case <-s.frames.ready:
			if fr, ok := s.frames.take(); ok {
				err = s.writer.Write(wCtx, fr)
			}
		}
		// The writer gives the reason once its answers close.
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}
}

// skipStored makes a late span of the time up to the last scan that the writer has not
// handled. No drop joins such a span, which can hold years.
func (s *liveSender) skipStored() {
	dropped := s.dropped
	s.dropped = make(map[channel.Key]telem.TimeRange)
	s.writer.Skip(s.stored)
	s.dropped, s.known = dropped, s.stored
}

// scan reads the end of what this Core stores for each channel. A sample can come after
// the news that this Core lost it, and take the position past the end again. So scan
// adds the samples between the two as lost.
func (s *liveSender) scan(ctx context.Context) error {
	stored := make(map[channel.Key]telem.TimeStamp, len(s.keys))
	positions := s.State().Positions
	for _, key := range s.keys {
		// The position comes first, since the end is never before a stored sample.
		end := max(s.cfg.Channel.End(key), s.cfg.Start)
		if lost := end.Range(positions[key]); lost.Start < lost.End {
			s.cfg.Deletes.AddKept(key, lost, end)
		}
		ranges, err := s.cfg.Channel.TimesWithData(
			ctx, key, telem.TimeRange{Start: positions[key], End: telem.TimeStampMax},
		)
		if err != nil {
			return err
		}
		if len(ranges) > 0 {
			stored[key] = ranges[len(ranges)-1].End
		}
	}
	s.stored = stored
	return nil
}

// open opens the writer, which has handled each sample before from.
func (s *liveSender) open(
	ctx context.Context,
	from map[channel.Key]telem.TimeStamp,
) error {
	groups, err := s.cfg.Framer.LatestClockGroups(ctx, s.keys)
	if err != nil {
		return err
	}
	copies, err := s.served(ctx, from)
	if err != nil {
		return err
	}
	cfg := s.writerConfig(framer.WriterModePersistStream, copies, groups)
	if s.cfg.Dialed != nil {
		cfg.Stream = s.cfg.Dialed.Stream
	}
	cfg.OnSkip = s.onSkip
	cfg.OnStore = s.onStore
	cfg.OnHold = s.hold
	w, err := writer.Open(ctx, cfg, from)
	if err != nil {
		return err
	}
	s.writer = w
	return nil
}

// served returns the copies with Served, for a writer that has handled each sample
// before from. A slot that holds such a sample needs no other one: the copy has its
// first sample, or a late span holds it.
func (s *liveSender) served(
	ctx context.Context,
	from map[channel.Key]telem.TimeStamp,
) (map[channel.Key]writer.Copy, error) {
	copies := maps.Clone(s.copies)
	for key, c := range copies {
		slot := telem.TimeRange{Start: c.Slot.Start(from[key]), End: from[key]}
		if slot.Start == slot.End {
			continue
		}
		held, err := s.cfg.Channel.TimesWithData(ctx, key, slot)
		if err != nil {
			return nil, err
		}
		if len(held) > 0 {
			c.Served = c.Slot.End(slot.Start)
			copies[key] = c
		}
	}
	return copies, nil
}

// reopen frees each time that the writer holds on the other Core.
func (s *liveSender) reopen(ctx context.Context) error {
	if err := s.close(); err != nil {
		return err
	}
	return s.open(ctx, s.writer.Positions())
}

// close stores what the writer wrote, and keeps the rest as late spans.
func (s *liveSender) close() error {
	err := s.writer.Close()
	s.owe(s.writer.Unanswered())
	positions := s.writer.Positions()
	s.update(func(st *State) { maps.Copy(st.Positions, positions) })
	return err
}

// deleteThere makes the deletes on the other Core. A writer there keeps the newest
// sample of its channels, so it closes the writer first, once that wrote the samples
// from before the deletes.
func (s *liveSender) deleteThere(ctx, wCtx context.Context) error {
	if _, ok := s.cfg.Deletes.first(s.owns); !ok {
		return nil
	}
	for range s.frames.len() {
		fr, ok := s.frames.take()
		if !ok {
			break
		}
		if err := s.writer.Write(wCtx, fr); err != nil {
			return errors.Skip(err, io.EOF)
		}
	}
	if err := s.close(); err != nil {
		return err
	}
	positions := s.writer.Positions()
	err := s.makeDeletes(ctx, positions)
	return errors.Combine(err, s.open(wCtx, positions))
}

// makeDeletes makes the deletes on the other Core. This Core can have stored samples in
// their time since, and those from before positions would not go out as live ones.
func (s *liveSender) makeDeletes(
	ctx context.Context,
	positions map[channel.Key]telem.TimeStamp,
) error {
	s.stored, s.known = nil, nil
	close(s.deleting)
	s.parts.Lock()
	defer s.parts.Unlock()
	s.deleting = make(chan struct{})
	for {
		d, ok := s.cfg.Deletes.first(s.owns)
		if !ok {
			return nil
		}
		crossing, err := s.crossing(ctx, d)
		if err != nil {
			return err
		}
		for _, key := range d.Channels {
			positions[key] = s.back(key, positions[key])
		}
		var (
			there = make(channel.Keys, 0, len(crossing))
			since []late.Fill
		)
		for _, key := range crossing {
			there = append(there, s.copies[key].Key)
			if tr, ok := s.changed(s.all[key], d.TimeRange, positions[key]); ok {
				since = append(since, late.Fill{Channel: key, TimeRange: tr})
			}
		}
		if len(there) > 0 {
			if err := s.cfg.Remote.DeleteTimeRange(
				ctx,
				there,
				d.TimeRange,
			); err != nil {
				return err
			}
			s.owe(since)
		}
		s.update(func(st *State) { maps.Copy(st.Positions, positions) })
		s.cfg.Deletes.made(d)
	}
}

// onSkip keeps the spans that the writer left out, and moves each position past them.
func (s *liveSender) onSkip(fills []late.Fill) {
	skipped := slices.Clone(fills)
	for i, f := range fills {
		fills[i].TimeRange.Start = max(f.TimeRange.Start, s.known[f.Channel])
	}
	fills = slices.DeleteFunc(fills, func(f late.Fill) bool {
		return f.TimeRange.Start >= f.TimeRange.End
	})
	for i, f := range fills {
		last, ok := s.dropped[f.Channel]
		if gap := f.TimeRange.Start - last.End; ok && gap >= 0 &&
			telem.TimeSpan(gap) <= joinWithin {
			fills[i].TimeRange.Start = last.Start
		}
		s.dropped[f.Channel] = fills[i].TimeRange
	}
	s.owe(fills)
	s.update(func(st *State) {
		for _, f := range skipped {
			// Samples between the position and the span still wait for an answer.
			if st.Positions[f.Channel] >= f.TimeRange.Start {
				st.Positions[f.Channel] = max(
					st.Positions[f.Channel], f.TimeRange.End,
				)
			}
		}
	})
}

func (s *liveSender) onStore(fills []late.Fill) {
	if len(fills) > 0 || len(s.cfg.Fills.All()) == 0 {
		s.works()
	}
	s.update(func(st *State) {
		for _, f := range fills {
			st.Positions[f.Channel] = max(st.Positions[f.Channel], f.TimeRange.End)
		}
	})
}
