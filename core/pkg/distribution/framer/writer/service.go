// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package writer writes frames to channels. It provides a Writer with a method-based
// interface, and a StreamWriter that passes requests and responses through streams
// (implementing the confluence.Segment interface).
package writer

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"sync/atomic"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Config is the configuration necessary for opening a Writer or StreamWriter.
type Config struct {
	// ErrOnUnauthorized sets whether the writer fails to open when another writer
	// controls one of its channels. If false, the writer opens, and its writes to the
	// channels that it does not control are dropped.
	//
	// [OPTIONAL] - Defaults to False
	ErrOnUnauthorized *bool
	// EnableAutoCommit sets whether the writer commits after each write, and syncs
	// those commits as AutoIndexPersistInterval says.
	//
	// [OPTIONAL] - Defaults to true.
	EnableAutoCommit *bool
	// Sync is set to true if the writer should send acknowledgments for every write
	// request, not just on failed requests.
	//
	// This only applies to write operations, as the writer will always send
	// acknowledgments for calls to Commit and SetAuthority.
	//
	// This setting is good for testing and debugging purposes, as it provides
	// guarantees that a writer has successfully processed a frame, but can have a
	// considerable performance impact.
	//
	// [OPTIONAL] - Defaults to false.
	Sync *bool
	// ControlSubject identifies the writer in control transfers.
	//
	// [REQUIRED] - The name is required. The key defaults to a new UUID.
	ControlSubject control.Subject
	// Keys are the channel keys to write to. At least one key must be provided. All
	// Frames written to the Writer must have a array specified for each key, and all
	// series must be the same length.
	//
	// [REQUIRED]
	Keys channel.Keys
	// Authorities sets the control authority the writer has on each channel for the
	// write. This should either be a single authority for all channels or a slice of
	// authorities with the same length as the number of channels where each authority
	// corresponds to the channel at the same index. Defaults to absolute authority for
	// all channels.
	//
	// [OPTIONAL]
	Authorities []control.Authority
	// Start marks the start of the time range that the writer claims, which keeps late
	// data and deletes of other callers out. When Start is zero, the writer claims no
	// time until its first write, in every mode. If telemetry occupying a non-zero
	// Start already exists for the provided keys, the writer fails to open.
	//
	// [OPTIONAL]
	Start telem.TimeStamp
	// AutoIndexPersistInterval is the least time between two syncs of auto commits. To
	// sync every auto commit, so that no committed sample is lost, set it to
	// AlwaysIndexPersistOnAutoCommit. A writer that does not auto commit syncs every
	// commit.
	//
	// [OPTIONAL] - Defaults to 1s.
	AutoIndexPersistInterval telem.TimeSpan
	// Mode sets whether the writer persists its frames, streams them, or both.
	//
	// [OPTIONAL] - Defaults to ModePersistStream.
	Mode Mode
	// TimeGroups splits the stored channels of Keys into groups that each take one
	// time, so a frame holds all channels of a group or none of them. Each stored
	// channel of Keys is in exactly one group, and no group holds a virtual channel.
	// With no TimeGroups and no TimeOf, the stored channels of Keys share one time, and
	// a frame can hold some of them. One that frames leave out often then moves to
	// another clock.
	//
	// [OPTIONAL] - Defaults to no groups.
	TimeGroups []channel.Keys
	// TimeOf is the stored data channel whose stamps the channels of Keys take, from
	// its sample at Start. Samples written ahead of the source wait until the source
	// commits their stamps. Needs Start.
	//
	// [OPTIONAL] - Defaults to no channel.
	TimeOf channel.Key
	// ArrivalTimed causes the writer to stamp each group of a frame on arrival. The
	// first sample of the group is stamped with telem.Now(), or 1ns after Start or
	// after the last stamp of the group when either is later. The remaining samples of
	// the frame are spaced 1ns apart. A frame that holds time fails.
	//
	// [OPTIONAL] - Defaults to false.
	ArrivalTimed *bool
	// DataTypes names the data type that the writer writes for a channel of Keys, by
	// key. A channel with no entry takes its data type at the open.
	//
	// [OPTIONAL] - Defaults to the data type of each channel at the open.
	DataTypes map[channel.Key]telem.DataType
	// Aligned marks a calculation session, a writer whose caller sets the alignment,
	// the time range, and the clock of each series of a free channel. The writer keeps
	// them, where it otherwise numbers and stamps each series in a domain of its own.
	// The frames of such a writer may also hold the time series of each clock that a
	// series names, which go to the relay only. Such a writer holds no channel that
	// Cesium stores.
	//
	// [OPTIONAL] - Defaults to false.
	Aligned *bool
	// SkipsLate keeps the writer open when the time of a write does not fit: when it is
	// not after the last sample that the writer stored in the clock, or when it reaches
	// samples that are stored already. The write then leaves out the samples that do
	// not fit, stores and streams the rest, and gets a response that names them in
	// Late. Only a stream writer sees Late: Writer drops it. Without SkipsLate, such a
	// write fails the writer. A writer that only persists cannot set it.
	//
	// With SkipsLate, a write also stores and does not stream each sample of a stored
	// channel that is more than 1 s older than the last one that another control
	// subject streamed on the channel since the Core started. Late names those too.
	//
	// [OPTIONAL] - Defaults to false.
	SkipsLate *bool
}

