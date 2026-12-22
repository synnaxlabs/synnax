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
	"slices"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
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
	cfg      ServiceConfig
}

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

// DeleteTimeRange deletes a time range in the specified channels. It is idempotent: if
// no data is found in the range, that channel is skipped. Free and virtual channels
// have no stored data and are skipped.
//
// It is NOT atomic: if any deletion fails after others have succeeded, the operation is
// abandoned midway.
func (s *Service) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) error {
	stored, err := s.stored(ctx, keys)
	if err != nil {
		return err
	}
	clocks, err := s.unrecordedClocks(ctx, stored, tr)
	if err != nil {
		return err
	}
	return s.cfg.TS.DeleteTimeRange(ctx, stored.Uint32(), clocks, tr)
}

// unrecordedClocks returns the clocks of the data of stored in tr that have no channel
// record. A clock with a record keeps its stamps.
func (s *Service) unrecordedClocks(
	ctx context.Context,
	stored channel.Keys,
	tr telem.TimeRange,
) ([]cesium.ChannelKey, error) {
	clocks, err := s.cfg.TS.Clocks(ctx, stored.Uint32(), tr)
	if err != nil || len(clocks) == 0 {
		return nil, err
	}
	resolver := *s.resolver.Load()
	unrecorded := make([]cesium.ChannelKey, 0, len(clocks))
	// A resolver can fail a call with query.ErrNotFound when one key of it has no
	// record, so each clock takes its own call.
	for _, clock := range clocks {
		key := channel.Key(clock)
		records, err := resolver.Resolve(ctx, channel.Keys{key})
		if err != nil && !errors.Is(err, query.ErrNotFound) {
			return nil, err
		}
		if _, ok := records[key]; !ok {
			unrecorded = append(unrecorded, clock)
		}
	}
	return unrecorded, nil
}

// stored returns the keys of keys that are neither free nor virtual, the data channels
// first. It returns the cesium.ErrChannelNotFound of a key with no record.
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
	kept := lo.Reject(
		notFree,
		func(k channel.Key, _ int) bool { return records[k].LeasedVirtual() },
	)
	// Storage refuses a delete with the first key whose range a writer holds, and a
	// writer on a data channel also holds the range of its index. Storage cannot tell
	// an index with no stamps from a data channel, so the data channels go first, and
	// the refusal names the channel that the writer controls.
	data, indexes := lo.FilterReject(
		kept,
		func(k channel.Key, _ int) bool { return !records[k].IsIndex },
	)
	return slices.Concat(data, indexes), nil
}
