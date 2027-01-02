// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package label

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
)

// Writer wraps a transaction to create, update, and delete labels.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Label]
	named      group.NamedTable[Key, *Label]
	handled    group.HandledTable[Key, *Label]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a label whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates a new label, assigning it a unique key if one is not provided. It
// returns an error wrapping validate.ErrValidation when a label with the key or the
// name exists. The commit carries a create action that holds the stored label.
func (w Writer) Create(ctx context.Context, l *Label) error {
	if l.Key == uuid.Nil() {
		l.Key = uuid.New()
	}
	if err := w.handled.Take(ctx, w.tx, l, w.named.RenameIfTaken); err != nil {
		return err
	}
	return w.write(ctx, l, func(ctx context.Context, tx gorp.Tx) error {
		return w.named.Create(ctx, tx, l)
	})
}

// replace gives l the key of the stored label id and writes l in its place, by the
// rules of Create. It returns an error wrapping query.ErrNotFound when there is none.
func (w Writer) replace(ctx context.Context, id resource.ID, l *Label) (err error) {
	if l.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, l, w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Label](l.Key)).
		Change(func(_ gorp.Context, stored *Label) *Label {
			l.Handle = stored.Handle
			return l
		}).
		Exec))
}

// write checks l, then writes it through store.
func (w Writer) write(
	ctx context.Context,
	l *Label,
	store func(context.Context, gorp.Tx) error,
) error {
	if err := l.Validate(); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx,
		l.Key,
		NewCreateAction(CreatePayload{Label: *l}),
	)
	return nil
}

// Apply applies the actions to the label with the given key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Apply
// returns an error wrapping validate.ErrValidation when an action is a create or the
// result fails to decode or validate, and an error wrapping query.ErrNotFound when no
// label has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	followed, err := w.apply(ctx, key, acts)
	if err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	return nil
}

// apply applies the actions to the label with the given key and stores the result.
func (w Writer) apply(
	ctx context.Context,
	key Key,
	acts []Action,
) (followed handle.Handle, err error) {
	err = group.SiblingError(w.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *Label](key)).
		ChangeErr(func(_ gorp.Context, l *Label) (*Label, error) {
			next, err := Reduce(*l, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, l, &next); err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			return &next, nil
		}).
		Exec(ctx, w.tx))
	return followed, err
}

// CreateMany creates multiple labels in a single transaction. It returns an error
// wrapping validate.ErrValidation when a label with one of their keys exists.
func (w Writer) CreateMany(ctx context.Context, labels *[]Label) error {
	for i := range *labels {
		if err := w.Create(ctx, &(*labels)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes a label from the database. Delete is idempotent, and will not return
// an error if the label does not exist.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Label](keys...)).
		Exec(ctx, w.tx)
}
