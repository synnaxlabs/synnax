// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package role

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

type Writer struct {
	tx            gorp.Tx
	allowInternal bool
	table         *gorp.Table[Key, *Role]
	named         group.NamedTable[Key, *Role]
	handled       group.HandledTable[Key, *Role]
	dispatcher    actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a role whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates a new role in the database. It returns an error wrapping
// validate.ErrValidation when a role with the key or the name exists. The commit
// carries a create action that holds the stored role.
func (w Writer) Create(ctx context.Context, r *Role) error {
	if r.Key == uuid.Nil() {
		r.Key = uuid.New()
	}
	if r.Internal && !w.allowInternal {
		return errors.Wrap(validate.ErrValidation, "cannot create internal role")
	}
	if err := w.handled.Take(ctx, w.tx, r, w.named.RenameIfTaken); err != nil {
		return err
	}
	return w.write(ctx, r, func(ctx context.Context, tx gorp.Tx) error {
		return w.named.Create(ctx, tx, r)
	})
}

// replace gives r the key of the stored role id and writes r in its place. It returns
// an error wrapping query.ErrNotFound when there is none, and one wrapping
// validate.ErrValidation when the stored role is built in and w does not allow internal
// writes.
func (w Writer) replace(ctx context.Context, id resource.ID, r *Role) (err error) {
	if r.Key, err = KeyFromResourceID(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, r, w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Role](r.Key)).
		ChangeErr(func(_ gorp.Context, stored *Role) (*Role, error) {
			if stored.Internal && !w.allowInternal {
				return nil, errors.Wrapf(
					validate.ErrValidation,
					"cannot change built-in role %s",
					stored.Name,
				)
			}
			r.Handle, r.Internal = stored.Handle, stored.Internal
			return r, nil
		}).
		Exec))
}

// write checks r, then writes it through store.
func (w Writer) write(
	ctx context.Context,
	r *Role,
	store func(context.Context, gorp.Tx) error,
) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, r.Key, NewCreateAction(CreatePayload{Role: *r}))
	return nil
}

// CreateMany creates the given roles. It returns an error wrapping
// validate.ErrValidation when a role with one of their keys exists.
func (w Writer) CreateMany(ctx context.Context, roles *[]Role) error {
	for i := range *roles {
		if err := w.Create(ctx, &(*roles)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Replace moves each user, rack, and policy that holds the role with key from to the
// role with key to, then deletes from. It returns an error wrapping
// validate.ErrValidation when from equals to or is built in and w does not allow
// internal writes, and one wrapping query.ErrNotFound when from or to does not exist.
func (w Writer) Replace(ctx context.Context, from, to Key) error {
	if err := w.table.Retarget(ctx, w.tx, map[Key]Key{from: to}); err != nil {
		return err
	}
	return w.Delete(ctx, from)
}

// Delete removes a role and its policies from the database. It returns a validation
// error for a built-in role, or for a role that a user or rack holds.
func (w Writer) Delete(ctx context.Context, key Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Role](key)).
		Guard(func(_ gorp.Context, r *Role) error {
			if r.Internal && !w.allowInternal {
				return errors.Wrap(validate.ErrValidation, "cannot delete builtin role")
			}
			return nil
		}).
		Exec(ctx, w.tx)
}
