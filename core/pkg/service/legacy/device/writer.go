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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
)

// Writer is used to create, update, and delete devices within Synnax. The writer
// executes all operations within the transaction provided to the Service.NewWriter
// method.
type Writer struct {
	tx       gorp.Tx
	status   status.Writer
	statuses *status.Service
	table    *gorp.Table[Key, Device]
}

// resolveStatus returns the status to persist for d. The owner selects the status, so a
// provided key is ignored.
func resolveStatus(d *Device, provided *Status) *Status {
	if provided == nil {
		return &Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.Now(),
			Variant: status.VariantDisabled,
			Message: "Device status unknown",
			Details: StatusDetails{Rack: d.Rack},
		}
	}
	stat := *provided
	stat.Key = ""
	stat.Owner = new(d.ResourceID())
	stat.Name = d.Name
	stat.Details.Rack = d.Rack
	return &stat
}

// writeStatus sets d.Status to the status that d now has in the DB. The stored status
// takes the name and rack of d. It writes the default status only when d has no stored
// status, because the Driver may have stored a live one.
func (w Writer) writeStatus(ctx context.Context, d *Device) error {
	var stored Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](d.ResourceID())).
		Entry(&stored).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		d.Status = resolveStatus(d, nil)
		return w.status.Set(ctx, d.Status)
	}
	if err != nil {
		return err
	}
	d.Status = resolveStatus(d, &stored)
	if stored.Name == d.Name && stored.Details.Rack == d.Rack {
		return nil
	}
	return w.status.Set(ctx, d.Status)
}

// Create creates the given device. A device
// with a parent cannot sit in a group. Create stores the status provided on the device,
// or the default "unknown" status when none is provided, and sets device.Status to it.
// Create returns an error wrapping validate.ErrValidation when the device fails to
// validate, or when a device with the key exists.
func (w Writer) Create(ctx context.Context, device *Device) error {
	if err := device.Validate(); err != nil {
		return err
	}
	providedStatus := device.Status
	device.Status = nil // Status stored separately, not in gorp
	if err := w.checkGroup(ctx, device.Group, *device); err != nil {
		return err
	}
	if err := w.table.
		NewCreate().
		Exclusive().
		Entry(device).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	device.Status = resolveStatus(device, providedStatus)
	if err := w.status.Set(ctx, device.Status); err != nil {
		return err
	}
	return nil
}

// CreateMany creates the given devices. It returns an error wrapping
// validate.ErrValidation when a device fails to validate, or when a device with one of
// their keys exists.
func (w Writer) CreateMany(ctx context.Context, devices *[]Device) error {
	for i := range *devices {
		if err := w.Create(ctx, &(*devices)[i]); err != nil {
			return err
		}
	}
	return nil
}

func (w Writer) checkGroup(ctx context.Context, key *group.Key, d Device) error {
	holder := d.Rack.ResourceID()
	if d.Parent != nil {
		holder = ResourceID(*d.Parent)
	}
	return group.CheckMember(ctx, w.tx, key, resource.TypeDevice, &holder)
}

// Delete deletes the device with the given key, its status, and every device it holds.
func (w Writer) Delete(ctx context.Context, key Key) error {
	return w.table.NewDelete().Where(gorp.MatchKeys[Key, Device](key)).Exec(ctx, w.tx)
}
