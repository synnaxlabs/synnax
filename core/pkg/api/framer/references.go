// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"context"
	"slices"
	"sync"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/signal"
)

// errReferencesOverflowed fails a stream whose reference changes arrive faster than it
// sends them.
var errReferencesOverflowed = errors.New(
	"[framer] - the stream fell behind the reference changes",
)

// referenceStream is the sender of one stream. The relay holds only the target of each
// reference change, so while the stream's keys hold the reference change channel, the
// stream reads the changes from the provider in place of the relay.
type referenceStream struct {
	*recordSender
	source signals.ReferenceChanges
	// routines starts run when the stream first wants the channel.
	routines  signal.Go
	queueSize int
	// out holds the frames of the changes for the goroutine that sends the stream.
	out chan StreamerResponse
	// opened closes when the stream sends its first response, which clients read as the
	// open ack. run sends nothing to out before it.
	opened     chan struct{}
	openedOnce sync.Once
	// queue holds the changes of the commits that wait to be sent. It is nil until the
	// stream first wants the channel, and never changes after. full closes when a
	// commit finds queue full, and closed closes when the stream sends nothing more.
	queue     chan []signals.ReferenceChange
	full      chan struct{}
	fullOnce  sync.Once
	closed    chan struct{}
	closeOnce sync.Once
	// mu guards the fields below it and the creation of queue. disconnect is nil while
	// the stream does not want the channel.
	mu         sync.Mutex
	disconnect observe.Disconnect
	// requests counts the requests after the open, and counted the ones that the
	// Applied of the responses through Send counts.
	requests, counted int
	// acks holds, for each request that asks the relay for an ack, whether the client
	// asked for it. The acks arrive in the order of their requests.
	acks []bool
	// added is the count of the last request that added the channel. ready closes once
	// counted reaches it: the transport encodes the frames before that response with
	// keys that lack the channel.
	added int
	ready chan struct{}
}

var _ freighter.StreamSenderCloser[StreamerResponse] = (*referenceStream)(nil)

func (s *Service) newReferenceStream(
	routines signal.Go,
	records *recordSender,
) *referenceStream {
	ready := make(chan struct{})
	close(ready)
	return &referenceStream{
		recordSender: records,
		source:       s.references,
		routines:     routines,
		queueSize:    s.referenceQueue,
		out:          make(chan StreamerResponse),
		opened:       make(chan struct{}),
		full:         make(chan struct{}),
		closed:       make(chan struct{}),
		ready:        ready,
	}
}

// route returns the keys of the open request that the relay serves: keys without the
// reference change channel. While keys hold it, the stream reads its changes from the
// provider. The first keys that hold it start run.
func (r *referenceStream) route(keys channel.Keys) channel.Keys {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys, _ = r.routeLocked(keys)
	return keys
}

// update routes the keys of req, a request after the open, as route does. The frames of
// the changes wait until a response counts the request that adds the channel, and
// update asks the relay to ack that request, so the response comes while the other
// channels are idle.
func (r *referenceStream) update(req StreamerRequest) StreamerRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests++
	var added bool
	if req.Keys, added = r.routeLocked(req.Keys); added {
		r.added = r.requests
		select {
		case <-r.ready:
			r.ready = make(chan struct{})
		default:
		}
	}
	if req.AckRequested || added {
		r.acks = append(r.acks, req.AckRequested)
		req.AckRequested = true
	}
	return req
}

// routeLocked returns the keys of route, and whether keys add the channel.
func (r *referenceStream) routeLocked(keys channel.Keys) (channel.Keys, bool) {
	wants := r.source.Key != 0 && slices.Contains(keys, r.source.Key)
	added := wants && r.disconnect == nil
	switch {
	case added:
		if r.queue == nil {
			r.queue = make(chan []signals.ReferenceChange, r.queueSize)
			r.routines.Go(r.run, signal.WithKey("references"), signal.CancelOnFail())
		}
		// enqueue sends to queue, so it registers only once queue exists.
		r.disconnect = r.source.OnChange(r.enqueue)
	case !wants && r.disconnect != nil:
		r.disconnect()
		r.disconnect = nil
	}
	if !wants {
		return keys, false
	}
	return slices.DeleteFunc(slices.Clone(keys), func(k channel.Key) bool {
		return k == r.source.Key
	}), added
}

// enqueue runs on the committing goroutine, so it never blocks.
func (r *referenceStream) enqueue(
	_ context.Context,
	changes []signals.ReferenceChange,
) {
	select {
	case r.queue <- changes:
	default:
		r.fullOnce.Do(func() { close(r.full) })
	}
}

// Send implements freighter.StreamSender. It drops an ack that only update asked for,
// and the next response that it sends carries the Applied of the ack.
func (r *referenceStream) Send(res StreamerResponse) error {
	if !r.count(res) {
		r.carry(res)
		return nil
	}
	if err := r.recordSender.Send(res); err != nil {
		return err
	}
	r.openedOnce.Do(func() { close(r.opened) })
	return nil
}

// count adds the requests that the Applied of res counts, closes ready once they reach
// the request that added the channel, and returns false for an ack that the client did
// not ask for.
func (r *referenceStream) count(res StreamerResponse) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counted += res.Applied
	if r.counted >= r.added {
		select {
		case <-r.ready:
		default:
			close(r.ready)
		}
	}
	if !res.Ack {
		return true
	}
	asked := r.acks[0]
	r.acks = r.acks[1:]
	return asked
}

// readiness returns the channel that closes once the transport encodes frames with keys
// that hold the reference change channel.
func (r *referenceStream) readiness() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ready
}

// CloseSend implements freighter.StreamSenderCloser. It stops run.
func (r *referenceStream) CloseSend() error {
	r.closeOnce.Do(func() { close(r.closed) })
	return nil
}

// run hands the frames of the queued changes to out, after the open ack, until the
// stream closes or ctx ends. It fails when the queue overflows.
func (r *referenceStream) run(ctx context.Context) error {
	if stop, err := r.await(ctx, r.opened); stop {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.closed:
			return nil
		case <-r.full:
			return errReferencesOverflowed
		case changes := <-r.queue:
			if stop, err := r.await(ctx, r.readiness()); stop {
				return err
			}
			res, ok, err := r.referenceResponse(r.source.Key, changes)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			select {
			case r.out <- res:
			case <-ctx.Done():
				return ctx.Err()
			case <-r.closed:
				return nil
			}
		}
	}
}

// await waits for ready to close, then returns whether run must stop, with the error
// that run returns. An overflow stops run before it sends any later change.
func (r *referenceStream) await(
	ctx context.Context,
	ready <-chan struct{},
) (bool, error) {
	select {
	case <-ctx.Done():
		return true, ctx.Err()
	case <-r.closed:
		return true, nil
	case <-ready:
	}
	select {
	case <-r.full:
		return true, errReferencesOverflowed
	default:
		return false, nil
	}
}
