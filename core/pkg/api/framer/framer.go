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
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/freightfluence"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	svcauth "github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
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
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type Frame = framer.Frame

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
	c.Errors = override.Nil(c.Errors, other.Errors)
	c.User = override.Nil(c.User, other.User)
	c.APIKey = override.Nil(c.APIKey, other.APIKey)
	c.Password = override.Nil(c.Password, other.Password)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Namer = override.Nil(c.Namer, other.Namer)
	c.Task = override.Nil(c.Task, other.Task)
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
	return v.Error()
}

type Service struct {
	db          *gorp.DB
	access      *rbac.Service
	channel     *channel.Service
	calculation *calculation.Service
	internal    *framer.Service
	records     map[channel.Key]signals.Record
	errs        *errors.Codec
	user        *user.Service
	apiKey      *apikey.Service
	password    *password.Service
	rack        *rack.Service
	namer       *apichannel.Namer
	task        *task.Service
	// commandChannel is the key of the task command channel.
	commandChannel channel.Key
	alamos.Instrumentation
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
		internal:        cfg.Framer,
		channel:         cfg.Channel,
		calculation:     cfg.Calculation,
		access:          cfg.RBAC,
		records:         cfg.Records,
		errs:            cfg.Errors,
		user:            cfg.User,
		apiKey:          cfg.APIKey,
		password:        cfg.Password,
		rack:            cfg.Rack,
		namer:           cfg.Namer,
		task:            cfg.Task,
		commandChannel:  cfg.Task.CommandChannelKey(),
	}, nil
}

type DeleteRequest struct {
	Keys   channel.Keys    `json:"keys"`
	Names  []string        `json:"names"`
	Bounds telem.TimeRange `json:"bounds"`
}

func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	named, err := apichannel.LookUpToAct(
		ctx,
		tx,
		s.access,
		s.channel,
		access.ActionDelete,
		resource.TypeFramer,
		req.Names,
	)
	if err != nil {
		return struct{}{}, err
	}
	keys := slices.Concat(req.Keys, named)
	var resChannels []channel.Channel
	if err := s.channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&resChannels).
		Exec(ctx, tx); err != nil {
		return struct{}{}, err
	}
	keys = channel.KeysFromChannels(resChannels)
	if err := s.access.NewEnforcer(tx).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionDelete,
		Objects: framer.ResourceIDs(keys),
	}); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.internal.DeleteTimeRange(ctx, keys, req.Bounds)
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
	// TimestampsIncluded also reads the index channels that timestamp Keys, when Keys
	// leaves them out. A CSV read fails without it unless Keys holds every index.
	TimestampsIncluded bool `json:"timestamps_included"`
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
	// Indexes holds the records of the index channels pulled in to timestamp the
	// requested channels, excluding any the caller already requested. It is empty
	// unless the request set TimestampsIncluded.
	Indexes []channel.Channel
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
	// OpenIterator opens an iterator over keys within bounds and under the read's
	// reduction. The iterator reads with no time the keys of untimed, and the keys
	// among keys that the read reads with no time. contiguous is as in the iterator's
	// config. The caller must close it.
	OpenIterator func(
		ctx context.Context,
		keys channel.Keys,
		bounds telem.TimeRange,
		untimed channel.Keys,
		contiguous bool,
	) (*framer.Iterator, error)
	// Name returns err with each channel error in it naming its channel for the
	// caller of the read. An encoder runs after the middleware that names errors
	// returns, so it passes each error of its iterators through Name.
	Name func(ctx context.Context, err error) error
}

