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
	"bytes"
	"cmp"
	"context"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// jobBlocks is the most blocks that one job of the check pass reads.
const jobBlocks = 16

const (
	// staleCheck is the log of a check that a change of its segment dropped.
	staleCheck = "dropped the check of a segment that changed during its pass"
	// failedRead is the log of a segment whose block reads never agree.
	failedRead = "segment failed its block reads and stays unchecked"
	// unreadPart is the log of a segment whose part the check pass cannot read.
	unreadPart = "segment in a part that cannot be read stays unchecked until the " +
		"next open"
	// riseCut is the log of the cuts of the rise check in one clock.
	riseCut = "cut the samples of a converted segment whose stamps do not rise"
)

// checker gives each unchecked version 0 segment its check file and turns its checks
// on, newest last stamp first. Each job of a segment runs on the executor: it reads at
// most jobBlocks blocks of the old data file, each two or three times, and counts every
// read in the limiter of the background reads. In a segment of a clock, it also cuts
// the samples of each pointer whose stamps lie outside the range of the pointer or do
// not rise, with the samples of each key that the stamps time. It warns once a round of
// the cuts of each clock.
type checker struct {
	e     *engine
	l     *alamos.Logger
	pacer *pacer
	// history receives the time range of each cut, for each key that lost samples.
	history func(context.Context, HistoryChange)
	// retry is the time from a round that a claim or a change cut short to the next
	// one.
	retry time.Duration
	// started is closed once the orphan pass is done, which would remove a check file
	// in progress.
	started  chan struct{}
	stop     chan struct{}
	exit     chan struct{}
	stopping sync.Once
	mu       struct {
		sync.Mutex
		// began is true once run starts, and closed once close runs, so close waits
		// only for a run that started.
		began, closed bool
	}
	// targets holds the targets of the next round, newest last stamp first.
	targets []target
	// reads holds the three reads of a block.
	reads [3][]byte
	// sg is the segment in progress.
	sg pass
	// cuts holds what the round in progress cut from each clock.
	cuts    map[ChannelKey]cuts
	step    func()
	stepped chan error
}

// pass is the check of one segment of key.
type pass struct {
	key  ChannelKey
	com  segment.Committed
	file io.ReaderAt
	// from is the first block that the check covers, and next the next one to read.
	from, next int64
	// read counts the bytes that the jobs read.
	read int64
	sums []uint32
	// rise is the rise check of a clock segment, or nil.
	rise *rise
}

// cuts is what a round cut from a clock: the number of samples of the clock, the range
// of the cuts, and the data channels that lost the samples at those stamps.
type cuts struct {
	samples int
	tr      telem.TimeRange
	timed   set.Set[ChannelKey]
}

// target is an unchecked version 0 segment of key, and its first and last stamps.
type target struct {
	key         ChannelKey
	seg         uint64
	first, last telem.TimeStamp
}

// targetOf returns the target of seg, a segment of key, and false when seg is no
// unchecked version 0 segment with a sample.
func targetOf(key ChannelKey, seg state.Segment) (target, bool) {
	if seg.Version != 0 || seg.Checked || seg.Pointers.Len() == 0 {
		return target{}, false
	}
	t := target{key: key, seg: seg.ID, first: telem.TimeStampMax}
	t.last = telem.TimeStampMin
	for _, p := range seg.Pointers.All() {
		t.first, t.last = min(t.first, p.First), max(t.last, p.Last)
	}
	return t, true
}

func newChecker(
	e *engine,
	l *alamos.Logger,
	limit *limiter,
	retry time.Duration,
	history func(context.Context, HistoryChange),
) *checker {
	c := &checker{
		e:       e,
		l:       l,
		history: history,
		retry:   retry,
		started: make(chan struct{}),
		stop:    make(chan struct{}),
		exit:    make(chan struct{}),
		stepped: make(chan error, 1),
	}
	for i := range c.reads {
		c.reads[i] = make([]byte, segment.BlockSize)
	}
	c.pacer = newPacer(e.clock, limit, c.stop)
	c.step = func() { c.stepped <- c.readBlocks() }
	return c
}

// start lets run check targets, once the orphan pass is done. targets can hold a target
// more than once.
func (c *checker) start(targets []target) {
	slices.SortFunc(targets, func(a, b target) int {
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.seg, b.seg))
	})
	targets = slices.CompactFunc(targets, func(a, b target) bool {
		return a.seg == b.seg
	})
	slices.SortStableFunc(targets, func(a, b target) int {
		return cmp.Compare(b.last, a.last)
	})
	c.targets = targets
	close(c.started)
}

