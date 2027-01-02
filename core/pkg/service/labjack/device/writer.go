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
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes LabJack devices in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Device]
	named      group.NamedTable[Key, *Device]
	handled    group.HandledTable[Key, *Device]
	dispatcher actions.Dispatcher[Key, Action]
	// replacing lets actions change the model, which a replace does.
	replacing bool
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// actions it broadcasts, so the client that sent them recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a device whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// WithHandlesLater returns a copy of the writer whose creates leave an empty handle
// empty. An upgrade uses it, and then calls Service.FillHandles, which orders the
// records before they choose.
func (w Writer) WithHandlesLater() Writer {
	w.handled.FillLater = true
	return w
}

func (w Writer) setStatus(ctx context.Context, d Device) error {
	var s Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](d.ResourceID())).
		Entry(&s).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		s = status.Pending(d.ResourceID(), StatusDetails{Device: d.Key})
	} else if err != nil {
		return err
	}
	s.Name = d.Name
	s.Details.Rack = d.Rack
	return w.status.Set(ctx, &s)
}

// Create stores d and writes a pending status when it has none. An existing status
// takes the name and rack of d. A device with a nil key gets a new one. It returns a
// validation error when d is invalid, its key exists, its name is taken, or its rack
// does not exist. After the transaction commits, Create broadcasts a create action that
// carries the stored device.
func (w Writer) Create(ctx context.Context, d *Device) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if d.Key == uuid.Nil() {
		d.Key = uuid.New()
	}
	if err := w.checkGroup(ctx, *d); err != nil {
		return err
	}
	if err := w.handled.Take(ctx, w.tx, d, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, d); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *d); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, d.Key, NewCreateAction(CreatePayload{Device: *d}))
	return nil
}

// update applies change to the device stored under key and broadcasts acts, the actions
// that change applies. A rename or rack move updates the status, or writes a pending
// one when it is missing. With no acts, a new name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Device) (Device, error),
	acts ...Action,
) error {
	var prev, next Device
	var left bool
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Device](key)).
		ChangeErr(func(_ gorp.Context, d *Device) (*Device, error) {
			prev = *d
			updated, err := change(*d)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, d, &updated)
			}
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				d.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				d.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			if !w.replacing {
				if err := refuseModelChange(d.Model, updated.Model); err != nil {
					return nil, err
				}
			}
			updated.Key = key
			if err := updated.Validate(); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	if len(acts) > 0 {
		w.dispatcher.Attach(w.tx, key, acts...)
	}
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		return w.setStatus(ctx, next)
	}
	return nil
}

func refuseModelChange(stored, next Model) error {
	v := validate.New()
	v.Ternaryf("model", next != stored, "cannot change from %s to %s", stored, next)
	return v.Error()
}

// replace stores d, read from a file, over the device that id names, and fills d with
// the stored device. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, d *Device) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Device) (Device, error) {
		d.Handle = stored.Handle
		return *d, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Device](key)), d).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Device: *d}))
	return nil
}

// Delete removes the devices stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Device](keys...)).
		Exec(ctx, w.tx)
}

// leaveGroup broadcasts that the record with key left its group. It carries no
// dispatch key, so the client that moved the record applies it too.
func (w Writer) leaveGroup(key Key) {
	w.dispatcher.WithDispatchKey("").Attach(
		w.tx,
		key,
		NewSetAction(SetPayload{Path: []string{"group"}}),
	)
}

func (w Writer) checkGroup(ctx context.Context, d Device) error {
	return group.CheckMember(
		ctx,
		w.tx,
		d.Group,
		resource.TypeLabjackDevice,
		new(d.Rack.ResourceID()),
	)
}