// Read checks that the caller may read the channels in req, along with their index
// channels when req sets TimestampsIncluded, and returns the response an encoder
// reads them through.
func (s *Service) Read(ctx context.Context, req ReadRequest) (ReadResponse, error) {
	subject := auth.GetSubject(ctx)
	ranges, err := validateRead(req)
	if err != nil {
		return ReadResponse{}, err
	}
	channels, indexes, readUntimed, err := s.retrieveReadChannels(ctx, subject, req)
	if err != nil {
		return ReadResponse{}, err
	}
	return ReadResponse{
		Channels:    channels,
		Indexes:     indexes,
		UntimedKeys: readUntimed,
		TimeRanges:  ranges,
		Reduction:   req.Reduction,
		Latest:      req.Latest,
		Earliest:    req.Earliest,
		Contiguous:  req.Contiguous,
		OpenIterator: func(
			ctx context.Context,
			keys channel.Keys,
			bounds telem.TimeRange,
			untimed channel.Keys,
			contiguous bool,
		) (*framer.Iterator, error) {
			read := keys.Lookup(len(readUntimed))
			for _, key := range readUntimed {
				if read.Contains(key) {
					untimed = append(untimed, key)
				}
			}
			return s.internal.OpenIterator(ctx, framer.IteratorConfig{
				Keys:        keys,
				UntimedKeys: untimed.Unique(),
				Bounds:      bounds,
				Reduction:   req.Reduction,
				ChunkSize:   int64(max(req.Latest, req.Earliest)),
				Contiguous:  contiguous,
			})
		},
		Name: func(ctx context.Context, err error) error {
			return s.namer.Name(ctx, subject, err)
		},
	}, nil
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
	ranges, err := mergeTimeRanges(req.TimeRanges)
	if err != nil {
		return nil, err
	}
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

// retrieveReadChannels checks that the caller may read the channels in req and returns
// them, along with their missing index channels when req sets TimestampsIncluded, and
// the keys that the read reads with no time.
func (s *Service) retrieveReadChannels(
	ctx context.Context,
	subject resource.ID,
	req ReadRequest,
) (channels, indexes []channel.Channel, untimed channel.Keys, err error) {
	if err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if err = s.enforceRetrieve(ctx, snap, subject, req.Keys); err != nil {
			return err
		}
		if err = s.channel.NewRetrieve().
			Entries(&channels).
			Where(channel.MatchKeys(req.Keys...)).
			Exec(ctx, snap); err != nil {
			return err
		}
		clocks, err := s.clocks(ctx, snap, channels)
		if err != nil {
			return err
		}
		if untimed, err = s.untimed(
			ctx,
			snap,
			subject,
			clocks,
			req.UntimedKeys,
		); err != nil {
			return err
		}
		if !req.TimestampsIncluded {
			return nil
		}
		if indexes, err = s.retrieveMissingIndexes(ctx, snap, channels); err != nil {
			return err
		}
		// An encoder writes every index it receives, and the time of each calculation,
		// so an index the caller never named still needs its own check.
		indexKeys := channel.KeysFromChannels(indexes)
		for _, ch := range channels {
			if clock := clocks[ch.Key()]; ch.Index() == 0 && clock != 0 {
				indexKeys = append(indexKeys, clock)
			}
		}
		if indexKeys = indexKeys.Unique(); len(indexKeys) == 0 {
			return nil
		}
		if err = apichannel.EnforceData(
			ctx,
			snap,
			s.access,
			subject,
			indexKeys,
		); err != nil {
			return err
		}
		return s.enforceInputs(ctx, snap, subject, indexKeys)
	}); err != nil {
		return nil, nil, nil, err
	}
	return channels, indexes, untimed, nil
}

// clocks returns the clock of each channel in channels, as snap sees them: its index,
// or the clock that times it when a calculation writes it. The clock is zero for a
// channel with neither, and for one on a clock with no record to check access to: one
// that storage picks, or one of a calculation itself, whose stamps go to each reader of
// its output.
func (s *Service) clocks(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []channel.Channel,
) (map[channel.Key]channel.Key, error) {
	var (
		clocks  = make(map[channel.Key]channel.Key, len(channels))
		without channel.Keys
	)
	for _, ch := range channels {
		clocks[ch.Key()] = ch.Index()
		if ch.Index() == 0 {
			without = append(without, ch.Key())
		}
	}
	calculated, err := s.calculation.Clocks(ctx, snap, without)
	if err != nil {
		return nil, err
	}
	for key, clock := range calculated {
		if clock == compiler.PickedClock || compiler.IsOwnClock(clock) {
			clock = 0
		}
		clocks[key] = clock
	}
	return clocks, nil
}

