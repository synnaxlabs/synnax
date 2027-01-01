// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package color

import (
	"context"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes named colors in a transaction.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Named]
	named      group.NamedTable[Key, *Named]
	handled    group.HandledTable[Key, *Named]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a named color whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates a named color and gives it a key if it has none. A color in a group
// takes the project of the group, or none when the group is Core-wide. It returns an
// error wrapping validate.ErrValidation when the color is not valid, its group cannot
// hold a named color, a named color with the key exists, or another one has its name in
// its group or project. The commit broadcasts a create action that holds the stored
// color.
func (w Writer) Create(ctx context.Context, n *Named) error {
	if n.Key == uuid.Nil() {
		n.Key = uuid.New()
	}
	return w.write(ctx, n, func(ctx context.Context, tx gorp.Tx) error {
		if err := w.handled.Take(ctx, tx, n, w.named.RenameIfTaken); err != nil {
			return err
		}
		return w.named.Create(ctx, tx, n)
	})
}

// replace gives n the key and the handle of the stored color id and writes n in its
// place, by the rules of Create. It returns an error wrapping query.ErrNotFound when
// there is none, and one wrapping validate.ErrValidation when a built-in would leave
// the "Series" palette or move into a project.
func (w Writer) replace(ctx context.Context, id resource.ID, n *Named) (err error) {
	if n.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, n, w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Named](n.Key)).
		ChangeErr(func(_ gorp.Context, stored *Named) (*Named, error) {
			n.Handle = stored.Handle
			return n, checkBuiltinMove(
				*stored, project.Placement{Group: n.Group, Project: n.Project},
			)
		}).
		Exec))
}

// write fills in and checks n, then writes it through store.
func (w Writer) write(
	ctx context.Context,
	n *Named,
	store func(context.Context, gorp.Tx) error,
) error {
	if err := check(*n); err != nil {
		return err
	}
	if n.Group != nil {
		proj, err := project.GroupProject(ctx, w.tx, n.Group, resource.TypeColor)
		if err != nil {
			return err
		}
		n.Project = proj
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, n.Key, NewCreateAction(CreatePayload{Named: *n}))
	return nil
}

func check(n Named) error {
	if err := n.Validate(); err != nil {
		return err
	}
	if n.Position == nil {
		return nil
	}
	return validatePosition(*n.Position)
}

// CreateMany creates the named colors as Create does, stopping at the first error.
func (w Writer) CreateMany(ctx context.Context, named []Named) error {
	for i := range named {
		if err := w.Create(ctx, &named[i]); err != nil {
			return err
		}
	}
	return nil
}

// Apply applies the actions to the named color with the given key, and the commit
// broadcasts them. A move into a group also moves the color into the project of the
// group, or out of its project when the group is Core-wide. A move into another project
// moves it out of its group. Apply broadcasts the actions of each such move after acts
// and returns them. It returns an error wrapping validate.ErrValidation when an action
// is a create, the result is not valid, the new group cannot hold a named color, or a
// built-in would leave the "Series" palette or move into a project. It returns an error
// wrapping query.ErrNotFound when no named color has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var added []Action
	var followed handle.Handle
	if err := w.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *Named](key)).
		ChangeErr(func(_ gorp.Context, n *Named) (*Named, error) {
			next, err := Reduce(*n, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, n, &next); err != nil {
				return nil, err
			}
			if err := check(next); err != nil {
				return nil, err
			}
			var placed project.Placement
			if placed, added, err = project.Place(
				ctx,
				w.tx,
				resource.TypeColor,
				project.Placement{Group: n.Group, Project: n.Project},
				project.Placement{Group: next.Group, Project: next.Project},
				newSetAction,
				newRemoveAction,
			); err != nil {
				return nil, err
			}
			if err := checkBuiltinMove(*n, placed); err != nil {
				return nil, err
			}
			next.Group, next.Project = placed.Group, placed.Project
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, added)...)
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	return added, nil
}

// checkBuiltinMove returns a validation error when n is a built-in and to puts it in
// another project or another palette. An older release could leave a built-in in no
// palette, so the check of the palette alone does not keep it Core-wide.
func checkBuiltinMove(n Named, to project.Placement) error {
	if !isBuiltin(n.Key) {
		return nil
	}
	if lo.FromPtr(to.Project) != lo.FromPtr(n.Project) {
		return errors.Wrapf(
			validate.ErrValidation,
			"cannot move built-in color %s into a project",
			n.Name,
		)
	}
	if lo.FromPtr(to.Group) != lo.FromPtr(n.Group) {
		return errors.Wrapf(
			validate.ErrValidation,
			"cannot move built-in color %s out of the Series palette",
			n.Name,
		)
	}
	return nil
}

// setProject moves the named colors with keys into p, or makes them Core-wide when p is
// nil. It returns an error wrapping validate.ErrValidation when p is not nil and one of
// them is built in.
func (w Writer) setProject(ctx context.Context, p *project.Key, keys ...Key) error {
	act := newRemoveAction(patch.Remove{Key: "project"})
	if p != nil {
		act = newSetAction(patch.Set{Path: []string{"project"}, Value: *p})
	}
	var moved []Key
	if err := w.table.NewUpdate().
		Where(gorp.And(
			gorp.MatchKeys[Key, *Named](keys...),
			gorp.Match(func(_ gorp.Context, n *Named) (bool, error) {
				return lo.FromPtr(n.Project) != lo.FromPtr(p), nil
			}),
		)).
		ChangeErr(func(_ gorp.Context, n *Named) (*Named, error) {
			if err := checkBuiltinMove(
				*n,
				project.Placement{Group: n.Group, Project: p},
			); err != nil {
				return nil, err
			}
			moved = append(moved, n.Key)
			n.Project = p
			return n, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, k := range moved {
		w.dispatcher.Attach(w.tx, k, act)
	}
	return nil
}

// Delete deletes the named colors with the given keys. A key with no named color is not
// an error. It returns an error wrapping validate.ErrValidation for a built-in named
// color, and then deletes none of them.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Named](keys...)).
		Guard(func(_ gorp.Context, n *Named) error {
			if isBuiltin(n.Key) {
				return errors.Wrapf(
					validate.ErrValidation,
					"cannot delete built-in color %s",
					n.Name,
				)
			}
			return nil
		}).
		Exec(ctx, w.tx)
}
