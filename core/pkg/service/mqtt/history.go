// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

const (
	// historyDelay is how long a task waits for more historical values before it
	// writes the ones it has, so that a burst lands in one domain. A live value waits
	// as well: the claim of the live writer leaves a gap once it writes that value.
	historyDelay = 500 * time.Millisecond
	// historyPoll is how often a task checks on a write of historical values.
	historyPoll = 100 * time.Millisecond
	// historyFlushCount is the count of waiting values that ends historyDelay early.
	historyFlushCount = 1 << 16
	// historyLimit is the count of waiting values that a task holds in memory.
	historyLimit = 1 << 20
	// gapLimit is the count of gaps with no waiting values that a task remembers for
	// one tag. An older outage takes no more values.
	gapLimit = 64
)

// historyRetry covers a live writer that has not yet reached the value that moves its
// claim out of a gap. One write shares it across its fills, which bounds how long a
// blocked write holds up a stop of the task.
var historyRetry = breaker.Config{
	BaseInterval: 100 * time.Millisecond,
	Scale:        2,
	MaxRetries:   4,
}

// historicalValue is one value that an edge node stored while offline.
type historicalValue struct {
	data []byte
	// raw is the raw reading of the value. It is nil for a tag that does not save them.
	raw   []byte
	stamp telem.TimeStamp
}

// gap is time that a tag has no data for, and the historical values that wait to fill
// it. A gap ends at the first live value after it, and is open until that value.
type gap struct {
	values []historicalValue
	telem.TimeRange
}

func (g gap) open() bool { return g.End == telem.TimeStampMax }

// tagGaps holds the gaps of one tag in time order. Only the last one can be open.
type tagGaps struct {
	gaps []gap
	tag  readTag
}

func (t *tagGaps) open() *gap {
	if n := len(t.gaps); n > 0 && t.gaps[n-1].open() {
		return &t.gaps[n-1]
	}
	return nil
}

// split removes the values of gap i, and the time that a writer spans to store them.
// The time on each side stays open to later values.
func (t *tagGaps) split(i int) {
	g := &t.gaps[i]
	start := g.Start
	first := slices.MinFunc(g.values, compareStamps).stamp
	g.Start = slices.MaxFunc(g.values, compareStamps).stamp + 1
	g.values = nil
	if start < first {
		t.gaps = slices.Insert(t.gaps, i, gap{Start: start, End: first})
	}
}

// prune forgets the oldest gaps with no waiting values, down to gapLimit.
func (t *tagGaps) prune() {
	for len(t.gaps) > gapLimit {
		i := slices.IndexFunc(t.gaps, func(g gap) bool {
			return !g.open() && len(g.values) == 0
		})
		if i == -1 {
			return
		}
		t.gaps = slices.Delete(t.gaps, i, i+1)
	}
}

// fill is the values of one tag for one gap. A writer spans the time between its first
// and last values, so that one writer cannot fill two gaps.
type fill struct {
	values []historicalValue
	tag    readTag
}

// errHistoryDropped is the error of a write that the Factory ended before it started.
var errHistoryDropped = errors.New(
	"dropped historical values: the MQTT factory stopped before the write started",
)

// history writes the historical values of a read task. Each fill goes through its own
// writer in persist mode. One write runs at a time, on a loop of the Factory, so that a
// slow or failed write never holds back live values. One fill failing leaves the others
// to go on. Only the reader of the task calls history, and it must call close.
type history struct {
	framer *framer.Service
	loops  *loops
	// tags holds the gaps of each tag that stores data, by its time key.
	tags map[channel.Key]*tagGaps
	// writing is the write in progress. Nil when there is none.
	writing *loop
	// writeErr is the error of the last write. Only finish reads it, after writing
	// ends.
	writeErr error
	// flushAt is when the waiting values are next due to be written. Zero when none
	// are.
	flushAt time.Time
	subject control.Subject
	// units holds the unit that the task states for each channel.
	units map[channel.Key]string
	// unitKeys holds the key of the unit that each channel had at the start, for a
	// channel with no entry in units.
	unitKeys map[channel.Key]uint16
	// count is the count of waiting values.
	count int
}