// untimed returns the keys of untimed, and each key of clocks whose clock subject may
// not retrieve, unless clocks holds that clock as a key. A time series leaves the Core
// only for a subject that may read it.
func (s *Service) untimed(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
	clocks map[channel.Key]channel.Key,
	untimed channel.Keys,
) (channel.Keys, error) {
	allowed, err := s.access.NewEnforcer(snap).
		Allowed(ctx, subject, access.ActionRetrieve)
	if err != nil {
		return nil, err
	}
	marked := untimed.Lookup(len(clocks))
	untimed = slices.Clone(untimed)
	for key, clock := range clocks {
		if _, read := clocks[clock]; read || clock == 0 || marked.Contains(key) {
			continue
		}
		if !allowed(framer.ResourceIDs(channel.Keys{clock})[0]) {
			untimed = append(untimed, key)
		}
	}
	return untimed, nil
}

// replyClocks returns each distinct index of the stored channels in channels that
// channels or writable holds, then each distinct clock of picked, which maps each
// stored channel with no index to the clock that storage picked for it. A virtual
// channel has no clock.
func replyClocks(
	channels []channel.Channel,
	writable channel.Keys,
	picked framer.PickedClocks,
) channel.Keys {
	var (
		keys    = set.New(channel.KeysFromChannels(channels)...)
		allowed = set.New(writable...)
		seen    = set.New[channel.Key]()
		clocks  channel.Keys
	)
	for _, ch := range channels {
		index := ch.Index()
		if ch.Virtual || index == 0 || seen.Contains(index) ||
			(!keys.Contains(index) && !allowed.Contains(index)) {
			continue
		}
		seen.Add(index)
		clocks = append(clocks, index)
	}
	for _, ch := range channels {
		if clock, ok := picked[ch.Key()]; ok && !seen.Contains(clock) {
			seen.Add(clock)
			clocks = append(clocks, clock)
		}
	}
	return clocks
}

// writableClocks returns the index of each channel in channels that channels does not
// hold and that subject may create, by enforcer. A writer of channels writes only these
// indexes.
func writableClocks(
	ctx context.Context,
	enforcer *rbac.Enforcer,
	subject resource.ID,
	channels []channel.Channel,
) (channel.Keys, error) {
	allowed, err := enforcer.Allowed(ctx, subject, access.ActionCreate)
	if err != nil {
		return nil, err
	}
	var (
		keys    = set.New(channel.KeysFromChannels(channels)...)
		checked = set.New[channel.Key]()
		clocks  channel.Keys
	)
	for _, ch := range channels {
		index := ch.Index()
		if index == 0 || keys.Contains(index) || checked.Contains(index) {
			continue
		}
		checked.Add(index)
		if allowed(framer.ResourceIDs(channel.Keys{index})[0]) {
			clocks = append(clocks, index)
		}
	}
	return clocks, nil
}

// enforceSource enforces retrieve access of subject on source, the channel whose stamps
// a writer takes, and on its index, since the writer copies the stamps of the index. A
// source with no record is left to the writer, which refuses it.
func (s *Service) enforceSource(
	ctx context.Context,
	snap gorp.Snapshot,
	enforcer *rbac.Enforcer,
	subject resource.ID,
	source channel.Key,
) error {
	var found []channel.Channel
	if err := s.channel.NewRetrieve().
		Entries(&found).
		Where(channel.MatchKeys(source)).
		Exec(ctx, snap); err != nil && !errors.Is(err, query.ErrNotFound) {
		return err
	}
	keys := channel.Keys{source}
	if len(found) > 0 && found[0].Index() != 0 && found[0].Index() != source {
		keys = append(keys, found[0].Index())
	}
	return enforcer.Enforce(ctx, access.Request{
		Subject: subject,
		Action:  access.ActionRetrieve,
		Objects: framer.ResourceIDs(keys),
	})
}

