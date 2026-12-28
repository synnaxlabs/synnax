// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Point is a place where a task reads or writes a channel.
type Point struct {
	// Address names the place on Device in the words of its integration, such as a
	// port, a register, or a topic. It is empty when Device alone names the place.
	Address string
	// Device is the device, or the zero ID when the config names none.
	Device resource.ID
	// Channel is the channel, or zero when the config names none yet.
	Channel channel.Key
	// Disabled is whether the task skips the point.
	Disabled bool
}

// PointsFunc finds where the task whose config record holder is uses each of its
// channels, as Registry.Points does.
type PointsFunc func(
	ctx context.Context,
	snap gorp.Snapshot,
	holder gorp.Target,
) (map[channel.Key][]Point, error)

// WiredFunc returns the channel fields that a file of a tree leaves out for the config
// with key of type typ, because an import takes their channels from the devices of the
// config.
type WiredFunc func(
	ctx context.Context,
	snap gorp.Snapshot,
	typ string,
	key uuid.UUID,
) ([]wiring.Slot, error)

// wiredStore is a Service with a ServiceConfig.Wiring.
type wiredStore interface {
	Type() string
	Wired(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
	) ([]wiring.Slot, error)
}

// NewWiredFunc returns a WiredFunc that asks the one of stores that has the type. It
// returns none for a type that no store has.
func NewWiredFunc(stores ...wiredStore) WiredFunc {
	wired := lo.KeyBy(stores, wiredStore.Type)
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		typ string,
		key uuid.UUID,
	) ([]wiring.Slot, error) {
		s, ok := wired[typ]
		if !ok {
			return nil, nil
		}
		return s.Wired(ctx, snap, key)
	}
}

// DeviceID returns the ID that toID gives the device with key, or the zero ID when key
// is nil.
func DeviceID[K any](key *K, toID func(K) resource.ID) resource.ID {
	if key == nil {
		return resource.ID{}
	}
	return toID(*key)
}

// CommandPoints returns at for the command channel and the state channel of an output.
func CommandPoints(command, state channel.Key, at Point) []Point {
	commanded, reported := at, at
	commanded.Channel, reported.Channel = command, state
	return []Point{commanded, reported}
}

// Points implements Store.
func (s *Service[T, E]) Points(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) ([]Point, error) {
	if s.cfg.Points == nil {
		return nil, nil
	}
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return nil, err
	}
	return s.cfg.Points(e), nil
}

// Wired returns the channel fields of the config stored under key whose devices hold
// exactly the channel of the field. It returns none when no config exists, and for a
// type that sets no ServiceConfig.Wiring.
func (s *Service[T, E]) Wired(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) ([]wiring.Slot, error) {
	if s.cfg.Wiring == nil {
		return nil, nil
	}
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return nil, errors.Skip(err, query.ErrNotFound)
	}
	slots, err := s.cfg.Wiring(ctx, snap, e)
	return wiring.Covered(slots), err
}
