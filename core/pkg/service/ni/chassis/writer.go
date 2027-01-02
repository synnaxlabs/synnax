// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package chassis

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
)

// Writer creates, updates, and deletes NI chassis in the transaction given to
// Service.NewWriter. A rack change moves only the chassis. The scanner moves each
// module when it finds the module on the new rack.
type Writer struct {
	tx           gorp.Tx
	status       status.Writer
	statuses     *status.Service
	table        *gorp.Table[Key, *Chassis]
	named        group.NamedTable[Key, *Chassis]
	handled      group.HandledTable[Key, *Chassis]
	dispatcher   actions.Dispatcher[Key, Action]
	onProjectSet func(ctx context.Context, tx gorp.Tx, key Key, proj project.Key) error
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a chassis whose name is taken.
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

func (w Writer) setStatus(ctx context.Context, c Chassis) error {
	var s Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](c.ResourceID())).
		Entry(&s).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		s = status.Pending(c.ResourceID(), StatusDetails{Chassis: c.Key})
	} else if err != nil {
		return err
	}
	s.Name = c.Name
	s.Details.Rack = c.Rack
	return w.status.Set(ctx, &s)
}

// Create stores c and writes a pending status when it has none. An existing status
// takes the name and rack of c. A chassis with a nil key gets a new one. It returns a
// validation error when c is invalid, its key exists, its name is taken, or its rack
// does not exist. After the transaction commits, Create broadcasts a create action that
// carries the stored chassis.
func (w Writer) Create(ctx context.Context, c *Chassis) error {
	if c.Key == uuid.Nil() {
		c.Key = uuid.New()
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *c); err != nil {
		return err
	}
	if err := w.handled.Take(ctx, w.tx, c, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, c); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *c); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, c.Key, NewCreateAction(CreatePayload{Chassis: *c}))
	return nil
}

// Apply applies the actions to the chassis stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so concurrent edits to different fields both survive. A
// move into a project takes the modules of the chassis with it, and fails when the name
// of one is taken there. Apply returns an error wrapping validate.ErrValidation when an
// action is a create or the result is invalid or has a taken name, and an error
// wrapping query.ErrNotFound when no chassis is stored under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	return w.update(ctx, key, func(c Chassis) (Chassis, error) {
		return Reduce(c, acts...)
	}, acts...)
}

// Update applies change to the chassis stored under key and stores the result. A rename
// or rack move updates the status, or writes a pending one when it is missing. A move
// into a project takes the modules of the chassis with it, and fails when the name of
// one is taken there. Update returns an error wrapping query.ErrNotFound when no
// chassis is stored under key and a validation error when the result is invalid or has
// a taken name. Gorp runs one transaction at a time, so no other write lands between
// the read and the write.
func (w Writer) Update(
	ctx context.Context,
	key Key,
	change func(Chassis) (Chassis, error),
) error {
	return w.update(ctx, key, change)
}

// update does what Update does, and broadcasts acts, the actions that change applies.
// With no acts, a new name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Chassis) (Chassis, error),
	acts ...Action,
) error {
	var prev, next Chassis
	var left bool
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Chassis](key)).
		ChangeErr(func(_ gorp.Context, c *Chassis) (*Chassis, error) {
			prev = *c
			updated, err := change(*c)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, c, &updated)
			}
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				c.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				c.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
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
	if w.onProjectSet != nil && next.Project != nil &&
		lo.FromPtr(prev.Project) != *next.Project {
		if err := w.onProjectSet(ctx, w.tx, key, *next.Project); err != nil {
			return err
		}
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		return w.setStatus(ctx, next)
	}
	return nil
}

// replace stores c, read from a file, over the chassis that id names, and fills c with
// the stored chassis. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, c *Chassis) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.Update(ctx, key, func(stored Chassis) (Chassis, error) {
		c.Handle = stored.Handle
		return *c, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Chassis](key)), c).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Chassis: *c}))
	return nil
}

// Delete removes the chassis stored under keys with their modules and statuses. Delete
// is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Chassis](keys...)).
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

func (w Writer) checkGroup(ctx context.Context, c Chassis) error {
	return group.CheckMember(
		ctx,
		w.tx,
		c.Group,
		resource.TypeNIChassis,
		new(c.Rack.ResourceID()),
	)
}