var _ config.Config[Config] = Config{}

// DefaultConfig is the default configuration for opening a new writer. This
// configuration is not valid by itself and must be overridden by the required fields
// specified in Config.
func DefaultConfig() Config {
	return Config{
		ControlSubject:           control.Subject{Key: uuid.New().String()},
		Authorities:              []control.Authority{control.AuthorityAbsolute},
		ErrOnUnauthorized:        new(false),
		Mode:                     ModePersistStream,
		EnableAutoCommit:         new(true),
		AutoIndexPersistInterval: 1 * telem.Second,
		Sync:                     new(false),
		ArrivalTimed:             new(false),
		Aligned:                  new(false),
		SkipsLate:                new(false),
	}
}

// split returns a copy of c holding only the channels that Cesium stores, a copy
// holding only the leased virtual channels in virtual, and the keys of the free
// channels. Each copy gives each of its channels its own authority. It must only be
// called after c has been validated.
func (c Config) split(
	virtual set.Set[channel.Key],
) (stored, leased Config, free channel.Keys) {
	stored, leased = c, c
	stored.Keys = make(channel.Keys, 0, len(c.Keys))
	stored.Authorities = make([]control.Authority, 0, len(c.Keys))
	leased.Keys, leased.Authorities = nil, nil
	for i, key := range c.Keys {
		auth := c.Authorities[i%len(c.Authorities)]
		switch {
		case key.Free():
			free = append(free, key)
		case virtual.Contains(key):
			leased.Keys = append(leased.Keys, key)
			leased.Authorities = append(leased.Authorities, auth)
		default:
			stored.Keys = append(stored.Keys, key)
			stored.Authorities = append(stored.Authorities, auth)
		}
	}
	return stored, leased, free
}

// controlled returns c without its free channels, which have no control.
func (c Config) controlled() Config {
	controlled, _, _ := c.split(nil)
	return controlled
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotEmptySlice("keys", c.Keys)
	v.Exec(func() error {
		return validate.PathedError(c.ControlSubject.Validate(), "control_subject")
	})
	v.NotNil("enable_auto_commit", c.EnableAutoCommit)
	v.NotNil("sync", c.Sync)
	v.NotNil("err_on_unauthorized", c.ErrOnUnauthorized)
	v.NotNil("arrival_timed", c.ArrivalTimed)
	v.NotNil("aligned", c.Aligned)
	v.NotNil("skips_late", c.SkipsLate)
	v.Ternary(
		"skips_late",
		c.SkipsLate != nil && *c.SkipsLate && c.Mode == ModePersistOnly,
		"cannot be set on a writer that only persists",
	)
	v.Ternaryf(
		"mode",
		c.Mode < ModePersistStream || c.Mode > ModeStreamOnly,
		"unknown writer mode %d",
		c.Mode,
	)
	v.Ternaryf(
		"authorities",
		len(c.Authorities) != 1 && len(c.Authorities) != len(c.Keys),
		"authorities must be a single authority or a slice of authorities with the same length as keys",
	)
	v.Exec(c.validateTime)
	v.Exec(c.validateDataTypes)
	return v.Error()
}