// unopenedIndexes returns each index that a writer of channels that auto indexes
// stamps and that channels does not hold, once each.
func unopenedIndexes(channels []channel.Channel) channel.Keys {
	dist := make([]distchannel.Channel, len(channels))
	for i, ch := range channels {
		dist[i] = ch.Distribution()
	}
	var (
		keys    = set.New(channel.KeysFromChannels(channels)...)
		stamped = distchannel.StampedIndexes(dist)
		indexes channel.Keys
	)
	for _, ch := range dist {
		index, ok := stamped[ch.Key()]
		if ok && !keys.Contains(index) {
			keys.Add(index)
			indexes = append(indexes, index)
		}
	}
	return indexes
}

// untimedKeys returns untimed with the keys that untimed adds for the channels of keys.
func (s *Service) untimedKeys(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
	keys, untimed channel.Keys,
) (channel.Keys, error) {
	var channels []channel.Channel
	if err := s.channel.NewRetrieve().
		Entries(&channels).
		Where(channel.MatchKeys(keys...)).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	clocks, err := s.clocks(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	return s.untimed(ctx, snap, subject, clocks, untimed)
}

// mergeTimeRanges returns ranges sorted by start, with each run of ranges that overlap
// or touch merged into one. It returns a validation error when ranges is empty or holds
// a range that ends before it starts.
func mergeTimeRanges(ranges []telem.TimeRange) ([]telem.TimeRange, error) {
	if len(ranges) == 0 {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"a read must take at least one time range",
		)
	}
	for _, tr := range ranges {
		if !tr.Valid() {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"a read cannot take time range %s, which ends before it starts",
				tr,
			)
		}
	}
	sorted := slices.SortedFunc(slices.Values(ranges), func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	merged := sorted[:1]
	for _, tr := range sorted[1:] {
		if last := &merged[len(merged)-1]; tr.Start <= last.End {
			last.End = max(last.End, tr.End)
			continue
		}
		merged = append(merged, tr)
	}
	return merged, nil
}

// enforceRetrieve reports whether subject may retrieve every given channel and every
// channel the calculated ones among them read. It reads through snap.
func (s *Service) enforceRetrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
	keys channel.Keys,
) error {
	if err := s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: subject,
		Action:  access.ActionRetrieve,
		Objects: framer.ResourceIDs(keys),
	}); err != nil {
		return err
	}
	return s.enforceInputs(ctx, snap, subject, keys)
}

// enforceInputs reports whether subject may retrieve every channel that the calculated
// channels among keys read. It reads through snap. A denial names a read channel only
// when subject can retrieve the channel.
func (s *Service) enforceInputs(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
	keys channel.Keys,
) error {
	inputs, err := s.calculation.Inputs(ctx, snap, keys)
	if err != nil {
		return err
	}
	return apichannel.EnforceData(ctx, snap, s.access, subject, inputs)
}

