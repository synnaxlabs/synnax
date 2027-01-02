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

// Fit is how an entry fits an address of a device.
type Fit struct {
	// Edits put the entry there, each with a path from the entry.
	Edits []patch.Set
	// Notes say what the entry loses there, such as a part of its range. Each is a
	// phrase that can follow the name of the channel and a colon.
	Notes []string
	// Confirm says why a person must pick the address, or is "" when no one must.
	Confirm string
}

// ErrNoAddress marks an error of Placement.Place that every address of the device
// gives. The error also wraps validate.ErrValidation.
var ErrNoAddress = errors.New("no address of the device can take the channel")

// noAddressError is a validation error that ErrNoAddress matches too.
type noAddressError struct{ error }

func (e noAddressError) Unwrap() error { return e.error }

func (noAddressError) Is(target error) bool { return target == ErrNoAddress }

// NoAddress returns a validation error that ErrNoAddress matches.
func NoAddress(format string, args ...any) error {
	return noAddressError{validate.Errorf(format, args...)}
}

// Placement says how the entries of a config move to other points.
type Placement[E any] struct {
	// Place returns how the entry of e with the key at.Entry fits at.Address of
	// at.Device. The edits leave out the device when the config names one device for
	// all entries. An entry that is already there needs no edits. It returns an error
	// wrapping validate.ErrValidation when the entry cannot use that address, made with
	// NoAddress when it can use none of the device. It writes nothing.
	//
	// [REQUIRED]
	Place func(
		ctx context.Context,
		snap gorp.Snapshot,
		e E,
		at Point,
	) (Fit, error)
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
	// Place returns the Fit of Placement.Place for the record stored under key. It
	// returns an error wrapping query.ErrNotFound when no record exists, or
	// validate.ErrValidation when the entry cannot use the address or Places is false.
	Place(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
		at Point,
	) (Fit, error)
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
) (Fit, error) {
	if !s.Places() {
		return Fit{}, validate.Errorf(
			"the channels of a task of type %q have no address to change", s.cfg.Type,
		)
	}
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return Fit{}, err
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
	) (Fit, error) {
		for _, ch := range channels(e) {
			entry, held := point(ch)
			if entry != at.Entry {
				continue
			}
			if at.Address == held {
				return Fit{}, nil
			}
			if at.Address == "" {
				return Fit{}, errors.Wrap(
					validate.ErrValidation, "the channel needs an address",
				)
			}
			return Fit{
				Edits: []patch.Set{{Path: []string{field}, Value: at.Address}},
			}, nil
		}
		return Fit{}, EntryNotFound(at.Entry)
	}}
}