// validateDataTypes checks that each entry of c.DataTypes names a known data type for a
// channel of c.Keys.
func (c Config) validateDataTypes() error {
	for _, key := range slices.Sorted(maps.Keys(c.DataTypes)) {
		var err error
		switch {
		case !c.Keys.Contains(key):
			err = channelInvalid(
				key,
				"has a data type, but the writer does not open it",
			)
		case c.DataTypes[key] == "":
			err = channelInvalid(key, "has an empty data type")
		case telem.CodeOf(c.DataTypes[key]) == telem.DataTypeCodeUnknown:
			err = channelInvalid(
				key,
				"has an unknown data type "+strconv.Quote(string(c.DataTypes[key])),
			)
		}
		if err != nil {
			return validate.PathedError(err, "data_types")
		}
	}
	return nil
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.ControlSubject.Name = override.String(
		c.ControlSubject.Name,
		other.ControlSubject.Name,
	)
	c.ControlSubject.Key = override.String(
		c.ControlSubject.Key,
		other.ControlSubject.Key,
	)
	c.ControlSubject.Group = override.Numeric(
		c.ControlSubject.Group,
		other.ControlSubject.Group,
	)
	c.Keys = override.Slice(c.Keys, other.Keys.Unique())
	c.Start = override.Zero(c.Start, other.Start)
	c.Authorities = override.Slice(c.Authorities, other.Authorities)
	c.ErrOnUnauthorized = override.Nil(c.ErrOnUnauthorized, other.ErrOnUnauthorized)
	c.Mode = override.Numeric(c.Mode, other.Mode)
	c.EnableAutoCommit = override.Nil(c.EnableAutoCommit, other.EnableAutoCommit)
	c.AutoIndexPersistInterval = override.Numeric(
		c.AutoIndexPersistInterval,
		other.AutoIndexPersistInterval,
	)
	c.Sync = override.Nil(c.Sync, other.Sync)
	c.TimeGroups = override.Slice(c.TimeGroups, other.TimeGroups)
	c.TimeOf = override.Numeric(c.TimeOf, other.TimeOf)
	c.ArrivalTimed = override.Nil(c.ArrivalTimed, other.ArrivalTimed)
	c.Aligned = override.Nil(c.Aligned, other.Aligned)
	c.SkipsLate = override.Nil(c.SkipsLate, other.SkipsLate)
	c.DataTypes = override.If(c.DataTypes, other.DataTypes, len(other.DataTypes) > 0)
	return c
}

// ErrDiskFull is the error of a write that a full disk refused. The write stored and
// streamed nothing. A writer that streams gets it only with Config.TimeOf set, also
// after the disk has room again, since samples that the disk refused leave no stamps to
// place later samples on.
var ErrDiskFull = errors.New("the disk is full: no space left on device")

