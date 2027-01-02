// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package streamer

import (
	"context"
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

const (
	// maxVideoAge is the longest that a video channel waits for a slow reader.
	maxVideoAge = 2 * telem.Second
	// maxVideoSize is the most video of one channel that waits for a slow reader.
	maxVideoSize = 16 * telem.Megabyte
)

// videoQueue is the last stage of a streamer. It holds the responses that the reader
// has not taken, in order. When the video of a channel waits too long, it drops the
// video of that channel up to the newest keyframe it holds, or up to the next one,
// since the frames between do not decode. The video of each channel starts at a
// keyframe.
type videoQueue struct {
	confluence.AbstractLinear[Response, Response]
	// missedRequested sets whether the reader gets missed markers.
	missedRequested bool
	backlog         int
	now             func() telem.TimeStamp
	// at is the time of the event that the stage handles, when atRead is true.
	at     telem.TimeStamp
	atRead bool
	queue  []queuedResponse
	// counted is the number of queued responses that videoOnly is false for. At
	// backlog, the stage takes no more, so the relay drops.
	counted int
	// keys holds the channels that the reader asks for.
	keys channel.Keys
	// channels holds each video channel that the reader has started.
	channels map[channel.Key]*videoChannel
	// applied is the total of the requests whose keys the stage took.
	applied int
	// stages holds the keys of the requests after applied, in order.
	stages struct {
		sync.Mutex
		keys []channel.Keys
	}
}

type videoChannel struct {
	// waiting is true after a drop, until the next keyframe.
	waiting bool
	// missed is the time range of the frames that the stage dropped since its last
	// marker, and nil when it dropped none.
	missed *telem.TimeRange
}

type queuedResponse struct {
	Response
	at        telem.TimeStamp
	videoOnly bool
}

func newVideoQueue(cfg Config, now func() telem.TimeStamp) *videoQueue {
	return &videoQueue{
		missedRequested: cfg.MissedRequested,
		backlog:         cfg.Backlog,
		now:             now,
		keys:            cfg.Keys,
		channels:        make(map[channel.Key]*videoChannel),
	}
}

// stage holds the keys of a request until a response counts it in Applied. It may run
// beside Flow.
func (q *videoQueue) stage(keys channel.Keys) {
	q.stages.Lock()
	defer q.stages.Unlock()
	q.stages.keys = append(q.stages.keys, keys)
}

// apply takes the stages of the requests up to applied. A channel that a request leaves
// out starts again at a keyframe, since the reader does not get the frames until a
// request adds it back.
func (q *videoQueue) apply(applied int) {
	if applied <= q.applied {
		return
	}
	q.stages.Lock()
	n := applied - q.applied
	taken := q.stages.keys[:n]
	q.stages.keys = q.stages.keys[n:]
	q.stages.Unlock()
	q.applied = applied
	for _, keys := range taken {
		q.keys = keys
		for key := range q.channels {
			if !keys.Contains(key) {
				delete(q.channels, key)
			}
		}
	}
}

// Flow implements confluence.Flow.
func (q *videoQueue) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(q.Out)
	sCtx.Go(q.serve, o.Signal...)
}

// Run implements confluence.Runner.
func (q *videoQueue) Run(ctx context.Context) error {
	defer q.Out.Close()
	return q.serve(ctx)
}

func (q *videoQueue) serve(ctx context.Context) error {
	for {
		var (
			in   = q.In.Outlet()
			out  chan<- Response
			next Response
		)
		if q.counted >= q.backlog {
			in = nil
		}
		if len(q.queue) > 0 {
			// The head may be late with no new frame to check it.
			q.dropLate(q.queue[0].Frame, false)
		}
		if len(q.queue) > 0 {
			out, next = q.Out.Inlet(), q.queue[0].Response
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case out <- next:
			q.atRead = false
			q.pop()
		case res, ok := <-in:
			if !ok {
				return q.drain(ctx)
			}
			q.atRead = false
			q.receive(res)
		}
	}
}

// drain sends the queued responses after the inlet closes.
func (q *videoQueue) drain(ctx context.Context) error {
	for _, r := range q.queue {
		if err := signal.SendUnderContext(ctx, q.Out.Inlet(), r.Response); err != nil {
			return err
		}
	}
	return nil
}

