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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes NI devices in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Device]
	named      group.NamedTable[Key, *Device]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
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

// validateDevice rejects an invalid device, and one in which two ports write into one
// channel: the channel of an input or the state channel of an output. A command channel
// may serve several outputs, since no port writes into it.
func validateDevice(d Device) error {
	if err := d.Validate(); err != nil {
		return err
	}
	v := validate.New()
	holders := make(map[channel.Key]string)
	for _, pc := range v2.PortChannels(&d) {
		if first, ok := holders[pc.Channel]; ok {
			v.Ternaryf(pc.Field, true, "%s holds the channel of %s", pc.Port, first)
			continue
		}
		holders[pc.Channel] = pc.Port
	}
	return v.Error()
}

// Create stores d and writes a pending status when it has none. An existing status
// takes the name and rack of d. A device with a nil key gets a new one, and a device in
// a chassis takes the project of the chassis, if any. It returns a validation error
// when d is invalid, two of its ports write into one channel, its key exists, its name
// is taken, its rack does not exist, or it is in another project than its chassis.
// After the transaction commits, Create broadcasts a create action that carries the
// stored device.
func (w Writer) Create(ctx context.Context, d *Device) error {
	if d.Key == uuid.Nil() {
		d.Key = uuid.New()
	}
	if err := validateDevice(*d); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *d); err != nil {
		return err
	}
	var err error
	if d.Project, err = w.follow(ctx, *d, nil); err != nil {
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

// Apply applies the actions to the device stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so concurrent edits to different fields both survive. The
// scanner writes only the identity paths (rack, serial, resource_name, model, and
// chassis), and users write the rest. Apply returns an error wrapping
// validate.ErrValidation when an action is a create or Update refuses the result, and
// an error wrapping query.ErrNotFound when no device is stored under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	added, err := w.update(ctx, key, func(d Device) (Device, error) {
		return Reduce(d, acts...)
	})
	if err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	w.attachAdded(key, added)
	return nil
}

// Update applies change to the device stored under key and stores the result, so a
// caller changes one field group and keeps the other as stored. A rename or rack move
// updates the status, or writes a pending one when it is missing. A device that joins a
// chassis takes the project of the chassis, if any. Update returns an error wrapping
// query.ErrNotFound when no device is stored under key. It returns a validation error
// when the result is invalid or has a taken name, two of its ports write into one
// channel, or change moves the device out of the project of its chassis. Gorp runs one
// transaction at a time, so no other write lands between the read and the write.
func (w Writer) Update(
	ctx context.Context,
	key Key,
	change func(Device) (Device, error),
) error {
	added, err := w.update(ctx, key, change)
	if err != nil {
		return err
	}
	w.attachAdded(key, added)
	return nil
}

// update does what Update does, but returns the actions of the changes that change did
// not make instead of broadcasting them.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Device) (Device, error),
) ([]Action, error) {
	var (
		prev, next Device
		added      []Action
	)
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Device](key)).
		ChangeErr(func(_ gorp.Context, d *Device) (*Device, error) {
			prev = *d
			updated, err := change(*d)
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(holder(*d), holder(updated), d.Group, updated.Group) {
				updated.Group = nil
				added = append(added, newSetAction("group", nil))
			}
			proj, err := w.follow(ctx, updated, d.Project)
			if err != nil {
				return nil, err
			}
			if lo.FromPtr(proj) != lo.FromPtr(updated.Project) {
				updated.Project = proj
				added = append(added, newSetAction("project", *proj))
			}
			updated.Key = key
			if err := validateDevice(updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return nil, err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		if err := w.setStatus(ctx, next); err != nil {
			return nil, err
		}
	}
	return added, nil
}

// replace stores d, read from a file, over the device that id names, and fills d with
// the stored device. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, d *Device) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if _, err = w.update(ctx, key, func(Device) (Device, error) {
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

// attachAdded broadcasts the actions that the Core added to a write of the device with
// key. They carry no dispatch key, so the client that sent the write applies them too.
func (w Writer) attachAdded(key Key, added []Action) {
	if len(added) > 0 {
		w.dispatcher.WithDispatchKey("").Attach(w.tx, key, added...)
	}
}

func newSetAction(field string, value any) Action {
	return NewSetAction(SetPayload{Path: []string{field}, Value: value})
}

// follow returns the project of d, whose stored project is prev: the project of its
// chassis, or its own when it has no chassis or the chassis is Core-wide.
func (w Writer) follow(
	ctx context.Context,
	d Device,
	prev *project.Key,
) (*project.Key, error) {
	if d.Chassis == nil {
		return d.Project, nil
	}
	return project.Follow(
		ctx, w.tx, chassis.ResourceID(*d.Chassis), prev, d.Project,
	)
}

func (w Writer) checkGroup(ctx context.Context, d Device) error {
	h := holder(d)
	return group.CheckMember(ctx, w.tx, d.Group, resource.TypeNIDevice, &h)
}

// holder is the record that holds d: its chassis, or else its rack.
func holder(d Device) resource.ID {
	if d.Chassis != nil {
		return chassis.ResourceID(*d.Chassis)
	}
	return d.Rack.ResourceID()
}