// ServiceConfig is the configuration for opening a Writer Service.
type ServiceConfig struct {
	// Writes is where writers send every frame they write, for the relay to stream.
	//
	// [REQUIRED]
	Writes confluence.Inlet[relay.Response]
	// RelayStopped closes when the relay stops. Writes then skip the relay.
	//
	// [REQUIRED]
	RelayStopped <-chan struct{}
	// TS is the local time series store to write to.
	//
	// [REQUIRED]
	TS *cesium.DB
	// DiskFull reports whether the disk has no room for samples, and how often it ran
	// out of room. While it is full, a write that streams stores nothing, and any other
	// write fails with ErrDiskFull. Each write calls it, so it must not block.
	//
	// [OPTIONAL] - Defaults to a disk that is never full.
	DiskFull func() (full bool, times uint64)
	// Clock times the AutoIndexPersistInterval of each writer, and the first alignment
	// of each channel that is not stored. It must be monotonic.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
	// ErrorHandler gets the cesium.ErrSamplesDropped errors of each writer that closes
	// after its client is gone, so no caller gets them. It must not block.
	//
	// [OPTIONAL] - Defaults to a log of the error at the Error level.
	ErrorHandler func(error)
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (cfg ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("writes", cfg.Writes)
	v.NotNil("relay_stopped", cfg.RelayStopped)
	v.NotNil("ts", cfg.TS)
	v.NotNil("clock", cfg.Clock)
	v.NotNil("disk_full", cfg.DiskFull)
	return v.Error()
}

// Override implements config.Config.
func (cfg ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	cfg.Writes = override.Nil(cfg.Writes, other.Writes)
	cfg.RelayStopped = override.Nil(cfg.RelayStopped, other.RelayStopped)
	cfg.TS = override.Nil(cfg.TS, other.TS)
	cfg.Clock = override.Nil(cfg.Clock, other.Clock)
	cfg.DiskFull = override.Nil(cfg.DiskFull, other.DiskFull)
	cfg.ErrorHandler = override.Nil(cfg.ErrorHandler, other.ErrorHandler)
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	return cfg
}

// Service is the central service for the writer package, allowing the caller to open
// Writers and StreamWriters for writing data to channels.
type Service struct {
	// freeWriteAlignments counts the alignments of each free channel across all writers
	// of this service, so concurrent free writers stamp distinct alignment domains.
	freeWriteAlignments *freeWriteAlignments
	// resolver looks up the records of free and virtual channels at open time.
	resolver atomic.Pointer[channel.Resolver]
	claims   *claims
	controls *controls
	cfg      ServiceConfig
}

// ControlStates returns the state of control over each channel that a writer controls.
func (s *Service) ControlStates() []ControlState { return s.controls.states() }

// OnControlUpdate calls handler with each batch of control transfers between writers.
func (s *Service) OnControlUpdate(
	handler func(context.Context, ControlUpdate),
) observe.Disconnect {
	return s.controls.updates.OnChange(handler)
}

// ClaimDelete claims keys, which are stored or leased virtual channels, for a delete
// and returns the function that releases the claim, which the caller calls once. While
// the claim holds, a writer open on one of keys waits. ClaimDelete fails with an error
// that wraps cesium.ErrOpen when a writer holds one of keys.
func (s *Service) ClaimDelete(keys channel.Keys) (release func(), err error) {
	if release, err = s.claims.claim(keys); err == nil {
		s.controls.commands.forget(keys)
	}
	return release, err
}

// NameHolder returns err with a refusal of a time range that a writer holds rewritten
// to name that writer and the part of the time range it holds.
func (s *Service) NameHolder(err error) error {
	return s.controls.nameHolder(err)
}

// SetChannelResolver injects the resolver used to look up the records of free and
// virtual channels when a writer is opened. It must be called before opening writers on
// such channels.
func (s *Service) SetChannelResolver(r channel.Resolver) { s.resolver.Store(&r) }

// NewService opens the writer service using the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{
		Clock:    xtime.Real,
		DiskFull: func() (bool, uint64) { return false, 0 },
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = func(err error) {
			cfg.L.Error(
				"dropped samples of a writer whose client is gone",
				zap.Error(err),
			)
		}
	}
	return &Service{
		cfg:      cfg,
		claims:   newClaims(),
		controls: newControls(cfg.Instrumentation),
		freeWriteAlignments: &freeWriteAlignments{
			clock:    cfg.Clock,
			counters: make(map[channel.Key]*telem.AlignmentCounter),
		},
	}, nil
}

const (
	synchronizerAddr  = address.Address("synchronizer")
	storageWriterAddr = address.Address("storage_writer")
	freeWriterAddr    = address.Address("free_writer")
	switchAddr        = address.Address("switch")
	sequencerAddr     = address.Address("sequencer")
)