// retrieveMissingIndexes returns the records of every index channel the given channels
// are indexed by that is not already among them.
func (s *Service) retrieveMissingIndexes(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []channel.Channel,
) ([]channel.Channel, error) {
	present := set.New(channel.KeysFromChannels(channels)...)
	var missing channel.Keys
	for _, ch := range channels {
		if idx := ch.Index(); idx != 0 && !present.Contains(idx) {
			missing = append(missing, idx)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	var indexes []channel.Channel
	err := s.channel.NewRetrieve().
		Entries(&indexes).
		Where(channel.MatchKeys(missing.Unique()...)).
		Exec(ctx, snap)
	return indexes, err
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
		signal.WithInstrumentation(s.Child("frame_iterator")),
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
			res.Error = s.errs.Encode(s.namer.Name(ctx, subject, res.Error), false)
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
	if err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if err = s.enforceRetrieve(ctx, snap, subject, req.Keys); err != nil {
			return err
		}
		req.UntimedKeys, err = s.untimedKeys(
			ctx,
			snap,
			subject,
			req.Keys,
			req.UntimedKeys,
		)
		return err
	}); err != nil {
		return nil, err
	}
	iter, err := s.internal.NewStreamIterator(ctx, framer.IteratorConfig{
		Bounds:      req.Bounds,
		Keys:        req.Keys,
		UntimedKeys: req.UntimedKeys,
		ChunkSize:   req.ChunkSize,
		Reduction:   req.Reduction,
		Contiguous:  req.Contiguous,
	})
	if err != nil {
		return nil, err
	}
	if err := stream.Send(IteratorResponse{
		Variant: framer.IteratorResponseVariantAck,
		Ack:     true,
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
		ctx, signal.WithInstrumentation(s.Child("frame_streamer")),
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
				err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
					req, err = s.checkStreamRequest(ctx, snap, subject, req)
					return err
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

// checkStreamRequest checks that subject may read the channels of req, and returns req
// with the keys that the stream sends with no time.
func (s *Service) checkStreamRequest(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
	req StreamerRequest,
) (StreamerRequest, error) {
	if err := s.enforceRetrieve(ctx, snap, subject, req.Keys); err != nil {
		return req, err
	}
	var err error
	req.UntimedKeys, err = s.untimedKeys(ctx, snap, subject, req.Keys, req.UntimedKeys)
	return req, err
}

func (s *Service) openStreamer(
	ctx context.Context,
	subject resource.ID,
	stream StreamerStream,
) (framer.Streamer, StreamerRequest, error) {
	req, err := stream.Receive()
	if err != nil {
		return nil, req, err
	}
	if err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		req, err = s.checkStreamRequest(ctx, snap, subject, req)
		return err
	}); err != nil {
		return nil, req, err
	}
	// The ack fires only after the relay applies this streamer's demands, so a write
	// issued after the client sees it is guaranteed to be delivered.
	req.SendOpenAck = true
	req.Backlog = framer.StreamerResponseBufferSize
	streamer, err := s.internal.NewStreamer(ctx, req)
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
	// ControlSubject is an identifier for the writer.
	ControlSubject control.Subject `json:"control_subject"`
	// Authorities is the authority to use when writing to the channels. We set this as
	// a uint32 and not control.Authorities because MessagePack has a tough time
	// decoding lists of uint8.
	Authorities []uint32 `json:"authorities"`
	// Keys is keys to write to. At least one key must be provided. The series of the
	// channels of one index must have the same length.
	//
	// [REQUIRED]
	Keys channel.Keys `json:"keys"`
	// Start marks the start of the time range that the writer claims, which keeps late
	// data and deletes of other callers out. When Start is zero, the writer claims no
	// time until its first write, in every mode. If telemetry occupying a non-zero
	// Start already exists for the provided keys, the writer fails to open.
	//
	// [OPTIONAL]
	Start telem.TimeStamp `json:"start"`
	// AutoIndexPersistInterval is the interval at which commits to the index will be
	// persisted. To persist every commit to guarantee minimal loss of data, set
	// AutoIndexPersistInterval to writer.AlwaysIndexPersistOnAutoCommit.
	AutoIndexPersistInterval telem.TimeSpan `json:"auto_index_persist_interval"`
	// Mode sets the persistence and streaming mode for the writer. The default mode is
	// writer.ModePersistStream.
	Mode framer.WriterMode `json:"mode"`
	// ErrOnUnauthorized sets whether the writer fails to open when another writer
	// controls one of its channels. If false, the writer opens, and its writes to the
	// channels that it does not control are dropped.
	ErrOnUnauthorized bool `json:"err_on_unauthorized"`
	// EnableAutoCommit determines whether the writer will automatically commit after
	// each write. If EnableAutoCommit is true, then the writer will commit after each
	// write, and will flush that commit to index on FS after the specified
	// AutoIndexPersistInterval.
	EnableAutoCommit bool `json:"enable_auto_commit"`
	// AutoIndex causes the server to generate timestamps for any index channel in the
	// writer's Keys that is not provided in a given Write frame. The first sample in
	// each Write call is stamped with the Core's current time, or 1ns after Start or
	// the last generated stamp of its index when either is later. The remaining
	// samples are spaced 1ns apart, so the stamps of each index rise across Write
	// calls. The writer also stamps the index of each stored data channel in Keys that
	// Keys does not hold, so the subject needs create access to that index.
	AutoIndex bool `json:"auto_index"`
	// TimeGroups splits the stored data channels of Keys into groups that each take one
	// time, so a write holds all channels of a group or none of them. A write holds the
	// time of each group under its clock, which the reply to the open gives in the
	// order of the groups. The subject needs create access to the index of each
	// channel of the groups.
	TimeGroups []channel.Keys `json:"time_groups"`
	// TimeOf is the channel whose stored stamps the channels of Keys take. The subject
	// needs retrieve access to it and to its index.
	TimeOf channel.Key `json:"time_of"`
	// ArrivalTimed causes the Core to stamp each write on arrival, and to fail a write
	// that holds time. The subject needs create access to the index of each stored
	// channel of Keys.
	ArrivalTimed bool `json:"arrival_timed"`
	// DataTypes names the data type that the writer writes for a channel of Keys, by
	// key. A channel with no entry takes its data type at the open.
	DataTypes map[channel.Key]telem.DataType `json:"data_types"`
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
	// Clocks holds, in the reply to the open command only, each distinct index of the
	// writer's stored channels that the writer may write, in no set order, then the
	// clock that storage picked for the stored channels with no index, which a write
	// holds their time under. A client takes a channel's clock from its index, not from
	// Clocks. For a writer with TimeGroups, Clocks holds the clock of each group
	// instead, in the order of the groups. Groups that share an index share a clock.
	Clocks channel.Keys `json:"clocks"`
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
// client is free to send segments.
// The server will persist the segments to disk.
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
		ctx, signal.WithInstrumentation(s.Child("frame_writer")),
	)
	// cancellation here would occur for one of two reasons. Either we encounter a fatal
	// error (transport or writer internal) and we need to free all resources, OR the
	// client executed the close command on the writer (in which case resources have
	// already been freed and cancel does nothing).
	defer cancel()

	// The pipeline runs on its own context, which holds no subject.
	subject := auth.GetSubject(ctx)
	w, err := s.openWriter(sCtx, subject, auth.GetSession(ctx), stream)
	if err != nil {
		return err
	}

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
	subject resource.ID,
	res framer.WriterResponse,
) (WriterResponse, bool, error) {
	return WriterResponse{
		Command:    res.Command,
		Authorized: res.Authorized,
		Err:        s.errs.Encode(s.namer.Name(ctx, subject, res.Err), false),
		End:        res.End,
		Late:       res.Late,
	}, true, nil
}

