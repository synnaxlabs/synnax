// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus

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
)

// Writer creates, updates, and deletes CAN buses in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Bus]
	named      group.NamedTable[Key, *Bus]
	handled    group.HandledTable[Key, *Bus]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the actions
// it broadcasts, so the client that sent them recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a bus whose name is taken.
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

func (w Writer) setStatus(ctx context.Context, s Bus) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](s.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		st = status.Pending(s.ResourceID(), StatusDetails{})
	} else if err != nil {
		return err
	}
	if !st.Details.State.IsValid() {
		// A new status, or one that a client set with no details, starts closed.
		st.Details = StatusDetails{Bus: s.Key, State: StateClosed}
	}
	st.Name = s.Name
	st.Details.Rack = s.Rack
	return w.status.Set(ctx, &st)
}

// Create stores s and writes a pending status when it has none. An existing status
// takes the name and rack of s. A bus with a nil key gets a new one. It returns a
// validation error when s is invalid, its name is taken, or its rack does not exist.
// After the transaction commits, Create broadcasts a create action that carries the
// stored bus.
func (w Writer) Create(ctx context.Context, s *Bus) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s.Key == uuid.Nil() {
		s.Key = uuid.New()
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
	w.dispatcher.Attach(w.tx, s.Key, NewCreateAction(CreatePayload{Bus: *s}))
	return nil
}

// Apply applies the actions to the bus stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so concurrent actions on other paths survive. A rename or
// rack move updates the status. Apply returns an error wrapping query.ErrNotFound when
// no bus is stored under key, and a validation error when an action is a create or
// fails, or the result is invalid or has a taken name.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if len(acts) == 0 {
		return nil
	}
	return w.update(ctx, key, func(s Bus) (Bus, error) {
		return Reduce(s, acts...)
	}, acts...)
}

// update applies change to the bus stored under key and broadcasts acts, the actions
// that change applies. A rename or rack move updates the status. With no acts, a new
// name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Bus) (Bus, error),
	acts ...Action,
) error {
	var prev, next Bus
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Bus](key)).
		ChangeErr(func(_ gorp.Context, s *Bus) (*Bus, error) {
			prev = *s
			updated, err := change(*s)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, s, &updated)
			}
			if err != nil {
				return nil, err
			}
			updated.Key = key
			if err = updated.Validate(); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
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

// replace stores s, read from a file, over the bus that id names, and fills s with the
// stored bus. After the transaction commits, replace broadcasts a create action that
// carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Bus) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Bus) (Bus, error) {
		s.Handle = stored.Handle
		return *s, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Bus](key)), s).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Bus: *s}))
	return nil
}

// Delete removes the buses stored under keys with their statuses. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Bus](keys...)).
		Exec(ctx, w.tx)
}
