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
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/cesium/internal/write"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const AutoSpan = unary.AutoSpan

var ErrIteratorClosed = resource.NewClosedError("cesium.iterator")

// IteratorConfig is the configuration of an Iterator.
type IteratorConfig struct {
	// Channels are the channels that the iterator reads.
	Channels []channel.Key
	// Bounds is the time range that the iterator reads. Its start is inclusive, and its
	// end is exclusive.
	Bounds telem.TimeRange
	// AutoChunkSize is the most samples of each channel that a Next or Prev of AutoSpan
	// reads. A read of many channels reads fewer, as WithChunkSize describes. It must
	// not be negative.
	AutoChunkSize int64
	// Reduction reduces the samples of each channel the iterator reads. A stride keeps
	// the samples whose alignment is a multiple of its factor and never reads the rest.
	// A stride above 1 fails at stored video, whose frames need the ones before them.
	// A limit reduces each channel in Bounds to about PointLimit points. Either way,
	// every channel on one index keeps the same alignments.
	Reduction telem.Reduction
	// Timed are the channels whose stamps each frame also holds: for each series of a
	// timed channel, a series of its clock with the same alignment bounds and multiple,
	// under the key of the clock. A frame holds stamps once when a series of stamps
	// that it holds covers them. A clock in Channels adds no stamps, since the read
	// gives each of its samples itself, maybe in another frame than the samples that it
	// times. A reduced point takes the stamp of the samples of the clock in its group
	// within the bounds, cut at the last seek, so the points of a group take the same
	// stamp in every channel. Each timed channel must be a channel of Channels.
	Timed []channel.Key
}

// Iterator reads the channels of a DB in time order. It is not safe for concurrent use.
// Each seek, Next, Prev, and SetBounds reads the newest state of the DB, so a write or
// a delete between two calls shows at the second, and an idle iterator keeps no file
// that a delete or a compaction frees. On the pointer log, a channel with no sample in
// the bounds can read nothing until the first seek or SetBounds after a commit of it. A
// Delete of a channel that the read opened with a sample, or took later, makes each
// later seek, Next, Prev, and chunk read fail with ErrChannelNotFound until Close, also
// when a create makes the key again.
type Iterator struct {
	internal []*unary.Iterator
	// cache is shared by every iterator in internal, so channels on one index resolve
	// each index lookup once. It is reset before each seek, Next, Prev, and chunk,
	// because writes can change the index between them.
	cache *index.Cache
	// stamps is shared by every iterator in internal, so timed channels on one clock
	// read the stamps of each segment once. It is nil when no channel is timed. Only a
	// Next or a Prev reads it, so each of their steps resets it, and a seek does not.
	stamps *unary.StampCache
	// requested holds the channels of a read with a timed channel.
	requested set.Set[ChannelKey]
	// view holds the channels and the clocks of a read. The channel of iterator n of
	// internal is key n of view. Each step loads view again with the reset of cache.
	view *read.LogView
	// limited is true when the read has a limit reduction. A limited read is never
	// chunked, because a chunk edge would cut its groups.
	limited   bool
	chunkSize int64
	// chunkBytes is the most bytes of samples of variable types that a chunk holds, and
	// of samples of fixed types that a chunk of AutoSpan holds, summed over the
	// channels. A chunk of AutoSpan with both holds half of it of the fixed types.
	chunkBytes telem.Size
	frame      Frame
	ins        alamos.Instrumentation
	// guard catches a skip predicate of a writer that calls into the iterator.
	guard  *write.SkipGuard
	closed bool
	// err is the error of the last read. It stops the iterator until a seek or
	// SetBounds clears it.
	err error
	// db is the DB of the read. deletes is the count of channel deletes of db that the
	// last check saw.
	db      *DB
	deletes uint64
	// pending holds the channels of a read on the pointer log that held no sample at
	// the open or at the last take. late is the configuration that take opens them
	// with, bounds the bounds of the read, and timed the timed channels of the read.
	pending []ChannelKey
	// untaken is true from an open that left a key whose samples only parts hold to the
	// first take, so the first Next or Prev takes it too. taken holds the errors of the
	// parts of the last take.
	untaken bool
	taken   error
	late    unary.IteratorConfig
	bounds  telem.TimeRange
	timed   set.Set[ChannelKey]
	// gone is the error of the first channel of the read that a Delete took after the
	// open. It stops the iterator until Close, also when a create makes the key again.
	gone error
}

