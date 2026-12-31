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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Sharing says which enabled entries can use one address of a device.
type Sharing uint8

const (
	// Shared lets any entries use one address.
	Shared Sharing = iota
	// SharedAcrossTasks lets entries of different tasks use one address.
	SharedAcrossTasks
	// NotShared lets one entry of the task type use an address.
	NotShared
)

// EntriesField is the field of a config with a Placement that lists its entries.
const EntriesField = "channels"

// DeviceField is the field that names the device, on the config or on each entry.
const DeviceField = "device"

// Placement says how the entries of a config move to other points.
type Placement[E any] struct {
	// Place returns the edits that put the entry of e with the key at.Entry on
	// at.Address of at.Device, each with a path from the entry. It leaves out the
	// device when the config names one device for all entries. An entry that is already
	// there needs no edits. It returns an error wrapping validate.ErrValidation when
	// the entry cannot use that address. It writes nothing.
	//
	// [REQUIRED]
	Place func(
		ctx context.Context,
		snap gorp.Snapshot,
		e E,
		at Point,
	) ([]patch.Set, error)
	// Beside returns whether one task can use both devices.
	//
	// [OPTIONAL] - nil when the config names one device for all entries.
	Beside func(ctx context.Context, snap gorp.Snapshot, a, b resource.ID) (bool, error)
	// Sharing says which entries can use one address.
	//
	// [OPTIONAL] - Defaults to Shared.
	Sharing Sharing
	// SameTerminal returns the other addresses of at.Device that name the terminal of
	// at.Address. While an entry uses one of them, no entry of any task can use at.
	//
	// [OPTIONAL] - nil when each terminal has one address.
	SameTerminal func(
		ctx context.Context,
		snap gorp.Snapshot,
		at Point,
	) ([]string, error)
}

// placer is the part of Store that moves the entries of a stored record.
type placer interface {
	// Places returns whether the entries of a record can move to other points.
	Places() bool
	// Place returns the edits of Placement.Place for the record stored under key. It
	// returns an error wrapping query.ErrNotFound when no record exists, or
	// validate.ErrValidation when the entry cannot use the address or Places is false.
	Place(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
		at Point,
	) ([]patch.Set, error)
	// Beside returns whether one task of the type can use both devices.
	Beside(ctx context.Context, snap gorp.Snapshot, a, b resource.ID) (bool, error)
	// OneDevice returns whether a config names one device for all its entries.
	OneDevice() bool
	// Sharing returns which entries can use one address.
	Sharing() Sharing
	// SameTerminal returns the other addresses of at.Device that name the terminal of
	// at.Address.
	SameTerminal(ctx context.Context, snap gorp.Snapshot, at Point) ([]string, error)
}

// Places implements Store.
func (s *Service[T, E]) Places() bool { return s.cfg.Placement != nil }

// Place implements Store.
func (s *Service[T, E]) Place(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	at Point,
) ([]patch.Set, error) {
	if !s.Places() {
		return nil, validate.Errorf(
			"the channels of a task of type %q have no address to change", s.cfg.Type,
		)
	}
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return nil, err
	}
	return s.cfg.Placement.Place(ctx, snap, e, at)
}

// Beside implements Store.
func (s *Service[T, E]) Beside(
	ctx context.Context,
	snap gorp.Snapshot,
	a, b resource.ID,
) (bool, error) {
	if a == b {
		return true, nil
	}
	if !s.Places() || s.cfg.Placement.Beside == nil {
		return false, nil
	}
	return s.cfg.Placement.Beside(ctx, snap, a, b)
}

// OneDevice implements Store.
func (s *Service[T, E]) OneDevice() bool {
	return s.Places() && s.cfg.Placement.Beside == nil
}

// Sharing implements Store.
func (s *Service[T, E]) Sharing() Sharing {
	if !s.Places() {
		return Shared
	}
	return s.cfg.Placement.Sharing
}

// SameTerminal implements Store.
func (s *Service[T, E]) SameTerminal(
	ctx context.Context,
	snap gorp.Snapshot,
	at Point,
) ([]string, error) {
	if !s.Places() || s.cfg.Placement.SameTerminal == nil {
		return nil, nil
	}
	return s.cfg.Placement.SameTerminal(ctx, snap, at)
}

// EntryNotFound returns the error of Placement.Place for a config with no entry key. It
// wraps query.ErrNotFound.
func EntryNotFound(key string) error {
	return errors.Wrapf(query.ErrNotFound, "no entry with key %q", key)
}

// NewTextPlacement returns the Placement of a config that names one device for all
// entries, where the text in one field of an entry is its address, such as an OPC UA
// node ID.
func NewTextPlacement[E, C any](
	field string,
	channels func(E) []C,
	point func(C) (entry, address string),
	sharing Sharing,
) *Placement[E] {
	return &Placement[E]{Sharing: sharing, Place: func(
		_ context.Context,
		_ gorp.Snapshot,
		e E,
		at Point,
	) ([]patch.Set, error) {
		for _, ch := range channels(e) {
			entry, held := point(ch)
			if entry != at.Entry {
				continue
			}
			if at.Address == held {
				return nil, nil
			}
			if at.Address == "" {
				return nil, errors.Wrap(
					validate.ErrValidation, "the channel needs an address",
				)
			}
			return []patch.Set{{Path: []string{field}, Value: at.Address}}, nil
		}
		return nil, EntryNotFound(at.Entry)
	}}
}
