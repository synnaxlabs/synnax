// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package writer is the service-layer entry point for writing telemetry frames to a
// Synnax cluster. It validates writes against channel metadata retrieved from the
// service-layer channel service before forwarding them to the distribution-layer
// writer.
package writer

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// Config is the configuration for opening a Writer or StreamWriter. It is an alias for
// the distribution-layer writer configuration.
type Config = writer.Config

// ServiceConfig is the configuration for opening the service-layer writer Service.
type ServiceConfig struct {
	// Framer is the distribution-layer framer service writes are forwarded to.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel retrieves the channel metadata that validates writes.
	//
	// [REQUIRED]
	Channel *channel.Service
	// DB holds the channels that writes resolve.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Reserved reports whether only the Core writes a channel. NewStream and Open
	// refuse a reserved channel.
	//
	// [OPTIONAL] - no channel is reserved.
	Reserved func(channel.Key) bool
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (cfg ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	cfg.Framer = override.Nil(cfg.Framer, other.Framer)
	cfg.Channel = override.Nil(cfg.Channel, other.Channel)
	cfg.DB = override.Nil(cfg.DB, other.DB)
	cfg.Reserved = override.Nil(cfg.Reserved, other.Reserved)
	return cfg
}

// Validate implements config.Config.
func (cfg ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("framer", cfg.Framer)
	v.NotNil("channel", cfg.Channel)
	v.NotNil("db", cfg.DB)
	return v.Error()
}

// Service is the service-layer entry point for opening Writers and StreamWriters that
// write telemetry frames to a Synnax cluster.
type Service struct{ cfg ServiceConfig }

// NewService creates a new service using the provided configuration(s). Each subsequent
// configuration overrides the one in the previous configuration. If the configuration
// is invalid, NewService returns a nil service and a non-nil error.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

const (
	validatorAddr    address.Address = "validator"
	distributionAddr address.Address = "distribution"
)

// NewStream opens a StreamWriter for the channels in cfg, driven through confluence
// inlet requests and outlet responses. It returns an error if cfg is invalid, or if any
// channel in cfg.Keys cannot be resolved, is reserved, or fails
// channel.Service.CheckOwedTimes. It is NewTimedStream for a caller that does not write
// the time of its samples.
func (s *Service) NewStream(ctx context.Context, cfg Config) (StreamWriter, error) {
	w, _, err := s.NewTimedStream(ctx, cfg)
	return w, err
}

// Opened holds what an open settled for a writer.
type Opened struct {
	// Clocks holds the clock that storage picked for each stored channel of the writer.
	// A frame holds the time of the group of a channel under that clock.
	Clocks PickedClocks
	// SubjectKey is the key of the control subject of the writer.
	SubjectKey string
}

// subjectKey returns the key of the control subject of a writer that opens with cfg.
// The writers of a task that take control share the key of the task, so the Core
// refuses a second one on a channel and knows a task after it opens its writer again. A
// writer that only persists works beside the live writer of its task, so it gets a key
// of its own, as every other writer does.
func subjectKey(cfg Config) string {
	src := cfg.ControlSubject.Source
	if src != nil && src.Type == string(resource.TypeTask) &&
		cfg.Mode != ModePersistOnly {
		return src.Key
	}
	return uuid.New().String()
}

// NewTimedStream opens a StreamWriter as NewStream does, and also returns what the open
// settled. It sets the key of the control subject itself, whatever cfg holds. A unit of
// cfg.Units that its channel never had gets an entry in the units of the channel.
func (s *Service) NewTimedStream(
	ctx context.Context,
	cfg Config,
) (StreamWriter, Opened, error) {
	cfg.ControlSubject.Key = subjectKey(cfg)
	keys := cfg.Keys.Unique()
	if s.cfg.Reserved != nil {
		for _, key := range keys {
			if s.cfg.Reserved(key) {
				return nil, Opened{}, errors.Wrapf(
					validate.ErrValidation,
					"channel %d holds changes that only the Core writes",
					key,
				)
			}
		}
	}
	if err := s.cfg.Channel.CheckOwedTimes(keys...); err != nil {
		return nil, Opened{}, err
	}
	var channels []channel.Channel
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&channels).
			Exec(ctx, snap)
	}); err != nil {
		return nil, Opened{}, err
	}
	channelMap := make(map[channel.Key]channel.Channel, len(channels))
	for _, ch := range channels {
		channelMap[ch.Key()] = ch
	}
	if err := s.checkBuiltinTypes(channels, cfg.DataTypes); err != nil {
		return nil, Opened{}, err
	}
	if err := s.addUnits(ctx, cfg.Units, channels); err != nil {
		return nil, Opened{}, err
	}
	dist, picked, err := s.cfg.Framer.NewTimedStreamWriter(ctx, cfg)
	if err != nil {
		return nil, Opened{}, err
	}
	pipe := plumber.New()
	pipe.SetSegment[Request, Request](
		validatorAddr,
		newValidator(
			channelMap,
			picked,
			cfg.DataTypes,
			lo.FromPtr(cfg.Aligned),
		),
	)
	pipe.SetSegment[Request, Response](distributionAddr, dist)
	pipe.MustConnect[Request](validatorAddr, distributionAddr, 30)
	seg := &plumber.Segment[Request, Response]{Pipeline: pipe}
	lo.Must0(seg.RouteInletTo(validatorAddr))
	lo.Must0(seg.RouteOutletFrom(distributionAddr))
	return seg, Opened{Clocks: picked, SubjectKey: cfg.ControlSubject.Key}, nil
}

