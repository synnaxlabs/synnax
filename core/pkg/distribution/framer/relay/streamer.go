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

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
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
	sendOpenAck     bool
	missedRequested bool
	excludeGroups   []uint32
	committedOnly   bool
	// open holds the channels and the units of the config.
	open Request
	// units converts each frame that the streamer sends. Only its goroutine uses it.
	units *units.Reader
	// replaces holds the streamers that the streamer replaces when it first connects.
	replaces []*streamer
	// keys holds the streamer's channels. The streamer's goroutine changes them under
	// the relay's mu, so it alone may read them without mu.
	keys *keySets
	// owed holds the clocks that the streamer is owed for its keys, in the order of the
	// relayed frames. The relay's mu guards it.
	owed owed
	// settled holds the owed clocks that the frame in work brings. The relay's mu
	// guards it.
	settled channel.Keys
	// replaced is true once another streamer replaced the streamer, which then gets no
	// more frames. The relay's mu guards it.
	replaced bool
	buffer
}

// keySets holds the channels of a streamer and the untimed ones among them.
type keySets struct{ keys, untimed set.Set[channel.Key] }

func newKeySets(keys, untimed channel.Keys) *keySets {
	return &keySets{keys: set.New(keys...), untimed: set.New(untimed...)}
}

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
	// Units names the unit that the streamer sends each channel in.
	//
	// [OPTIONAL] - Defaults to the unit of each channel at the open.
	Units units.Selection
	// ExcludeGroups is a list of writer group IDs whose frames should be filtered out
	// before delivery. This is used by the telemetry bypass to prevent duplicate
	// delivery of frames that were already routed via the local bus.
	//
	// [OPTIONAL] - Defaults to empty.
	ExcludeGroups []uint32
	// CommittedOnly leaves out each frame with Committed unset.
	//
	// [OPTIONAL] - Defaults to false.
	CommittedOnly *bool
	// MissedRequested asks for a Response with Missed set after the relay drops frames
	// for the streamer.
	//
	// [OPTIONAL] - Defaults to false.
	MissedRequested *bool
	// Replaces holds streamers of the same relay that the new streamer takes the place
	// of. Each frame reaches them or the new streamer, never both: they send the frames
	// from before its connection and then end with no error, and it sends the later
	// ones. Its open ack means that they get no more frames. Keep their inlets open
	// until they end, or they lose the frames that they have not sent yet. One of them
	// that itself replaces others must have connected first, or those others go on and
	// get each later frame too.
	//
	// [OPTIONAL] - Defaults to empty.
	Replaces []Streamer
}

var _ config.Config[StreamerConfig] = StreamerConfig{}

// Override implements config.Config.
func (c StreamerConfig) Override(other StreamerConfig) StreamerConfig {
	c.Keys = override.Slice(c.Keys, other.Keys)
	c.UntimedKeys = override.Slice(c.UntimedKeys, other.UntimedKeys)
	if !other.Units.IsZero() {
		c.Units = other.Units
	}
	c.SendOpenAck = override.Nil(c.SendOpenAck, other.SendOpenAck)
	c.ExcludeGroups = override.Slice(c.ExcludeGroups, other.ExcludeGroups)
	c.CommittedOnly = override.Nil(c.CommittedOnly, other.CommittedOnly)
	c.MissedRequested = override.Nil(c.MissedRequested, other.MissedRequested)
	c.Replaces = override.Slice(c.Replaces, other.Replaces)
	return c
}

// Validate implements config.Config.
func (c StreamerConfig) Validate() error {
	v := validate.New()
	v.NotNil("send_open_ack", c.SendOpenAck)
	v.NotNil("committed_only", c.CommittedOnly)
	v.NotNil("missed_requested", c.MissedRequested)
	v.Exec(c.Units.Validate)
	return v.Error()
}

