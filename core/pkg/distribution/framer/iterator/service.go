// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"context"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Config the configuration for opening an Iterator or StreamIterator.
type Config struct {
	// Keys are the keys of the channels to iterator over. At least one key must be
	// specified. An iterator cannot iterate over non-calculated virtual channels or
	// free channels, and calls to Open or NewStream will return an error when
	// attempting to iterate over channels of these types.
	//
	// [REQUIRED] - must have at least one key.
	Keys channel.Keys
	// Bounds sets the time range to iterate over. This time range must be valid i.e.,
	// the start value must be before or equal to the end value.
	//
	// [REQUIRED]
	Bounds telem.TimeRange
	// ChunkSize sets the most samples of each channel that a Next or Prev with AutoSpan
	// reads. A read of many channels reads fewer, so that a response stays small.
	//
	// [OPTIONAL]
	ChunkSize int64
	// Reduction reduces the samples of each channel read from storage.
	//
	// [OPTIONAL]
	Reduction telem.Reduction
	// UntimedKeys are the keys among Keys that the iterator sends with no time. Each
	// series of another channel comes with the stamps of its clock for the same
	// alignments, unless Keys holds a channel with the key of that clock, as an
	// upgraded store can. Such a channel sends each of its samples once, and they can
	// come in another frame than the series that they time.
	//
	// [OPTIONAL]
	UntimedKeys channel.Keys
}

// Validate ensures that Keys is non-empty and contains no free channels, which cannot
// be iterated over as they have no underlying storage.
func (cfg Config) Validate() error {
	v := validate.New()
	if v.NotEmptySlice("keys", cfg.Keys) {
		return v.Error()
	}
	for _, k := range cfg.Keys {
		if k.Free() {
			return errors.Wrapf(
				validate.ErrValidation,
				"cannot read from free channel %v",
				k,
			)
		}
	}
	return v.Error()
}

// ServiceConfig is the configuration for opening the iterator Service, the main
// entrypoint for using iterators.
type ServiceConfig struct {
	// TS is the underlying storage layer time-series database for reading frames.
	//
	// [REQUIRED]
	TS *cesium.DB
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (cfg ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	cfg.TS = override.Nil(cfg.TS, other.TS)
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	return cfg
}

// Validate implements config.Config.
func (cfg ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("ts", cfg.TS)
	return v.Error()
}

// Service is the distribution layer entry point for using iterators within Synnax.
// Iterators allow for reading chunks of historical data from channels.
type Service struct {
	// resolver finds the virtual channels of a read. Set once at startup via
	// SetChannelResolver; an open fails until it is set.
	resolver atomic.Pointer[channel.Resolver]
	cfg      ServiceConfig
}

// SetChannelResolver injects the resolver that finds the virtual channels of a read. It
// must be called before opening iterators.
func (s *Service) SetChannelResolver(r channel.Resolver) { s.resolver.Store(&r) }

// NewService opens a new iterator service using the provided configuration. If the
// configuration is invalid, NewService returns a nil service and an error.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Open opens a new iterator for reading historical data from channels. If the returned
// error is nil, the iterator must be closed after use. For information on configuration
// parameters, see the IteratorConfig struct. The iterator stops when ctx ends, so ctx
// must outlive every use of it.
//
// The returned iterator uses a synchronous, method-based model. For a channel-based
// iterator model, use NewStream.
func (s *Service) Open(ctx context.Context, cfg Config) (*Iterator, error) {
	stream, err := s.NewStream(ctx, cfg)
	if err != nil {
		return nil, err
	}
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(s.cfg.Instrumentation),
	)
	req := confluence.NewStream[Request]()
	// One slot lets the stream read its next chunk while the caller takes the last.
	res := confluence.NewStream[Response](1)
	stream.InFrom(req)
	stream.OutTo(res)
	stream.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.CancelOnFail(),
		confluence.RecoverWithErrOnPanic(),
	)
	return &Iterator{pipeline: Pipeline{
		Requests:  req,
		Responses: res,
		Shutdown:  cancel,
		WaitGroup: sCtx,
	}}, nil
}

// ClockGroups returns keys in groups whose samples in tr are on the same clocks, or in
// all of the history when tr is zero. The keys with no samples there form one group.
// The groups are in the order of their first key.
func (s *Service) ClockGroups(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) ([]channel.Keys, error) {
	stored, err := s.cfg.TS.ClockGroups(ctx, keys.Uint32(), tr)
	if err != nil {
		return nil, err
	}
	return keysOfGroups(stored), nil
}

// LatestClockGroups returns keys in groups by the clock of the newest sample of each
// key. The keys with no sample, and those whose newest sample storage cannot read, form
// the last group. The other groups are in the order of their first key.
func (s *Service) LatestClockGroups(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Keys, error) {
	stored, err := s.cfg.TS.LatestClockGroups(ctx, keys.Uint32())
	if err != nil {
		return nil, err
	}
	return keysOfGroups(stored), nil
}

func keysOfGroups(groups [][]cesium.ChannelKey) []channel.Keys {
	return lo.Map(groups, func(group []cesium.ChannelKey, _ int) channel.Keys {
		return channel.KeysFromUint32(group)
	})
}

// NewStream returns an iterator for reading historical data from channels. The returned
// StreamIterator is a confluence.Segment that uses a channel-based interface, where
// requests are sent through an input stream, and responses are received through an
// output stream.
func (s *Service) NewStream(ctx context.Context, cfg Config) (StreamIterator, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.Keys = cfg.Keys.Unique()
	return s.newStorage(ctx, cfg)
}
