// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package relay streams the frames that the writers of a Core write to the streamers
// that demand their channels.
package relay

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Config is the configuration for opening the telemetry relay. See its fields for more
// information.
type Config struct {
	// Writes carries every frame that the writers of this node write. The relay streams
	// each frame to the readers that demand its channels.
	//
	// [REQUIRED]
	Writes confluence.Outlet[Response]
	// Instrumentation is used for logging, tracing, etc.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// StreamerBufferSize sets the channel buffer size, in frames, between the relay and
	// each streamer. The relay drops a frame for a streamer whose buffer is full, so a
	// slow streamer never delays the relay or other streamers.
	//
	// [OPTIONAL] - Defaults to 100.
	StreamerBufferSize int
	// RestartInterval is how long the relay waits before it goes on after a panic. The
	// panic drops every streamer.
	//
	// [OPTIONAL] - Defaults to 1 second.
	RestartInterval telem.TimeSpan
}

var (
	_ config.Config[Config] = Config{}
	// DefaultConfig is the default configuration for opening a relay. This
	// configuration is not valid on its own and must be overridden with the required
	// fields. See Config for more information.
	DefaultConfig = Config{
		StreamerBufferSize: 100,
		RestartInterval:    telem.Second,
	}
)

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Writes = override.Nil(c.Writes, other.Writes)
	c.StreamerBufferSize = override.Numeric(
		c.StreamerBufferSize,
		other.StreamerBufferSize,
	)
	c.RestartInterval = override.Numeric(c.RestartInterval, other.RestartInterval)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("writes", c.Writes)
	v.Positive("streamer_buffer_size", c.StreamerBufferSize)
	v.Positive("restart_interval", c.RestartInterval)
	return v.Error()
}

// Relay is the central mechanism for streaming real-time telemetry within the
// distribution layer. It moves frames from writers to the streamers that demand them
// while Run runs. One goroutine moves the frames, and it never waits for a streamer.
type Relay struct {
	cfg   Config
	guard lifetime.Guard
	// resolver finds the units of the channels of a streamer.
	resolver atomic.Pointer[channel.Resolver]
	// running closes when Run starts.
	running chan struct{}
	// stopped closes when Run returns, or on a Close without a Run.
	stopped chan struct{}
	stop    func()
	// mu guards the fields below, and the fields of each streamer that name it. The
	// relay holds it for one frame at a time, so a change of the streamers or of their
	// keys lies between two frames. Nothing may block while it holds mu.
	mu        sync.Mutex
	streamers []*streamer
	// demanded holds the channels of every streamer. It is nil after a change, until
	// the next frame needs it.
	demanded set.Set[channel.Key]
	// settled and ends are scratch space for each frame. settled holds the owed clocks
	// that the frame brings to any streamer.
	settled channel.Keys
	ends    []stampEnd
}

// Open opens a Relay. It starts no goroutines: streamers wait for Run to start.
func Open(configs ...Config) (*Relay, error) {
	cfg, err := config.New(DefaultConfig, configs...)
	if err != nil {
		return nil, err
	}
	r := &Relay{
		cfg:     cfg,
		running: make(chan struct{}),
		stopped: make(chan struct{}),
	}
	r.stop = sync.OnceFunc(func() {
		// This order lets no streamer connect after the drop, where it would never end.
		close(r.stopped)
		r.dropStreamers()
	})
	return r, nil
}

// SetChannelResolver injects the resolver that finds the units of channels. It must be
// called before a streamer that converts to one unit runs.
func (r *Relay) SetChannelResolver(resolver channel.Resolver) {
	r.resolver.Store(&resolver)
}

// Run moves frames to streamers until ctx ends. It then drops every streamer and
// returns. A streamer that runs after Run returns fails. A second Run, or a Run after
// Close, returns an error.
func (r *Relay) Run(ctx context.Context) error {
	if err := r.guard.Begin(); err != nil {
		return err
	}
	defer r.guard.End()
	defer r.stop()
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(r.cfg.Instrumentation),
	)
	defer cancel()
	close(r.running)
	sCtx.Go(
		r.relayWrites,
		signal.WithKey("relay"),
		signal.RecoverWithErrOnPanic(),
		signal.WithRetryOnPanic(),
		signal.WithBaseRetryInterval(r.cfg.RestartInterval.Duration()),
	)
	return errors.Skip(sCtx.Wait(), context.Canceled)
}

