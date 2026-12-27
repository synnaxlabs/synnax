// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package upgrade

import (
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/cesium/internal/remove"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/cesium/internal/write"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// copyStamps is the most stamps that one write of CopyUnusedStamps holds.
const copyStamps = 1 << 16

// UnusedStamps counts the stamps of clocks that no key uses, as DB.UnusedStamps does.
func UnusedStamps(
	ctx context.Context,
	e *store.Engine,
	clocks []channel.Key,
) (map[channel.Key]int64, error) {
	if err := remove.WaitForRange(ctx, e, telem.TimeRange{}); err != nil {
		return nil, err
	}
	uses, err := stampUses(e, clocks)
	if err != nil {
		return nil, err
	}
	counts := make(map[channel.Key]int64, len(uses))
	for clock, u := range uses {
		if u.unread {
			continue
		}
		counts[clock] = 0
		for _, r := range u.unused() {
			counts[clock] += int64(r.samples)
		}
	}
	return counts, nil
}

// CopyUnusedStamps copies stamps of clock to the key to, as DB.CopyUnusedStamps does.
func CopyUnusedStamps(
	ctx context.Context,
	ws *write.Writers,
	clock, to channel.Key,
) (int64, error) {
	if err := remove.WaitForRange(ctx, ws.E, telem.TimeRange{}); err != nil {
		return 0, err
	}
	uses, err := stampUses(ws.E, []channel.Key{clock, to})
	if err != nil {
		return 0, err
	}
	u, copied := uses[clock], uses[to]
	if u.unread {
		return 0, channel.Wrap(clock, errors.Wrap(
			checkpoint.ErrPartReadFailed,
			"failed to find the stamps that no channel uses",
		))
	}
	if copied.unread {
		return 0, channel.Wrap(to, errors.Wrap(
			checkpoint.ErrPartReadFailed, "failed to find the end of an earlier copy",
		))
	}
	if len(copied.stamps) == 0 && ws.E.State.HasSegments(to) {
		return 0, channel.Wrap(to, errors.Wrapf(
			validate.ErrValidation,
			"a copy of the stamps of channel %d needs a channel that holds stamps",
			clock,
		))
	}
	runs := u.unused()
	if len(runs) == 0 {
		return 0, nil
	}
	w, err := ws.OpenWriter(ctx, write.WriterConfig{
		Clock:    to,
		Channels: []channel.Key{to},
		Types:    map[channel.Key]telem.DataType{to: telem.TimestampT},
	})
	if err != nil {
		return 0, err
	}
	c := stampCopy{e: ws.E, w: w, clock: clock, to: to, after: telem.TimeStampMin}
	for _, p := range copied.stamps {
		c.after = max(c.after, p.Last)
	}
	err = c.copy(ctx, runs)
	if err = errors.Join(err, w.Close(ctx)); err != nil {
		return 0, err
	}
	return c.written, nil
}

// stampRun is samples of a clock that follow each other in one of its pointers.
type stampRun struct {
	alignment telem.Alignment
	samples   uint32
	// first is the first stamp of the pointer.
	first telem.TimeStamp
}

// stampUse is what the records tell of the use of a clock.
type stampUse struct {
	// stamps holds the pointers of the clock.
	stamps []state.Pointer
	// used holds the alignments of the samples that the clock times for other keys.
	used []telem.AlignmentBounds
	// unread is true when a part that failed a read can name the clock.
	unread bool
}

// stampUses returns the use of each of clocks, from the durable records of every key
// that no delete removes.
func stampUses(
	e *store.Engine,
	clocks []channel.Key,
) (map[channel.Key]*stampUse, error) {
	uses := make(map[channel.Key]*stampUse, len(clocks))
	for _, clock := range clocks {
		uses[clock] = &stampUse{}
	}
	keys := read.LiveKeys(e)
	// The registered count keeps the parts that failed for mayUse.
	count := e.Register()
	defer e.Unregister(count)
	var failed []state.Part
	if err := e.ScanSegments(
		keys,
		func(key channel.Key, seg state.Segment) {
			u, ok := uses[seg.Clock]
			if !ok {
				return
			}
			for _, p := range seg.Pointers.All() {
				if key == seg.Clock {
					u.stamps = append(u.stamps, p)
				} else {
					u.use(p)
				}
			}
		},
		func(p state.Part, chs []*state.Channel) {
			failed = append(failed, p)
			for clock, u := range uses {
				if i, ok := slices.BinarySearch(
					keys,
					clock,
				); ok &&
					recovery.MayHold(p, chs[i]) {
					u.unread = true
				}
			}
		},
	); err != nil {
		return nil, err
	}
	for clock, u := range uses {
		u.unread = u.unread || len(u.stamps) > 0 && mayUse(e, failed, clock, u)
	}
	return uses, nil
}

// mayUse reports whether one of parts, which failed a read, can hold a record on clock
// of another key. The samples of such a record lie at the stamps of clock, which u
// holds.
func mayUse(e *store.Engine, parts []state.Part, clock channel.Key, u *stampUse) bool {
	first, last := telem.TimeStampMax, telem.TimeStampMin
	for _, p := range u.stamps {
		first, last = min(first, p.First), max(last, p.Last)
	}
	users, _, err := e.Ckpt.Cache().Users(clock, parts, first, last, nil, false)
	return err != nil || len(users) > 0
}

// use adds the samples of p, a pointer of a key that the clock times. The pointers of a
// segment mostly follow each other, so it joins p to the last ones where they touch.
func (u *stampUse) use(p state.Pointer) {
	b := telem.AlignmentBounds{
		Lower: p.Alignment,
		Upper: p.Alignment.AddSamples(p.Samples),
	}
	if n := len(u.used); n > 0 && u.used[n-1].Upper == b.Lower {
		u.used[n-1].Upper = b.Upper
		return
	}
	u.used = append(u.used, b)
}

// unused returns the runs of the stamps that time no sample of another key, in time
// order. It sorts u.
func (u *stampUse) unused() []stampRun {
	slices.SortFunc(u.stamps, func(a, b state.Pointer) int {
		return cmp.Compare(a.Alignment, b.Alignment)
	})
	slices.SortFunc(u.used, func(a, b telem.AlignmentBounds) int {
		return cmp.Compare(a.Lower, b.Lower)
	})
	var (
		runs []stampRun
		used = u.used
	)
	for _, p := range u.stamps {
		at, end := p.Alignment, p.Alignment.AddSamples(p.Samples)
		add := func(to telem.Alignment) {
			if at < to {
				runs = append(runs, stampRun{
					alignment: at, samples: uint32(to - at), first: p.First,
				})
			}
		}
		for len(used) > 0 && used[0].Lower < end {
			add(used[0].Lower)
			at = max(at, used[0].Upper)
			if used[0].Upper > end {
				break
			}
			used = used[1:]
		}
		add(end)
	}
	slices.SortStableFunc(runs, func(a, b stampRun) int {
		return cmp.Compare(a.first, b.first)
	})
	return runs
}

// stampCopy writes stamps of clock to the key to.
type stampCopy struct {
	e         *store.Engine
	w         *write.Writer
	clock, to channel.Key
	// after is the last stamp that an earlier copy wrote, and the least time with none.
	after telem.TimeStamp
	// held are the newest stamps read, sorted, which no write holds yet. Stamps of an
	// older release can fall back, so the stamps of the next read can go before them.
	held []telem.TimeStamp
	// last is the last stamp written, and written the number of them.
	last    telem.TimeStamp
	written int64
}

// copy writes the stamps of runs.
func (c *stampCopy) copy(ctx context.Context, runs []stampRun) error {
	for _, r := range runs {
		for r.samples > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			s, err := read.StampSeries(
				c.e,
				c.clock,
				r.alignment,
				min(r.samples, copyStamps),
				r.first,
			)
			if err != nil {
				return channel.Wrap(c.clock, err)
			}
			// The check pass can cut a stamp that falls back after the records were
			// read, and s then ends before it.
			n := max(uint32(s.Len()), 1)
			for i := range int(s.Len()) {
				// A block that a crash left unwritten reads as zeros.
				t := s.ValueAt[telem.TimeStamp](i)
				if t > c.after && (t != 0 || r.first == 0) {
					c.held = append(c.held, t)
				}
			}
			r.alignment, r.samples = r.alignment.AddSamples(n), r.samples-n
			if err = c.write(ctx, copyStamps); err != nil {
				return err
			}
		}
	}
	return c.write(ctx, 0)
}

// write writes the held stamps except the newest keep ones.
func (c *stampCopy) write(ctx context.Context, keep int) error {
	slices.Sort(c.held)
	c.held = slices.Compact(c.held)
	n := len(c.held) - keep
	if n <= 0 {
		return nil
	}
	stamps := c.held[:n]
	if c.written > 0 {
		late, repeats := slices.BinarySearch(stamps, c.last)
		if stamps = stamps[late:]; repeats {
			stamps = stamps[1:]
		}
		if late > 0 {
			c.e.ErrorHandler(channel.Wrap(c.clock, errors.Newf(
				"left %d stamps that fall back too far out of the copy to channel %d",
				late,
				c.to,
			)))
		}
	}
	if len(stamps) > 0 {
		fr := telem.UnaryFrame(c.to, telem.NewSeries(stamps))
		if _, _, err := c.w.Write(ctx, fr, nil); err != nil {
			return err
		}
		if _, _, err := c.w.Commit(ctx, nil); err != nil {
			return err
		}
		c.last = stamps[len(stamps)-1]
		c.written += int64(len(stamps))
	}
	c.held = slices.Delete(c.held, 0, n)
	return nil
}