// Next reads all data occupying the next span of time, returning true if any channel
// read data. A channel whose read fails reads nothing more until a seek or SetBounds,
// and the iterator logs its error once. A failed index lookup stops the iterator until
// a seek or SetBounds, and Error and Close return its error. When the internal
// iterators have different views, each reads the next span of time from its own view.
// For example, if the iterator on channel 1 has view [00:01, 00:02) and the iterator on
// channel 2 has view [00:03, 00:04), Next(5) reads [00:02, 00:07) and [00:04, 00:09).
func (i *Iterator) Next(ctx context.Context, span telem.TimeSpan) bool {
	return i.move(ctx, span, false)
}

// Prev reads all data occupying the previous span of time, as Next does forward.
func (i *Iterator) Prev(ctx context.Context, span telem.TimeSpan) bool {
	return i.move(ctx, span, true)
}

// move reads span as Next or Prev do, and keeps the error of a failed read.
func (i *Iterator) move(ctx context.Context, span telem.TimeSpan, prev bool) bool {
	i.guard.Check()
	if i.err != nil {
		return false
	}
	if i.untaken {
		i.taken = i.take()
	}
	g, err := i.startCall()
	if err != nil {
		i.err = err
		return false
	}
	if g != nil {
		defer g.Exit()
	}
	defer i.park()
	ok, err := i.read(ctx, span, prev, i.collect)
	i.err = err
	return ok && err == nil
}

// NextChunks reads the next span of time as Next does, and hands the data to emit in
// chunks, in time order, instead of keeping it as Value. WithChunkSize and
// AutoChunkSize set the size of a chunk. It returns whether any channel moved, or false
// and the error of emit or of an index lookup. A failed lookup stops the iterator as in
// Next, and an error of emit does not. On the pointer log, shutdown can finish during
// emit. If shutdown prevents the first or a later chunk, NextChunks returns false and
// ErrDBClosed, and the iterator stops. A successful last emit completes the read.
func (i *Iterator) NextChunks(
	ctx context.Context,
	span telem.TimeSpan,
	emit func(Frame) error,
) (bool, error) {
	i.guard.Check()
	return i.chunks(ctx, span, false, emit)
}

// PrevChunks reads the previous span of time as Prev does, and hands the data to emit
// as NextChunks does.
func (i *Iterator) PrevChunks(
	ctx context.Context,
	span telem.TimeSpan,
	emit func(Frame) error,
) (bool, error) {
	i.guard.Check()
	return i.chunks(ctx, span, true, emit)
}

// One admission covers all keys, from the first lookup to the last segment release.
func (i *Iterator) enterRead() (*store.AppendGate, error) {
	if i.closed {
		return nil, ErrIteratorClosed
	}
	if len(i.internal)+len(i.pending) == 0 {
		return nil, nil
	}
	g := i.view.Shared.E.Appends
	if !g.Enter() {
		return nil, ErrDBClosed
	}
	return g, nil
}

// startCall starts a public seek, Next, Prev, or chunk read as enterRead does, after it
// checks that no Delete took a channel of the read. load checks again after the first
// load of the call. A Delete after that takes effect at the next call.
func (i *Iterator) startCall() (*store.AppendGate, error) {
	if !i.closed && i.gone == nil {
		i.checkChannels()
	}
	if i.gone != nil && !i.closed {
		return nil, i.gone
	}
	return i.enterRead()
}

// checkChannels sets gone when a Delete took a channel of the read since its open. The
// key gets new Reads at its next segment, which the read does not read.
func (i *Iterator) checkChannels() {
	deletes := i.db.engine.Keys.Deletes.Load()
	if deletes == i.deletes {
		return
	}
	i.db.engine.Keys.RLock()
	defer i.db.engine.Keys.RUnlock()
	i.deletes = deletes
	for _, u := range i.internal {
		if i.db.reads.Held(u.Channel.Key) != u.Reads() {
			i.gone = channel.Wrap(u.Channel.Key, channel.ErrNotFound)
			return
		}
	}
}

// load loads the state for a call that startCall started, and checks the channels
// again. A Delete between the first check and this load leaves its channel out of the
// load, and the read would end early with no error. Later loads of the call keep each
// channel that this one holds.
func (i *Iterator) load() error {
	i.view.Load()
	i.checkChannels()
	return i.gone
}

