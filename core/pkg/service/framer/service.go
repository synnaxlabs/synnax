// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package framer provides the service-level types for writing, reading, and streaming
// telemetry data through Synnax. This extends the distribution-layer framer service
// with calculated channel functionality, throttling, and other features.
package framer

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	live "github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type (
	Frame                   = framer.Frame
	Iterator                = iterator.Iterator
	IteratorResponseVariant = iterator.ResponseVariant
	IteratorRequest         = iterator.Request
	IteratorResponse        = iterator.Response
	StreamIterator          = iterator.StreamIterator
	Writer                  = writer.Writer
	WriterCommand           = writer.Command
	WriterConfig            = writer.Config
	WriterMode              = writer.Mode
	WriterRequest           = writer.Request
	WriterResponse          = writer.Response
	WriterLate              = writer.Late
	StreamWriter            = writer.StreamWriter
	PickedClocks            = writer.PickedClocks
	IteratorConfig          = iterator.Config
	StreamerConfig          = streamer.Config
	StreamerRequest         = streamer.Request
	StreamerResponse        = streamer.Response
	Streamer                = streamer.Streamer
	HistoryChange           = framer.HistoryChange
	MixedUnitsError         = framer.MixedUnitsError
	UnitReader              = framer.UnitReader
	UnitSelection           = framer.UnitSelection
	Usage                   = framer.Usage
	// ControlState is the control state of a channel: the subject that controls it, and
	// the authority of the subject.
	ControlState = control.State[channel.Key]
	// ControlUpdate is a batch of transfers of control that occurred atomically.
	ControlUpdate = control.Update[channel.Key]
)

const StreamerResponseBufferSize = streamer.ResponseBufferSize

const (
	IteratorResponseVariantAck     = iterator.ResponseVariantAck
	IteratorResponseVariantData    = iterator.ResponseVariantData
	IteratorCommandNext            = iterator.CommandNext
	IteratorCommandPrev            = iterator.CommandPrev
	IteratorCommandSeekFirst       = iterator.CommandSeekFirst
	IteratorCommandSeekLast        = iterator.CommandSeekLast
	IteratorCommandSeekLE          = iterator.CommandSeekLE
	IteratorCommandSeekGE          = iterator.CommandSeekGE
	IteratorCommandValid           = iterator.CommandValid
	IteratorCommandError           = iterator.CommandError
	IteratorCommandSetBounds       = iterator.CommandSetBounds
	IteratorAutoSpan               = iterator.AutoSpan
	HistoryAdded                   = framer.HistoryAdded
	HistoryDeleted                 = framer.HistoryDeleted
	HistoryLost                    = framer.HistoryLost
	HistoryExpired                 = framer.HistoryExpired
	WriterCommandOpen              = writer.CommandOpen
	WriterCommandWrite             = writer.CommandWrite
	WriterCommandCommit            = writer.CommandCommit
	WriterCommandSetAuthority      = writer.CommandSetAuthority
	WriterCommandEndDomain         = writer.CommandEndDomain
	WriterModePersistStream        = writer.ModePersistStream
	WriterModePersistOnly          = writer.ModePersistOnly
	WriterLateOutcomeOld           = writer.LateOutcomeOld
	WriterModeStreamOnly           = writer.ModeStreamOnly
	AlwaysIndexPersistOnAutoCommit = writer.AlwaysIndexPersistOnAutoCommit
)

// ServiceConfig is the configuration for opening a framer Service. All fields are
// required except the embedded Instrumentation.
type ServiceConfig struct {
	// DB holds the channels, and stores the statuses of calculations.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Framer is the distribution-layer framer service this service extends.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel resolves channel metadata.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation holds the calculation of each calculated channel.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// ChannelGraph reconciles calculated channel definitions and owns their statuses.
	// The calculation service subscribes to it and reports through it.
	//
	// [REQUIRED]
	ChannelGraph *calcgraph.Graph
	// Reserved reports whether only the Core writes a channel. OpenWriter and
	// NewStreamWriter refuse a reserved channel.
	//
	// [OPTIONAL] - no channel is reserved.
	Reserved func(channel.Key) bool
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("framer", c.Framer)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("channel_graph", c.ChannelGraph)
	return v.Error()
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.ChannelGraph = override.Nil(c.ChannelGraph, other.ChannelGraph)
	c.Reserved = override.Nil(c.Reserved, other.Reserved)
	return c
}