// newHistory returns a history with an open gap for each tag that s stores. A tag with
// no time, or in a task that saves no data, has no time to fill.
func newHistory(s *readSource) *history {
	h := &history{
		framer:   s.framer,
		loops:    s.pool.loops,
		subject:  s.subject,
		units:    s.units,
		unitKeys: s.unitKeys,
		tags:     make(map[channel.Key]*tagGaps),
	}
	if len(s.stored) == 0 {
		return h
	}
	for _, tag := range s.tags {
		if key := tag.timeKey(); key != 0 {
			h.tags[key] = &tagGaps{tag: tag}
			h.end(key, s.lastStamp[key])
		}
	}
	return h
}

// end opens a gap after last, the last timestamp of the tag of timeKey. It returns
// false when the tag needs no end: it stores no data, or it already has an open gap.
func (h *history) end(timeKey channel.Key, last telem.TimeStamp) bool {
	t, ok := h.tags[timeKey]
	if !ok || t.open() != nil {
		return false
	}
	t.gaps = append(t.gaps, gap{Start: last + 1, End: telem.TimeStampMax})
	t.prune()
	return true
}

// live ends the open gap of the tag of timeKey, if it has one, at stamp, the timestamp
// of a live value. It returns an error for waiting values at or after stamp.
func (h *history) live(
	now time.Time,
	timeKey channel.Key,
	stamp telem.TimeStamp,
) error {
	t, ok := h.tags[timeKey]
	if !ok {
		return nil
	}
	g := t.open()
	if g == nil {
		return nil
	}
	g.End = stamp
	if len(g.values) == 0 {
		return nil
	}
	h.flushAt = now.Add(historyDelay)
	count := len(g.values)
	g.values = slices.DeleteFunc(g.values, func(v historicalValue) bool {
		return v.stamp >= stamp
	})
	if rejected := count - len(g.values); rejected > 0 {
		h.count -= rejected
		return errors.Newf(
			"rejected historical values of %s: their timestamps are not before the "+
				"first live value after the outage",
			t.tag,
		)
	}
	return nil
}

// add takes v, a historical value of tag. It returns an error for a value that fits no
// gap, which would write over stored data. A tag that stores no data drops the value.
func (h *history) add(
	now time.Time,
	tag readTag,
	v historicalValue,
) error {
	t, ok := h.tags[tag.timeKey()]
	if !ok {
		return nil
	}
	i := slices.IndexFunc(t.gaps, func(g gap) bool {
		return g.ContainsStamp(v.stamp)
	})
	if i == -1 {
		return errors.Newf(
			"rejected a historical value of %s: its timestamp is not inside an outage",
			tag,
		)
	}
	if h.count >= historyLimit {
		return errors.Newf(
			"rejected a historical value of %s: %d values already wait to be written",
			tag, h.count,
		)
	}
	t.gaps[i].values = append(t.gaps[i].values, v)
	h.count++
	if h.count >= historyFlushCount {
		h.flushAt = now
	} else {
		h.flushAt = now.Add(historyDelay)
	}
	return nil
}

// deadline returns the next time that tick has work to do.
func (h *history) deadline(now time.Time) (deadline time.Time, ok bool) {
	if h.writing != nil {
		return now.Add(historyPoll), true
	}
	return h.flushAt, !h.flushAt.IsZero()
}

// tick takes the result of a finished write, and starts the next one when values are
// due. It returns the error of the finished write.
func (h *history) tick(now time.Time) (err error) {
	if h.writing != nil {
		select {
		case <-h.writing.done:
			err = h.finish()
		default:
			return nil
		}
	}
	if h.flushAt.IsZero() || now.Before(h.flushAt) {
		return err
	}
	h.flushAt = time.Time{}
	if fills := h.take(false); len(fills) > 0 {
		h.start(fills)
	}
	return err
}

