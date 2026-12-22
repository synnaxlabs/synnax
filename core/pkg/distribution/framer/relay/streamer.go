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
	"maps"
	"slices"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type Streamer = confluence.Segment[Request, Response]

type streamer struct {
	confluence.AbstractLinear[Request, Response]
	relay           *Relay
	addr            address.Address
	sendOpenAck     bool
	missedRequested bool
	excludeGroups   []uint32
	// keys holds the streamer's channels. The relay's delta reads it to skip frames
	// before they reach the streamer's buffer.
	keys atomic.Pointer[keySets]
	// owed holds the clocks that the streamer is owed, for the keys in owedFor. Only
	// accepts reads or writes them, on the delta's goroutine, so the owed clocks follow
	// the order of the frames.
	owed    owed
	owedFor *keySets
	// sub is the last connection of the streamer to the delta. Only the delta's
	// goroutine reads or writes it.
	sub *subscriber
	// replaced is true once another streamer replaced the streamer, which then connects
	// no more. Only the delta's goroutine reads or writes it.
	replaced bool
	// replaces holds the streamers that the streamer replaces when it first connects.
	replaces []*streamer
}

// keySets holds the channels of a streamer and the untimed ones among them.
type keySets struct{ keys, untimed set.Set[channel.Key] }

// StreamerConfig is the configuration for creating a new streamer.
type StreamerConfig struct {
	// SendOpenAck sets whether to send an acknowledgment when the streamer has
	// successfully connected to the relay and is ready to start streaming data.
	//
	// [OPTIONAL] - Defaults to false.
	SendOpenAck *bool
	// Keys are the list of channels to read from. This slice may be empty, in
	// which case no data will be streamed until a new configuration is provided
	// as a request to the streamer.
	//
	// [OPTIONAL] - Defaults to empty.
	Keys channel.Keys
	// UntimedKeys are the keys among Keys whose samples the streamer needs with no
	// time. A frame holds the time series of a clock only beside a series of a key
	// outside them that names the clock.
	//
	// [OPTIONAL] - Defaults to empty.
	UntimedKeys channel.Keys
	// ExcludeGroups is a list of writer group IDs whose frames should be filtered out
	// before delivery. This is used by the telemetry bypass to prevent duplicate
	// delivery of frames that were already routed via the local bus.
	//
	// [OPTIONAL] - Defaults to empty.
	ExcludeGroups []uint32
	// MissedRequested asks for a Response with Missed set after the relay drops frames
	// for the streamer.
	//
	// [OPTIONAL] - Defaults to false.
	MissedRequested *bool
	// Replaces holds streamers of the same relay that the new streamer takes the place
	// of. Each frame reaches them or the new streamer, never both: they send the frames
	// from before its connection and then end with no error, and it sends the later
	// ones. Its open ack means that they get no more frames. Keep their inlets open
	// until they end, or they lose the frames that they have not sent yet.
	//
	// [OPTIONAL] - Defaults to empty.
	Replaces []Streamer
}

var _ config.Config[StreamerConfig] = StreamerConfig{}

// Override implements config.Config.
func (c StreamerConfig) Override(other StreamerConfig) StreamerConfig {
	c.Keys = override.Slice(c.Keys, other.Keys)
	c.UntimedKeys = override.Slice(c.UntimedKeys, other.UntimedKeys)
	c.SendOpenAck = override.Nil(c.SendOpenAck, other.SendOpenAck)
	c.ExcludeGroups = override.Slice(c.ExcludeGroups, other.ExcludeGroups)
	c.MissedRequested = override.Nil(c.MissedRequested, other.MissedRequested)
	c.Replaces = override.Slice(c.Replaces, other.Replaces)
	return c
}

// Validate implements config.Config.
func (c StreamerConfig) Validate() error {
	v := validate.New()
	v.NotNil("send_open_ack", c.SendOpenAck)
	v.NotNil("missed_requested", c.MissedRequested)
	return v.Error()
}

