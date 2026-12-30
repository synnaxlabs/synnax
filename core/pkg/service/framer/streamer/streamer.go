// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package streamer streams live telemetry frames to clients, with calculated and
// downsampled channels.
package streamer

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type (
	Request         = Config
	Response        = framer.StreamerResponse
	Streamer        = confluence.Segment[Request, Response]
	responseSegment = confluence.Segment[Response, Response]
)

// MinKeepAlive is the fastest keep-alive cadence a streamer accepts. Faster cadences
// buy no useful detection latency and let a client multiply its per-stream send rate.
const MinKeepAlive = 2 * telem.Second

type Config struct {
	// Keys are the channels to stream live samples from.
	//
	// [OPTIONAL]
	Keys channel.Keys `json:"keys"`
	// UntimedKeys are the keys among Keys whose samples the streamer needs with no
	// time. A frame holds the time series of a clock only beside a series of a key
	// outside them that names the clock.
	//
	// [OPTIONAL]
	UntimedKeys channel.Keys `json:"untimed_keys"`
	// SendOpenAck sets whether an empty readiness response is sent once the relay has
	// applied the streamer's demands.
	//
	// [OPTIONAL]
	SendOpenAck bool `json:"send_open_ack"`
	// AckRequested asks for a response with Ack set once the relay applies this
	// request's Keys. A write issued after the ack is delivered, except on channels
	// leased to another node. Ignored on the open request; see SendOpenAck.
	//
	// [OPTIONAL]
	AckRequested bool `json:"ack_requested"`
	// MissedRequested asks for a response with Missed set after the Core drops frames
	// because the streamer fell behind, or after the subject's access changes. Applied
	// at open; ignored on later requests.
	//
	// [OPTIONAL]
	MissedRequested bool `json:"missed_requested"`
	// DownsampleFactor keeps the samples whose alignment is a multiple of n, and drops
	// a frame left with no samples. Of a calculation on a clock of its own, it keeps
	// the first sample of the stream and each n-th one after it. Values below 2 keep
	// every sample. A factor above 1 takes no video channel, since a video frame needs
	// each frame before it.
	//
	// [OPTIONAL]
	DownsampleFactor uint32 `json:"downsample_factor"`
	// ThrottleRate caps the rate at which frames are delivered. A period sends at most
	// one frame of writers and one frame of calculations. Zero disables throttling.
	//
	// [OPTIONAL]
	ThrottleRate telem.Rate `json:"throttle_rate"`
	// ExcludeGroups are writer group IDs whose frames are filtered out before delivery
	// (see relay ExcludeGroups).
	//
	// [OPTIONAL]
	ExcludeGroups []uint32 `json:"exclude_groups"`
	// KeepAlive is the interval at which the wire sender emits empty keep-alive
	// responses so the client can detect a silently dead connection. Zero disables
	// them. Applied at open; ignored on later requests.
	//
	// [OPTIONAL]
	KeepAlive telem.TimeSpan `json:"keep_alive"`
	// Backlog is the most responses that wait for a slow reader before the relay drops
	// frames. A response that holds only video does not count. Applied at open; ignored
	// on later requests. No client sets it.
	//
	// [OPTIONAL] - Defaults to 1, so a reader inside the Core acts on recent samples.
	Backlog int `json:"-"`
	// CommittedOnly leaves out the samples that a read does not find yet, since their
	// writer only streams or commits later. Applied at open; ignored on later requests.
	// No client sets it.
	//
	// [OPTIONAL] - Defaults to false.
	CommittedOnly bool `json:"-"`
	// Units is the unit that the streamer gives each channel in. A later request can
	// name a unit for each of its Keys. A channel that it does not name keeps its unit,
	// and a new one takes the unit that the channel has then.
	//
	// [OPTIONAL] - Defaults to the unit that each channel has at the open.
	Units framer.UnitSelection `json:"units"`
}

