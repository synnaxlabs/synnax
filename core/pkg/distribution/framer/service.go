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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/deleter"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type (
	// DeletePreview is what a delete takes and frees.
	DeletePreview = cesium.DeletePreview
	// DiskUsage is the disk space that the samples of channels use.
	DiskUsage = cesium.DiskUsage
	// Usage is the disk space of samples.
	Usage = cesium.Usage
)

// Service is the distribution layer interface for reading, writing, and streaming
// telemetry frames through Synnax. The service provides access to three APIs: writers
// for writing data, iterators for reading historical data, and streamers for consuming
// real-time data.
//
// To create a new service, call OpenService with a valid ServiceConfig. Streamers
// need Run to run.
type Service struct {
	relay    *relay.Relay
	writer   *writer.Service
	iterator *iterator.Service
	deleter  *deleter.Service
	cfg      ServiceConfig
}

// ServiceConfig is the configuration for the Service.
type ServiceConfig struct {
	// TS is the underlying storage time-series database for reading and writing
	// telemetry.
	//
	// [REQUIRED]
	TS *cesium.DB
	// DiskFull is writer.ServiceConfig.DiskFull.
	//
	// [OPTIONAL] - Defaults to a disk that is never full.
	DiskFull func() bool
	// Instrumentation is used for logging, tracing, etc.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("ts", c.TS)
	return v.Error()
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.TS = override.Nil(c.TS, other.TS)
	c.DiskFull = override.Nil(c.DiskFull, other.DiskFull)
	return c
}

const writePipelineBuffer = 4000

