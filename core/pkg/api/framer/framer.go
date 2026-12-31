// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package framer gives clients of the Core API access to telemetry. Clients read,
// iterate, stream, write, and delete frames of channel data through it.
package framer

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/freightfluence"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/activity"
	svcauth "github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type (
	// Frame is a set of series by channel key.
	Frame = framer.Frame
	// UnitSelection names the unit in which a reader gets the samples of each channel.
	UnitSelection = framer.UnitSelection
)

const (
	frameSenderAddr    address.Address = "sender"
	frameReceiverAddr  address.Address = "receiver"
	frameIteratorAddr  address.Address = "iterator"
	framerStreamerAddr address.Address = "streamer"
	frameWriterAddr    address.Address = "writer"
	recordFilterAddr   address.Address = "record_filter"
)

// ServiceConfig is the configuration for the framer API service.
type ServiceConfig struct {
	// DB opens the snapshots that access checks and channel lookups read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// Framer reads, writes, and streams frames of telemetry.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel stores and retrieves channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation finds the channels that each calculated channel reads.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// RBAC enforces access control on every request.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Records maps each channel whose samples describe records to the Record that finds
	// the record of a sample. A streamer sends such a sample only to a subject that can
	// retrieve its record.
	//
	// [OPTIONAL]
	Records map[channel.Key]signals.Record
	// Shipped names the records that every subject can retrieve, as in
	// bind.ServiceConfig.Shipped. A streamer sends their samples to every subject.
	//
	// [OPTIONAL]
	Shipped []resource.ID
	// Errors encodes the errors that streams send to clients.
	//
	// [REQUIRED]
	Errors *errors.Codec
	// User retrieves the user that names a writer opened without a subject name.
	//
	// [REQUIRED]
	User *user.Service
	// APIKey retrieves the API key that names a writer opened without a subject name.
	//
	// [REQUIRED]
	APIKey *apikey.Service
	// Password retrieves the username that names a writer opened without a subject
	// name.
	//
	// [REQUIRED]
	Password *password.Service
	// Rack retrieves the rack that names a writer opened without a subject name.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Namer names the channels in the errors that streams send to clients.
	//
	// [REQUIRED]
	Namer *apichannel.Namer
	// Task finds the task of each command that a writer sends on the task command
	// channel.
	//
	// [REQUIRED]
	Task *task.Service
	// Activity lists the open writers that save data.
	//
	// [REQUIRED]
	Activity *activity.Service
	// Ranger finds the ranges that a delete keeps or takes samples from.
	//
	// [REQUIRED]
	Ranger *ranger.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Records = override.Nil(c.Records, other.Records)
	c.Shipped = override.Slice(c.Shipped, other.Shipped)
	c.Errors = override.Nil(c.Errors, other.Errors)
	c.User = override.Nil(c.User, other.User)
	c.APIKey = override.Nil(c.APIKey, other.APIKey)
	c.Password = override.Nil(c.Password, other.Password)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Namer = override.Nil(c.Namer, other.Namer)
	c.Task = override.Nil(c.Task, other.Task)
	c.Activity = override.Nil(c.Activity, other.Activity)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("framer", c.Framer)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("rbac", c.RBAC)
	v.NotNil("errors", c.Errors)
	v.NotNil("user", c.User)
	v.NotNil("api_key", c.APIKey)
	v.NotNil("password", c.Password)
	v.NotNil("rack", c.Rack)
	v.NotNil("namer", c.Namer)
	v.NotNil("task", c.Task)
	v.NotNil("activity", c.Activity)
	v.NotNil("ranger", c.Ranger)
	return v.Error()
}

type Service struct {
	cfg ServiceConfig
	// commandChannel is the key of the task command channel.
	commandChannel channel.Key
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, commandChannel: cfg.Task.CommandChannelKey()}, nil
}

// ReadRequest requests every sample in TimeRanges for the given channels.
type ReadRequest struct {
	Keys channel.Keys `json:"keys"`
	// UntimedKeys are the keys among Keys that the read needs with no time. A frame of
	// the read holds the time series of each other key's clock beside its series,
	// unless Keys holds the clock. A requested clock sends each of its samples once,
	// and they can come in another frame.
	UntimedKeys channel.Keys `json:"untimed_keys"`
	// TimeRanges are the time ranges to read, in any order. A read takes at least one.
	// Ranges that overlap or touch read as one, and the samples of every range arrive
	// in time order.
	TimeRanges []telem.TimeRange `json:"time_ranges"`
	// Reduction reduces the samples of each channel. A read without one keeps every
	// sample. A stride keeps samples by their stored position. Of a calculation on a
	// clock of its own, it keeps the first sample of each range and each factor-th one
	// after it. So each range keeps the samples it keeps when read alone. A read cannot
	// take a limit over more than one range.
	Reduction telem.Reduction `json:"reduction"`
	// Latest reads only the newest Latest samples of each channel, when it is above 0.
	// A CSV or TDMS read takes the newest Latest rows of its time column instead. A
	// read cannot combine it with Earliest, Reduction, or more than one range.
	Latest uint32 `json:"latest"`
	// Earliest reads only the oldest Earliest samples of each channel, when it is above
	// 0. A CSV or TDMS read takes the oldest Earliest rows of its time column instead.
	// A read cannot combine it with Latest, Reduction, or more than one range.
	Earliest uint32 `json:"earliest"`
	// Contiguous is true for a reader that uses the alignments of calculated samples
	// only to pair the series of one frame with their times. The read then sends them
	// in fewer series, and their alignments are not those of a live stream or of
	// another read, so the reader never joins by them. CSV and TDMS reads ignore it.
	Contiguous bool `json:"contiguous"`
	// Units is the unit that the read gives each channel in. A channel that it does not
	// name comes in the unit that it has now.
	Units framer.UnitSelection `json:"units"`
	// UnitsRequested asks a read of frames to send the unit that it gives each channel
	// in before its samples. CSV and TDMS reads ignore it.
	UnitsRequested bool `json:"units_requested"`
}