var _ config.Config[Config] = Config{}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.Exec(func() error { return throttleRateError(c.ThrottleRate) })
	if c.KeepAlive != 0 {
		v.GreaterThanEq("keep_alive", c.KeepAlive, MinKeepAlive)
	}
	validateUntimed(v, c.Keys, c.UntimedKeys)
	v.Exec(c.Units.Validate)
	v.GreaterThanEq("backlog", c.Backlog, 0)
	v.LessThanEq("backlog", c.Backlog, ResponseBufferSize)
	return v.Error()
}

// throttleRateError returns an error when rate is negative, is above telem.MaxRate, or
// has a period longer than telem.TimeSpanMax.
func throttleRateError(rate telem.Rate) error {
	v := validate.New()
	if v.GreaterThanEq("throttle_rate", rate, 0) || rate == 0 {
		return v.Error()
	}
	if !v.LessThanEq("throttle_rate", rate, telem.MaxRate) {
		v.Ternaryf(
			"throttle_rate",
			float64(telem.Second)/float64(rate) > float64(telem.TimeSpanMax),
			"must have a period of at most %s",
			telem.TimeSpanMax,
		)
	}
	return v.Error()
}

// validateUntimed adds an error to v for each key of untimed that keys does not hold.
func validateUntimed(v *validate.Validator, keys, untimed channel.Keys) {
	requested := keys.Lookup(len(untimed))
	for _, key := range untimed {
		v.Ternaryf(
			"untimed_keys",
			!requested.Contains(key),
			"channel %d is not requested",
			key,
		)
	}
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Keys = override.Slice(c.Keys, other.Keys)
	c.UntimedKeys = override.Slice(c.UntimedKeys, other.UntimedKeys)
	c.SendOpenAck = other.SendOpenAck
	c.MissedRequested = other.MissedRequested
	c.DownsampleFactor = override.Numeric(c.DownsampleFactor, other.DownsampleFactor)
	c.ThrottleRate = override.Numeric(c.ThrottleRate, other.ThrottleRate)
	c.ExcludeGroups = override.Slice(c.ExcludeGroups, other.ExcludeGroups)
	c.KeepAlive = override.Numeric(c.KeepAlive, other.KeepAlive)
	c.Backlog = override.Numeric(c.Backlog, other.Backlog)
	c.CommittedOnly = c.CommittedOnly || other.CommittedOnly
	c.Units = override.If(c.Units, other.Units, !other.Units.IsZero())
	return c
}

func (c Config) distribution() framer.StreamerConfig {
	return framer.StreamerConfig{
		Keys:          c.Keys,
		UntimedKeys:   c.UntimedKeys,
		SendOpenAck:   &c.SendOpenAck,
		ExcludeGroups: c.ExcludeGroups,
		CommittedOnly: &c.CommittedOnly,
		// The video stage needs each marker, and drops those that nobody asked for.
		MissedRequested: new(true),
		Units:           c.Units,
	}
}