// StreamerBufferSize returns the most frames that the relay holds for each streamer
// before it drops them.
func (r *Relay) StreamerBufferSize() int { return r.cfg.StreamerBufferSize }

// Stopped returns a channel that closes when Run returns, or at a Close with no Run.
func (r *Relay) Stopped() <-chan struct{} { return r.stopped }

// Close fails streamers that wait for a Run that has not started, and makes a later
// Run fail. Close while Run runs returns an error. Close after Run returns does
// nothing.
func (r *Relay) Close() error {
	if _, err := r.guard.Close(); err != nil {
		return err
	}
	r.stop()
	return nil
}

var (
	errStopped = errors.New("relay stopped")
	errDropped = errors.New("relay dropped the streamer")
)

func (r *Relay) relayWrites(ctx context.Context) error {
	// A panic can leave a frame with some of the streamers only.
	defer r.dropStreamers()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res := <-r.cfg.Writes.Outlet():
			r.send(res)
		}
	}
}

// send puts res in the buffer of each streamer that wants it, with the series that any
// streamer wants. A full buffer drops res for its streamer alone, so a slow streamer
// delays neither the relay nor the other streamers.
func (r *Relay) send(res Response) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.streamers) == 0 {
		return
	}
	if r.demanded == nil {
		r.demanded = make(set.Set[channel.Key])
		for _, s := range r.streamers {
			for key := range s.keys.keys {
				r.demanded.Add(key)
			}
		}
	}
	// Each streamer settles its owed clocks before the filter, which keeps them.
	r.settled = r.settled[:0]
	for _, s := range r.streamers {
		if !s.excludes(res.Group) {
			s.settled = s.owed.settle(res.Frame, nil)
			r.settled = append(r.settled, s.settled...)
		}
	}
	res.Frame = res.Frame.KeepTimed(r.demanded, nil, r.settled)
	if res.Frame.Empty() {
		return
	}
	var ahead []past
	ahead, r.ends = findPast(res.Frame, r.ends)
	for _, s := range r.streamers {
		if s.excludes(res.Group) {
			continue
		}
		s.owed.owe(ahead, s.keys.keys, s.keys.untimed)
		if len(s.settled) == 0 && !s.demands(res.Frame) {
			continue
		}
		res.owed, res.accepted = s.settled, s.keys
		if s.push(res, s.missedRequested) {
			r.cfg.L.Warn(
				"relay: dropping frames for slow streamer",
				zap.Int("channels", len(s.keys.keys)),
			)
		}
	}
}

// connect waits for Run to start, and then gives s an empty buffer that gets the frames
// from the next one on. It fails when ctx ends or the relay stops first. The first
// connect of s replaces the streamers of s.replaces. The responses of a streamer that
// was itself replaced close at once.
func (r *Relay) connect(ctx context.Context, s *streamer) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.stopped:
		return errStopped
	case <-r.running:
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.stopped:
		return errStopped
	default:
	}
	s.buffer = newBuffer(r.cfg.StreamerBufferSize)
	if s.replaced {
		s.close(nil)
		return nil
	}
	for _, old := range s.replaces {
		old.replaced = true
		if r.remove(old) {
			old.close(nil)
		}
		s.takeOwed(old)
	}
	s.replaces = nil
	r.streamers = append(r.streamers, s)
	r.demanded = nil
	return nil
}

// disconnect stops the frames to s.
func (r *Relay) disconnect(s *streamer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.remove(s)
}

// remove takes s out of the streamers, and returns false if it is not one of them. The
// caller holds mu.
func (r *Relay) remove(s *streamer) bool {
	i := slices.Index(r.streamers, s)
	if i < 0 {
		return false
	}
	r.streamers = slices.Delete(r.streamers, i, i+1)
	r.demanded = nil
	return true
}

// setKeys changes the channels of s from the next frame on.
func (r *Relay) setKeys(s *streamer, keys *keySets) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.keys = keys
	s.owed.retain(keys.keys, keys.untimed)
	r.demanded = nil
}

func (r *Relay) dropStreamers() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.streamers {
		s.close(errDropped)
	}
	r.streamers, r.demanded = nil, nil
}
