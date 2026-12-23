// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay

import (
	"context"
	"io"
	"sync/atomic"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"go.uber.org/zap"
)

// demand represents a demand for streaming data from a specific entity. This entity
// should generate a unique address (preferably through address.Rand) and use it
// throughout its lifecycle. To update the requested keys, the entity sends a demand
// with its keys. To remove the demand, it sends one with removed set.
type demand struct {
	// addr is the address of the entity.
	addr address.Address
	// keys are the channels that the entity demands.
	keys channel.Keys
	// removed is true when the entity no longer demands any channels.
	removed bool
	// ack, when non-nil, is closed by the tapper after it has fully applied this demand
	// to its taps. It lets a streamer acknowledge an open or a key update only once the
	// relay is actually filtering its channels in, closing the window where a write
	// could be dropped before the demand propagates. nil for demands that need no
	// acknowledgment.
	ack chan struct{}
	// state is the state of the entity's demands. nil for a removal.
	state *demandState
}

// demandState lets an entity withdraw its demands without waiting for the tapper. Its
// state moves once, from pending to applied or to withdrawn.
type demandState struct{ v atomic.Int32 }

const (
	demandPending int32 = iota
	demandApplied
	demandWithdrawn
)

// apply marks the demands applied and reports whether the tapper must apply them.
func (s *demandState) apply() bool {
	s.v.CompareAndSwap(demandPending, demandApplied)
	return s.v.Load() == demandApplied
}

// withdraw reports whether the tapper never applied a demand of the entity. When it
// returns true, the tapper skips the entity's queued demands.
func (s *demandState) withdraw() bool {
	return s.v.CompareAndSwap(demandPending, demandWithdrawn)
}

// tapper tracks the channels that readers demand to stream, and filters the frames that
// the writers of this node write down to those channels for the relay's delta.
type tapper struct {
	// AbstractUnarySink receives the demands of readers.
	confluence.AbstractUnarySink[demand]
	confluence.AbstractUnarySource[Response]
	writes confluence.Outlet[Response]
	// demands track the current channels demanded by each entity.
	demands map[address.Address]channel.Keys
	// tap is the always-open tap of writes. sink applies key updates to it
	// synchronously and lock-free (see writeTap.keys).
	tap      *writeTap
	closeTap io.Closer
	Config
}

func newTapper(config Config) confluence.Segment[demand, Response] {
	t := &tapper{
		Config:  config,
		demands: make(map[address.Address]channel.Keys),
		writes:  config.Writes,
	}
	return t
}

// sink applies d. The tap filters in the demanded channels before d's ack closes, so a
// write issued after the ack reaches the reader.
func (t *tapper) sink(_ context.Context, d demand) error {
	if !d.removed && !d.state.apply() {
		if d.ack != nil {
			close(d.ack)
		}
		return nil
	}
	t.tap.setKeys(t.updateDemands(d))
	if d.ack != nil {
		close(d.ack)
	}
	return nil
}

// updateDemands applies d to the current demands and returns every demanded channel.
func (t *tapper) updateDemands(d demand) channel.Keys {
	if d.removed {
		delete(t.demands, d.addr)
	} else {
		t.demands[d.addr] = d.keys
	}
	var keys channel.Keys
	for _, demanded := range t.demands {
		keys = append(keys, demanded...)
	}
	return keys
}

// Flow starts the tapper goroutines, which listen for demands that update the tap of
// writes.
func (t *tapper) Flow(sCtx signal.Context, opts ...confluence.Option) {
	t.tap = &writeTap{writes: t.writes}
	_, t.closeTap = t.startTap(sCtx, t.tap, "write_tap")
	o := confluence.NewOptions(append(opts,
		// The tapper's deferral must run before the inlet to the delta closes.
		confluence.WithClosables(t.Out),
		confluence.Defer(t.close),
	))
	t.GoRange(sCtx, t.sink, o.Signal...)
}

func (t *tapper) close() {
	if err := t.closeTap.Close(); err != nil {
		t.L.Error("failed to close write tap", zap.Error(err))
	}
}

// startTap wires the given segment's frames into the tapper's outlet and starts it
// under a child of ctx, returning the segment's request inlet and a closer that
// hard-shuts it down.
func (t *tapper) startTap(
	ctx context.Context,
	seg confluence.Segment[Request, Response],
	tapKey string,
) (confluence.Inlet[Request], io.Closer) {
	requests := confluence.NewStream[Request](1)
	seg.InFrom(requests)
	seg.OutTo(t.Out)
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(t.Child(tapKey)),
	)
	seg.Flow(
		sCtx,
		confluence.RecoverWithErrOnPanic(),
		confluence.WithAddress(address.Address(tapKey)),
	)
	return requests, signal.NewHardShutdown(sCtx, cancel)
}

// writeTap filters the frames that the writers of this node write into the relay's
// delta, keeping only the channels currently demanded by streamers and the clocks that
// their series name.
type writeTap struct {
	confluence.AbstractUnarySink[Request]
	confluence.AbstractUnarySource[Response]
	writes confluence.Outlet[Response]
	// keys holds the demanded channels. The tapper sets it while Flow reads it, so it
	// is an atomic pointer that Flow loads without a lock. It is nil before the first
	// demand, and the tap then drops every write.
	keys atomic.Pointer[set.Set[channel.Key]]
	// owed holds the clocks that the demanded channels are owed, for the keys in
	// owedFor. kept and ends are scratch space for each frame. Only Flow touches them.
	owed    owed
	owedFor *set.Set[channel.Key]
	kept    channel.Keys
	ends    []stampEnd
}

// setKeys sets the channels that the tap keeps.
func (f *writeTap) setKeys(keys channel.Keys) {
	s := set.New(keys...)
	f.keys.Store(&s)
}

// filter keeps the series of req that keys demand, their time series, and the time
// series of the clocks that the demanded channels are owed. It sets the series of the
// kept frame that go past their stamps in ahead, and owes their clocks.
func (f *writeTap) filter(req Response, keys *set.Set[channel.Key]) Response {
	// A key that leaves the demand clears the clocks it is owed, so that the owed
	// clocks of one streamer survive a change to the keys of another.
	if keys != f.owedFor {
		f.owed.retain(*keys, nil)
		f.owedFor = keys
	}
	f.kept = f.owed.settle(req.Frame, f.kept[:0])
	req.Frame = req.Frame.KeepTimed(*keys, nil, f.kept)
	req.ahead, f.ends = findPast(req.Frame, nil, f.ends)
	f.owed.owe(req.ahead, *keys, nil)
	return req
}

func (f *writeTap) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(f.Out)
	sCtx.Go(func(ctx context.Context) error {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case req := <-f.writes.Outlet():
				keys := f.keys.Load()
				if keys == nil {
					continue
				}
				req = f.filter(req, keys)
				if req.Frame.Empty() {
					continue
				}
				// A non-blocking send first keeps the select off the hot path.
				select {
				case f.Out.Inlet() <- req:
				default:
					if err := signal.SendUnderContext(
						ctx,
						f.Out.Inlet(),
						req,
					); err != nil {
						return err
					}
				}
			}
		}
	}, append(o.Signal, signal.WithKey("write-tap"))...)
}