// chunks reads span as NextChunks or PrevChunks do, and keeps the error of a failed
// read as move does. An error of emit is not one.
func (i *Iterator) chunks(
	ctx context.Context,
	span telem.TimeSpan,
	prev bool,
	emit func(Frame) error,
) (bool, error) {
	if i.err != nil {
		return false, i.Error()
	}
	if i.untaken {
		i.taken = i.take()
	}
	g, err := i.startCall()
	if err != nil {
		i.err = err
		return false, err
	}
	defer func() {
		// emit can close the iterator, which gives the view back.
		if !i.closed {
			i.park()
		}
		if g != nil {
			g.Exit()
		}
	}()
	var emitErr error
	ok, err := i.read(ctx, span, prev, func(fr Frame, more bool) error {
		// The caller can wait for Run in emit.
		if g != nil {
			g.Exit()
			g = nil
		}
		if emitErr = emit(fr); emitErr != nil {
			return emitErr
		}
		if !more {
			return nil
		}
		var err error
		g, err = i.enterRead()
		return err
	})
	if emitErr == nil {
		i.err = err
	}
	return ok, err
}

// SeekFirst moves the iterator to the start of its bounds, returning true if any
// channel holds data there.
func (i *Iterator) SeekFirst(ctx context.Context) bool {
	i.guard.Check()
	return i.seek(func(u *unary.Iterator) bool { return u.SeekFirst(ctx) })
}

// SeekLast moves the iterator to the end of its bounds, returning true if any channel
// holds data there.
func (i *Iterator) SeekLast(ctx context.Context) bool {
	i.guard.Check()
	return i.seek(func(u *unary.Iterator) bool { return u.SeekLast(ctx) })
}

// SeekLE moves the iterator to the last sample at or before ts.
func (i *Iterator) SeekLE(ctx context.Context, ts telem.TimeStamp) bool {
	i.guard.Check()
	return i.seek(func(u *unary.Iterator) bool { return u.SeekLE(ctx, ts) })
}

// SeekGE moves the iterator to the first sample at or after ts.
func (i *Iterator) SeekGE(ctx context.Context, ts telem.TimeStamp) bool {
	i.guard.Check()
	return i.seek(func(u *unary.Iterator) bool { return u.SeekGE(ctx, ts) })
}

// Valid returns true if any channel's iterator points to data. It returns false once
// the iterator is closed.
func (i *Iterator) Valid() bool {
	if i.closed {
		return false
	}
	for _, u := range i.internal {
		if u.Valid() {
			return true
		}
	}
	return false
}

// Error returns the error of the last read, or else the ErrChannelNotFound of a
// deleted channel, or else the errors of the parts of channels that the last seek or
// SetBounds could not read, or else the first error of a channel's iterator. On the
// pointer log, if shutdown refuses a seek, Next or Prev, the call returns false and
// Error and Close report ErrDBClosed. NextChunks and PrevChunks also return that error.
// After Close, Error returns ErrIteratorClosed.
func (i *Iterator) Error() error {
	if i.closed {
		return ErrIteratorClosed
	}
	if i.err != nil {
		return i.err
	}
	if i.gone != nil {
		return i.gone
	}
	if i.taken != nil {
		return i.taken
	}
	for _, u := range i.internal {
		if err := u.Error(); err != nil {
			return err
		}
	}
	return nil
}

// SetBounds sets the iterator's bounds and empties its frame, so Valid returns false
// until a Next or Prev reads data. Next and Prev read from the view, which SetBounds
// puts at the end of the bounds.
func (i *Iterator) SetBounds(bounds telem.TimeRange) {
	i.guard.Check()
	if i.closed {
		return
	}
	i.err = nil
	i.frame = Frame{}
	i.bounds = bounds
	i.taken = i.take()
	i.reset()
	for _, u := range i.internal {
		u.SetBounds(bounds)
	}
	i.park()
}

// Value returns the data that the last Next or Prev read.
func (i *Iterator) Value() Frame { return i.frame }

// Close closes the iterator and returns the error that stopped it, unless a seek or
// SetBounds has cleared that error since. The error of a deleted channel stays. Closing
// a closed iterator returns nil.
func (i *Iterator) Close() error {
	i.guard.Check()
	if i.closed {
		return nil
	}
	i.closed = true
	err := i.err
	if err == nil {
		err = i.gone
	}
	err = errors.Join(err, i.taken)
	for _, u := range i.internal {
		err = errors.Join(err, u.Close())
	}
	i.view.Free()
	i.view = nil
	return err
}

// reset starts a step of the read: it resets the cache and makes the view load again at
// its next seek, since writes can change the state between steps.
func (i *Iterator) reset() {
	i.cache.Reset()
	i.view.Reset()
}

// park ends a public call: the view releases what the call loaded, so the iterator
// holds no count between calls.
func (i *Iterator) park() { i.view.Park() }