// OpenService opens a new service using the provided configuration(s). Fields defined
// in each subsequent configuration override those in previous configurations. See the
// ServiceConfig struct for information required fields.
//
// Returns the Service and a nil error if opened successfully, and a nil Service and
// non-nil error if the configuration is invalid or another error occurs.
func OpenService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg}
	if s.iterator, err = iterator.NewService(iterator.ServiceConfig{
		Instrumentation: cfg.Child("iterator"),
		TS:              cfg.TS,
	}); err != nil {
		return nil, err
	}
	writes := confluence.NewStream[relay.Response](writePipelineBuffer)
	if s.relay, err = relay.Open(relay.Config{
		Instrumentation: cfg.Child("relay"),
		Writes:          writes,
	}); err != nil {
		return nil, err
	}
	if s.writer, err = writer.NewService(writer.ServiceConfig{
		Instrumentation: cfg.Child("writer"),
		TS:              cfg.TS,
		Writes:          writes,
		RelayStopped:    s.relay.Stopped(),
		DiskFull:        cfg.DiskFull,
	}); err != nil {
		return nil, err
	}
	if s.deleter, err = deleter.NewService(deleter.ServiceConfig{
		TS: cfg.TS,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Run runs the relay that streamers read from until ctx ends, then stops every
// streamer and returns. A second Run returns an error.
func (s *Service) Run(ctx context.Context) error { return s.relay.Run(ctx) }

// Close fails streamers that wait for a Run that has not started, and makes a later
// Run fail. Close while Run runs returns an error.
func (s *Service) Close() error { return s.relay.Close() }

// OpenIterator opens a new iterator for reading historical data from channels. If the
// returned error is nil, the iterator must be closed after use. For information on
// configuration parameters, see the IteratorConfig struct.
//
// The returned iterator uses a synchronous, method-based model. For a channel-based
// iterator model, use NewStreamIterator.
func (s *Service) OpenIterator(
	ctx context.Context,
	cfg IteratorConfig,
) (*Iterator, error) {
	return s.iterator.Open(ctx, cfg)
}

// NewStreamIterator returns an iterator for reading historical data from channels. The
// returned StreamIterator is a confluence.Segment that uses a channel-based interface,
// where requests are sent through an input stream, and responses are received through
// an output stream.
func (s *Service) NewStreamIterator(
	ctx context.Context,
	cfg IteratorConfig,
) (StreamIterator, error) {
	return s.iterator.NewStream(ctx, cfg)
}

// ClockGroups returns keys in groups whose samples in tr are on the same clocks, or in
// all of the history when tr is zero. One iterator can read a group with chunks of the
// same time. The keys with no samples there form one group, and the groups are in the
// order of their first key.
func (s *Service) ClockGroups(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) ([]channel.Keys, error) {
	return s.iterator.ClockGroups(ctx, keys, tr)
}

// LatestClockGroups returns keys in groups by the clock of the newest sample of each
// key. The keys with no sample, and those whose newest sample storage cannot read, form
// the last group. The other groups are in the order of their first key.
func (s *Service) LatestClockGroups(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Keys, error) {
	return s.iterator.LatestClockGroups(ctx, keys)
}

// OpenWriter opens a new writer for writing data to channels. If the returned error is
// nil, the writer must be closed after use. For information on configuration
// parameters, see the WriterConfig struct.
//
// The returned writer uses a synchronous, method-based model. For a channel-based
// writer model, use NewStreamWriter.
func (s *Service) OpenWriter(ctx context.Context, cfg WriterConfig) (*Writer, error) {
	return s.writer.Open(ctx, cfg)
}

// NewStreamWriter returns a writer for writing data to channels. The returned writer is
// a confluence.Segment that uses a channel-based interface, where requests are sent
// through an input stream, and responses are received through an output stream.
func (s *Service) NewStreamWriter(
	ctx context.Context,
	cfg WriterConfig,
) (StreamWriter, error) {
	return s.writer.NewStream(ctx, cfg)
}

// NewTimedStreamWriter returns a writer as NewStreamWriter does, and also the clock
// that storage picked for each stored channel of the writer.
func (s *Service) NewTimedStreamWriter(
	ctx context.Context,
	cfg WriterConfig,
) (StreamWriter, writer.PickedClocks, error) {
	return s.writer.NewTimedStream(ctx, cfg)
}

// NewStreamer returns a streamer that delivers live writes to the channels in cfg as
// they occur. The returned Streamer is a confluence.Segment that uses a channel-based
// interface, where requests are sent through an input stream, and responses are
// received through an output stream.
func (s *Service) NewStreamer(cfg StreamerConfig) (Streamer, error) {
	return s.relay.NewStreamer(cfg)
}

// SetChannelResolver injects the resolver that the iterator, writer, and deleter
// services use to look up the records of channels. It must be called before opening
// iterators or writers, or deleting time ranges of channels that are not free.
func (s *Service) SetChannelResolver(resolver channel.Resolver) {
	s.iterator.SetChannelResolver(resolver)
	s.writer.SetChannelResolver(resolver)
	s.deleter.SetChannelResolver(resolver)
}

// SetClocks injects what tells which clocks a delete of a time range can cut. It must
// be called before deleting time ranges of samples that a clock times.
func (s *Service) SetClocks(clocks deleter.Clocks) { s.deleter.SetClocks(clocks) }

// ClaimDelete claims keys, the stored and leased virtual channels of a delete, and
// returns the function that releases the claim, which the caller calls once. While the
// claim holds, a writer open on one of keys waits. ClaimDelete fails with an error that
// wraps cesium.ErrOpen when a writer holds one of keys.
func (s *Service) ClaimDelete(keys channel.Keys) (release func(), err error) {
	return s.writer.ClaimDelete(keys)
}

// ControlStates returns the state of control over each channel that a writer controls.
func (s *Service) ControlStates() []writer.ControlState {
	return s.writer.ControlStates()
}

// OnControlUpdate calls handler with each batch of control transfers between writers.
func (s *Service) OnControlUpdate(
	handler func(context.Context, writer.ControlUpdate),
) observe.Disconnect {
	return s.writer.OnControlUpdate(handler)
}

// DeleteTimeRange deletes timeRanges in the specified channels, as
// cesium.DB.DeleteTimeRange does. It keeps the newest saved sample of a channel that a
// writer records, and the writer goes on. It fails with control.ErrUnauthorized, naming
// the writer, when a persist only writer holds part of a time range, and with
// validate.ErrValidation, naming the channel, when a time range holds both samples that
// a writer records and stored samples that are newer than them.
func (s *Service) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) error {
	return s.deleteTimeRanges(ctx, s.deleter.DeleteTimeRange, keys, timeRanges)
}

// ExpireTimeRange deletes as DeleteTimeRange does, for a caller that keeps samples only
// for a time, once that time ends. OnHistoryChange reports the delete as
// HistoryExpired.
func (s *Service) ExpireTimeRange(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) error {
	return s.deleteTimeRanges(ctx, s.deleter.ExpireTimeRange, keys, timeRanges)
}

// deleteTimeRanges deletes timeRanges in keys with del, a delete of the deleter.
func (s *Service) deleteTimeRanges(
	ctx context.Context,
	del func(context.Context, channel.Keys, ...telem.TimeRange) error,
	keys channel.Keys,
	timeRanges []telem.TimeRange,
) error {
	return s.writer.NameHolder(del(ctx, keys, timeRanges...))
}

// PreviewDelete returns what a DeleteTimeRange of keys over each of timeRanges takes
// and frees, and how much of it lies in each of inside. It reads no sample, so the
// sizes are estimates. It deletes nothing and never makes a write wait.
func (s *Service) PreviewDelete(
	ctx context.Context,
	keys channel.Keys,
	timeRanges, inside []telem.TimeRange,
) (DeletePreview, error) {
	return s.deleter.PreviewDelete(ctx, keys, timeRanges, inside)
}

// DiskUsage returns the disk space of the samples of keys in timeRanges, or at any time
// when there is none, by the estimate of cesium.DB.DiskUsage. A channel with no stored
// data uses nothing.
func (s *Service) DiskUsage(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) (DiskUsage, error) {
	return s.cfg.TS.DiskUsage(ctx, keys.Uint32(), timeRanges...)
}

// StreamerBufferSize returns the most frames that the relay holds for each streamer
// before it drops them.
func (s *Service) StreamerBufferSize() int { return s.relay.StreamerBufferSize() }