// Open a new writer using the given configuration. The provided context is used to
// control the lifetime of goroutines spawned by the writer. If the given context is
// cancelled, the writer will immediately abort all pending writes and return an error.
func (s *Service) Open(ctx context.Context, cfgs ...Config) (*Writer, error) {
	cfg, err := config.New(DefaultConfig(), cfgs...)
	if err != nil {
		return nil, err
	}
	seg, picked, err := s.NewTimedStream(ctx, cfg)
	if err != nil {
		return nil, err
	}
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(s.cfg.Instrumentation),
	)
	req := confluence.NewStream[Request]()
	res := confluence.NewStream[Response]()
	seg.InFrom(req)
	seg.OutTo(res)
	seg.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.CancelOnFail(),
		confluence.RecoverWithErrOnPanic(),
	)
	return &Writer{
		Clocks:    picked,
		cfg:       cfg,
		requests:  req,
		responses: res,
		shutdown:  signal.NewHardShutdown(sCtx, cancel),
	}, nil
}

// PickedClocks maps each stored channel of a writer to the clock that storage picked
// for its group at the open. A frame holds the time of a group under that clock.
type PickedClocks map[channel.Key]channel.Key

// NewStream opens a new StreamWriter using the given configuration. The provided
// context is only used for opening the stream and is not used for concurrent flow
// control. The context for managing flow control must be provided to StreamWriter.Flow.
// It is NewTimedStream for a caller that does not write the time of its samples.
func (s *Service) NewStream(ctx context.Context, cfgs ...Config) (StreamWriter, error) {
	w, _, err := s.NewTimedStream(ctx, cfgs...)
	return w, err
}

// NewTimedStream opens a new StreamWriter as NewStream does, and also returns the clock
// that storage picked for each stored channel of the writer.
func (s *Service) NewTimedStream(
	ctx context.Context,
	cfgs ...Config,
) (StreamWriter, PickedClocks, error) {
	cfg, err := config.New(DefaultConfig(), cfgs...)
	if err != nil {
		return nil, nil, err
	}

	stored, virtual, err := s.resolve(ctx, cfg.Keys)
	if err != nil {
		return nil, nil, err
	}
	virtualKeys := keysOf(virtual)
	if err = s.checkTime(ctx, cfg, stored, virtualKeys); err != nil {
		return nil, nil, err
	}
	if err = checkStoredTypes(cfg, stored); err != nil {
		return nil, nil, err
	}
	p := streamParts{cfg: cfg, virtual: virtual}
	p.storedCfg, p.leased, p.freeKeys = cfg.split(virtualKeys)

	// Reserve the write alignments before any pipeline resources are opened, so a
	// failure requires no cleanup.
	if p.alignments, err = s.reserveFree(p.freeKeys, p.leased.Keys); err != nil {
		return nil, nil, err
	}
	// The hold comes before the Cesium open, and the gates after it, so that no other
	// session's transfer or write waits on either.
	if len(p.leased.Keys) > 0 {
		if p.releaseLeased, err = s.holdLeased(ctx, p.leased); err != nil {
			return nil, nil, err
		}
	}
	return s.openPipeline(ctx, p)
}

// streamParts are what NewTimedStream resolves, reserves, and holds for a writer before
// it opens the pipeline of the writer.
type streamParts struct {
	cfg        Config
	storedCfg  Config
	leased     Config
	virtual    []channel.Channel
	freeKeys   channel.Keys
	alignments map[channel.Key]telem.Alignment
	// releaseLeased releases the hold on the channels of leased.
	releaseLeased func()
}

// leasedChannels returns the leased virtual channels of p, which the storage session of
// the writer gates and writes.
func (p streamParts) leasedChannels() leasedChannels {
	return leasedChannels{
		keys:     p.leased.Keys,
		channels: p.virtual,
		aligner:  newAligner(p.leased.Keys, p.alignments),
		release:  p.releaseLeased,
	}
}

