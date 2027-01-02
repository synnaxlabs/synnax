// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master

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
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes EtherCAT masters in the transaction given to
// Service.NewWriter. A rack change moves only the master. The scanner moves each slave
// when it finds the slave on the new rack.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Master]
	named      group.NamedTable[Key, *Master]
	handled    group.HandledTable[Key, *Master]
	dispatcher actions.Dispatcher[Key, Action]
	// onProjectSet is Service.onProjectSet.
	onProjectSet func(ctx context.Context, tx gorp.Tx, key Key, proj project.Key) error
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a master whose name is taken.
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

func (w Writer) setStatus(ctx context.Context, m Master) error {
	var s Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](m.ResourceID())).
		Entry(&s).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		s = status.Pending(m.ResourceID(), StatusDetails{Master: m.Key})
	} else if err != nil {
		return err
	}
	s.Name = m.Name
	s.Details.Rack = m.Rack
	return w.status.Set(ctx, &s)
}

func validateMaster(m Master) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if len(lo.Uniq(m.Slaves)) != len(m.Slaves) {
		return errors.Wrapf(validate.ErrValidation, "slaves: must not repeat a key")
	}
	return nil
}

// Create stores m and writes a pending status when it has none. An existing status
// takes the name and rack of m. A master with a nil key gets a new one. It returns a
// validation error when m is invalid, repeats a slave key, its name is taken, its rack
// does not exist, or a master with its key exists. After the transaction commits,
// Create broadcasts a create action that carries the stored master.
func (w Writer) Create(ctx context.Context, m *Master) error {
	if m.Key == uuid.Nil() {
		m.Key = uuid.New()
	}
	if err := validateMaster(*m); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *m); err != nil {
		return err
	}
	if err := w.handled.Take(ctx, w.tx, m, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, m); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *m); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, m.Key, NewCreateAction(CreatePayload{Master: *m}))
	return nil
}

// Apply applies the actions to the master stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so concurrent edits to different fields both survive. A
// move into a project takes the slaves of the master with it, and fails when the name
// of one is taken there. Apply returns an error wrapping validate.ErrValidation when an
// action is a create or the result is invalid or has a taken name, and an error
// wrapping query.ErrNotFound when no master is stored under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	return w.update(ctx, key, func(m Master) (Master, error) {
		return Reduce(m, acts...)
	}, acts...)
}

// update applies change to the master stored under key and broadcasts acts, the actions
// that change applies. A rename or rack move updates the status. With no acts, a new
// name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Master) (Master, error),
	acts ...Action,
) error {
	var prev, next Master
	var left bool
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Master](key)).
		ChangeErr(func(_ gorp.Context, m *Master) (*Master, error) {
			prev = *m
			updated, err := change(*m)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, m, &updated)
			}
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				m.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				m.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			updated.Key = key
			if err := validateMaster(updated); err != nil {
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

// replace stores m, read from a file, over the master that id names, and fills m with
// the stored master. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, m *Master) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Master) (Master, error) {
		m.Handle = stored.Handle
		return *m, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Master](key)), m).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Master: *m}))
	return nil
}

// Delete removes the masters stored under keys with their slaves and statuses. Delete
// is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Master](keys...)).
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

func (w Writer) checkGroup(ctx context.Context, m Master) error {
	return group.CheckMember(
		ctx,
		w.tx,
		m.Group,
		resource.TypeEtherCATMaster,
		new(m.Rack.ResourceID()),
	)
}