// run checks the targets in rounds: once at the start, and again retry after a round
// that a claim or a change cut short. It returns nil after a round that cut none short
// or at close, and the error of ctx or of a failed state otherwise.
func (c *checker) run(ctx context.Context) error {
	c.mu.Lock()
	if c.mu.closed {
		c.mu.Unlock()
		return nil
	}
	c.mu.began = true
	c.mu.Unlock()
	defer close(c.exit)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stop:
		return nil
	case <-c.started:
	}
	for {
		again, err := c.round(ctx)
		if err == nil {
			c.l.Debug("finished a round of the check pass")
			if !again {
				return nil
			}
			err = c.pacer.wait(ctx, c.e.clock.Now().Add(c.retry))
		}
		if errors.Is(err, errStopped) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// close stops run, which drops a check in progress, and waits for it to return.
func (c *checker) close() {
	c.mu.Lock()
	c.mu.closed = true
	began := c.mu.began
	c.mu.Unlock()
	c.stopping.Do(func() { close(c.stop) })
	if began {
		<-c.exit
	}
}

// round checks each target of c, and reports whether a claim or a change cut one short.
// The next round checks only the targets that were cut short.
func (c *checker) round(ctx context.Context) (again bool, err error) {
	var next []target
	c.cuts = make(map[ChannelKey]cuts)
	// A round that ends early warns of what it cut too.
	defer c.warnCuts()
	for _, t := range c.targets {
		retry, err := c.check(ctx, t)
		if err != nil {
			return false, err
		}
		if retry {
			next = append(next, t)
		}
	}
	c.targets = next
	return len(next) > 0, nil
}

// check checks t, and logs a failure. It reports whether a claim or a change cut the
// check short, so that the next round tries t again. It returns only an error of ctx,
// of close, or of a failed state.
func (c *checker) check(ctx context.Context, t target) (retry bool, err error) {
	defer func() { c.sg = pass{} }()
	fields := []zap.Field{zap.Uint32("key", t.key), zap.Uint64("segment", t.seg)}
	seg, live, err := c.read(ctx, t)
	switch {
	case !live:
		return false, nil
	case ctx.Err() != nil:
		return false, ctx.Err()
	case errors.Is(err, errStopped):
		return false, err
	case errors.Is(err, state.ErrStale):
		c.l.Debug(staleCheck, append(fields, zap.Error(err))...)
		return false, nil
	case errors.Is(err, ErrPartReadFailed):
		// The orphan pass of a later open reads the part again.
		c.l.Warn(unreadPart, append(fields, zap.Error(err))...)
		return false, nil
	case errors.Is(err, place.ErrCorrupt):
		c.l.Error(failedRead, append(fields, zap.Error(err))...)
		c.e.errorHandler(errors.Wrapf(
			err,
			"segment %d of channel %d failed its block reads and stays unchecked",
			t.seg,
			t.key,
		))
		return false, nil
	case err != nil:
		c.l.Warn("check of a segment failed", append(fields, zap.Error(err))...)
		return false, c.fatal(err)
	}
	if c.sg.rise != nil && len(c.sg.rise.bad()) > 0 {
		err = c.cut(ctx, t.key, c.sg.rise.bad())
	}
	if err == nil {
		err = c.logCheck(t.key, seg)
	}
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, claim.ErrHeld):
		c.l.Debug("a claim holds a cut of the check pass", fields...)
		return true, nil
	case errors.Is(err, state.ErrStale) || errors.Is(err, channel.ErrNotFound):
		c.l.Debug(staleCheck, append(fields, zap.Error(err))...)
		return true, nil
	}
	c.l.Warn("check of a segment failed", append(fields, zap.Error(err))...)
	return false, c.fatal(err)
}

// fatal returns err when the state failed, and nil otherwise.
func (c *checker) fatal(err error) error {
	if c.e.state.Err() != nil {
		return err
	}
	return nil
}