// NewStreamer opens a new Streamer for consuming real-time telemetry frames from the
// relay. Each subsequent StreamerConfig overrides the parameters specified in the
// previous config. See the StreamerConfig struct for information on required fields.
func (r *Relay) NewStreamer(cfgs ...StreamerConfig) (Streamer, error) {
	cfg, err := config.New(StreamerConfig{
		SendOpenAck:     new(false),
		MissedRequested: new(false),
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &streamer{
		sendOpenAck:     *cfg.SendOpenAck,
		missedRequested: *cfg.MissedRequested,
		excludeGroups:   cfg.ExcludeGroups,
		addr:            address.Rand(),
		relay:           r,
	}
	for _, replaced := range cfg.Replaces {
		old, ok := replaced.(*streamer)
		if !ok || old.relay != r {
			return nil, validate.PathedError(
				validate.Errorf("must hold only streamers of the same relay"),
				"replaces",
			)
		}
		s.replaces = append(s.replaces, old)
	}
	s.setKeys(cfg.Keys, cfg.UntimedKeys)
	return s, nil
}

func (s *streamer) setKeys(keys, untimed channel.Keys) {
	s.keys.Store(&keySets{keys: set.New(keys...), untimed: set.New(untimed...)})
}

// accepts reports whether r comes from a group the streamer does not exclude, and holds
// any of the streamer's channels or the time series of a clock that the streamer is
// owed. It returns r with its owed clocks and, unless r is Aligned, the stamps that the
// streamer already got of the clocks that r repeats. It owes the clocks that the kept
// series of r go past. A change to the streamer's keys clears every owed clock.
func (s *streamer) accepts(r Response) (Response, bool) {
	if r.Group != 0 && slices.Contains(s.excludeGroups, r.Group) {
		return r, false
	}
	ks := s.keys.Load()
	if ks != s.owedFor {
		s.owed.reset()
		s.owedFor = ks
	}
	r.owed = s.owed.settle(r.Frame, nil)
	if len(r.Repeats) > 0 && !r.Aligned {
		r.sent = s.owed.repeated(r.Frame, r.Repeats)
	}
	if len(r.owed) > 0 {
		s.owed.send(r.Frame, r.owed)
	}
	s.owed.owe(r.ahead, ks.keys, ks.untimed)
	if len(r.owed) > 0 {
		return r, true
	}
	for k := range r.Frame.Keys() {
		if ks.keys.Contains(k) {
			return r, true
		}
	}
	return r, false
}

// takeOwed owes s the clocks that the streamers of replaced are owed, for the channels
// that s keeps. It does not take the stamps that they already got, since the reader of
// s can need those for other channels. It runs on the delta's goroutine, before s
// accepts a response.
func (s *streamer) takeOwed(replaced []*streamer) {
	ks := s.keys.Load()
	s.owedFor = ks
	for _, old := range replaced {
		if old.owedFor != old.keys.Load() {
			continue
		}
		for _, c := range old.owed.clocks {
			s.owed.owe(
				[]past{{key: c.by, clock: c.clock, end: c.end}},
				ks.keys,
				ks.untimed,
			)
		}
	}
}

// dropped clears the sent stamps of each clock that the streamer was owed in r, since
// the relay dropped r before the streamer got it.
func (s *streamer) dropped(r Response) { s.owed.unsend(r.owed) }

func (s *streamer) Flow(ctx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	ctx.Go(func(ctx context.Context) error {
		// Set demands only when the streamer starts, and before it connects to the
		// delta, or extreme load can deadlock it. With an open ack, ack blocks below
		// until the relay applies the demand to its taps, so the ack signals readiness.
		var ack chan struct{}
		if s.sendOpenAck {
			ack = make(chan struct{})
		}
		state := &demandState{}
		if err := s.relay.sendDemand(ctx, demand{
			addr:  s.addr,
			keys:  s.keys.Load().keys.Slice(),
			ack:   ack,
			state: state,
		}); err != nil {
			return err
		}
		// A change below this point can deadlock the relay.
		sub, disconnect, err := s.relay.connectToDelta(ctx, s, s.replaces)
		if err != nil {
			s.relay.removeDemand(s.addr, state)
			return err
		}
		// A restart after a panic connects again and replaces no streamer.
		s.replaces = nil
		defer func() {
			// Disconnect and drain the responses before the demands change, or the
			// relay can deadlock.
			disconnect()
			s.relay.removeDemand(s.addr, state)
		}()
		if s.sendOpenAck {
			if err := s.awaitOpenAck(ctx, ack); err != nil {
				return err
			}
		}
		return s.forward(ctx, sub, state)
	}, o.Signal...)
}

// sendMissed sends through send a missed marker for the drops whose buffered frames are
// among the first received frames, with the missed ranges of the streamer's channels.
// It returns whether drops remain that wait for later frames.
func (s *streamer) sendMissed(
	sub *subscriber,
	received uint64,
	send func(Response) error,
) (bool, error) {
	ranges, ok, pending := sub.takeMissed(received)
	if !ok {
		return pending, nil
	}
	keys := s.keys.Load().keys
	maps.DeleteFunc(ranges, func(k channel.Key, _ telem.TimeRange) bool {
		return !keys.Contains(k)
	})
	return pending, send(Response{Missed: true, MissedRanges: ranges})
}

// awaitOpenAck waits for the relay to confirm the opening demand, then signals
// readiness. The tapper filters in the demanded keys before the ack fires, so a write
// issued after the open ack is delivered.
func (s *streamer) awaitOpenAck(ctx context.Context, ack chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.relay.stopped:
		return errStopped
	case <-ack:
	}
	return signal.SendUnderContext(ctx, s.Out.Inlet(), Response{})
}

// forward applies key updates from the inlet and sends matching frames from responses
// until the context is canceled or the inlet closes. After a value on missed, it sends
// a missed marker once it has sent every frame buffered before the drop. Each response
// after a request counts it in Applied. When responses closes, it returns nil if
// another streamer replaced s, and errDropped if not.
func (s *streamer) forward(
	ctx context.Context,
	sub *subscriber,
	state *demandState,
) error {
	responses, missed := sub.responses, sub.missed
	// pendingAcks holds the ack channels of key updates the tapper has not applied
	// yet. The tapper applies demands in order, so the head always closes first.
	// Waiting here instead of blocking on the send keeps frames for live keys flowing
	// while an update propagates.
	var pendingAcks []chan struct{}
	lost := false
	// received counts the frames taken from responses. At the top of the loop, the
	// streamer has forwarded all of them.
	var received uint64
	// applied counts the requests since the open, which each response carries.
	applied := 0
	send := func(res Response) error {
		res.Applied = applied
		return signal.SendUnderContext(ctx, s.Out.Inlet(), res)
	}
	for {
		// Checking missed here, not only in the select, sends a marker right after
		// the frames due before it.
		if lost || len(missed) > 0 {
			var err error
			if lost, err = s.sendMissed(sub, received, send); err != nil {
				return err
			}
		}
		var nextAck chan struct{}
		if len(pendingAcks) > 0 {
			nextAck = pendingAcks[0]
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-missed:
			lost = true
		case <-nextAck:
			pendingAcks = pendingAcks[1:]
			if err := send(Response{Ack: true}); err != nil {
				return err
			}
		case req, ok := <-s.In.Outlet():
			if !ok {
				return nil
			}
			req.Keys = lo.Uniq(req.Keys)
			// The keys must change before the demand, so the delta accepts frames for
			// an added channel as soon as the relay taps it.
			s.setKeys(req.Keys, req.UntimedKeys)
			applied++
			d := demand{addr: s.addr, keys: req.Keys, state: state}
			if req.AckRequested {
				d.ack = make(chan struct{})
				pendingAcks = append(pendingAcks, d.ack)
			}
			if err := s.relay.sendDemand(ctx, d); err != nil {
				return err
			}
		case r, ok := <-responses:
			if !ok {
				// The select can take the closed responses before a pending signal.
				if len(missed) > 0 {
					if _, err := s.sendMissed(sub, received, send); err != nil {
						return err
					}
				}
				if sub.replaced {
					return nil
				}
				return errDropped
			}
			received++
			// A frame buffered before a key update can hold channels the streamer no
			// longer wants.
			keys := s.keys.Load()
			kept := dropRepeats(&r, keys.keys, keys.untimed)
			filtered := kept.KeepTimed(keys.keys, keys.untimed, r.owed)
			if filtered.Empty() {
				continue
			}
			if err := send(Response{
				Frame:   filtered,
				Group:   r.Group,
				Aligned: r.Aligned,
			}); err != nil {
				return err
			}
		}
	}
}

// dropRepeats returns the frame of r without the series of each clock of r.Repeats that
// the streamer is not owed and that no series of keys outside untimed, of another
// channel, names as its clock. It also drops from the series of those clocks the stamps
// that the streamer already got.
func dropRepeats(r *Response, keys, untimed set.Set[channel.Key]) frame.Frame {
	fr := r.Frame
	var drop channel.Keys
	for _, clock := range r.Repeats {
		if !slices.Contains(r.owed, clock) && !named(fr, clock, keys, untimed) {
			drop = append(drop, clock)
		}
	}
	if len(drop) > 0 {
		fr = fr.ExcludeKeys(drop)
	}
	return trimSent(fr, r.sent)
}

// named reports whether a series of fr of keys outside untimed, of another channel,
// names clock as its clock.
func named(fr frame.Frame, clock channel.Key, keys, untimed set.Set[channel.Key]) bool {
	for i, k := range fr.RawKeys() {
		if k != clock && !fr.ShouldExcludeRaw(i) && keys.Contains(k) &&
			!untimed.Contains(k) && channel.Key(fr.RawSeriesAt(i).Clock) == clock {
			return true
		}
	}
	return false
}