// ServiceConfig is the configuration for opening a new streamer service.
type ServiceConfig struct {
	// DB is used to look up the data types of downsampled channels.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Calculation updates the calculation request manager with the requested keys.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Channel retrieves channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer is the underlying framer service to stream telemetry frames.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Now returns the current time.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

func (cfg ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	cfg.Calculation = override.Nil(cfg.Calculation, other.Calculation)
	cfg.Channel = override.Nil(cfg.Channel, other.Channel)
	cfg.Framer = override.Nil(cfg.Framer, other.Framer)
	cfg.DB = override.Nil(cfg.DB, other.DB)
	cfg.Now = override.Nil(cfg.Now, other.Now)
	return cfg
}

func (cfg ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("calculation", cfg.Calculation)
	v.NotNil("channel", cfg.Channel)
	v.NotNil("framer", cfg.Framer)
	v.NotNil("db", cfg.DB)
	v.NotNil("now", cfg.Now)
	return v.Error()
}

// Service is the service layer entry point for using streamers to stream telemetry
// frames.
type Service struct{ cfg ServiceConfig }

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{Now: telem.Now}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

var (
	distAddr       address.Address = "distribution"
	utAddr         address.Address = "updater_transform"
	downsampleAddr address.Address = "downsample"
	throttleAddr   address.Address = "throttle"
	videoAddr      address.Address = "video"
)

const (
	// ResponseBufferSize is the most responses that each stage of a streamer buffers.
	// The last stage buffers Config.Backlog, and does not count a response that holds
	// only video.
	ResponseBufferSize = 200
	// BufferSize is the most responses that a streamer buffers: one ResponseBufferSize
	// each for the downsample stage, the throttle stage, and the video stage. A reader
	// adds no buffer of its own, since video limits hold only in the video stage.
	BufferSize        = 3 * ResponseBufferSize
	requestBufferSize = 10
)

func (s *Service) New(ctx context.Context, cfgs ...Config) (Streamer, error) {
	cfg, err := config.New(Config{Backlog: 1}, cfgs...)
	if err != nil {
		return nil, err
	}
	if err = s.validateDownsampled(ctx, cfg.DownsampleFactor, cfg.Keys); err != nil {
		return nil, err
	}
	p := plumber.New()
	video := newVideoQueue(cfg, s.cfg.Now)
	dist, err := s.cfg.Framer.NewStreamer(cfg.distribution())
	if err != nil {
		return nil, err
	}
	p.SetSegment(distAddr, dist)
	ut, err := s.newCalculationUpdaterTransform(ctx, cfg, video)
	if err != nil {
		return nil, err
	}
	p.SetSegment(utAddr, ut)
	p.MustConnect[framer.StreamerRequest](utAddr, distAddr, requestBufferSize)
	routeOutletFrom := distAddr
	if cfg.DownsampleFactor > 1 {
		p.SetSegment(downsampleAddr, newDownsampler(cfg))
		p.MustConnect[Response](routeOutletFrom, downsampleAddr, ResponseBufferSize)
		routeOutletFrom = downsampleAddr
	}
	if cfg.ThrottleRate > 0 {
		p.SetSegment(throttleAddr, newThrottle(cfg))
		p.MustConnect[Response](routeOutletFrom, throttleAddr, ResponseBufferSize)
		routeOutletFrom = throttleAddr
	}
	p.SetSegment(videoAddr, video)
	p.MustConnect[Response](routeOutletFrom, videoAddr, 1)
	return &plumber.Segment[Request, Response]{
		Pipeline:         p,
		RouteInletsTo:    []address.Address{utAddr},
		RouteOutletsFrom: []address.Address{videoAddr},
	}, nil
}

func (s *Service) newCalculationUpdaterTransform(
	ctx context.Context,
	cfg Config,
	video *videoQueue,
) (confluence.Segment[Request, framer.StreamerRequest], error) {
	ut := &calculationUpdaterTransform{
		Instrumentation: s.cfg.Instrumentation,
		calcManager:     s.cfg.Calculation.OpenRequestManager(),
		validate: func(ctx context.Context, keys channel.Keys) error {
			return s.validateDownsampled(ctx, cfg.DownsampleFactor, keys)
		},
		stage: video.stage,
	}
	ut.Transform = ut.transform
	if err := ut.calcManager.Set(ctx, cfg.Keys); err != nil {
		return nil, errors.Join(err, ut.calcManager.Close())
	}
	return ut, nil
}

// validateDownsampled returns an error when factor drops samples and keys holds a video
// channel, since the frames that remain do not decode.
func (s *Service) validateDownsampled(
	ctx context.Context,
	factor uint32,
	keys channel.Keys,
) error {
	if factor <= 1 || len(keys) == 0 {
		return nil
	}
	var video []channel.Channel
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Where(channel.MatchDataTypes(telem.VideoT)).
			Entries(&video).
			Exec(ctx, snap)
	}); err != nil {
		return err
	}
	v := validate.New()
	for _, ch := range video {
		v.Ternaryf(
			"downsample_factor", true, "cannot downsample video channel %d", ch.Key(),
		)
	}
	return v.Error()
}