// time returns the time of the event that the stage handles. It reads the clock at most
// once for each event, so that each event has one time.
func (q *videoQueue) time() telem.TimeStamp {
	if !q.atRead {
		q.at, q.atRead = q.now(), true
	}
	return q.at
}

func (q *videoQueue) push(res Response) {
	q.enqueue(queuedResponse{
		Response:  res,
		at:        q.time(),
		videoOnly: videoOnly(res.Frame),
	})
}

func (q *videoQueue) enqueue(r queuedResponse) {
	if !r.videoOnly {
		q.counted++
	}
	q.queue = append(q.queue, r)
}

func (q *videoQueue) pop() {
	if !q.queue[0].videoOnly {
		q.counted--
	}
	// The queue is short, and a shift keeps its array for the next response.
	n := copy(q.queue, q.queue[1:])
	q.queue[n] = queuedResponse{}
	q.queue = q.queue[:n]
}

func isVideo(s telem.Series) bool { return s.DataType == telem.VideoT }

func hasVideo(fr frame.Frame) bool {
	for s := range fr.Series() {
		if isVideo(s) {
			return true
		}
	}
	return false
}

// videoOnly returns whether fr holds video, and nothing else but times. The limits of
// each video channel bound such a frame.
func videoOnly(fr frame.Frame) bool {
	for s := range fr.Series() {
		if !isVideo(s) && s.DataType != telem.TimestampT {
			return false
		}
	}
	return hasVideo(fr)
}

// receive queues res without the video that does not decode.
func (q *videoQueue) receive(res Response) {
	q.apply(res.Applied)
	if res.Missed {
		for key := range res.MissedRanges {
			if ch, ok := q.channels[key]; ok {
				ch.waiting = true
			}
		}
		if q.missedRequested {
			q.push(res)
		}
		return
	}
	if hasVideo(res.Frame) {
		q.dropLate(res.Frame, true)
		if res.Frame = q.keepDecodable(res.Frame); q.unwanted(res.Frame) {
			return
		}
	}
	q.push(res)
}

// dropLate drops the queued video of each video channel of fr that is over a limit. New
// is true for a frame that is not in the queue yet.
func (q *videoQueue) dropLate(fr frame.Frame, isNew bool) {
	if len(q.queue) == 0 {
		return
	}
	var checked channel.Keys
	for key, s := range fr.Entries() {
		if !isVideo(s) || checked.Contains(key) {
			continue
		}
		checked = append(checked, key)
		var added telem.Size
		if isNew {
			added = sizeOf(fr, key)
		}
		if keep, late := q.late(key, added); late {
			q.dropBefore(key, keep)
		}
	}
}

// late returns whether the queued video of key is too old, or added makes it too large.
// The reader then goes on from the response at keep: the newest one that holds a
// keyframe within the limits, or the end of the queue when none does.
func (q *videoQueue) late(key channel.Key, added telem.Size) (keep int, late bool) {
	keep = len(q.queue)
	size := added
	now := q.time()
	for i, r := range slices.Backward(q.queue) {
		n := sizeOf(r.Frame, key)
		if n == 0 {
			continue
		}
		size += n
		if (added > 0 && size > maxVideoSize) || r.at.Span(now) > maxVideoAge {
			return keep, true
		}
		if keep == len(q.queue) && hasKeyframe(r.Frame, key) {
			keep = i
		}
	}
	return keep, false
}

// dropBefore drops the video of key that is queued before the keyframe in the response
// at keep, and queues a missed marker there. With no such response, the channel waits
// for the next keyframe.
func (q *videoQueue) dropBefore(key channel.Key, keep int) {
	var (
		queue      = q.queue
		_, started = q.channels[key]
		lost       *telem.TimeRange
	)
	q.queue = make([]queuedResponse, 0, len(queue)+1)
	q.counted = 0
	for i, r := range queue {
		if i <= keep && sizeOf(r.Frame, key) > 0 {
			r.Frame, lost = cut(r.Frame, key, i == keep, lost)
			if i == keep && lost != nil && started {
				q.pushMissed(key, *lost)
			}
			if q.unwanted(r.Frame) {
				continue
			}
			r.videoOnly = videoOnly(r.Frame)
		}
		q.enqueue(r)
	}
	if keep == len(queue) && lost != nil {
		q.miss(key, *lost)
	}
}