// Service is the service-layer entry point for reading, writing, streaming, and
// deleting telemetry. It composes the writer, iterator, streamer, and calculation
// services behind a single handle.
type Service struct {
	closer      io.MultiCloser
	calculation *live.Service
	streamer    *streamer.Service
	iterator    *iterator.Service
	writer      *writer.Service
	cfg         ServiceConfig
}

// OpenService opens a framer Service from the provided configuration. All fields are
// required. It wires up calculation-backed streaming and iteration.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{cfg: cfg}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.writer, err = writer.NewService(writer.ServiceConfig{
		Instrumentation: cfg.Child("writer"),
		Framer:          cfg.Framer,
		Channel:         cfg.Channel,
		DB:              cfg.DB,
		Reserved:        cfg.Reserved,
	}); !ok(err, nil) {
		return nil, err
	}
	if s.iterator, err = iterator.NewService(iterator.ServiceConfig{
		Instrumentation: cfg.Child("iterator"),
		Framer:          cfg.Framer,
		Channel:         cfg.Channel,
		Calculation:     cfg.Calculation,
		DB:              cfg.DB,
	}); !ok(err, nil) {
		return nil, err
	}
	if s.calculation, err = live.OpenService(live.ServiceConfig{
		Instrumentation: cfg.Child("calculation"),
		DB:              cfg.DB,
		Channel:         cfg.Channel,
		Calculation:     cfg.Calculation,
		Framer:          cfg.Framer,
		Writer:          s.writer,
		Iterator:        s.iterator,
		ChannelGraph:    cfg.ChannelGraph,
	}); !ok(err, s.calculation) {
		return nil, err
	}
	if s.streamer, err = streamer.NewService(streamer.ServiceConfig{
		Instrumentation: cfg.Child("streamer"),
		DB:              cfg.DB,
		Framer:          cfg.Framer,
		Channel:         cfg.Channel,
		Calculation:     s.calculation,
	}); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// OpenWriter opens a buffered Writer for the channels in cfg starting at cfg.Start. The
// caller must Close the returned Writer to release its control over its channels. It
// returns an error if cfg is invalid, any channel in cfg.Keys cannot be resolved, or
// any channel in cfg.Keys is reserved.
func (s *Service) OpenWriter(ctx context.Context, cfg WriterConfig) (*Writer, error) {
	return s.writer.Open(ctx, cfg)
}

// NewStreamWriter opens a StreamWriter for the channels in cfg, driven through
// confluence inlet requests and outlet responses. It returns an error if cfg is
// invalid, any channel in cfg.Keys cannot be resolved, or any channel in cfg.Keys is
// reserved.
func (s *Service) NewStreamWriter(
	ctx context.Context, cfg WriterConfig,
) (StreamWriter, error) {
	return s.writer.NewStream(ctx, cfg)
}

// NewTimedStreamWriter opens a StreamWriter as NewStreamWriter does, and also returns
// what the open settled.
func (s *Service) NewTimedStreamWriter(
	ctx context.Context, cfg WriterConfig,
) (StreamWriter, writer.Opened, error) {
	return s.writer.NewTimedStream(ctx, cfg)
}

// OpenIterator opens a buffered Iterator that reads telemetry from the channels in cfg
// over cfg.Bounds. The caller must Close the returned Iterator, which stops when ctx
// ends. It returns an error if cfg is invalid or any channel in cfg.Keys cannot be
// resolved.
func (s *Service) OpenIterator(
	ctx context.Context, cfg IteratorConfig,
) (*Iterator, error) {
	return s.iterator.Open(ctx, cfg)
}

// NewStreamIterator opens a StreamIterator over the channels in cfg, driven through
// confluence inlet requests and outlet responses. It returns an error if cfg is invalid
// or any channel in cfg.Keys cannot be resolved.
func (s *Service) NewStreamIterator(
	ctx context.Context, cfg IteratorConfig,
) (StreamIterator, error) {
	return s.iterator.NewStream(ctx, cfg)
}

// ClockGroups returns keys in groups whose samples in tr are on the same clocks, or in
// all of the history when tr is zero. The keys with no samples there form one group.
func (s *Service) ClockGroups(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) ([]channel.Keys, error) {
	return s.cfg.Framer.ClockGroups(ctx, keys, tr)
}

// LatestClockGroups returns keys in groups by the clock of the newest sample of each
// key. The keys with no sample, and those whose newest sample storage cannot read, form
// the last group.
func (s *Service) LatestClockGroups(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Keys, error) {
	return s.cfg.Framer.LatestClockGroups(ctx, keys)
}