// seek runs f on the iterator of each channel and returns true if f returned true for
// any of them, or false once the iterator is closed. It empties the frame, clears the
// error of the last read, and logs the error of each channel whose seek failed.
func (i *Iterator) seek(f func(*unary.Iterator) bool) (ok bool) {
	i.taken = nil
	g, err := i.startCall()
	i.err = err
	if err != nil {
		return false
	}
	if g != nil {
		defer g.Exit()
	}
	defer i.park()
	i.frame = Frame{}
	i.reset()
	if len(i.pending) > 0 {
		var (
			parts    = make(lateParts)
			takenErr error
		)
		i.view.LoadWith(func() (count uint64) {
			count, takenErr = i.takeLoaded(parts)
			return count
		})
		i.taken = errors.Join(parts.err(), takenErr)
	}
	if i.err = i.load(); i.err != nil {
		return false
	}
	for _, u := range i.internal {
		if f(u) {
			ok = true
		} else {
			i.report(u)
		}
	}
	return ok
}

// report logs the error of the iterator u of a channel. A read skips a channel whose
// iterator holds an error, so each error is logged once.
func (i *Iterator) report(u *unary.Iterator) {
	if err := u.Error(); err != nil {
		i.ins.L.Error(
			"read of a channel failed",
			zap.Stringer("channel", u.Channel),
			zap.Stringer("time_range", u.View()),
			zap.Error(err),
		)
	}
}

func (i *Iterator) collect(fr Frame, _ bool) error {
	i.frame = i.frame.Extend(fr)
	return nil
}

// read runs a Next, or a Prev when prev is true, and hands its data to emit. A limited
// read or a read of AutoSpan moves each channel's iterator once and emits one frame.
func (i *Iterator) read(
	ctx context.Context,
	span telem.TimeSpan,
	prev bool,
	emit func(Frame, bool) error,
) (bool, error) {
	i.frame = Frame{}
	i.reset()
	i.stamps.Reset()
	if err := i.load(); err != nil {
		return false, err
	}
	if !i.limited && span != AutoSpan {
		return i.readInChunks(ctx, span, prev, emit)
	}
	if span == AutoSpan {
		i.capAuto(ctx, prev)
	}
	var (
		fr     Frame
		stamps frameStamps
		ok     bool
	)
	for _, u := range i.internal {
		if u.Error() != nil {
			continue
		}
		var moved bool
		if prev {
			moved = u.Prev(ctx, span)
		} else {
			moved = u.Next(ctx, span)
		}
		if !moved {
			i.report(u)
			continue
		}
		ok = true
		fr = fr.Extend(u.Value())
		if i.stamps != nil {
			stamps.add(u.Time(), i.requested)
		}
	}
	if i.stamps != nil {
		fr = fr.Extend(stamps.frame)
	}
	if err := emitFrame(emit, fr, false); err != nil {
		return false, err
	}
	return ok, nil
}

// readInChunks runs a Next or Prev with a fixed span. It reads the range of each
// iterator forward in chunks that each hold at most chunkSize samples, and chunkBytes
// bytes of samples of variable types, summed over the channels, or more for a run of
// equal timestamps or one large sample. Each chunk holds every channel's data up to the
// end of the chunk.
func (i *Iterator) readInChunks(
	ctx context.Context,
	span telem.TimeSpan,
	prev bool,
	emit func(Frame, bool) error,
) (ok bool, err error) {
	var (
		ends, last = i.startChunks(ctx, span, prev)
		// probed holds the clocks that the end of the chunk was found on.
		probed = make(set.Set[channel.Key], len(i.internal))
	)
	for {
		i.reset()
		i.stamps.Reset()
		// The chunk ends on each clock that the channels have now.
		i.view.Load()
		clear(probed)
		var end telem.TimeStamp
		if end, err = i.chunkEnd(ctx, ends, last, probed); err != nil {
			return false, err
		}
		var (
			chunk  Frame
			stamps frameStamps
		)
		for j, u := range i.internal {
			stop := min(end, ends[j])
			if stop <= u.View().End {
				continue
			}
			if !u.Continue(ctx, stop) {
				if u.Error() != nil {
					i.report(u)
					ends[j] = 0
				}
				continue
			}
			ok = true
			chunk = chunk.Extend(u.Value())
			if i.stamps != nil {
				stamps.add(u.Time(), i.requested)
			}
		}
		if i.stamps != nil {
			chunk = chunk.Extend(stamps.frame)
		}
		if err = emitFrame(emit, chunk, end < last); err != nil {
			return false, err
		}
		if end >= last {
			return ok, nil
		}
	}
}