// UnmarshalJSONFrom implements json.UnmarshalerFrom. It adds the time range in bounds,
// which older clients send in place of time_ranges, to TimeRanges.
func (r *ReadRequest) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	type plain ReadRequest
	var body struct {
		plain  `json:",inline"`
		Bounds *telem.TimeRange `json:"bounds"`
	}
	if err := json.UnmarshalDecode(dec, &body); err != nil {
		return err
	}
	*r = ReadRequest(body.plain)
	if body.Bounds != nil {
		r.TimeRanges = append(r.TimeRanges, *body.Bounds)
	}
	return nil
}

// ReadResponse is the handle a read encoder drives to produce the response body. It is
// never encoded by a general-purpose codec.
type ReadResponse struct {
	// Channels holds the records of the requested channels, in no particular order.
	Channels []channel.Channel
	// UntimedKeys are the keys that the read reads with no time.
	UntimedKeys channel.Keys
	// TimeRanges holds the request's time ranges, sorted by start, with none that
	// overlap or touch. It holds one range when Latest or Earliest is above 0.
	TimeRanges []telem.TimeRange
	// Reduction is the request's reduction.
	Reduction telem.Reduction
	// Latest is the request's count of newest samples, or 0 to not limit the read to
	// them.
	Latest uint32
	// Earliest is the request's count of oldest samples, or 0 to not limit the read to
	// them.
	Earliest uint32
	// Contiguous is the request's choice of alignments for calculated samples.
	Contiguous bool
	// Units names the unit that the read gives each channel in, or is nil when the
	// request does not ask for it.
	Units *framer.UnitSelection
	// OpenIterator opens an iterator over keys within bounds and under the read's
	// reduction. The iterator reads with no time the keys among keys that the read
	// reads with no time. contiguous is as in the iterator's config. The caller must
	// close it.
	OpenIterator func(
		ctx context.Context,
		keys channel.Keys,
		bounds telem.TimeRange,
		contiguous bool,
	) (*framer.Iterator, error)
	// StoredTypes returns the data types of the stored samples of a channel in
	// TimeRanges, maybe with repeats. They can differ from the type of its record.
	StoredTypes func(ctx context.Context, key channel.Key) ([]telem.DataType, error)
	// MixedUnits returns two units, as text, when the samples of a channel in ranges do
	// not come as numbers in one unit, and none otherwise.
	MixedUnits func(
		ctx context.Context,
		ch channel.Channel,
		ranges []telem.TimeRange,
	) ([]string, error)
	// Name returns err with each channel error in it naming its channel for the
	// caller of the read. An encoder runs after the middleware that names errors
	// returns, so it passes each error of its iterators through Name.
	Name func(ctx context.Context, err error) error
}

// Read checks that the caller may read the channels in req, and returns the response an
// encoder reads them through.
func (s *Service) Read(ctx context.Context, req ReadRequest) (ReadResponse, error) {
	subject := auth.GetSubject(ctx)
	ranges, err := validateRead(req)
	if err != nil {
		return ReadResponse{}, err
	}
	channels, err := s.readableChannels(ctx, subject, req.Keys)
	if err != nil {
		return ReadResponse{}, err
	}
	// The read opens many iterators, and a channel can get another unit between two.
	units, err := s.cfg.Framer.FixUnits(ctx, req.Units, req.Keys)
	if err != nil {
		return ReadResponse{}, err
	}
	var requested *framer.UnitSelection
	if req.UnitsRequested {
		requested = &units
	}
	return ReadResponse{
		Channels:    channels,
		UntimedKeys: req.UntimedKeys,
		TimeRanges:  ranges,
		Reduction:   req.Reduction,
		Latest:      req.Latest,
		Earliest:    req.Earliest,
		Contiguous:  req.Contiguous,
		Units:       requested,
		OpenIterator: func(
			ctx context.Context,
			keys channel.Keys,
			bounds telem.TimeRange,
			contiguous bool,
		) (*framer.Iterator, error) {
			return s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
				Keys:        keys,
				UntimedKeys: untimedIn(keys, req.UntimedKeys),
				Bounds:      bounds,
				Reduction:   req.Reduction,
				ChunkSize:   int64(max(req.Latest, req.Earliest)),
				Contiguous:  contiguous,
				Units:       units,
			})
		},
		StoredTypes: func(
			ctx context.Context,
			key channel.Key,
		) ([]telem.DataType, error) {
			return s.storedTypes(ctx, key, ranges)
		},
		MixedUnits: func(
			ctx context.Context,
			ch channel.Channel,
			ranges []telem.TimeRange,
		) ([]string, error) {
			return s.cfg.Framer.MixedUnits(ctx, units, ch, ranges)
		},
		Name: func(ctx context.Context, err error) error {
			return s.cfg.Namer.Name(ctx, subject, err)
		},
	}, nil
}