// NewUnitReader returns a reader that converts the samples of keys, each into the unit
// that selection names, or the unit that the channel has now. It fails as
// framer.Service.NewUnitReader does.
func (s *Service) NewUnitReader(
	ctx context.Context,
	selection UnitSelection,
	keys channel.Keys,
) (*UnitReader, error) {
	return s.cfg.Framer.NewUnitReader(ctx, selection, keys)
}

// FixUnits returns a selection that names the unit of each of keys: the one that
// selection names, or the one that the channel has now. Readers that open with it at
// different times give the same numbers. It returns an error wrapping
// validate.ErrValidation when selection is not valid, or names a unit that a channel
// does not have.
func (s *Service) FixUnits(
	ctx context.Context,
	selection UnitSelection,
	keys channel.Keys,
) (UnitSelection, error) {
	r, err := s.cfg.Framer.NewUnitReader(ctx, selection, keys)
	if err != nil {
		return UnitSelection{}, err
	}
	return r.Selection(), nil
}

// MixedUnits returns two units, as text, when the samples of ch in ranges do not come
// as numbers in one unit under selection, and none otherwise. It returns the errors of
// FixUnits.
func (s *Service) MixedUnits(
	ctx context.Context,
	selection UnitSelection,
	ch channel.Channel,
	ranges []telem.TimeRange,
) ([]string, error) {
	if len(ch.Units) == 0 {
		return nil, nil
	}
	var keys []uint16
	if ch.Virtual {
		keys = append(keys, uint16(ch.Unit))
	}
	for _, tr := range ranges {
		stored, err := s.cfg.Channel.StoredUnits(ctx, ch.Key(), tr)
		if err != nil {
			return nil, err
		}
		for _, key := range stored {
			keys = append(keys, uint16(key))
		}
	}
	return selection.Mixed(ch.Distribution(), keys)
}

// NewStreamer opens a Streamer that delivers live writes to the channels in cfg as they
// occur, driven through confluence inlet requests and outlet responses. It returns an
// error if cfg is invalid or any channel in cfg.Keys cannot be resolved.
func (s *Service) NewStreamer(
	ctx context.Context,
	cfg StreamerConfig,
) (Streamer, error) {
	return s.streamer.New(ctx, cfg)
}

// deleteSize is the most channels that DeleteTimeRange deletes from at once, so that a
// delete never holds up a writer for long.
const deleteSize = 500

// DeleteTimeRange deletes all samples stored for the given channels within tr and
// outside each of keep, except the newest saved sample of a channel that a writer
// records. It returns an error if a persist only writer holds part of the time to
// delete, and one that wraps validate.ErrValidation if that time holds both samples
// that a writer records and stored samples that are newer than them. It also fails as
// channel.Service.CheckOwedTimes does, and for a channel that does not exist. Both of
// these checks run before it deletes anything.
//
// It deletes from one chunk of SplitDelete after another. For each chunk, it deletes
// the times between keep in as few steps as storage can, from the newest to the oldest.
// A step deletes all of its times or none, and a step that fails ends the call. So a
// call that fails can leave part of the data deleted, and the same call again deletes
// the rest.
//
// A caller that deletes samples because of their age calls ExpireTimeRange instead, so
// that OnHistoryChange reports the delete as HistoryExpired.
func (s *Service) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
	keep ...telem.TimeRange,
) error {
	return s.deleteTimeRange(ctx, s.cfg.Framer.DeleteTimeRange, keys, tr, keep)
}

// ExpireTimeRange deletes as DeleteTimeRange does, for a caller that keeps samples only
// for a time, once that time ends. OnHistoryChange reports the delete as
// HistoryExpired.
func (s *Service) ExpireTimeRange(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
	keep ...telem.TimeRange,
) error {
	return s.deleteTimeRange(ctx, s.cfg.Framer.ExpireTimeRange, keys, tr, keep)
}

// deleteTimeRange deletes the times of tr outside keep in keys with del, a delete of
// the distribution layer.
func (s *Service) deleteTimeRange(
	ctx context.Context,
	del func(context.Context, channel.Keys, ...telem.TimeRange) error,
	keys channel.Keys,
	tr telem.TimeRange,
	keep []telem.TimeRange,
) error {
	if err := s.cfg.Channel.CheckOwedTimes(keys...); err != nil {
		return err
	}
	chunks, err := s.SplitDelete(ctx, keys)
	if err != nil {
		return err
	}
	if len(chunks) > 1 {
		if err = s.checkExist(ctx, keys); err != nil {
			return err
		}
	}
	times := deleted(tr, keep)
	for _, chunk := range chunks {
		if err = del(ctx, chunk, times...); err != nil {
			return err
		}
	}
	return nil
}

