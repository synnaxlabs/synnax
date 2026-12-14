// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/set"
)

const tableName = "device"

// Retrieve queries legacy devices.
type Retrieve struct{ gorp gorp.Retrieve[Key, Device] }

// Filter is a filter on legacy devices.
type Filter = gorp.BoundFilter[Retrieve, Key, Device]

// Match returns a filter for the devices that f matches.
func Match(f func(ctx gorp.Context, r Retrieve, e *Device) (bool, error)) Filter {
	return gorp.MatchBound[Retrieve, Key, Device](f)
}

// And returns a filter for the devices that every filter in fs matches.
func And(fs ...Filter) Filter { return gorp.AndBound[Retrieve, Key, Device](fs...) }

// MatchKeys returns a filter for the devices with the given keys.
func MatchKeys(keys ...Key) Filter {
	return func(Retrieve) gorp.Filter[Key, Device] {
		return gorp.MatchKeys[Key, Device](keys...)
	}
}

// MatchRacks returns a filter for the devices on the given racks.
func MatchRacks(racks ...rack.Key) Filter { return matchField(racks, rackOf) }

// MatchMakes returns a filter for the devices of the given makes.
func MatchMakes(makes ...string) Filter { return matchField(makes, makeOf) }

func rackOf(d *Device) rack.Key { return d.Rack }

func makeOf(d *Device) string { return d.Make }

func matchField[T comparable](vals []T, field func(*Device) T) Filter {
	want := set.New(vals...)
	return func(Retrieve) gorp.Filter[Key, Device] {
		return gorp.Match(func(_ gorp.Context, e *Device) (bool, error) {
			return want.Contains(field(e)), nil
		})
	}
}

// Where applies filter to the query.
func (r Retrieve) Where(filter Filter) Retrieve {
	r.gorp = r.gorp.Where(filter(r))
	return r
}

// Entry binds e as the result of the query.
func (r Retrieve) Entry(e *Device) Retrieve {
	r.gorp = r.gorp.Entry(e)
	return r
}

// Entries binds es as the results of the query.
func (r Retrieve) Entries(es *[]Device) Retrieve {
	r.gorp = r.gorp.Entries(es)
	return r
}

// Exec runs the query against snap.
func (r Retrieve) Exec(ctx context.Context, snap gorp.Snapshot) error {
	return r.gorp.Exec(ctx, snap)
}

// Count returns the number of devices in snap that match the query.
func (r Retrieve) Count(ctx context.Context, snap gorp.Snapshot) (int, error) {
	return r.gorp.Count(ctx, snap)
}

// Exists reports whether any device in snap matches the query.
func (r Retrieve) Exists(ctx context.Context, snap gorp.Snapshot) (bool, error) {
	return r.gorp.Exists(ctx, snap)
}

// references keeps a device on its rack, detaches it from a deleted group, and deletes
// it with the device that holds it.
func references() []gorp.Reference[Key, Device] {
	return []gorp.Reference[Key, Device]{
		gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, Device, rack.Key]{
			Name:     "rack",
			Table:    "rack",
			OnDelete: gorp.Restrict,
			Kind:     gorp.Place,
			Targets:  func(e *Device) []rack.Key { return []rack.Key{e.Rack} },
			Retarget: retarget(func(e *Device) *rack.Key { return &e.Rack }),
		}),
		gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, Device, group.Key]{
			Name:     "group",
			Table:    "group",
			OnDelete: gorp.Detach,
			Kind:     gorp.Place,
			Targets:  optional[group.Key](func(e *Device) *group.Key { return e.Group }),
			Detach:   func(e *Device, _ group.Key) { e.Group = nil },
			Retarget: retarget(func(e *Device) *group.Key { return e.Group }),
		}),
		gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, Device, Key]{
			Name:     "parent",
			Table:    tableName,
			OnDelete: gorp.Cascade,
			Kind:     gorp.Place,
			Acyclic:  true,
			Targets:  optional[Key](func(e *Device) *Key { return e.Parent }),
			Retarget: retarget(func(e *Device) *Key { return e.Parent }),
		}),
	}
}

func optional[T any](field func(*Device) *T) func(*Device) []T {
	return func(e *Device) []T {
		if v := field(e); v != nil {
			return []T{*v}
		}
		return nil
	}
}

func retarget[T comparable](
	field func(*Device) *T,
) func(context.Context, gorp.Tx, *Device, map[T]T) error {
	return func(_ context.Context, _ gorp.Tx, e *Device, to map[T]T) error {
		if v := field(e); v != nil {
			if t, ok := to[*v]; ok {
				*v = t
			}
		}
		return nil
	}
}