// close waits for the write in progress, then writes every waiting value. The caller
// must have closed the live writer: its claim then blocks no gap, open ones included.
func (h *history) close() error {
	var err error
	if h.writing != nil {
		err = h.finish()
	}
	if fills := h.take(true); len(fills) > 0 {
		h.start(fills)
		err = errors.Combine(err, h.finish())
	}
	return err
}

// start writes fills on a loop of the Factory, so that the end of the context of the
// task does not cut the write.
func (h *history) start(fills []fill) {
	h.writeErr = errHistoryDropped
	h.writing = newLoop(func(ctx context.Context, _ func()) {
		h.writeErr = h.write(ctx, fills)
	})
	h.loops.add(h.writing)
}

// finish waits for the write in progress, and returns its error.
func (h *history) finish() error {
	<-h.writing.done
	h.writing = nil
	return h.writeErr
}

// take removes the waiting values of every closed gap, and of open gaps too if all is
// true.
func (h *history) take(all bool) []fill {
	var fills []fill
	for _, t := range h.tags {
		for i := len(t.gaps) - 1; i >= 0; i-- {
			g := &t.gaps[i]
			if len(g.values) == 0 || (g.open() && !all) {
				continue
			}
			fills = append(fills, fill{tag: t.tag, values: g.values})
			h.count -= len(g.values)
			t.split(i)
		}
		t.prune()
	}
	return fills
}

func compareStamps(a, b historicalValue) int { return cmp.Compare(a.stamp, b.stamp) }

// write writes fills, and returns the first error. The status of a task holds one
// warning, so the first failure stands for all of them.
func (h *history) write(ctx context.Context, fills []fill) error {
	brk, err := breaker.NewBreaker(historyRetry)
	if err != nil {
		return err
	}
	for _, f := range fills {
		err = errors.Combine(err, h.writeFill(ctx, &brk, f))
	}
	return err
}

func (h *history) writeFill(
	ctx context.Context,
	brk *breaker.Breaker,
	f fill,
) error {
	slices.SortStableFunc(f.values, compareStamps)
	values := slices.CompactFunc(f.values, func(a, b historicalValue) bool {
		return a.stamp == b.stamp
	})
	var (
		stamps = telem.Series{DataType: telem.TimestampT}
		series = []telem.Series{{DataType: f.tag.dataType}}
	)
	if len(f.tag.timed()) > 1 {
		series = append(series, telem.Series{DataType: f.tag.raw.dataType})
	}
	for _, v := range values {
		stamps.Data = telem.ByteOrder.AppendUint64(stamps.Data, uint64(v.stamp))
		series[0].Data = append(series[0].Data, v.data...)
		if len(series) > 1 {
			series[1].Data = append(series[1].Data, v.raw...)
		}
	}
	for {
		err := h.persist(ctx, values[0].stamp, f.tag, stamps, series)
		if !errors.Is(err, control.ErrUnauthorized) || !brk.Wait(ctx) {
			return errors.Wrapf(err, "failed to write historical values of %s", f.tag)
		}
	}
}

// persist writes series, the samples of each timed channel of tag at stamps, which
// start at start, through a writer of its own.
func (h *history) persist(
	ctx context.Context,
	start telem.TimeStamp,
	tag readTag,
	stamps telem.Series,
	series []telem.Series,
) (err error) {
	keys := tag.timed()
	w, err := h.framer.OpenWriter(ctx, framer.WriterConfig{
		ControlSubject:    h.subject,
		Keys:              keys,
		Units:             lo.PickByKeys(h.units, keys),
		UnitKeys:          lo.PickByKeys(h.unitKeys, keys),
		Start:             start,
		Mode:              framer.WriterModePersistOnly,
		ErrOnUnauthorized: new(true),
		Sync:              new(true),
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, w.Close()) }()
	authorized, err := w.Write(frame.NewMulti(
		slices.Concat(channel.Keys{w.Clocks()[tag.channel]}, keys),
		slices.Concat([]telem.Series{stamps}, series),
	))
	if err == nil && !authorized {
		return control.ErrUnauthorized
	}
	return err
}