// NewStreamer opens a new Streamer for consuming real-time telemetry frames from the
// relay. Each subsequent StreamerConfig overrides the parameters specified in the
// previous config. See the StreamerConfig struct for information on required fields.
func (r *Relay) NewStreamer(cfgs ...StreamerConfig) (Streamer, error) {
	cfg, err := config.New(StreamerConfig{
		SendOpenAck:     new(false),
		CommittedOnly:   new(false),
		MissedRequested: new(false),
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &streamer{
		sendOpenAck:     *cfg.SendOpenAck,
		missedRequested: *cfg.MissedRequested,
		excludeGroups:   cfg.ExcludeGroups,
		committedOnly:   *cfg.CommittedOnly,
		relay:           r,
		keys:            newKeySets(cfg.Keys, cfg.UntimedKeys),
		open:            Request{Keys: cfg.Keys, Units: cfg.Units},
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
	return s, nil
}

// excludes reports whether the control group of res, or a missing commit, keeps res
// from the streamer.
func (s *streamer) excludes(res Response) bool {
	return res.Group != 0 && slices.Contains(s.excludeGroups, res.Group) ||
		s.committedOnly && !res.Committed
}

// demands reports whether fr holds any of the streamer's channels.
func (s *streamer) demands(fr frame.Frame) bool {
	for k := range fr.Keys() {
		if s.keys.keys.Contains(k) {
			return true
		}
	}
	return false
}

// takeOwed owes s the clocks that old is owed, for the channels that s keeps.
func (s *streamer) takeOwed(old *streamer) {
	ahead := make([]past, len(old.owed.clocks))
	for i, c := range old.owed.clocks {
		ahead[i] = past{key: c.by, clock: c.clock, end: c.end}
	}
	s.owed.owe(ahead, s.keys.keys, s.keys.untimed)
}

// Flow implements confluence.Flow.
func (s *streamer) Flow(ctx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	ctx.Go(s.serve, o.Signal...)
}

// Run implements confluence.Runner.
func (s *streamer) Run(ctx context.Context) error {
	defer s.Out.Close()
	return s.serve(ctx)
}

// serve connects to the relay, sends the open ack, and forwards frames until the inlet
// closes or ctx ends.
func (s *streamer) serve(ctx context.Context) error {
	rp := s.relay.resolver.Load()
	if rp == nil || *rp == nil {
		return errors.New("cannot open a streamer: no channel resolver configured")
	}
	s.units = units.NewReader(*rp)
	if err := s.units.Update(ctx, s.open.Units, s.open.Keys); err != nil {
		return err
	}
	if err := s.relay.connect(ctx, s); err != nil {
		return err
	}
	defer s.relay.disconnect(s)
	if s.sendOpenAck {
		if err := signal.SendUnderContext(
			ctx,
			s.Out.Inlet(),
			Response{Units: s.units.Selection()},
		); err != nil {
			return err
		}
	}
	return s.forward(ctx)
}

// sendMissed sends through send a missed marker for the drops whose buffered frames are
// among the first received frames, with the missed ranges of the streamer's channels.
// It returns whether drops remain that wait for later frames.
func (s *streamer) sendMissed(
	received uint64,
	send func(Response) error,
) (bool, error) {
	s.relay.mu.Lock()
	due, pending := s.takeDrops(received)
	s.relay.mu.Unlock()
	if len(due) == 0 {
		return pending, nil
	}
	ranges := due[0].ranges
	for _, d := range due[1:] {
		for key, tr := range d.ranges {
			addRange(ranges, key, tr)
		}
	}
	maps.DeleteFunc(ranges, func(k channel.Key, _ telem.TimeRange) bool {
		return !s.keys.keys.Contains(k)
	})
	return pending, send(Response{Missed: true, MissedRanges: ranges})
}

// forward applies key updates from the inlet and sends matching frames from the buffer
// until the context is canceled or the inlet closes. After a value on missed, it sends
// a missed marker once it has sent every frame buffered before the drop. Each response
// after a request counts it in Applied. When responses closes, it returns nil if
// another streamer replaced s, and errDropped if not.
func (s *streamer) forward(ctx context.Context) error {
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
		var err error
		// Checking missed here, not only in the select, sends a marker right after
		// the frames due before it.
		if lost || len(s.missed) > 0 {
			if lost, err = s.sendMissed(received, send); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.missed:
			lost = true
		case req, ok := <-s.In.Outlet():
			if !ok {
				return nil
			}
			if err = s.units.Update(ctx, req.Units, req.Keys); err != nil {
				return err
			}
			s.relay.setKeys(s, newKeySets(req.Keys, req.UntimedKeys))
			applied++
			if req.AckRequested {
				err = send(Response{Ack: true, Units: s.units.Selection()})
			}
		case r, ok := <-s.responses:
			if !ok {
				// The select can take the closed responses before a pending signal.
				if _, err = s.sendMissed(received, send); err != nil {
					return err
				}
				return s.err
			}
			received++
			fr := s.filter(r)
			if fr.Empty() {
				continue
			}
			if fr, err = s.units.Convert(ctx, fr); err != nil {
				return err
			}
			err = send(Response{Frame: fr, Group: r.Group, Aligned: r.Aligned})
		}
		if err != nil {
			return err
		}
	}
}

// filter returns the frame of r with only the series that the streamer wants.
func (s *streamer) filter(r Response) frame.Frame {
	// A frame buffered before a key update can hold channels the streamer no longer
	// wants, and samples of an added channel whose clocks it was not owed when the
	// relay buffered the frame. So it gets the keys that both sets hold.
	keys := s.keys.keys
	if r.accepted != s.keys {
		keys = keys.Difference(keys.Difference(r.accepted.keys))
	}
	return dropRepeats(&r, keys, s.keys.untimed).
		KeepTimed(keys, s.keys.untimed, r.owed)
}

// dropRepeats returns the frame of r without the series of each clock of r.Repeats that
// the streamer is not owed and that no series of keys outside untimed, of another
// channel, names as its clock. The kept series can hold stamps that the streamer
// already got, since its reader can need them again for the samples of another writer.
func dropRepeats(r *Response, keys, untimed set.Set[channel.Key]) frame.Frame {
	fr := r.Frame
	var drop channel.Keys
	for _, clock := range r.Repeats {
		if !slices.Contains(r.owed, clock) && !named(fr, clock, keys, untimed) {
			drop = append(drop, clock)
		}
	}
	if len(drop) == 0 {
		return fr
	}
	return fr.ExcludeKeys(drop)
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