// read reads each block of t from the block of its first pointer, in jobs on the
// executor, and leaves the sums of the blocks and the rise check in c.sg. It keeps the
// file of t until the last block, and no longer. It returns the segment of t, and false
// when neither the state nor a part holds it. With an error, it returns no segment and
// true. It returns an error that wraps place.ErrCorrupt when no two reads of a block
// agree, one that wraps state.ErrStale when a Drop takes the key of t before the last
// block, and one that wraps ErrPartReadFailed when it cannot read a part that can hold
// t.
func (c *checker) read(ctx context.Context, t target) (state.Segment, bool, error) {
	count := c.e.register()
	defer c.e.unregister(count)
	segs, found, err := c.e.reaching(t.key, t.first, t.last)
	if err != nil || !found {
		return state.Segment{}, err != nil, err
	}
	var seg state.Segment
	ok := false
	for _, s := range segs {
		if s.ID == t.seg {
			seg, ok = s, true
			break
		}
	}
	if !ok {
		return seg, false, nil
	}
	from := int64(seg.Pointers.At(0).Offset) / segment.BlockSize
	c.sg = pass{key: t.key, com: c.e.committed(t.key, seg), from: from, next: from}
	if seg.Clock == t.key {
		c.sg.rise = &rise{
			ptrs: seg.Pointers,
			next: func(from telem.TimeStamp) (telem.TimeStamp, bool, error) {
				ref, ok, err := c.e.nextPointer(t.key, from)
				return ref.Pointer.First, ok, err
			},
		}
	}
	hs := c.e.readHandles(t.key, seg.ID, seg.File)
	h := hs.take(c.e.budget, c.e.dataFS(seg.File))
	defer hs.give(h)
	file, err := h.Hold()
	if err != nil {
		return state.Segment{}, true, err
	}
	defer h.Release()
	c.sg.file = file
	for c.sg.next*segment.BlockSize < c.sg.com.Length && err == nil {
		read := c.sg.read
		c.e.exec(c.step)
		err = <-c.stepped
		// The reads of a job that fails count too, so a bad disk is not read faster.
		if paceErr := c.pacer.pace(ctx, c.sg.read-read); paceErr != nil {
			err = paceErr
		}
	}
	if err != nil {
		return state.Segment{}, true, err
	}
	return seg, true, nil
}

// reaching returns the segments of key that no part holds, and the live records of the
// parts of key whose pointers reach the stamps from first to last, in rising order of
// identity. It returns false when the state holds no key. Call it between a register
// and its unregister, which keep the parts that it reads and the files of its segments.
// It returns the errors of checkpoint.Cache.Reaching.
func (e *engine) reaching(
	key ChannelKey,
	first, last telem.TimeStamp,
) ([]state.Segment, bool, error) {
	chs := []*state.Channel{nil}
	e.state.Load([]uint32{key}, chs)
	ch := chs[0]
	if ch == nil {
		return nil, false, nil
	}
	parted := ch.Oldest != 0
	segs := make([]state.Segment, 0, ch.Len())
	for s := range ch.All() {
		if !parted || s.Part == 0 {
			segs = append(segs, *s)
		}
	}
	if !parted {
		return segs, true, nil
	}
	p := &state.Preload{}
	if _, err := e.ckpt.Cache().Reaching(p, ch, first, last, false); err != nil {
		return nil, false, err
	}
	segs = append(segs, p.Segments...)
	slices.SortFunc(
		segs,
		func(a, b state.Segment) int { return cmp.Compare(a.ID, b.ID) },
	)
	return segs, true, nil
}

// usersOf returns the keys of snap other than clock whose segments, or live records in
// the parts of the last head over all time, name clock as their clock. Call it between
// a register and its unregister. It returns the errors of checkpoint.Cache.Users.
func (e *engine) usersOf(
	snap *state.Snapshot,
	clock ChannelKey,
) (set.Set[ChannelKey], error) {
	users := clockUsers(snap)[clock]
	if users == nil {
		users = set.New[ChannelKey]()
	}
	records, _, err := e.ckpt.Cache().Users(
		clock,
		e.state.Parts(),
		telem.TimeStampMin,
		telem.TimeStampMax,
		nil,
		false,
	)
	if err != nil {
		return nil, err
	}
	for _, u := range records {
		i, ok := slices.BinarySearchFunc(
			snap.Channels,
			u.Key,
			func(ch *state.Channel, key ChannelKey) int {
				return cmp.Compare(ch.Key, key)
			},
		)
		if !ok {
			continue
		}
		ch, part := snap.Channels[i], u.Segment.Part
		if ch.Oldest != 0 && ch.Oldest <= part && part <= ch.Newest &&
			!slices.ContainsFunc(ch.Kills, func(k state.Kill) bool {
				return k.Segment == u.Segment.ID
			}) {
			users.Add(u.Key)
		}
	}
	return users, nil
}

