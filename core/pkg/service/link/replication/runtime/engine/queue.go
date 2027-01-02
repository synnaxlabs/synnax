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
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
)

// queue holds the live frames that wait for the line. A push never blocks.
type queue struct {
	// lag is how long a frame may wait before others make room for the newest samples.
	lag time.Duration
	// onDrop is called after the queue dropped frames.
	onDrop func()
	mu     sync.Mutex
	frames []queuedFrame
	// kept is how many frames the last cut left.
	kept int
	// ready holds a value while frames can hold one.
	ready chan struct{}
	// empty is closed while frames holds none.
	empty chan struct{}
}

type queuedFrame struct {
	framer.Frame
	at time.Time
}

func newQueue(lag time.Duration, onDrop func()) *queue {
	q := &queue{
		lag:    lag,
		onDrop: onDrop,
		ready:  make(chan struct{}, 1),
		empty:  make(chan struct{}),
	}
	close(q.empty)
	return q
}

func (q *queue) push(fr framer.Frame) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.frames) == 0 {
		q.empty = make(chan struct{})
	}
	q.frames = append(q.frames, queuedFrame{Frame: fr, at: time.Now()})
	if len(q.frames) > 2*q.kept {
		q.cut()
	}
	q.signal()
}

// take returns the oldest frame, and false when there is none.
func (q *queue) take() (framer.Frame, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.frames) == 0 {
		return framer.Frame{}, false
	}
	q.cut()
	fr := q.frames[0].Frame
	q.frames[0] = queuedFrame{}
	q.frames = q.frames[1:]
	if len(q.frames) == 0 {
		q.frames, q.kept = nil, 0
		close(q.empty)
	}
	q.signal()
	return fr, true
}

// cut drops each frame that holds the newest samples of no channel, when the oldest one
// waited too long. q.mu must be held.
func (q *queue) cut() {
	if time.Since(q.frames[0].at) <= q.lag {
		return
	}
	var (
		seen = make(set.Set[channel.Key])
		next = len(q.frames)
	)
	for _, f := range slices.Backward(q.frames) {
		newest := false
		for _, key := range f.RawKeys() {
			if !seen.Contains(key) {
				newest = true
				seen.Add(key)
			}
		}
		if newest {
			next--
			q.frames[next] = f
		}
	}
	dropped := next > 0
	clear(q.frames[:next])
	q.frames = q.frames[next:]
	q.kept = len(q.frames)
	if dropped {
		q.onDrop()
	}
}

// signal puts a value in ready when a frame waits. q.mu must be held.
func (q *queue) signal() {
	if len(q.frames) == 0 {
		return
	}
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// len returns how many frames wait.
func (q *queue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.frames)
}

// wait returns once no frame waits. It returns errDeleting once deleting closes: the
// delete then keeps the live sender from taking frames, so the queue stays full.
func (q *queue) wait(ctx context.Context, deleting <-chan struct{}) error {
	q.mu.Lock()
	empty := q.empty
	q.mu.Unlock()
	select {
	case <-empty:
		return nil
	case <-deleting:
		return errDeleting
	case <-ctx.Done():
		return ctx.Err()
	}
}

// giveWay is wait for samples that must not be lost any more: it also returns nil once
// deleting closes, so that they are written before the delete. It cannot hang on a live
// sender that takes no frames: that one closes deleting before it waits for parts.
func (q *queue) giveWay(ctx context.Context, deleting <-chan struct{}) error {
	return errors.Skip(q.wait(ctx, deleting), errDeleting)
}

// backlog is how many frames the relay may hold until the queue takes them.
const backlog = 64

// openStreamer pushes each live frame of keys to frames until ctx ends. It returns once
// the streamer is open.
func (e *Engine) openStreamer(
	ctx signal.Context, keys channel.Keys, frames *queue,
) error {
	s, err := e.cfg.Framer.NewStreamer(
		ctx,
		framer.StreamerConfig{
			Keys: keys, SendOpenAck: true, CommittedOnly: true, Backlog: backlog,
			Units: framer.UnitSelection{Stored: true},
		},
	)
	if err != nil {
		return err
	}
	var (
		requests  = confluence.NewStream[framer.StreamerRequest]()
		responses = confluence.NewStream[framer.StreamerResponse](1)
		opened    = make(chan struct{})
	)
	s.InFrom(requests)
	s.OutTo(responses)
	s.Flow(
		ctx,
		confluence.CloseOutputInletsOnExit(),
		confluence.RecoverWithErrOnPanic(),
		confluence.CancelOnFail(),
	)
	ctx.Go(func(ctx context.Context) error {
		defer requests.Close()
		<-responses.Outlet()
		close(opened)
		for res := range responses.Outlet() {
			frames.push(res.Frame)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("the live stream closed unexpectedly")
	}, signal.CancelOnFail(), signal.RecoverWithErrOnPanic(), signal.WithKey("stream"))
	select {
	case <-opened:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
