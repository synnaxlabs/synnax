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
// video of that channel up to the next keyframe, since the frames between do not
// decode. The video of each channel starts at a keyframe.
type videoQueue struct {
	confluence.AbstractLinear[Response, Response]
	// missedRequested sets whether the reader gets missed markers.
	missedRequested bool
	backlog         int
	now             func() telem.TimeStamp
	queue           []queuedResponse
	// counted is the number of queued responses that videoOnly is false for. At
	// backlog, the stage takes no more, so the relay drops.
	counted int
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
	sCtx.Go(func(ctx context.Context) error {
		for {
			var (
				in   = q.In.Outlet()
				out  chan<- Response
				next Response
			)
			if len(q.queue) > 0 {
				out, next = q.Out.Inlet(), q.queue[0].Response
			}
			if q.counted >= q.backlog {
				in = nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case out <- next:
				q.pop()
			case res, ok := <-in:
				if !ok {
					return q.drain(ctx)
				}
				q.receive(res)
			}
		}
	}, o.Signal...)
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

func (q *videoQueue) push(res Response) {
	r := queuedResponse{Response: res, at: q.now(), videoOnly: videoOnly(res.Frame)}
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
		q.dropLate(res.Frame)
		if res.Frame = q.keepDecodable(res.Frame); res.Frame.Empty() {
			return
		}
	}
	q.push(res)
}

// dropLate drops the queued video of each video channel of fr that is over a limit.
func (q *videoQueue) dropLate(fr frame.Frame) {
	if len(q.queue) == 0 {
		return
	}
	var late channel.Keys
	for key, s := range fr.Entries() {
		if isVideo(s) && !late.Contains(key) && q.late(key, fr) {
			late = append(late, key)
		}
	}
	if len(late) == 0 {
		return
	}
	kept := q.queue[:0]
	q.counted = 0
	for _, r := range q.queue {
		for key, s := range r.Frame.Entries() {
			if s.Size() > 0 && late.Contains(key) {
				q.miss(key, s.TimeRange)
			}
		}
		if !r.Frame.Empty() {
			if r.Frame = r.Frame.ExcludeKeys(late); r.Frame.Empty() {
				continue
			}
			r.videoOnly = videoOnly(r.Frame)
		}
		if !r.videoOnly {
			q.counted++
		}
		kept = append(kept, r)
	}
	clear(q.queue[len(kept):])
	q.queue = kept
}

// late returns whether the queued video of key is too old, or too large with that of
// fr.
func (q *videoQueue) late(key channel.Key, fr frame.Frame) bool {
	var (
		queued bool
		size   telem.Size
	)
	for k, s := range fr.Entries() {
		if k == key {
			size += s.Size()
		}
	}
	for _, r := range q.queue {
		for k, s := range r.Frame.Entries() {
			if k != key {
				continue
			}
			if !queued && r.at.Span(q.now()) > maxVideoAge {
				return true
			}
			queued = true
			size += s.Size()
		}
	}
	return queued && size > maxVideoSize
}

// miss marks a dropped series of the video channel key. A reader misses nothing of a
// channel that it has not started.
func (q *videoQueue) miss(key channel.Key, tr telem.TimeRange) {
	ch, ok := q.channels[key]
	if !ok {
		return
	}
	ch.waiting = true
	if ch.missed != nil {
		// A zero range stays zero, since part of the samples have no known time.
		if ch.missed.IsZero() || tr.IsZero() {
			tr = telem.TimeRange{}
		} else {
			tr = ch.missed.Union(tr)
		}
	}
	ch.missed = &tr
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
		if started && ch.missed != nil && q.missedRequested {
			q.push(Response{
				Missed:       true,
				MissedRanges: map[channel.Key]telem.TimeRange{key: *ch.missed},
			})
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
		if f, err := telem.DecodeVideoSample(sample); err == nil && f.Keyframe {
			s.Data = s.Data[offset:]
			s.Alignment = s.Alignment.AddSamples(index)
			return s, true
		}
		data = data[n:]
		offset += n
	}
}
