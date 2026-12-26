// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// copyStamps is the most stamps that one write of CopyUnusedStamps holds.
const copyStamps = 1 << 16

// UnusedStamps returns, for each of clocks, how many of its stored stamps time no
// stored sample of another key. It counts the durable samples from their records alone,
// in one pass for all of clocks, and reads no sample. A stamp whose data a delete
// removed counts, and so does each stamp of a clock that no key uses. A part that it
// cannot read goes to the error handler, and each clock that the part can name stays
// out of the counts. While the recovery entry of Open is pending, it returns the cause.
// It returns ErrDBClosed after Close, and the error of ctx when ctx ends first.
func (db *DB) UnusedStamps(
	ctx context.Context,
	clocks []ChannelKey,
) (map[ChannelKey]int64, error) {
	db.guard.check()
	if err := db.waitForRange(ctx, telem.TimeRange{}); err != nil {
		return nil, err
	}
	uses, err := db.stampUses(clocks)
	if err != nil {
		return nil, err
	}
	counts := make(map[ChannelKey]int64, len(uses))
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

// CopyUnusedStamps writes each stamp of clock that UnusedStamps counts to the key to,
// in rising order, and returns how many it wrote. The samples of to are their own
// stamps. It writes a stamp that clock holds twice once, and none that a crash of an
// older release left unwritten, so the result can be below the count of UnusedStamps.
// The copy is durable when CopyUnusedStamps returns. With no such stamp, it writes
// nothing.
//
// After an error or a crash, to can hold the first part of the copy. The next call then
// goes on after the last stamp of to, so it writes no stamp twice. It returns an error
// that wraps ErrPartReadFailed when it cannot read a part that can name clock or to,
// one that wraps validate.ErrValidation when to holds samples that are not their own
// stamps, the cause while the recovery entry of Open is pending, ErrDBClosed after
// Close, and the error of ctx when ctx ends first. No writer or delete of clock, of a
// key that it times, or of to can run meanwhile.
func (db *DB) CopyUnusedStamps(
	ctx context.Context,
	clock, to ChannelKey,
) (int64, error) {
	db.guard.check()
	if err := db.waitForRange(ctx, telem.TimeRange{}); err != nil {
		return 0, err
	}
	uses, err := db.stampUses([]ChannelKey{clock, to})
	if err != nil {
		return 0, err
	}
	u, copied := uses[clock], uses[to]
	if u.unread {
		return 0, channel.Wrap(clock, errors.Wrap(
			ErrPartReadFailed, "failed to find the stamps that no channel uses",
		))
	}
	if copied.unread {
		return 0, channel.Wrap(to, errors.Wrap(
			ErrPartReadFailed, "failed to find the end of an earlier copy",
		))
	}
	if len(copied.stamps) == 0 && db.engine.state.Holds(to) {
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
	w, err := db.OpenWriter(ctx, WriterConfig{
		Clock:    to,
		Channels: []ChannelKey{to},
		Types:    map[ChannelKey]telem.DataType{to: telem.TimestampT},
	})
	if err != nil {
		return 0, err
	}
	c := stampCopy{db: db, w: w, clock: clock, to: to, after: telem.TimeStampMin}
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
func (db *DB) stampUses(clocks []ChannelKey) (map[ChannelKey]*stampUse, error) {
	uses := make(map[ChannelKey]*stampUse, len(clocks))
	for _, clock := range clocks {
		uses[clock] = &stampUse{}
	}
	var keys []ChannelKey
	db.engine.keys.RLock()
	for key := range db.engine.state.Keys() {
		if !db.engine.deleteRunning(key) {
			keys = append(keys, key)
		}
	}
	db.engine.keys.RUnlock()
	slices.Sort(keys)
	// The registered count keeps the parts that failed for mayUse.
	count := db.engine.register()
	defer db.engine.unregister(count)
	var failed []state.Part
	if err := db.engine.scanSegments(
		keys,
		func(key ChannelKey, seg state.Segment) {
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
				if i, ok := slices.BinarySearch(keys, clock); ok && mayHold(p, chs[i]) {
					u.unread = true
				}
			}
		},
	); err != nil {
		return nil, err
	}
	for clock, u := range uses {
		u.unread = u.unread || len(u.stamps) > 0 && db.engine.mayUse(failed, clock, u)
	}
	return uses, nil
}

// mayUse reports whether one of parts, which failed a read, can hold a record on clock
// of another key. The samples of such a record lie at the stamps of clock, which u
// holds.
func (e *engine) mayUse(parts []state.Part, clock ChannelKey, u *stampUse) bool {
	first, last := telem.TimeStampMax, telem.TimeStampMin
	for _, p := range u.stamps {
		first, last = min(first, p.First), max(last, p.Last)
	}
	users, _, err := e.ckpt.Cache().Users(clock, parts, first, last, nil, false)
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
	db        *DB
	w         *Writer
	clock, to ChannelKey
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
			s, err := c.db.engine.stampSeries(
				c.clock, r.alignment, min(r.samples, copyStamps), r.first,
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
			c.db.engine.errorHandler(channel.Wrap(c.clock, errors.Newf(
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