// readableChannels returns the channels of keys. It returns an error wrapping
// access.ErrDenied when subject may not retrieve all of them.
func (s *Service) readableChannels(
	ctx context.Context,
	subject access.Subject,
	keys channel.Keys,
) ([]channel.Channel, error) {
	var channels []channel.Channel
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.enforceRetrieve(ctx, snap, subject, keys); err != nil {
			return err
		}
		return s.cfg.Channel.NewRetrieve().
			Entries(&channels).
			Where(channel.MatchKeys(keys...)).
			Exec(ctx, snap)
	}); err != nil {
		return nil, err
	}
	return channels, nil
}

// untimedIn returns the distinct keys of untimed that keys holds.
func untimedIn(keys, untimed channel.Keys) channel.Keys {
	var in channel.Keys
	read := keys.Lookup(len(untimed))
	for _, key := range untimed {
		if read.Contains(key) {
			in = append(in, key)
		}
	}
	return in.Unique()
}

// storedTypes returns the data types of the stored samples of the channel with key in
// ranges, maybe with repeats.
func (s *Service) storedTypes(
	ctx context.Context,
	key channel.Key,
	ranges []telem.TimeRange,
) ([]telem.DataType, error) {
	var types []telem.DataType
	for _, tr := range ranges {
		stored, err := s.cfg.Channel.DataTypes(ctx, key, tr)
		if err != nil {
			return nil, err
		}
		types = append(types, stored...)
	}
	return types, nil
}

// validateRead checks the options in req against each other and returns its merged
// time ranges.
func validateRead(req ReadRequest) ([]telem.TimeRange, error) {
	if req.Latest > 0 && req.Earliest > 0 {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"a read cannot take both latest and earliest",
		)
	}
	read := req.Keys.Lookup(len(req.UntimedKeys))
	for _, key := range req.UntimedKeys {
		if !read.Contains(key) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"untimed_keys: channel %d is not requested",
				key,
			)
		}
	}
	if (req.Latest > 0 || req.Earliest > 0) && req.Reduction.Variant != nil {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"a read cannot take latest or earliest with a reduction",
		)
	}
	if err := checkTimeRanges(req.TimeRanges); err != nil {
		return nil, err
	}
	ranges := telem.MergeTimeRanges(req.TimeRanges)
	if len(ranges) > 1 && (req.Latest > 0 || req.Earliest > 0) {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"a read cannot take latest or earliest over more than one time range",
		)
	}
	if _, ok := req.Reduction.Variant.(telem.LimitReduction); ok && len(ranges) > 1 {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"a read cannot take a limit reduction over more than one time range",
		)
	}
	return ranges, nil
}

// replyClocks returns each distinct clock of picked, which maps each stored channel to
// the clock that storage picked for it, in the order of channels.
func replyClocks(channels []channel.Channel, picked framer.PickedClocks) channel.Keys {
	var clocks channel.Keys
	for _, ch := range channels {
		if clock, ok := picked[ch.Key()]; ok && !clocks.Contains(clock) {
			clocks = append(clocks, clock)
		}
	}
	return clocks
}

// checkTimeRanges returns a validation error when the ranges of a read are empty or
// hold a range that ends before it starts.
func checkTimeRanges(ranges []telem.TimeRange) error {
	if len(ranges) == 0 {
		return errors.Wrap(
			validate.ErrValidation,
			"a read must take at least one time range",
		)
	}
	for _, tr := range ranges {
		if !tr.Valid() {
			return errors.Wrapf(
				validate.ErrValidation,
				"a read cannot take time range %s, which ends before it starts",
				tr,
			)
		}
	}
	return nil
}

// enforceRetrieve reports whether subject may retrieve every given channel and every
// channel the calculated ones among them read. It reads through snap. A denial names a
// read channel only when subject can retrieve the channel.
func (s *Service) enforceRetrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	subject access.Subject,
	keys channel.Keys,
) error {
	if err := s.cfg.RBAC.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: subject,
		Action:  access.ActionRetrieve,
		Objects: framer.ResourceIDs(keys),
	}); err != nil {
		return err
	}
	inputs, err := s.cfg.Calculation.Inputs(ctx, snap, keys)
	if err != nil {
		return err
	}
	return apichannel.EnforceData(ctx, snap, s.cfg.RBAC, subject, inputs)
}

type (
	IteratorResponseVariant = framer.IteratorResponseVariant
	IteratorRequest         = framer.IteratorRequest
	IteratorResponse        = framer.IteratorResponse
	IteratorStream          = freighter.ServerStream[IteratorRequest, IteratorResponse]
)

