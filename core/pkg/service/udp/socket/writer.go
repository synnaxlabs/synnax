// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket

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
	"github.com/synnaxlabs/x/telem"
)

// Writer creates, updates, and deletes UDP sockets in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Socket]
	named      group.NamedTable[Key, *Socket]
	handled    group.HandledTable[Key, *Socket]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the actions
// it broadcasts, so the client that sent them recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a socket whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

func (w Writer) setStatus(ctx context.Context, s Socket) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](s.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		st = unmonitored(s)
	} else if err != nil {
		return err
	}
	st.Name = s.Name
	st.Details.Rack = s.Rack
	return w.status.Set(ctx, &st)
}

// unmonitored returns the status of a new socket. UDP has no connection, so no Driver
// reports whether it reaches the socket.
func unmonitored(s Socket) Status {
	owner := s.ResourceID()
	return Status{
		Owner:       &owner,
		Time:        telem.Now(),
		Variant:     status.VariantDisabled,
		Message:     "Connection not monitored",
		Description: "UDP has no connection, so nothing checks whether the Driver reaches the device.",
		Details:     StatusDetails{Socket: s.Key},
	}
}

func validateSocket(s Socket) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return s.ValidateLocal()
}

// Create stores s and writes a disabled status when it has none, since nothing monitors
// a UDP socket. An existing status takes the name and rack of s. A socket with a nil
// key gets a new one. It returns a validation error when s is invalid, its name is
// taken, its local side does not validate, or its rack does not exist. After the
// transaction commits, Create broadcasts a create action that carries the stored
// socket.
func (w Writer) Create(ctx context.Context, s *Socket) error {
	if err := validateSocket(*s); err != nil {
		return err
	}
	if s.Key == uuid.Nil() {
		s.Key = uuid.New()
	}
	if err := w.checkGroup(ctx, *s); err != nil {
		return err
	}
	if err := w.handled.Take(ctx, w.tx, s, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, s); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *s); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, s.Key, NewCreateAction(CreatePayload{Socket: *s}))
	return nil
}

// Apply applies the actions to the socket stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so concurrent actions on other paths survive. A rename or
// rack move updates the status. Apply returns an error wrapping query.ErrNotFound when
// no socket is stored under key, and a validation error when an action is a create or
// fails, or the result is invalid, has a taken name, or has a local side that does not
// validate.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if len(acts) == 0 {
		return nil
	}
	return w.update(ctx, key, func(s Socket) (Socket, error) {
		return Reduce(s, acts...)
	}, acts...)
}

// update applies change to the socket stored under key and broadcasts acts, the actions
// that change applies. A rename or rack move updates the status. With no acts, a new
// name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Socket) (Socket, error),
	acts ...Action,
) error {
	var prev, next Socket
	var left bool
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Socket](key)).
		ChangeErr(func(_ gorp.Context, s *Socket) (*Socket, error) {
			prev = *s
			updated, err := change(*s)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, s, &updated)
			}
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				s.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				s.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			updated.Key = key
			if err := validateSocket(updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		if err := w.setStatus(ctx, next); err != nil {
			return err
		}
	}
	if len(acts) > 0 {
		w.dispatcher.Attach(w.tx, key, acts...)
	}
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	return nil
}

// replace stores s, read from a file, over the socket that id names, and fills s with
// the stored socket. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Socket) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Socket) (Socket, error) {
		s.Handle = stored.Handle
		return *s, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Socket](key)), s).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Socket: *s}))
	return nil
}

// Delete removes the sockets stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Socket](keys...)).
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

func (w Writer) checkGroup(ctx context.Context, s Socket) error {
	return group.CheckMember(
		ctx,
		w.tx,
		s.Group,
		resource.TypeUDPSocket,
		new(s.Rack.ResourceID()),
	)
}
