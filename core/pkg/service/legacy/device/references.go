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
)

const tableName = "device"

// references keeps a device on its rack, detaches it from a deleted group, and deletes
// it with the device that holds it through parent.
func references(
	parent *gorp.KeyReference[Key, Device, Key],
) []gorp.Reference[Key, Device] {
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
			Targets: optional[group.Key](
				func(e *Device) *group.Key { return e.Group },
			),
			Detach:   func(e *Device, _ group.Key) { e.Group = nil },
			Retarget: retarget(func(e *Device) *group.Key { return e.Group }),
		}),
		parent,
	}
}

// newParentReference returns the reference from a device to the device that holds it.
func newParentReference() *gorp.KeyReference[Key, Device, Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, Device, Key]{
		Name:     "parent",
		Table:    tableName,
		OnDelete: gorp.Cascade,
		Kind:     gorp.Place,
		Acyclic:  true,
		Targets:  optional[Key](func(e *Device) *Key { return e.Parent }),
		Retarget: retarget(func(e *Device) *Key { return e.Parent }),
	})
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
