// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package deleter deletes time ranges of data from channels.
package deleter

import (
	"context"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Service is the distribution layer interface for deleting time ranges of data from
// channels.
type Service struct {
	// resolver looks up the records of the channels of a delete. Set once at startup
	// via SetChannelResolver; a delete of a channel that is not free fails until it is
	// set.
	resolver atomic.Pointer[channel.Resolver]
	// clocks tells which clocks a delete can cut. Set once at startup via SetClocks; a
	// delete of samples that a clock times fails until it is set.
	clocks atomic.Pointer[Clocks]
	cfg    ServiceConfig
}

// Clocks tells which clocks a delete can cut with the samples that they time.
type Clocks interface {
	// Unheld returns the clocks of clocks whose stamps nothing needs once their samples
	// are gone.
	Unheld(ctx context.Context, clocks []cesium.ChannelKey) ([]cesium.ChannelKey, error)
}

// SetClocks injects what tells which clocks a delete can cut. It must be called before
// deleting time ranges of samples that a clock times.
func (s *Service) SetClocks(c Clocks) { s.clocks.Store(&c) }

// SetChannelResolver injects the resolver that tells which channels of a delete are
// virtual. It must be called before deleting time ranges of channels that are not free.
func (s *Service) SetChannelResolver(r channel.Resolver) { s.resolver.Store(&r) }

// ServiceConfig is the configuration for the Service.
type ServiceConfig struct {
	// TS is the storage-layer time-series database to delete data from.
	//
	// [REQUIRED]
	TS *cesium.DB
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate validates the ServiceConfig.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("ts", c.TS)
	return v.Error()
}

// Override overrides the ServiceConfig with the other ServiceConfig.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.TS = override.Nil(c.TS, other.TS)
	return c
}

// NewService creates a new Service from the given ServiceConfig(s).
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// DeleteTimeRange deletes timeRanges in the specified channels, as
// cesium.DB.DeleteTimeRange does. It is idempotent: a channel with no data in them is
// skipped. Free and virtual channels have no stored data and are skipped.
func (s *Service) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) error {
	return s.deleteTimeRanges(ctx, s.cfg.TS.DeleteTimeRange, keys, timeRanges)
}

// ExpireTimeRange deletes as DeleteTimeRange does, for a caller that keeps samples only
// for a time, once that time ends, as cesium.DB.ExpireTimeRange does.
func (s *Service) ExpireTimeRange(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) error {
	return s.deleteTimeRanges(ctx, s.cfg.TS.ExpireTimeRange, keys, timeRanges)
}

// deleteTimeRanges deletes timeRanges in keys with del, a delete of cesium.DB.
func (s *Service) deleteTimeRanges(
	ctx context.Context,
	del func(
		ctx context.Context,
		keys, clocks []cesium.ChannelKey,
		timeRanges ...telem.TimeRange,
	) error,
	keys channel.Keys,
	timeRanges []telem.TimeRange,
) error {
	stored, err := s.stored(ctx, keys)
	if err != nil {
		return err
	}
	clocks, err := s.unheldClocks(ctx, stored, timeRanges)
	if err != nil {
		return err
	}
	return del(ctx, stored.Uint32(), clocks, timeRanges...)
}

// PreviewDelete returns what a DeleteTimeRange of keys over each of timeRanges takes
// and frees, and how much of it lies in each of inside, by the estimate of
// cesium.DB.PreviewDelete. It deletes nothing and never makes a write wait.
func (s *Service) PreviewDelete(
	ctx context.Context,
	keys channel.Keys,
	timeRanges, inside []telem.TimeRange,
) (cesium.DeletePreview, error) {
	stored, err := s.stored(ctx, keys)
	if err != nil {
		return cesium.DeletePreview{}, err
	}
	clocks, err := s.unheldClocks(ctx, stored, timeRanges)
	if err != nil {
		return cesium.DeletePreview{}, err
	}
	return s.cfg.TS.PreviewDelete(ctx, stored.Uint32(), clocks, timeRanges, inside)
}

// unheldClocks returns the clocks of the data of stored that a delete of timeRanges can
// cut, with those of the data between them. Every other clock keeps its stamps.
func (s *Service) unheldClocks(
	ctx context.Context,
	stored channel.Keys,
	timeRanges []telem.TimeRange,
) ([]cesium.ChannelKey, error) {
	if len(timeRanges) == 0 {
		return nil, nil
	}
	whole := timeRanges[0]
	for _, tr := range timeRanges[1:] {
		whole = whole.Union(tr)
	}
	clocks, err := s.cfg.TS.Clocks(ctx, stored.Uint32(), whole)
	if err != nil || len(clocks) == 0 {
		return nil, err
	}
	holders := s.clocks.Load()
	if holders == nil || *holders == nil {
		return nil, errors.New("cannot delete a time range: SetClocks was not called")
	}
	return (*holders).Unheld(ctx, clocks)
}

// stored returns the keys of keys that are neither free nor virtual, in order. It
// returns the cesium.ErrChannelNotFound of a key with no record.
func (s *Service) stored(ctx context.Context, keys channel.Keys) (channel.Keys, error) {
	notFree := lo.Reject(keys, func(k channel.Key, _ int) bool { return k.Free() })
	if len(notFree) == 0 {
		return nil, nil
	}
	rp := s.resolver.Load()
	if rp == nil || *rp == nil {
		return nil, errors.New(
			"cannot delete a time range: no channel resolver configured",
		)
	}
	records, err := (*rp).Resolve(ctx, notFree)
	if err != nil {
		return nil, err
	}
	for _, k := range notFree {
		if _, ok := records[k]; !ok {
			return nil, channel.Error{Key: k, Err: cesium.ErrChannelNotFound}
		}
	}
	return lo.Reject(
		notFree,
		func(k channel.Key, _ int) bool { return records[k].LeasedVirtual() },
	), nil
}