// cut returns fr without the video of key, or with toKeyframe, without the part before
// its first keyframe. It adds the times of what it cuts to lost.
func cut(
	fr frame.Frame,
	key channel.Key,
	toKeyframe bool,
	lost *telem.TimeRange,
) (frame.Frame, *telem.TimeRange) {
	var (
		out     = frame.Alloc(fr.Count())
		reached bool
	)
	for k, s := range fr.Entries() {
		if k == key && !reached {
			var kept telem.Series
			if toKeyframe {
				kept, reached = fromKeyframe(s)
			}
			if kept.Size() < s.Size() {
				lost = extend(lost, s.TimeRange)
			}
			if !reached {
				continue
			}
			s = kept
		}
		out = out.Append(k, s)
	}
	return out, lost
}

// unwanted returns whether fr, which lost video, holds at most the times of that video
// and the reader did not ask for them. In the queue, such frames would count toward the
// backlog and stop the other channels of the reader.
func (q *videoQueue) unwanted(fr frame.Frame) bool {
	for key, s := range fr.Entries() {
		if s.DataType != telem.TimestampT || q.keys.Contains(key) {
			return false
		}
	}
	return true
}

// extend returns the range that covers lost and tr. A zero range stays zero, since part
// of the samples have no known time.
func extend(lost *telem.TimeRange, tr telem.TimeRange) *telem.TimeRange {
	if lost != nil {
		if lost.IsZero() || tr.IsZero() {
			tr = telem.TimeRange{}
		} else {
			tr = lost.Union(tr)
		}
	}
	return &tr
}

// pushMissed queues a missed marker for key if the reader asked for markers.
func (q *videoQueue) pushMissed(key channel.Key, tr telem.TimeRange) {
	if !q.missedRequested {
		return
	}
	q.push(Response{
		Missed:       true,
		MissedRanges: map[channel.Key]telem.TimeRange{key: tr},
	})
}

func sizeOf(fr frame.Frame, key channel.Key) (size telem.Size) {
	for k, s := range fr.Entries() {
		if k == key {
			size += s.Size()
		}
	}
	return size
}

func hasKeyframe(fr frame.Frame, key channel.Key) bool {
	for k, s := range fr.Entries() {
		if k == key {
			if _, ok := fromKeyframe(s); ok {
				return true
			}
		}
	}
	return false
}

// miss marks a dropped series of the video channel key. A reader misses nothing of a
// channel that it has not started.
func (q *videoQueue) miss(key channel.Key, tr telem.TimeRange) {
	ch, ok := q.channels[key]
	if !ok {
		return
	}
	ch.waiting = true
	ch.missed = extend(ch.missed, tr)
}

// keepDecodable returns fr without the video that comes before a keyframe. Before a
// channel starts again, it queues a missed marker with what the channel lost.
func (q *videoQueue) keepDecodable(fr frame.Frame) frame.Frame {
	out := frame.Alloc(fr.Count())
	for key, s := range fr.Entries() {
		ch, started := q.channels[key]
		if !isVideo(s) || (started && !ch.waiting) {
			out = out.Append(key, s)
			continue
		}
		kept, ok := fromKeyframe(s)
		if kept.Size() < s.Size() {
			q.miss(key, s.TimeRange)
		}
		if !ok {
			continue
		}
		if started && ch.missed != nil {
			q.pushMissed(key, *ch.missed)
		}
		q.channels[key] = &videoChannel{}
		out = out.Append(key, kept)
	}
	return out
}

// fromKeyframe returns the samples of s from its first keyframe on, and false when it
// has none.
func fromKeyframe(s telem.Series) (telem.Series, bool) {
	var (
		index  uint32
		offset int
	)
	for data := s.Data; ; index++ {
		sample, n := telem.UnmarshalVariableSample(data)
		if n == 0 {
			return telem.Series{}, false
		}
		if telem.IsKeyframe(s.DataType, sample) {
			s.Data = s.Data[offset:]
			s.Alignment = s.Alignment.AddSamples(index)
			return s, true
		}
		data = data[n:]
		offset += n
	}
}