const (
	IteratorResponseVariantAck  = framer.IteratorResponseVariantAck
	IteratorResponseVariantData = framer.IteratorResponseVariantData
	IteratorCommandNext         = framer.IteratorCommandNext
	IteratorCommandPrev         = framer.IteratorCommandPrev
	IteratorCommandSeekFirst    = framer.IteratorCommandSeekFirst
	IteratorCommandSeekLast     = framer.IteratorCommandSeekLast
	IteratorCommandSeekLE       = framer.IteratorCommandSeekLE
	IteratorCommandSeekGE       = framer.IteratorCommandSeekGE
	IteratorCommandValid        = framer.IteratorCommandValid
	IteratorCommandError        = framer.IteratorCommandError
	IteratorCommandSetBounds    = framer.IteratorCommandSetBounds
	IteratorAutoSpan            = framer.IteratorAutoSpan
)

const (
	iteratorResponseBufferSize = 50
	iteratorRequestBufferSize  = 2
)

func (s *Service) Iterate(ctx context.Context, stream IteratorStream) error {
	// The pipeline runs on its own context, which holds no subject.
	subject := auth.GetSubject(ctx)
	iter, err := s.openIterator(ctx, stream)
	if err != nil {
		return err
	}

	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(s.cfg.Child("frame_iterator")),
	)
	// Cancellation here would occur for one of two reasons. Either we encounter a fatal
	// error (transport or iterator internal) and we need to free all resources, OR the
	// client executed the close command on the iterator (in which case resources have
	// already been freed and cancel does nothing).
	defer cancel()

	receiver := &freightfluence.Receiver[IteratorRequest]{Receiver: stream}
	sender := &freightfluence.TransformSender[IteratorResponse, IteratorResponse]{
		Sender: freighter.SenderNopCloser[IteratorResponse]{
			StreamSender: stream,
		},
		Transform: func(
			ctx context.Context,
			res IteratorResponse,
		) (IteratorResponse, bool, error) {
			res.Error = s.cfg.Errors.Encode(
				s.cfg.Namer.Name(ctx, subject, res.Error),
				false,
			)
			return res, true, nil
		},
	}
	pipe := plumber.New()
	pipe.SetSegment(frameIteratorAddr, iter)
	pipe.SetSink(frameSenderAddr, sender)
	pipe.SetSource(frameReceiverAddr, receiver)
	pipe.MustConnect[IteratorResponse](
		frameIteratorAddr,
		frameSenderAddr,
		iteratorResponseBufferSize,
	)
	pipe.MustConnect[IteratorRequest](
		frameReceiverAddr,
		frameIteratorAddr,
		iteratorRequestBufferSize,
	)

	pipe.Flow(sCtx, confluence.CloseOutputInletsOnExit(), confluence.CancelOnFail())
	return sCtx.Wait()
}

func (s *Service) openIterator(
	ctx context.Context,
	stream IteratorStream,
) (framer.StreamIterator, error) {
	req, err := stream.Receive()
	if err != nil {
		return nil, err
	}
	subject := auth.GetSubject(ctx)
	if err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.enforceRetrieve(ctx, snap, subject, req.Keys)
	}); err != nil {
		return nil, err
	}
	units, err := s.cfg.Framer.FixUnits(ctx, req.Units, req.Keys)
	if err != nil {
		return nil, err
	}
	iter, err := s.cfg.Framer.NewStreamIterator(ctx, framer.IteratorConfig{
		Bounds:      req.Bounds,
		Keys:        req.Keys,
		UntimedKeys: req.UntimedKeys,
		ChunkSize:   req.ChunkSize,
		Reduction:   req.Reduction,
		Contiguous:  req.Contiguous,
		Units:       units,
	})
	if err != nil {
		return nil, err
	}
	if err := stream.Send(IteratorResponse{
		Variant: framer.IteratorResponseVariantAck,
		Ack:     true,
		Units:   units,
	}); err != nil {
		return nil, errors.Combine(err, release(iter))
	}
	return iter, nil
}

type (
	StreamerRequest  = framer.StreamerRequest
	StreamerResponse = framer.StreamerResponse
	StreamerStream   = freighter.ServerStream[StreamerRequest, StreamerResponse]
)

const streamingRequestBufferSize = 5

func (s *Service) Stream(ctx context.Context, stream StreamerStream) error {
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(s.cfg.Child("frame_streamer")),
	)
	defer cancel()
	subject := auth.GetSubject(ctx)
	streamer, req, err := s.openStreamer(sCtx, subject, stream)
	if err != nil {
		return err
	}
	records, err := s.newRecordFilter(sCtx, subject, req.MissedRequested)
	if err != nil {
		return err
	}
	var (
		receiver = &freightfluence.TransformReceiver[StreamerRequest, StreamerRequest]{
			Receiver: stream,
			Transform: func(
				ctx context.Context,
				req StreamerRequest,
			) (StreamerRequest, bool, error) {
				err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
					return s.enforceRetrieve(ctx, snap, subject, req.Keys)
				})
				return req, true, err
			},
		}
		sender = &freightfluence.Sender[StreamerResponse]{
			Sender: freighter.SenderNopCloser[StreamerResponse]{
				StreamSender: stream,
			},
			KeepAliveInterval: req.KeepAlive.Duration(),
			NewKeepAlive: func() StreamerResponse {
				return StreamerResponse{KeepAlive: true}
			},
		}
		pipe = plumber.New()
	)

	pipe.SetSegment(framerStreamerAddr, streamer)
	pipe.SetSegment(recordFilterAddr, records)
	pipe.SetSink(frameSenderAddr, sender)
	pipe.SetSource(frameReceiverAddr, receiver)
	pipe.MustConnect[StreamerRequest](
		frameReceiverAddr,
		framerStreamerAddr,
		streamingRequestBufferSize,
	)
	// The streamer holds the buffer, so that it can drop the video of a slow client.
	// The links and the filter add at most three responses.
	pipe.MustConnect[StreamerResponse](framerStreamerAddr, recordFilterAddr, 1)
	pipe.MustConnect[StreamerResponse](recordFilterAddr, frameSenderAddr, 1)
	pipe.Flow(sCtx, confluence.CloseOutputInletsOnExit(), confluence.CancelOnFail())
	return sCtx.Wait()
}