func (s *Service) openWriter(
	ctx context.Context,
	subject resource.ID,
	session svcauth.Session,
	stream WriterStream,
) (framer.StreamWriter, error) {
	req, err := stream.Receive()
	if err != nil {
		return nil, err
	}
	if req.Command != WriterCommandOpen {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"the first writer request must be an open command, not %s",
			req.Command,
		)
	}

	var (
		clocks   channel.Keys
		channels []channel.Channel
	)
	if err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		enforcer := s.access.NewEnforcer(snap)
		if err = enforcer.Enforce(ctx, access.Request{
			Subject: subject,
			Action:  access.ActionCreate,
			Objects: framer.ResourceIDs(req.Config.Keys),
		}); err != nil {
			return err
		}
		if err = s.channel.NewRetrieve().
			Entries(&channels).
			Where(channel.MatchKeys(req.Config.Keys...)).
			Exec(ctx, snap); err != nil {
			return err
		}
		if req.Config.AutoIndex || req.Config.ArrivalTimed ||
			len(req.Config.TimeGroups) > 0 {
			if indexes := unopenedIndexes(channels); len(indexes) > 0 {
				if err = enforcer.Enforce(ctx, access.Request{
					Subject: subject,
					Action:  access.ActionCreate,
					Objects: framer.ResourceIDs(indexes),
				}); err != nil {
					return err
				}
			}
		}
		if req.Config.TimeOf != 0 {
			if err = s.enforceSource(
				ctx, snap, enforcer, subject, req.Config.TimeOf,
			); err != nil {
				return err
			}
		}
		clocks, err = writableClocks(ctx, enforcer, subject, channels)
		return err
	}); err != nil {
		return nil, err
	}
	if req.Config.ControlSubject.Name == "" {
		req.Config.ControlSubject.Name, err = s.principalName(ctx, session)
		if err != nil {
			return nil, err
		}
	}

	authorities := make([]control.Authority, len(req.Config.Authorities))
	for i, a := range req.Config.Authorities {
		authorities[i] = control.Authority(a)
	}

	cfg := framer.WriterConfig{
		ControlSubject:           req.Config.ControlSubject,
		Start:                    req.Config.Start,
		Keys:                     req.Config.Keys,
		Clocks:                   clocks,
		Authorities:              authorities,
		Mode:                     req.Config.Mode,
		ErrOnUnauthorized:        new(req.Config.ErrOnUnauthorized),
		EnableAutoCommit:         new(req.Config.EnableAutoCommit),
		AutoIndexPersistInterval: req.Config.AutoIndexPersistInterval,
		AutoIndex:                new(req.Config.AutoIndex),
		TimeGroups:               req.Config.TimeGroups,
		TimeOf:                   req.Config.TimeOf,
		ArrivalTimed:             new(req.Config.ArrivalTimed),
		DataTypes:                req.Config.DataTypes,
		SkipsLate:                new(req.Config.SkipsLate),
	}
	w, picked, err := s.internal.NewTimedStreamWriter(ctx, cfg)
	if err != nil {
		// The errors of the time that an open declares name channels as frame errors
		// do. The errors of other opens keep their keys.
		if len(cfg.TimeGroups) > 0 || cfg.TimeOf != 0 || req.Config.ArrivalTimed {
			return nil, s.namer.Name(ctx, subject, err)
		}
		return nil, err
	}
	replied := replyClocks(channels, clocks, picked)
	if len(cfg.TimeGroups) > 0 {
		indexes := make(map[channel.Key]channel.Key, len(channels))
		for _, ch := range channels {
			indexes[ch.Key()] = ch.Index()
		}
		maps.Copy(indexes, picked)
		replied = cfg.GroupClocks(func(k channel.Key) channel.Key { return indexes[k] })
	}

	// Let the client know the writer is ready to receive segments.
	if err := stream.Send(WriterResponse{
		Command: framer.WriterCommandOpen,
		Err:     errors.Payload{Type: errors.TypeNil},
		Clocks:  replied,
	}); err != nil {
		return nil, errors.Combine(err, release(w))
	}
	return w, nil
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

// principalName returns "<owner> (<qualifier>)" for the session that opened the
// request. The owner is the user or rack that holds the session's API key, and the
// qualifier is the key's name. A session with no API key names its user and the
// user's username. An empty qualifier leaves the owner alone.
func (s *Service) principalName(
	ctx context.Context,
	session svcauth.Session,
) (string, error) {
	var name string
	err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var key apikey.APIKey
		err := s.apiKey.NewRetrieve().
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
		if err = s.password.NewRetrieve().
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
		err = s.user.NewRetrieve().Where(user.MatchKeys(key)).Entry(&u).Exec(ctx, snap)
		return u.Name, err
	}
	if owner.Type == resource.TypeRack {
		key, err := rack.KeyFromResourceID(owner)
		if err != nil {
			return "", err
		}
		var r rack.Rack
		err = s.rack.NewRetrieve().Where(rack.MatchKeys(key)).Entry(&r).Exec(ctx, snap)
		return r.Name, err
	}
	panic(fmt.Sprintf("session owner %v is not a user or a rack", owner))
}