// readBlocks is one job of the segment in progress: it reads at most jobBlocks blocks
// from the next one, and adds the sum of each. It stops with an error that wraps
// state.ErrStale once a Drop takes the key of the segment.
func (c *checker) readBlocks() error {
	sg := &c.sg
	for end := sg.next + jobBlocks; sg.next < end; sg.next++ {
		off := sg.next * segment.BlockSize
		if off >= sg.com.Length {
			return nil
		}
		if c.e.dropping(sg.key) {
			return errors.Wrapf(state.ErrStale, "a Drop took key %d during the check "+
				"of segment %d", sg.key, sg.com.ID)
		}
		block, err := c.agree(off, int(min(segment.BlockSize, sg.com.Length-off)))
		if err != nil {
			return err
		}
		sg.sums = append(sg.sums, sg.com.BlockSum(sg.next, block))
		if sg.rise != nil {
			if err = sg.rise.feed(block, off); err != nil {
				return err
			}
		}
	}
	return nil
}

// agree reads the size bytes at stream offset off of the segment in progress two times,
// and a third time when they differ, and returns the bytes that two reads agree on. It
// returns an error that wraps place.ErrCorrupt when no two of them agree.
func (c *checker) agree(off int64, size int) ([]byte, error) {
	sg := &c.sg
	read := func(i int) ([]byte, error) {
		p := c.reads[i][:size]
		n, err := sg.file.ReadAt(p, sg.com.FileOffset(off))
		sg.read += int64(n)
		if n < size {
			return nil, sg.com.ReadError(err, off)
		}
		return p, nil
	}
	a, err := read(0)
	if err != nil {
		return nil, err
	}
	b, err := read(1)
	switch {
	case err != nil:
		return nil, err
	case bytes.Equal(a, b):
		return a, nil
	}
	third, err := read(2)
	switch {
	case err != nil:
		return nil, err
	case bytes.Equal(third, a):
		return a, nil
	case bytes.Equal(third, b):
		return b, nil
	}
	return nil, errors.Wrapf(place.ErrCorrupt, "no two of three reads of block %d of "+
		"segment %d of key %d agree", off/segment.BlockSize, sg.com.ID, sg.key)
}

// cut cuts the samples of spans, the spans of a segment of clock, with the samples of
// each key that clock times there. It reports each cut to history, and adds it to the
// cuts of the round. It returns an error that wraps claim.ErrHeld when a claim reaches
// the range of the pointer of a span, one that wraps channel.ErrNotFound when a Drop
// took one of the keys, and one that wraps state.ErrStale when a writer of clock
// committed in the time that a cut raises since the read. Then some of the spans can
// already be cut, and the next check of the segment finds the others. It cuts the last
// span first. Then each pointer after a span starts at a kept stamp when the span goes,
// so the range of the span reaches none of them.
func (c *checker) cut(ctx context.Context, clock ChannelKey, spans []badSpan) error {
	slices.SortFunc(spans, func(a, b badSpan) int {
		aFrom, _ := a.alignments()
		bFrom, _ := b.alignments()
		return cmp.Compare(aFrom, bFrom)
	})
	for len(spans) > 0 {
		timed, n, err := c.cutEntry(clock, spans)
		if err != nil {
			return err
		}
		var entry []badSpan
		spans, entry = spans[:len(spans)-n], spans[len(spans)-n:]
		samples, tr := 0, entry[0].timeRange()
		for _, b := range entry {
			samples += int(b.n)
			tr = tr.Union(b.timeRange())
		}
		for _, key := range append(timed, clock) {
			c.history(ctx, HistoryChange{Key: key, TimeRange: tr})
		}
		done, ok := c.cuts[clock]
		if !ok {
			done = cuts{tr: tr, timed: set.New[ChannelKey]()}
		}
		done.samples += samples
		done.tr = done.tr.Union(tr)
		done.timed.Add(timed...)
		c.cuts[clock] = done
	}
	return nil
}