// chunkEnd returns the end of the next chunk, at most last, at which the chunk keeps to
// chunkSize and chunkBytes. ends holds the end of the range of each iterator, and
// probed the clocks that the call probes, none at the start.
func (i *Iterator) chunkEnd(
	ctx context.Context,
	ends []telem.TimeStamp,
	last telem.TimeStamp,
	probed set.Set[channel.Key],
) (telem.TimeStamp, error) {
	n, end := i.share(), last
	for j, u := range i.internal {
		if u.View().End >= ends[j] {
			continue
		}
		clockEnd, err := i.probe(ctx, j, n, probed)
		if err != nil {
			return 0, err
		}
		end = min(end, clockEnd)
	}
	return i.cutToBytes(ctx, ends, end), nil
}

// share returns the most stamps that a chunk takes on each clock, so that it holds at
// most chunkSize samples summed over the channels, a channel on several clocks
// included.
func (i *Iterator) share() int64 {
	return max(1, i.chunkSize/int64(max(1, i.view.CountClocks())))
}

// probe returns the earliest chunk end that holds the next n samples of the iterator j,
// over each clock of its channel that probed does not hold, and adds those clocks to
// probed. It returns telem.TimeStampMax when probed holds every clock of the channel.
func (i *Iterator) probe(
	ctx context.Context,
	j int,
	n int64,
	probed set.Set[channel.Key],
) (telem.TimeStamp, error) {
	u := i.internal[j]
	end := telem.TimeStampMax
	for _, clocks := range i.view.Chs[j].Names() {
		for _, clock := range clocks {
			if probed.Contains(clock) {
				continue
			}
			probed.Add(clock)
			chunkEnd, err := i.view.Of(clock).EndAfter(ctx, u.View().End, n)
			if err != nil {
				return 0, channel.Wrap(u.Channel.Key, err)
			}
			end = min(end, chunkEnd)
		}
	}
	return end, nil
}

// startChunks moves the iterator of each channel to the start of the range of a read
// of span, and returns the end of each range and the latest of them. A channel whose
// read failed has a zero end, so the chunks pass over it.
func (i *Iterator) startChunks(
	ctx context.Context,
	span telem.TimeSpan,
	prev bool,
) (ends []telem.TimeStamp, last telem.TimeStamp) {
	ends = make([]telem.TimeStamp, len(i.internal))
	for j, u := range i.internal {
		if u.Error() != nil {
			continue
		}
		tr := u.View().End.SpanRange(span)
		if prev {
			tr = u.View().Start.SpanRange(-span)
		}
		tr = tr.BoundBy(u.Bounds())
		u.MoveTo(ctx, tr.Start)
		if u.Error() != nil {
			i.report(u)
			continue
		}
		ends[j] = tr.End
		last = max(last, tr.End)
	}
	return ends, last
}

// frameStamps is the stamps that a read adds to one frame.
type frameStamps struct {
	frame   Frame
	byClock map[channel.Key]clockStamps
}

// clockStamps is the series of one clock in a frameStamps.
type clockStamps struct {
	series []telem.Series
	// next is the position after the last series that a search found. Channels on one
	// clock mostly hold the same pieces in the same order, so a search starts there.
	next int
	// upper is the highest upper alignment bound in series.
	upper telem.Alignment
}

// add adds each series of src that no series of the same clock covers. It leaves out
// each clock in requested, which are the channels of the read.
func (f *frameStamps) add(src Frame, requested set.Set[channel.Key]) {
	for clock, s := range src.Entries() {
		if requested.Contains(clock) {
			continue
		}
		held := f.byClock[clock]
		if !held.find(s) {
			held.series = append(held.series, s)
			held.upper = max(held.upper, s.AlignmentBounds().Upper)
			f.frame = f.frame.Append(clock, s)
		}
		if f.byClock == nil {
			f.byClock = make(map[channel.Key]clockStamps)
		}
		f.byClock[clock] = held
	}
}

// find reports whether a series of c covers s, and moves next after that series.
func (c *clockStamps) find(s telem.Series) bool {
	if s.AlignmentBounds().Upper > c.upper {
		return false
	}
	for i := range c.series {
		at := (c.next + i) % len(c.series)
		if covers(c.series[at], s) {
			c.next = at + 1
			return true
		}
	}
	return false
}

// covers reports whether held holds a sample at every alignment of s, at the same step.
func covers(held, s telem.Series) bool {
	h, bounds := held.AlignmentBounds(), s.AlignmentBounds()
	return held.Multiple() == s.Multiple() &&
		h.Lower <= bounds.Lower && h.Upper >= bounds.Upper &&
		uint32(bounds.Lower-h.Lower)%s.Multiple() == 0
}

// emitFrame hands fr to emit unless it holds no series.
func emitFrame(emit func(Frame, bool) error, fr Frame, more bool) error {
	if fr.Empty() {
		return nil
	}
	return emit(fr, more)
}