func (s *Service) openStreamer(
	ctx context.Context,
	subject access.Subject,
	stream StreamerStream,
) (framer.Streamer, StreamerRequest, error) {
	req, err := stream.Receive()
	if err != nil {
		return nil, req, err
	}
	if err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.enforceRetrieve(ctx, snap, subject, req.Keys)
	}); err != nil {
		return nil, req, err
	}
	// The ack fires only after the relay applies this streamer's demands, so a write
	// issued after the client sees it is guaranteed to be delivered.
	req.SendOpenAck = true
	req.Backlog = framer.StreamerResponseBufferSize
	streamer, err := s.cfg.Framer.NewStreamer(ctx, req)
	if err != nil {
		return nil, req, err
	}
	return streamer, req, nil
}

type WriterCommand = framer.WriterCommand

const (
	WriterCommandOpen         = framer.WriterCommandOpen
	WriterCommandWrite        = framer.WriterCommandWrite
	WriterCommandCommit       = framer.WriterCommandCommit
	WriterCommandSetAuthority = framer.WriterCommandSetAuthority
)

type WriterMode = framer.WriterMode

type WriterConfig struct {
	// ControlSubject is what the writer tells about itself in the control state of its
	// channels.
	ControlSubject control.WriterSubject `json:"control_subject"`
	// Authorities is the authority to use when writing to the channels. We set this as
	// a uint32 and not control.Authorities because MessagePack has a tough time
	// decoding lists of uint8.
	Authorities []uint32 `json:"authorities"`
	// Keys is keys to write to. At least one key must be provided. The series of a
	// write that share a clock must have the same length.
	//
	// [REQUIRED]
	Keys channel.Keys `json:"keys"`
	// Start marks the start of the time range that the writer claims, which keeps late
	// data of other callers out. The claim of a writer that only persists also keeps
	// their deletes out. When Start is zero, the writer claims no time until its first
	// write, in every mode. If telemetry occupying a non-zero Start already exists for
	// the provided keys, the writer fails to open.
	//
	// [OPTIONAL]
	Start telem.TimeStamp `json:"start"`
	// AutoIndexPersistInterval is the least time between two syncs of auto commits. To
	// sync every auto commit, so that no committed sample is lost, set it to
	// writer.AlwaysIndexPersistOnAutoCommit.
	AutoIndexPersistInterval telem.TimeSpan `json:"auto_index_persist_interval"`
	// Mode sets the persistence and streaming mode for the writer. The default mode is
	// writer.ModePersistStream.
	Mode framer.WriterMode `json:"mode"`
	// ErrOnUnauthorized sets whether the writer fails to open when another writer
	// controls one of its channels. If false, the writer opens, and its writes to the
	// channels that it does not control are dropped.
	ErrOnUnauthorized bool `json:"err_on_unauthorized"`
	// EnableAutoCommit sets whether the writer commits after each write, and syncs
	// those commits as AutoIndexPersistInterval says.
	EnableAutoCommit bool `json:"enable_auto_commit"`
	// TimeGroups splits the stored data channels of Keys into groups that each take one
	// time, so a write holds all channels of a group or none of them. A write holds the
	// time of each group under its clock, which the reply to the open gives in the
	// order of the groups.
	TimeGroups []channel.Keys `json:"time_groups"`
	// TimeOf is the channel whose stored stamps the channels of Keys take. The subject
	// needs retrieve access to it.
	TimeOf channel.Key `json:"time_of"`
	// ArrivalTimed causes the Core to stamp each write on arrival, and to fail a write
	// that holds time.
	ArrivalTimed bool `json:"arrival_timed"`
	// DataTypes names the data type that the writer writes for a channel of Keys, by
	// key. A channel with no entry takes its data type at the open. A built-in channel
	// takes only its own data type.
	DataTypes map[channel.Key]telem.DataType `json:"data_types"`
	// Units names the unit of the samples that the writer writes to a channel of Keys,
	// by key. A channel with no entry takes the unit that it has at the open. The units
	// of a channel get an entry for a new unit, and the unit of the channel stays.
	Units map[channel.Key]string `json:"units"`
	// UnitKeys names the unit as Units does, by its key in the units of the channel. A
	// label that is corrected keeps its key, so a writer that opens again with a key
	// writes the unit that it wrote before. A copy of a channel of another Core also
	// takes telem.UnknownUnit, for samples whose unit is lost.
	UnitKeys map[channel.Key]uint16 `json:"unit_keys"`
	// SkipsLate keeps the writer open when the time of a write does not fit. The write
	// then leaves out the samples that do not fit, and stores and streams the rest. It
	// also stores and does not stream each sample that is more than 1 s older than the
	// last one of another control subject on its channel. The response names both in
	// Late. A writer that only persists cannot set it.
	SkipsLate bool `json:"skips_late"`
}