// checkExist returns an error for a key of keys that is not free and has no channel, as
// a delete from the key does.
func (s *Service) checkExist(ctx context.Context, keys channel.Keys) error {
	stored := lo.Reject(keys, func(k channel.Key, _ int) bool { return k.Free() })
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(stored...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, s.cfg.DB); err != nil {
		return err
	}
	missing, _ := lo.Difference(stored, channel.KeysFromChannels(channels))
	if len(missing) > 0 {
		return distchannel.Error{Key: missing[0], Err: cesium.ErrChannelNotFound}
	}
	return nil
}

// SplitDelete splits keys into chunks of at most 500 channels, for a delete from one
// chunk after another. The time channels of v0.62 come last, in chunks of their own,
// because storage refuses to delete stamps that the samples of a later chunk need. For
// 500 keys or fewer, it returns one chunk of them all.
func (s *Service) SplitDelete(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Keys, error) {
	if len(keys) <= deleteSize {
		return []channel.Keys{keys}, nil
	}
	clocks, err := channel.RetiredClocks(ctx, s.cfg.DB)
	if err != nil {
		return nil, err
	}
	timing, others := lo.FilterReject(keys, func(k channel.Key, _ int) bool {
		_, ok := clocks[k]
		return ok
	})
	return slices.Concat(
		lo.Chunk(others, deleteSize),
		lo.Chunk(timing, deleteSize),
	), nil
}

// PreviewDelete returns what a DeleteTimeRange of keys over tr that keeps each of keep
// takes and frees, and how much of it lies in each of inside. It reads no sample, so
// the sizes are estimates. It deletes nothing and never makes a write wait.
func (s *Service) PreviewDelete(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
	keep, inside []telem.TimeRange,
) (framer.DeletePreview, error) {
	return s.cfg.Framer.PreviewDelete(ctx, keys, deleted(tr, keep), inside)
}

// deleted returns the times that a delete of tr takes when it keeps each of keep, in
// order.
func deleted(tr telem.TimeRange, keep []telem.TimeRange) []telem.TimeRange {
	// Storage refuses a tr that is not valid, so it must get it.
	if len(keep) == 0 || !tr.Valid() {
		return []telem.TimeRange{tr}
	}
	return telem.SubtractTimeRanges([]telem.TimeRange{tr}, keep)
}

// DiskUsage returns the disk space of the samples of keys in timeRanges, or at any time
// when there is none. It reads no sample, so it estimates the size of a time range that
// starts or ends inside a stretch of samples. A channel with no stored data uses
// nothing.
func (s *Service) DiskUsage(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) (framer.DiskUsage, error) {
	return s.cfg.Framer.DiskUsage(ctx, keys, timeRanges...)
}

// DiskSpace returns the space of the disk that holds the samples, or false when it is
// not known, as for samples in memory.
func (s *Service) DiskSpace() (framer.DiskSpace, bool) { return s.cfg.Framer.DiskSpace() }

// Recorded returns the bytes of the samples that writers wrote to storage since the
// Core started, before compression. It counts each write at once, with or without a
// commit, and the stamps of a clock too. It counts no sample that a writer only
// streamed.
func (s *Service) Recorded() telem.Size { return s.cfg.Framer.Recorded() }

// ControlStates returns the state of control over each channel that a writer controls.
func (s *Service) ControlStates() []ControlState { return s.cfg.Framer.ControlStates() }

// OnControlUpdate registers handler to receive every transfer of control between
// writers. A writer waits for the handler, so the handler must be fast. The returned
// function unregisters the handler.
func (s *Service) OnControlUpdate(
	handler func(context.Context, ControlUpdate),
) observe.Disconnect {
	return s.cfg.Framer.OnControlUpdate(handler)
}

// OnHistoryChange registers handler to receive every HistoryChange to channels stored
// on this Core. A writer or a delete waits for the handler, so the handler must be
// fast. The returned function unregisters the handler.
func (s *Service) OnHistoryChange(
	handler func(context.Context, HistoryChange),
) observe.Disconnect {
	return s.cfg.Framer.OnHistoryChange(handler)
}

// Run runs the calculations that streamers request until ctx ends. A calculation
// requested before Run starts runs when Run starts. A second Run, or a Run after Close,
// returns an error.
func (s *Service) Run(ctx context.Context) error { return s.calculation.Run(ctx) }

// Close releases the resources held by the Service and its underlying streaming,
// iteration, and calculation sub-services. Call it after Run returns: while Run runs,
// Close returns an error.
func (s *Service) Close() error { return s.closer.Close() }