// warnCuts warns of what the round cut, in one line for each clock.
func (c *checker) warnCuts() {
	for _, clock := range slices.Sorted(maps.Keys(c.cuts)) {
		done := c.cuts[clock]
		c.l.Warn(
			riseCut,
			zap.Uint32("key", clock),
			zap.Int("data_channels", len(done.timed)),
			zap.Int("samples", done.samples),
			zap.Stringer("range", done.tr),
		)
	}
}

// cutEntry cuts the samples of the last of spans, as many as fit in one log entry and
// whose Tombstones fall in each key, and returns the keys that clock times where it cut
// a sample, and the number of spans that it cut. The cuts are by position, since the
// stamps there do not rise. A span inside its pointer splits it around the span, and
// one that reaches the end of its pointer cuts it there. The timed keys go first, since
// the state refuses a cut of a range of clock that a key still uses.
func (c *checker) cutEntry(
	clock ChannelKey,
	spans []badSpan,
) (timed []ChannelKey, _ int, _ error) {
	drops := c.e.state.Drops()
	snap, err := c.e.state.Snapshot()
	if err != nil {
		return nil, 0, err
	}
	// The registered count keeps each part and segment that the cuts read until they
	// end.
	count := c.e.register()
	defer c.e.unregister(count)
	users, err := c.e.usersOf(snap, clock)
	if err != nil {
		return nil, 0, err
	}
	keys := append(slices.Sorted(maps.Keys(users)), clock)
	n := min(len(spans), max(1, log.Tombstones(c.e.entryLimit)/len(keys)))
	spans = spans[len(spans)-n:]
	// A cut can raise the last stamp of a pointer of a timed key up to the last stamp
	// of the pointer of its span, and the last stamp of a pointer up to the last stamp
	// that it keeps before the span, so the claim covers both.
	start, end := telem.TimeStampMax, telem.TimeStampMin
	for _, b := range spans {
		start, end = min(start, b.p.First), max(end, b.p.Last+1)
		if b.i > 0 {
			end = max(end, b.prev+1)
		}
	}
	d, err := c.e.state.BeginCuts(keys, drops, start, end)
	if err != nil {
		return nil, 0, err
	}
	// A channel Delete of a key that d claims waits for d to end.
	defer c.e.askDelete()
	rd := c.e.segmentReader()
	defer c.e.giveSegmentReader(rd)
	var buf []byte
	ofs := make([][]*log.Tombstone, len(keys))
	for i, key := range keys {
		if ofs[i], err = c.tombstones(
			rd,
			&buf,
			key,
			spans,
			start.Range(end),
		); err != nil {
			return nil, 0, errors.Join(err, d.Release())
		}
	}
	// The state checks the ranges of the Tombstones of a key in an entry against the
	// last stamps that it stores. A cut that keeps stamps above the last stamp of a
	// pointer can break their fall, so the entry takes only the last spans whose
	// Tombstones fall, and the next entry meets the pointers that this one leaves.
	for _, of := range ofs {
		n = min(n, falling(of))
	}
	timed, ts := lastTombstones(keys, clock, ofs, n)
	if err = d.Log(ts); err != nil {
		return nil, 0, err
	}
	return timed, n, nil
}

// lastTombstones returns the Tombstones of the last n spans of each of keys from ofs,
// last span first, and the keys other than clock that they cut.
func lastTombstones(
	keys []ChannelKey,
	clock ChannelKey,
	ofs [][]*log.Tombstone,
	n int,
) (timed []ChannelKey, ts []*log.Tombstone) {
	ts = make([]*log.Tombstone, 0, len(keys)*n)
	for i, of := range ofs {
		of = slices.DeleteFunc(
			slices.Clone(of[len(of)-n:]),
			func(t *log.Tombstone) bool { return t == nil },
		)
		slices.Reverse(of)
		if keys[i] != clock && len(of) > 0 {
			timed = append(timed, keys[i])
		}
		ts = append(ts, of...)
	}
	return timed, ts
}

// falling returns how many of the last spans of an entry can cut a key in it, from of,
// the Tombstone of the key for each span, or nil.
func falling(of []*log.Tombstone) int {
	var order []*log.Tombstone
	var at []int
	for i, t := range slices.Backward(of) {
		if t != nil {
			order, at = append(order, t), append(at, i)
		}
	}
	if m := state.Falling(order); m < len(order) {
		return len(of) - 1 - at[m]
	}
	return len(of)
}

