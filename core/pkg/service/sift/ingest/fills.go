// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// maxFillWindow is the longest that a reader sends fills at one checkpoint, so that a
// long fill does not hold back the live samples. It sends the rest at later
// checkpoints.
const maxFillWindow = time.Second

// errFillWindow ends the read of a fill once the time to send fills is over.
var errFillWindow = errors.New("the time to send fills is over")

// queuedFill is a fill that a reader still sends.
type queuedFill struct {
	late.Taken
	flow    flow
	channel channel.Channel
	// next is the time before which the reader sent the fill.
	next telem.TimeStamp
}

// moveBack moves back the positions that a delete or a loss made wrong, and those of
// the sender.
func (r *reader) moveBack(ctx context.Context) error {
	back, taken := r.engine.cfg.Fills.TakeBack()
	if len(back) == 0 {
		return nil
	}
	Positions(back).lower(r.sent)
	for key := range back {
		// A sample can be stored before the next live one, which then must not
		// continue the last one. An unsent end already stops that, and fillGap still
		// needs it.
		if !r.ends[key].unsent {
			delete(r.ends, key)
		}
	}
	maps.Copy(r.back, taken)
	return r.emit(ctx, batch{back: back})
}

// takeFills queues the part of each pending fill behind the position of the reader, and
// returns the part ahead of it. Right after, the caller must read storage from the
// positions on, which sends the part ahead. A live sample can move a position past
// stored data that no read has sent, so nothing else is sure to send it. Storage
// reports a commit after it shows it, so a read can already have sent a part behind.
// Sift then gets the same values twice, and keeps one.
func (r *reader) takeFills() (ahead []late.Taken) {
	behind, ahead := r.engine.cfg.Fills.Take(r.sent)
	for _, t := range behind {
		f, ch := r.engine.source(t.Channel)
		r.fills = append(r.fills, queuedFill{
			Taken:   t,
			flow:    f,
			channel: ch,
			next:    t.TimeRange.Start,
		})
	}
	return ahead
}

// source returns the channel with key and its flow. The engine must send the channel.
func (e *Engine) source(key channel.Key) (flow, channel.Channel) {
	for _, f := range e.flows {
		for _, ch := range f.channels {
			if ch.Key() == key {
				return f, ch
			}
		}
	}
	panic(fmt.Sprintf("the engine does not send channel %d", key))
}

// sendFills sends the stored samples of the queued fills for up to one checkpoint
// interval and maxFillWindow, but always at least one read of them. It returns, by the
// key of each fill, the time before which the reader sent it since the last sendFills.
// It moves no position.
func (r *reader) sendFills(
	ctx context.Context,
) (map[uint64]telem.TimeStamp, error) {
	end := time.Now().Add(
		min(maxFillWindow, r.engine.cfg.CheckpointInterval.Duration()),
	)
	for len(r.fills) > 0 {
		q := &r.fills[0]
		err := r.sendFill(ctx, q, end)
		paused := errors.Is(err, errFillWindow)
		if err != nil && !paused {
			return nil, err
		}
		if paused && q.next < q.TimeRange.End {
			r.filled[q.Key] = q.next
			break
		}
		r.filled[q.Key] = q.TimeRange.End
		r.fills = r.fills[1:]
		if paused || time.Now().After(end) {
			break
		}
	}
	filled := r.filled
	r.filled = make(map[uint64]telem.TimeStamp)
	return filled, nil
}

// sendFill sends the stored samples of q from q.next on, and moves q.next past them. It
// returns errFillWindow after the first read that ends after end.
func (r *reader) sendFill(ctx context.Context, q *queuedFill, end time.Time) error {
	from := Positions{q.Channel: q.next}
	return r.engine.read(
		ctx,
		[]channel.Channel{q.channel},
		telem.TimeRange{Start: q.next, End: q.TimeRange.End},
		func(fr keyed, through telem.TimeStamp) error {
			if err := encode(
				r.configID,
				q.flow,
				fr,
				from,
				through,
				func(b batch) error {
					b.advance(from)
					return r.emitFill(ctx, b)
				},
			); err != nil {
				return err
			}
			q.next = through
			if time.Now().After(end) {
				return errFillWindow
			}
			return nil
		},
	)
}

// emitFill hands the requests of b to the sender. It moves no position, because the
// values of a fill can precede values that are still to send.
func (r *reader) emitFill(ctx context.Context, b batch) error {
	if len(b.requests) == 0 {
		return nil
	}
	return r.emit(ctx, batch{requests: b.requests, samples: b.samples})
}