// WriterRequest represents a request to write telemetry data for a set of channels.
type WriterRequest struct {
	Config  WriterConfig  `json:"config"`
	Frame   Frame         `json:"frame"`
	Command WriterCommand `json:"command"`
}

type WriterResponse struct {
	Err        errors.Payload  `json:"err"`
	End        telem.TimeStamp `json:"end"`
	Command    WriterCommand   `json:"command"`
	Authorized bool            `json:"authorized"`
	// Unsaved is true in the reply to a write that streamed and was not saved, since
	// the disk was full, and in the reply to the next commit.
	Unsaved bool `json:"unsaved,omitempty"`
	// Clocks holds, in the reply to the open command only, the clocks that storage
	// picked for the writer. A write holds the time of its stored channels under a
	// clock. For a writer with TimeGroups, Clocks holds the clock of each group, in the
	// order of the groups. Any other writer has one clock, or none when each of its
	// channels is virtual.
	Clocks channel.Keys `json:"clocks"`
	// SubjectKey is, in the reply to the open command only, the key of the control
	// subject of the writer.
	SubjectKey string `json:"subject_key,omitempty"`
	// Late names the samples that a write did not stream for their time. A clock can
	// have more than one entry. Only a writer with SkipsLate gets it.
	Late []framer.WriterLate `json:"late,omitempty"`
}

type WriterStream = freighter.ServerStream[WriterRequest, WriterResponse]

const (
	writerResponseBufferSize = 2
	writerRequestBufferSize  = 50
)

// Write exposes a high-level API for writing segmented telemetry to a Core. The client
// is expected to send an initial request containing the keys of the channels to write
// to. The server opens the writer with the given control authorities. Unless
// ErrOnUnauthorized is set, a writer that lacks control of a channel opens, and its
// writes to that channel are not authorized. After sending the initial request, the
// client is free to send segments. The server will persist the segments to disk.
//
// If the client cancels the provided context, the server will immediately abort all
// pending writes and return errors.Canceled.
//
// To ensure writes are durable, the client can issue a Close request (i.e. calling
// freighter.ClientStream.CloseSend()) after sending all segments, and then wait for the
// server to acknowledge the request with a Close response of its own.
//
// Concrete API implementations (gRPC, WebSocket, etc.) are expected to implement the
// WriterStream interface according to the protocol defined in the
// freighter.StreamServer interface.
//
// When Write returns an error that is not errors.Canceled, the API implementation is
// expected to return a WriterResponse whose Err holds the error, and then wait for a
// reasonable amount of time for the client to close the connection before forcibly
// terminating the connection.
func (s *Service) Write(ctx context.Context, stream WriterStream) error {
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(s.cfg.Child("frame_writer")),
	)
	// cancellation here would occur for one of two reasons. Either we encounter a fatal
	// error (transport or writer internal) and we need to free all resources, OR the
	// client executed the close command on the writer (in which case resources have
	// already been freed and cancel does nothing).
	defer cancel()

	// The pipeline runs on its own context, which holds no subject.
	subject := auth.GetSubject(ctx)
	w, endActivity, err := s.openWriter(sCtx, subject, auth.GetSession(ctx), stream)
	if err != nil {
		return err
	}
	defer endActivity()

	receiver := &freightfluence.TransformReceiver[framer.WriterRequest, WriterRequest]{
		Receiver: stream,
		Transform: func(
			ctx context.Context,
			req WriterRequest,
		) (framer.WriterRequest, bool, error) {
			if err := s.checkCommands(ctx, subject, req.Frame); err != nil {
				return framer.WriterRequest{}, false, err
			}
			return translateWriterRequest(ctx, req)
		},
	}
	sender := &freightfluence.TransformSender[framer.WriterResponse, WriterResponse]{
		Sender: freighter.SenderNopCloser[WriterResponse]{StreamSender: stream},
		Transform: func(
			ctx context.Context,
			res framer.WriterResponse,
		) (WriterResponse, bool, error) {
			return s.translateWriterResponse(ctx, subject, res)
		},
	}

	pipe := plumber.New()

	pipe.SetSegment("writer", w)
	pipe.SetSource(frameReceiverAddr, receiver)
	pipe.SetSink(frameSenderAddr, sender)
	pipe.MustConnect[framer.WriterRequest](
		frameReceiverAddr,
		frameWriterAddr,
		writerRequestBufferSize,
	)
	pipe.MustConnect[framer.WriterResponse](
		frameWriterAddr,
		frameSenderAddr,
		writerResponseBufferSize,
	)

	pipe.Flow(sCtx, confluence.CloseOutputInletsOnExit(), confluence.CancelOnFail())
	err = sCtx.Wait()
	return err
}