// openPipeline opens the writers of p and connects them into one segment. It releases
// the hold on the leased channels of p when it fails.
func (s *Service) openPipeline(
	ctx context.Context,
	p streamParts,
) (StreamWriter, PickedClocks, error) {
	var (
		hasStorage = len(p.storedCfg.Keys) > 0
		// A writer with stored channels gates and writes its leased virtual channels in
		// its session, so that each command makes one control update.
		freeLeased        = !hasStorage && len(p.leased.Keys) > 0
		hasFree           = len(p.freeKeys) > 0 || freeLeased
		pipe              = plumber.New()
		receiverAddresses []address.Address
		routeSequencerTo  address.Address
		picked            PickedClocks
	)
	pipe.SetSegment(sequencerAddr, &sequencer{})
	pipe.SetSegment(synchronizerAddr, newSynchronizer(
		lo.Ternary(hasStorage, 1, 0)+lo.Ternary(hasFree, 1, 0),
		*p.cfg.Sync,
		s.cfg.Instrumentation,
	))

	if hasStorage {
		routeSequencerTo = storageWriterAddr
		w, clocks, err := s.newStorage(
			ctx,
			p.storedCfg,
			p.cfg.controlled(),
			p.leasedChannels(),
		)
		if err != nil {
			if p.releaseLeased != nil {
				p.releaseLeased()
			}
			return nil, nil, timeOfError(p.storedCfg.TimeOf, err)
		}
		picked = clocks
		pipe.SetSegment(storageWriterAddr, w)
		receiverAddresses = append(receiverAddresses, storageWriterAddr)
	}

	if hasFree {
		routeSequencerTo = freeWriterAddr
		w, err := s.openFree(p, freeLeased)
		if err != nil {
			return nil, nil, err
		}
		pipe.SetSegment(freeWriterAddr, w)
		receiverAddresses = append(receiverAddresses, freeWriterAddr)
	}

	var sw func(context.Context, Request, map[address.Address]Request) error
	if hasStorage && hasFree {
		routeSequencerTo = switchAddr
		sw = switchFree
	}
	return newSegment(pipe, receiverAddresses, routeSequencerTo, sw), picked, nil
}