// tombstones returns, for each of spans, the Tombstone of key that cuts its samples at
// the alignments of the span by position, or nil where key holds no sample. tr holds
// the stamps of the pointers of spans, and the records of key that reach it, in the
// state or in parts, hold its samples there. It reads through rd, with *buf as scratch
// space for a variable-density key.
func (c *checker) tombstones(
	rd *segment.Reader,
	buf *[]byte,
	key ChannelKey,
	spans []badSpan,
	tr telem.TimeRange,
) ([]*log.Tombstone, error) {
	segs, found, err := c.e.reaching(key, tr.Start, tr.End-1)
	if err != nil {
		return nil, channel.Wrap(key, err)
	}
	if !found {
		return nil, nil
	}
	ts := make([]*log.Tombstone, len(spans))
	for _, seg := range segs {
		for _, p := range seg.Pointers.All() {
			if err := c.cutPointer(rd, buf, key, seg, p, spans, ts); err != nil {
				return nil, channel.Wrap(key, err)
			}
		}
	}
	for i, t := range ts {
		if t != nil {
			bound(t, segs, spans[i])
		}
	}
	return ts, nil
}

// bound ends t, the Tombstone of b in segs, at the first stamp of each pointer of segs
// that starts after t and holds no sample of b, so that t takes out only the samples of
// b. A commit at a stamp that falls gives a key a pointer ahead of its earlier samples
// in time.
func bound(t *log.Tombstone, segs []state.Segment, b badSpan) {
	from, to := b.alignments()
	for _, seg := range segs {
		for _, q := range seg.Pointers.All() {
			if q.Alignment < to && from < q.Alignment.AddSamples(q.Samples) {
				continue
			}
			if first := int64(q.First); first > t.Start {
				t.End = min(t.End, first)
			}
		}
	}
}

// cutPointer adds to ts, the Tombstones of key for each of spans, the cuts of pointer p
// of seg, a segment of key. A span that no pointer reached so far has none in ts.
func (c *checker) cutPointer(
	rd *segment.Reader,
	buf *[]byte,
	key ChannelKey,
	seg state.Segment,
	p state.Pointer,
	spans []badSpan,
	ts []*log.Tombstone,
) error {
	end := p.Alignment.AddSamples(p.Samples)
	i := sort.Search(len(spans), func(i int) bool {
		_, to := spans[i].alignments()
		return to > p.Alignment
	})
	for ; i < len(spans); i++ {
		b := spans[i]
		from, to := b.alignments()
		if from >= end {
			return nil
		}
		if ts[i] == nil {
			tr := b.timeRange()
			ts[i] = &log.Tombstone{Key: key, Start: int64(tr.Start), End: int64(tr.End)}
		}
		t, split := ts[i], b.split() && to < end
		// The state finds the pointers of the range by their stamps. The last stamp of
		// p can lie below the range when p ends inside a span, and the first one when p
		// starts inside b. Each pointer before p ends below both, outside the wider
		// range. Every span takes the last stamp that the state stores for p, so that
		// the starts fall.
		t.Start = min(t.Start, int64(p.Last))
		if p.Alignment >= from {
			t.Start = min(t.Start, int64(p.First))
		}
		var err error
		if b.i > 0 && p.Alignment < from {
			if t.Left, err = c.cutAt(rd, buf, key, seg, p, from, b.prev); err != nil {
				return err
			}
		}
		if !split {
			return nil
		}
		if t.Right, err = c.cutAt(rd, buf, key, seg, p, to, b.next); err != nil {
			return err
		}
		// The next cut counts its samples from this one.
		p.Alignment, p.Samples = to, uint32(end-to)
		p.Offset, p.Length = t.Right.Offset, p.Offset+p.Length-t.Right.Offset
	}
	return nil
}

// cutAt returns the cut of pointer p of seg, a segment of key, at the sample at
// alignment at, which p holds after its first sample. stamp is the last kept stamp
// before a left cut, or the stamp of the sample at a right cut.
func (c *checker) cutAt(
	rd *segment.Reader,
	buf *[]byte,
	key ChannelKey,
	seg state.Segment,
	p state.Pointer,
	at telem.Alignment,
	stamp telem.TimeStamp,
) (*log.Cut, error) {
	k := at.SampleIndex() - p.Alignment.SampleIndex()
	dt := telem.DataTypeCode(seg.DataType).DataType()
	var offset uint32
	if dt.IsVariable() {
		if *buf == nil {
			*buf = make([]byte, segment.BlockSize)
		}
		edge := &state.Edge{Segment: seg, Pointer: p}
		var err error
		if offset, err = c.e.variableOffset(rd, *buf, key, edge, int(k)); err != nil {
			return nil, err
		}
	} else {
		offset = p.Offset + uint32(dt.Density().Size(int64(k)))
	}
	return &log.Cut{
		Segment:   seg.ID,
		Offset:    offset,
		Alignment: uint64(at),
		Stamp:     int64(stamp),
	}, nil
}