// checkBuiltinTypes returns a path error on data_types, wrapping
// validate.ErrValidation, when named holds another data type for a built-in channel of
// channels. The data type of a built-in channel never changes, so its readers handle
// one type. Any other channel takes a named type, so that a writer that opened before a
// type change can write on. The distribution writer refuses an empty or unknown type.
func (s *Service) checkBuiltinTypes(
	channels []channel.Channel,
	named map[channel.Key]telem.DataType,
) error {
	for _, ch := range channels {
		dt, ok := named[ch.Key()]
		if !ok || dt == ch.DataType || telem.CodeOf(dt) == telem.DataTypeCodeUnknown ||
			!s.cfg.Channel.IsBuiltin(ch.Key()) {
			continue
		}
		return validate.PathedError(distchannel.Error{
			Key: ch.Key(),
			Err: errors.Wrapf(
				validate.ErrValidation,
				"built-in channel %q holds %s, not %s",
				ch.Handle,
				ch.DataType,
				dt,
			),
		}, "data_types")
	}
	return nil
}

// addUnits gives each of channels an entry for the unit that units names for it, when
// the channel never had that unit. Only then does it take the write lock of the store.
func (s *Service) addUnits(
	ctx context.Context,
	units map[channel.Key]string,
	channels []channel.Channel,
) error {
	if len(units) == 0 {
		return nil
	}
	added := make(map[channel.Key]string)
	for _, ch := range channels {
		text := unit.Normalize(units[ch.Key()])
		if text == "" {
			continue
		}
		if _, ok := ch.Distribution().FindUnit(text); !ok {
			added[ch.Key()] = text
		}
	}
	if len(added) == 0 {
		return nil
	}
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		err := s.cfg.Channel.NewWriter(tx).AddUnits(ctx, added)
		return validate.PathedError(err, "units")
	})
}

// Open opens a buffered Writer for the channels in cfg starting at cfg.Start. The
// caller must Close the returned Writer to release its control over its channels. It
// returns an error if cfg is invalid, any channel in cfg.Keys cannot be resolved, or
// any channel in cfg.Keys is reserved or fails channel.Service.CheckOwedTimes.
func (s *Service) Open(ctx context.Context, cfg Config) (*Writer, error) {
	resolved, err := config.New(writer.DefaultConfig(), cfg)
	if err != nil {
		return nil, err
	}
	seg, opened, err := s.NewTimedStream(ctx, resolved)
	if err != nil {
		return nil, err
	}
	return writer.New(ctx, seg, resolved, opened.Clocks, s.cfg.Instrumentation), nil
}