func translateWriterRequest(
	_ context.Context,
	req WriterRequest,
) (framer.WriterRequest, bool, error) {
	r := framer.WriterRequest{Command: req.Command, Frame: req.Frame}
	if r.Command == framer.WriterCommandEndDomain {
		r.Config.Keys = req.Config.Keys
	}
	if r.Command == framer.WriterCommandSetAuthority {
		// We decode like this because MessagePack has a tough time decoding slices of
		// uint8.
		r.Config.Authorities = make([]control.Authority, len(req.Config.Authorities))
		for i, a := range req.Config.Authorities {
			r.Config.Authorities[i] = control.Authority(a)
		}
		r.Config.Keys = req.Config.Keys
	}
	return r, true, nil
}

func (s *Service) translateWriterResponse(
	ctx context.Context,
	subject access.Subject,
	res framer.WriterResponse,
) (WriterResponse, bool, error) {
	return WriterResponse{
		Command:    res.Command,
		Authorized: res.Authorized,
		Err:        s.cfg.Errors.Encode(s.cfg.Namer.Name(ctx, subject, res.Err), false),
		End:        res.End,
		Late:       res.Late,
		Unsaved:    res.Unsaved,
	}, true, nil
}

// openWriter opens a writer from the first request of stream. The caller must call
// endActivity once the writer closes.
func (s *Service) openWriter(
	ctx context.Context,
	subject access.Subject,
	session svcauth.Session,
	stream WriterStream,
) (_ framer.StreamWriter, endActivity func(), err error) {
	req, err := stream.Receive()
	if err != nil {
		return nil, nil, err
	}
	if req.Command != WriterCommandOpen {
		return nil, nil, errors.Wrapf(
			validate.ErrValidation,
			"the first writer request must be an open command, not %s",
			req.Command,
		)
	}

	if err = validateSource(req.Config.ControlSubject.Source); err != nil {
		return nil, nil, validate.PathedError(err, "control_subject", "source")
	}

	channels, err := s.retrieveWritten(ctx, subject, req.Config)
	if err != nil {
		return nil, nil, err
	}
	if err = validateUnitKeys(req.Config.UnitKeys, channels); err != nil {
		return nil, nil, err
	}
	controller, err := s.controlSubject(ctx, session, req.Config.ControlSubject)
	if err != nil {
		return nil, nil, err
	}

	cfg := req.Config.framerConfig(controller)
	w, opened, err := s.cfg.Framer.NewTimedStreamWriter(ctx, cfg)
	if err != nil {
		// The errors of the time that an open declares name channels as frame errors
		// do. The errors of other opens keep their keys.
		if len(cfg.TimeGroups) > 0 || cfg.TimeOf != 0 || req.Config.ArrivalTimed {
			return nil, nil, s.cfg.Namer.Name(ctx, subject, err)
		}
		return nil, nil, err
	}
	// Storage picks a clock only for a channel that it stores.
	endActivity = func() {}
	if cfg.Mode != framer.WriterModeStreamOnly && len(opened.Clocks) > 0 {
		endActivity = s.cfg.Activity.OpenWriter(ctx, subject.ID(), controller)
	}
	replied := replyClocks(channels, opened.Clocks)
	if len(cfg.TimeGroups) > 0 {
		replied = cfg.GroupClocks(opened.Clocks)
	}

	// Let the client know the writer is ready to receive segments.
	if err := stream.Send(WriterResponse{
		Command:    framer.WriterCommandOpen,
		Err:        errors.Payload{Type: errors.TypeNil},
		Clocks:     replied,
		SubjectKey: opened.SubjectKey,
	}); err != nil {
		endActivity()
		return nil, nil, errors.Combine(err, release(w))
	}
	return w, endActivity, nil
}

// retrieveWritten checks that subject may write the channels of cfg, and read the one
// that cfg takes its time of, and returns the channels that cfg writes.
func (s *Service) retrieveWritten(
	ctx context.Context,
	subject access.Subject,
	cfg WriterConfig,
) ([]channel.Channel, error) {
	var channels []channel.Channel
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		enforcer := s.cfg.RBAC.NewEnforcer(snap)
		if err = enforcer.Enforce(ctx, access.Request{
			Subject: subject,
			Action:  access.ActionCreate,
			Objects: framer.ResourceIDs(cfg.Keys),
		}); err != nil {
			return err
		}
		if err = s.cfg.Channel.NewRetrieve().
			Entries(&channels).
			Where(channel.MatchKeys(cfg.Keys...)).
			Exec(ctx, snap); err != nil {
			return err
		}
		if cfg.TimeOf == 0 {
			return nil
		}
		// The writer copies the stamps of the source, so its subject must read it.
		return enforcer.Enforce(ctx, access.Request{
			Subject: subject,
			Action:  access.ActionRetrieve,
			Objects: framer.ResourceIDs(channel.Keys{cfg.TimeOf}),
		})
	}); err != nil {
		return nil, err
	}
	return channels, nil
}

// framerConfig returns the config of the writer that c opens as subject.
func (c WriterConfig) framerConfig(subject control.Subject) framer.WriterConfig {
	authorities := make([]control.Authority, len(c.Authorities))
	for i, a := range c.Authorities {
		authorities[i] = control.Authority(a)
	}
	return framer.WriterConfig{
		ControlSubject:           subject,
		Start:                    c.Start,
		Keys:                     c.Keys,
		Authorities:              authorities,
		Mode:                     c.Mode,
		ErrOnUnauthorized:        new(c.ErrOnUnauthorized),
		EnableAutoCommit:         new(c.EnableAutoCommit),
		AutoIndexPersistInterval: c.AutoIndexPersistInterval,
		TimeGroups:               c.TimeGroups,
		TimeOf:                   c.TimeOf,
		ArrivalTimed:             new(c.ArrivalTimed),
		DataTypes:                c.DataTypes,
		Units:                    c.Units,
		UnitKeys:                 c.UnitKeys,
		SkipsLate:                new(c.SkipsLate),
	}
}