// logCheck writes the check file of seg, a segment of key, with the sums of the segment
// in progress, makes it durable, and then logs the Check of seg. It removes the file
// when the state refuses the Check as stale. After any other error, the log can hold
// the Check, so the file stays for the orphan pass of the next open. It returns an
// error that wraps state.ErrStale when a Drop took key.
func (c *checker) logCheck(key ChannelKey, seg state.Segment) error {
	name := checkName(key, seg.ID)
	b := c.sg.com.EncodeChecks(c.sg.from, c.sg.sums)
	if err := c.writeChecks(key, name, b); err != nil {
		return err
	}
	last := telem.TimeStampMin
	for _, p := range seg.Pointers.All() {
		last = max(last, p.Last)
	}
	err := c.e.state.Check(&log.Check{Segment: seg.ID, Key: key, At: int64(last)})
	if errors.Is(err, state.ErrStale) {
		if rmErr := c.e.fs.Remove(name); rmErr != nil &&
			!errors.Is(rmErr, os.ErrNotExist) {
			c.l.Error(
				"removal of a dropped check file failed",
				zap.String("file", name),
				zap.Error(rmErr),
			)
		}
	}
	return err
}

// writeChecks writes b to the check file name of key, then syncs the file and the
// directory of key. It never makes the directory of key. It returns an error that wraps
// state.ErrStale when a Drop took key.
func (c *checker) writeChecks(key ChannelKey, name string, b []byte) error {
	if err := c.createChecks(key, name, b); err != nil {
		return err
	}
	err := c.e.fs.SyncDir(keyToDirName(key))
	if errors.Is(err, os.ErrNotExist) {
		return errors.Wrapf(state.ErrStale, "a Drop took key %d during the sync of "+
			"%s: %v", key, name, err)
	}
	return err
}

// createChecks writes b to the check file name of key, and syncs and closes it, under
// the lock that a Drop takes to mark key. A Drop then never removes the directory of
// key while the file is open or not yet made. It writes nothing once a Drop took key.
func (c *checker) createChecks(key ChannelKey, name string, b []byte) error {
	c.e.cover.marking.Lock()
	defer c.e.cover.marking.Unlock()
	if c.e.dropping(key) {
		return errors.Wrapf(state.ErrStale, "a Drop took key %d before the write of %s",
			key, name)
	}
	f, err := c.e.fs.Open(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if errors.Is(err, os.ErrNotExist) {
		return errors.Wrapf(state.ErrStale, "a Drop took key %d before the write of "+
			"%s: %v", key, name, err)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// badSpan is the span of n samples of pointer p of a clock from sample i whose stamps
// lie outside the range of p or are not above prev, the last kept stamp before the
// span. next is the first kept stamp after the span, when the span ends inside p.
type badSpan struct {
	p          state.Pointer
	i, n       uint32
	prev, next telem.TimeStamp
}

// split reports whether the pointer of b keeps samples after b.
func (b badSpan) split() bool { return b.i+b.n < b.p.Samples }

// alignments returns the alignment of the first sample of b, and that of the sample
// after its last one.
func (b badSpan) alignments() (from, to telem.Alignment) {
	return b.p.Alignment.AddSamples(b.i), b.p.Alignment.AddSamples(b.i + b.n)
}

// timeRange returns the range of time, never empty, that a cut of b takes out.
func (b badSpan) timeRange() telem.TimeRange {
	tr := telem.TimeRange{Start: b.p.First, End: b.p.Last + 1}
	if b.split() {
		tr.End = b.next
	}
	if b.i > 0 {
		// The cut keeps the samples stamped prev by position, so the range starts at
		// prev only when no stamp lies between prev and its end.
		tr.Start = min(b.prev+1, tr.End-1)
	}
	tr.End = max(tr.End, tr.Start+1)
	return tr
}
