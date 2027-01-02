// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes WebSocket servers in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Server]
	named      group.NamedTable[Key, *Server]
	handled    group.HandledTable[Key, *Server]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the actions
// it broadcasts, so the client that sent them recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a server whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

func (w Writer) setStatus(ctx context.Context, s Server) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](s.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		st = status.Pending(s.ResourceID(), StatusDetails{Server: s.Key})
	} else if err != nil {
		return err
	}
	st.Name = s.Name
	st.Details.Rack = s.Rack
	return w.status.Set(ctx, &st)
}

// check returns a validation error when s is invalid or has a Digest login, which the
// Driver cannot send to open a WebSocket.
func check(s Server) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if _, ok := s.Auth.Variant.(auth.DigestAuth); ok {
		return validate.PathedError(
			errors.Wrap(
				validate.ErrValidation,
				"a WebSocket server cannot use a Digest login",
			),
			"auth",
		)
	}
	return nil
}

// Create stores s and writes a pending status when it has none. An existing status
// takes the name and rack of s. A server with a nil key gets a new one. It returns a
// validation error when s is invalid, when another server holds its key, when its name
// is taken, or when its rack, a secret of its login, or a certificate of its transport
// does not exist. After the transaction commits, Create broadcasts a create action that
// carries the stored server.
func (w Writer) Create(ctx context.Context, s *Server) error {
	if err := check(*s); err != nil {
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
	w.dispatcher.Attach(w.tx, s.Key, NewCreateAction(CreatePayload{Server: *s}))
	return nil
}

// Apply applies the actions to the server stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so concurrent actions on other paths survive. A rename or
// rack move updates the status. Apply returns an error wrapping query.ErrNotFound when
// no server is stored under key, and a validation error when an action is a create or
// fails, or the result is invalid or has a taken name.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if len(acts) == 0 {
		return nil
	}
	if err := w.update(ctx, key, func(s Server) (Server, error) {
		return Reduce(s, acts...)
	}); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}

// update applies change to the server stored under key. A rename or rack move updates
// the status.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Server) (Server, error),
) error {
	var prev, next Server
	var left bool
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Server](key)).
		ChangeErr(func(_ gorp.Context, s *Server) (*Server, error) {
			prev = *s
			updated, err := change(*s)
			if err != nil {
				return nil, err
			}
			if err := w.handled.CheckChange(s, &updated); err != nil {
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
			if err := check(updated); err != nil {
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
	return nil
}

// replace stores s, read from a file, over the server that id names, and fills s with
// the stored server. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Server) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Server) (Server, error) {
		s.Handle = stored.Handle
		return *s, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Server](key)), s).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Server: *s}))
	return nil
}

// Delete removes the servers stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Server](keys...)).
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

func (w Writer) checkGroup(ctx context.Context, s Server) error {
	return group.CheckMember(
		ctx,
		w.tx,
		s.Group,
		resource.TypeWebsocketServer,
		new(s.Rack.ResourceID()),
	)
}