// holdLeased holds the channels of leased against a delete. The hold waits out a delete
// claim, so it reads the records of the channels again once it holds them: a channel
// that a delete removed fails as not found. It returns the function that releases the
// hold.
func (s *Service) holdLeased(ctx context.Context, leased Config) (func(), error) {
	release, err := s.claims.hold(ctx, leased.Keys)
	if err != nil {
		return nil, err
	}
	if _, _, err = s.resolve(ctx, leased.Keys); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// resolve returns the records of the stored keys of keys, and the records of the leased
// virtual keys. A key with no record fails as not found.
func (s *Service) resolve(
	ctx context.Context,
	keys channel.Keys,
) (
	stored, virtual []channel.Channel,
	err error,
) {
	rp := s.resolver.Load()
	if rp == nil || *rp == nil {
		return nil, nil, errors.New(
			"cannot open a writer: no channel resolver configured",
		)
	}
	records, err := (*rp).Resolve(ctx, keys)
	if err != nil {
		return nil, nil, err
	}
	stored = make([]channel.Channel, 0, len(keys))
	for _, k := range keys {
		r, ok := records[k]
		switch {
		case !ok:
			return nil, nil, channel.Error{Key: k, Err: cesium.ErrChannelNotFound}
		case k.Free():
		case r.Virtual:
			// A session gates a leased virtual channel as shared, whatever an old
			// record holds.
			virtual = append(virtual, channel.Channel{
				Leaseholder: r.Leaseholder,
				LocalKey:    r.LocalKey,
				Virtual:     true,
			})
		default:
			stored = append(stored, r)
		}
	}
	return stored, virtual, nil
}

// keysOf returns the keys of channels, or nil when there are none.
func keysOf(channels []channel.Channel) set.Set[channel.Key] {
	if len(channels) == 0 {
		return nil
	}
	keys := make(set.Set[channel.Key], len(channels))
	for _, ch := range channels {
		keys.Add(ch.Key())
	}
	return keys
}

// reserveFree reserves the write alignments of the free channels freeKeys and the
// leased channels leasedKeys.
func (s *Service) reserveFree(
	freeKeys, leasedKeys channel.Keys,
) (map[channel.Key]telem.Alignment, error) {
	if len(freeKeys) == 0 && len(leasedKeys) == 0 {
		return nil, nil
	}
	return s.freeWriteAlignments.reserve(slices.Concat(freeKeys, leasedKeys))
}

// openFree opens the writer of the free channels of p. When withLeased is true, the
// writer also gates and writes the leased virtual channels of p, and openFree releases
// the hold on them when the gates fail to open.
func (s *Service) openFree(p streamParts, withLeased bool) (StreamWriter, error) {
	var (
		keys    = p.freeKeys
		g       *gates
		release func()
	)
	if withLeased {
		keys = slices.Concat(p.freeKeys, p.leased.Keys)
		gs, transfers, err := s.controls.openGates(p.leased, p.virtual)
		if err != nil {
			p.releaseLeased()
			return nil, err
		}
		s.controls.notify(transfers)
		g, release = gs, p.releaseLeased
	}
	a := newAligner(keys, p.alignments)
	a.kept = *p.cfg.Aligned
	group := p.cfg.ControlSubject.Group
	return s.newFree(p.cfg.Mode, *p.cfg.Sync, a, group, g, release), nil
}

// checkStoredTypes checks that storage can open each channel of stored with the type
// that cfg.DataTypes names for it. Cesium has no segment format for video.
func checkStoredTypes(cfg Config, stored []channel.Channel) error {
	for _, ch := range stored {
		dt, ok := cfg.DataTypes[ch.Key()]
		if !ok {
			continue
		}
		if dt != telem.VideoT {
			continue
		}
		return validate.PathedError(channelInvalid(
			ch.Key(),
			"is not virtual, so the writer cannot write it as video",
		), "data_types")
	}
	return nil
}

// withDataTypes sets the type of each channel of stored to the type that cfg.DataTypes
// names for it, so that storage opens each key with the type that the writer writes.
func withDataTypes(cfg Config, stored []channel.Channel) {
	for i, ch := range stored {
		if dt, ok := cfg.DataTypes[ch.Key()]; ok {
			stored[i].DataType = dt
		}
	}
}

// newSegment connects the sequencer to routeSequencerTo and the receivers to the
// synchronizer, then returns pipe as a segment from the sequencer to the synchronizer.
// When routeSequencerTo is the switch, it also routes the switch sw to the receivers.
func newSegment(
	pipe *plumber.Pipeline,
	receiverAddresses []address.Address,
	routeSequencerTo address.Address,
	sw func(context.Context, Request, map[address.Address]Request) error,
) *plumber.Segment[Request, Response] {
	if routeSequencerTo == switchAddr {
		pipe.SetSegment(
			switchAddr,
			&confluence.BatchSwitch[Request, Request]{Switch: sw},
		)
		plumber.MultiRouter[Request]{
			SourceTargets: []address.Address{switchAddr},
			SinkTargets:   receiverAddresses,
			Stitch:        plumber.StitchWeave,
			Capacity:      len(receiverAddresses) * 5,
		}.MustRoute(pipe)
	}
	pipe.MustConnect[Request](sequencerAddr, routeSequencerTo, 30)
	plumber.MultiRouter[Response]{
		SourceTargets: receiverAddresses,
		SinkTargets:   []address.Address{synchronizerAddr},
		Stitch:        plumber.StitchUnary,
		Capacity:      len(receiverAddresses),
	}.MustRoute(pipe)
	seg := &plumber.Segment[Request, Response]{Pipeline: pipe}
	lo.Must0(seg.RouteInletTo(sequencerAddr))
	lo.Must0(seg.RouteOutletFrom(synchronizerAddr))
	return seg
}

// sendWrite sends res to writes, and skips it once relayStopped closes, so a write
// never waits on a relay that stopped.
func sendWrite(
	ctx context.Context,
	writes confluence.Inlet[relay.Response],
	relayStopped <-chan struct{},
	res relay.Response,
) error {
	select {
	case writes.Inlet() <- res:
		return nil
	case <-relayStopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