// release frees what an opened segment owns when the segment will never join a
// pipeline. Its routines run on a canceled context only to release it.
func release[I, O confluence.Value](seg confluence.Segment[I, O]) error {
	sCtx, cancel := signal.Isolated()
	seg.InFrom(confluence.NewStream[I]())
	seg.OutTo(confluence.NewStream[O]())
	cancel()
	seg.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	return errors.Skip(sCtx.Wait(), context.Canceled)
}

// validateSource returns an error wrapping validate.ErrValidation when src names no
// resource. The source is what the writer says, so it can name a resource that does not
// exist.
func validateSource(src *control.Reference) error {
	if src == nil {
		return nil
	}
	v := validate.New()
	v.Exec(resource.ID{Type: resource.Type(src.Type), Key: src.Key}.Validate)
	v.NotEmptyString("key", src.Key)
	return v.Error()
}

// validateUnitKeys returns an error wrapping validate.ErrValidation when keys gives
// telem.UnknownUnit to one of channels that is no copy. Only a copy gets samples whose
// unit a repair of another Core lost.
func validateUnitKeys(
	keys map[channel.Key]uint16,
	channels []channel.Channel,
) error {
	for _, ch := range channels {
		if keys[ch.Key()] == telem.UnknownUnit && ch.Origin == nil {
			return validate.PathedError(validate.Errorf(
				"channel %q is not a copy, so its samples cannot have the lost unit %d",
				ch.Name,
				telem.UnknownUnit,
			), "unit_keys")
		}
	}
	return nil
}

// controlSubject returns the control subject of a writer that session opens and that
// tells told about itself. For a narrowed session, it holds the name of the scope, not
// the name that the writer tells, and no owner.
func (s *Service) controlSubject(
	ctx context.Context,
	session svcauth.Session,
	told control.WriterSubject,
) (control.Subject, error) {
	subject := control.Subject{Name: told.Name, Group: told.Group, Source: told.Source}
	if session.Scope != nil {
		subject.Name = session.Scope.Name
		return subject, nil
	}
	subject.Owner = framer.SubjectReference(session.Subject)
	if subject.Name != "" {
		return subject, nil
	}
	name, err := s.principalName(ctx, session)
	if err != nil {
		return control.Subject{}, err
	}
	subject.Name = name
	return subject, nil
}

// principalName returns "<owner> (<qualifier>)" for the session that opened the
// request. The owner is the user or rack that holds the session's API key, and the
// qualifier is the key's name. A session with no API key names its user and the
// user's username. An empty qualifier leaves the owner alone.
func (s *Service) principalName(
	ctx context.Context,
	session svcauth.Session,
) (string, error) {
	var name string
	err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var key apikey.APIKey
		err := s.cfg.APIKey.NewRetrieve().
			Where(apikey.MatchKeys(session.Credential)).
			Entry(&key).
			Exec(ctx, snap)
		if err == nil {
			owner, err := s.ownerName(ctx, snap, key.Subject)
			name = qualify(owner, key.Name)
			return err
		}
		if !errors.Is(err, query.ErrNotFound) {
			return err
		}
		owner, err := s.ownerName(ctx, snap, session.Subject)
		if err != nil {
			return err
		}
		var p password.Password
		if err = s.cfg.Password.NewRetrieve().
			Where(password.MatchSubjects(session.Subject)).
			Entry(&p).
			Exec(ctx, snap); err != nil && !errors.Is(err, query.ErrNotFound) {
			return err
		}
		name = qualify(owner, p.Username)
		return nil
	})
	return name, err
}

func qualify(owner, qualifier string) string {
	if qualifier == "" {
		return owner
	}
	return fmt.Sprintf("%s (%s)", owner, qualifier)
}

// ownerName returns the name of the user or rack that owner identifies. It panics for
// any other resource type, since only users and racks log in.
func (s *Service) ownerName(
	ctx context.Context,
	snap gorp.Snapshot,
	owner resource.ID,
) (string, error) {
	if owner.Type == resource.TypeUser {
		key, err := user.KeyFromResourceID(owner)
		if err != nil {
			return "", err
		}
		var u user.User
		err = s.cfg.User.NewRetrieve().
			Where(user.MatchKeys(key)).
			Entry(&u).
			Exec(ctx, snap)
		return u.Name, err
	}
	if owner.Type == resource.TypeRack {
		key, err := rack.KeyFromResourceID(owner)
		if err != nil {
			return "", err
		}
		var r rack.Rack
		err = s.cfg.Rack.NewRetrieve().
			Where(rack.MatchKeys(key)).
			Entry(&r).
			Exec(ctx, snap)
		return r.Name, err
	}
	panic(fmt.Sprintf("session owner %v is not a user or a rack", owner))
}
